package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// advanceMarketplaceTimeOrderInTx settles one locked time order through a state
// boundary. Callers must lock the plan (new snapshots) or listing (legacy)
// before the order, so service transitions share a consistent lock hierarchy.
func advanceMarketplaceTimeOrderInTx(tx *gorm.DB, order *model.MarketplaceOrder, at int64, listingActive bool) (int64, error) {
	if order == nil || model.MarketplaceOrderMode(order) != constant.MarketplacePackageModeTime {
		return 0, fmt.Errorf("%w: expected a time marketplace order", model.ErrMarketplaceSettlementInput)
	}
	if order.Status != constant.MarketplaceOrderStatusActive {
		return 0, nil
	}
	duration := model.MarketplaceOrderDurationSeconds(order)
	if duration <= 0 || (order.CreatedTime <= 0 && order.LastAccrualAt <= 0) {
		return 0, fmt.Errorf("%w: marketplace time order %d has no trustworthy duration or start time", model.ErrMarketplaceSettlementInput, order.Id)
	}
	plan, err := model.PlanMarketplaceTimeAccrual(model.MarketplaceTimeAccrual{
		OrderId:         order.Id,
		At:              at,
		ListingActive:   listingActive,
		ServedSeconds:   order.ServedSeconds,
		LastAccrualAt:   order.LastAccrualAt,
		DurationSeconds: duration,
		ExpiredTime:     order.ExpiredTime,
		CreatedTime:     order.CreatedTime,
		StoppedAt:       order.AccrualStoppedAt,
		ResumedAt:       order.AccrualResumedAt,
	})
	if err != nil {
		return 0, err
	}
	if plan.LastAccrualAt > order.LastAccrualAt {
		if err := model.AccrueMarketplaceServedSecondsInTx(tx, order, plan.DeltaSeconds, plan.LastAccrualAt); err != nil {
			return 0, err
		}
	}
	legacyListingOrder := order.SnapshotVersion == 0 && order.SubscriptionPlanId == 0
	if (legacyListingOrder || listingActive) && (order.AccrualStoppedAt != 0 || order.AccrualResumedAt != 0) {
		if err := model.ClearMarketplaceTimeOrderAccrualPause(tx, order.Id); err != nil {
			return 0, err
		}
		order.AccrualStoppedAt = 0
		order.AccrualResumedAt = 0
	}
	if err := SettleMarketplaceOrderUsageInTx(tx, order.Id, 0); err != nil {
		return 0, err
	}
	return plan.DeltaSeconds, nil
}

// advanceMarketplaceListingTimeOrdersInTx closes each time order's interval at
// a listing status change. The listing is already locked by the caller.
func advanceMarketplaceListingTimeOrdersInTx(tx *gorm.DB, listingId int, at int64, wasActive bool) error {
	if listingId <= 0 || at <= 0 {
		return errors.New("invalid marketplace listing accrual boundary")
	}
	var orderIds []int
	if err := tx.Model(&model.MarketplaceOrder{}).
		Where("listing_id = ? AND subscription_plan_id = 0 AND mode = ? AND status = ?", listingId, constant.MarketplacePackageModeTime, constant.MarketplaceOrderStatusActive).
		Order("id ASC").Pluck("id", &orderIds).Error; err != nil {
		return err
	}
	for _, orderId := range orderIds {
		order, err := model.LockMarketplaceOrder(tx, orderId)
		if err != nil {
			return err
		}
		if order.ListingId != listingId || order.Status != constant.MarketplaceOrderStatusActive {
			continue
		}
		if _, err := advanceMarketplaceTimeOrderInTx(tx, order, at, wasActive); err != nil {
			return err
		}
	}
	return nil
}
