package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// PackageOrderFulfillment is the trusted service state for a locked order. Sales
// publication is deliberately absent: unpublishing never revokes sold service.
type PackageOrderFulfillment struct {
	Order   *model.MarketplaceOrder
	Plan    *model.SubscriptionPlan
	Listing *model.MarketplaceListing
	Channel *model.Channel
	Active  bool
}

// LockPackageOrderFulfillment locks the service resource before the order. The
// hint must be loaded outside the transaction; immutable references are checked
// again after locking so a stale hint cannot select a different lock hierarchy.
func LockPackageOrderFulfillment(tx *gorm.DB, hint *model.MarketplaceOrder) (*PackageOrderFulfillment, error) {
	if tx == nil || hint == nil || hint.Id <= 0 {
		return nil, errors.New("invalid marketplace fulfillment reference")
	}
	state := &PackageOrderFulfillment{}
	if hint.SubscriptionPlanId > 0 {
		if (hint.SnapshotVersion < 0 || hint.SnapshotVersion > 3) || hint.ChannelId <= 0 {
			return nil, errors.New("invalid marketplace package order snapshot")
		}
		plan, err := model.LockSubscriptionPlan(tx, hint.SubscriptionPlanId)
		if err != nil {
			return nil, err
		}
		state.Plan = plan
		if plan.ServiceScope != model.SubscriptionServiceChannel || plan.OwnerUserId != hint.SellerId || plan.ChannelId != hint.ChannelId {
			return nil, errors.New("marketplace package order service reference mismatch")
		}
		var channel model.Channel
		err = tx.Where("id = ?", hint.ChannelId).First(&channel).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil {
			state.Channel = &channel
		}
		state.Active = plan.FulfillmentStatus == model.PlanFulfillmentActive &&
			err == nil && channel.OwnerUserId == hint.SellerId && channel.IsPersonal() && channel.Status == common.ChannelStatusEnabled
		if !state.Active && plan.FulfillmentStatus == model.PlanFulfillmentActive {
			if err := TransitionPackagePlanFulfillmentInTx(tx, plan, model.PlanFulfillmentSuspended, "channel", common.GetTimestamp()); err != nil {
				return nil, err
			}
		}
	} else if hint.SnapshotVersion != 0 {
		return nil, errors.New("versioned marketplace order has no package fulfillment reference")
	} else if hint.ListingId > 0 {
		listing, err := model.LockMarketplaceListing(tx, hint.ListingId)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		state.Listing = listing
		state.Active = listing != nil && listing.Status == constant.MarketplaceListingStatusActive
	}
	order, err := model.LockMarketplaceOrder(tx, hint.Id)
	if err != nil {
		return nil, err
	}
	if order.ListingId != hint.ListingId || order.SubscriptionPlanId != hint.SubscriptionPlanId || order.ChannelId != hint.ChannelId || order.SnapshotVersion != hint.SnapshotVersion || order.SellerId != hint.SellerId {
		return nil, errors.New("marketplace order service reference changed while locking")
	}
	if order.SubscriptionPlanId == 0 && order.SnapshotVersion == 0 && order.Status == constant.MarketplaceOrderStatusActive && state.Listing == nil && model.MarketplaceOrderMode(order) == constant.MarketplacePackageModeTime {
		return nil, fmt.Errorf("marketplace time order %d has no trusted listing state", order.Id)
	}
	state.Order = order
	return state, nil
}

// TransitionPackagePlanFulfillmentInTx changes service, not publication. Callers
// must hold the plan lock before calling; all time orders are locked by ID and
// their previous service interval is settled before the boundary is written.
func TransitionPackagePlanFulfillmentInTx(tx *gorm.DB, plan *model.SubscriptionPlan, status string, reason string, at int64) error {
	return transitionPackagePlanFulfillmentInTx(tx, plan, status, reason, at, false)
}

func transitionPackagePlanFulfillmentInTx(tx *gorm.DB, plan *model.SubscriptionPlan, status string, reason string, at int64, listingWillEnableChannel bool) error {
	if plan == nil || plan.ServiceScope != model.SubscriptionServiceChannel || at <= 0 {
		return errors.New("invalid package fulfillment transition")
	}
	if status != model.PlanFulfillmentActive && status != model.PlanFulfillmentSuspended && status != model.PlanFulfillmentBanned {
		return errors.New("invalid package fulfillment status")
	}
	if plan.FulfillmentStatus == status {
		if status != model.PlanFulfillmentActive && plan.FulfillmentSuspensionReason != reason {
			if err := tx.Model(&model.SubscriptionPlan{}).Where("id = ?", plan.Id).Update("fulfillment_suspension_reason", reason).Error; err != nil {
				return err
			}
			plan.FulfillmentSuspensionReason = reason
		}
		return nil
	}
	if status == model.PlanFulfillmentActive {
		var open int64
		if err := tx.Model(&model.MarketplaceDispute{}).Where("subscription_plan_id = ? AND status = ?", plan.Id, constant.MarketplaceDisputeStatusOpen).Count(&open).Error; err != nil {
			return err
		}
		if open > 0 {
			return errors.New("package fulfillment has unresolved disputes")
		}
		var channel model.Channel
		if err := tx.Where("id = ? AND owner_user_id = ?", plan.ChannelId, plan.OwnerUserId).First(&channel).Error; err != nil {
			return err
		}
		if !channel.IsPersonal() || channel.Status != common.ChannelStatusEnabled && !listingWillEnableChannel {
			return errors.New("package fulfillment channel is not personal")
		}
		reason = ""
	}
	orders, err := lockPackagePlanTimeOrders(tx, plan.Id)
	if err != nil {
		return err
	}
	for _, order := range orders {
		if (order.SnapshotVersion < 0 || order.SnapshotVersion > 3) || order.SubscriptionPlanId != plan.Id || order.ChannelId != plan.ChannelId || order.SellerId != plan.OwnerUserId {
			return errors.New("package time order service reference mismatch")
		}
		if _, err := advanceMarketplaceTimeOrderInTx(tx, order, at, plan.FulfillmentStatus == model.PlanFulfillmentActive); err != nil {
			return err
		}
		stop := at
		if status == model.PlanFulfillmentActive {
			stop = 0
		}
		if err := tx.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{"accrual_stopped_at": stop, "accrual_resumed_at": 0}).Error; err != nil {
			return err
		}
	}
	stoppedAt := at
	if status == model.PlanFulfillmentActive {
		stoppedAt = 0
	}
	if err := tx.Model(&model.SubscriptionPlan{}).Where("id = ?", plan.Id).
		Updates(map[string]any{"fulfillment_status": status, "fulfillment_stopped_at": stoppedAt, "fulfillment_suspension_reason": reason}).Error; err != nil {
		return err
	}
	plan.FulfillmentStatus = status
	plan.FulfillmentStoppedAt = stoppedAt
	plan.FulfillmentSuspensionReason = reason
	return nil
}

// lockLegacyListingPackageState locks every migrated plan before every active
// time order for a listing. The caller already holds the listing row lock; this
// preserves listing -> plan ID -> order ID -> seller balance ordering.
func LockMarketplaceListingFulfillmentState(tx *gorm.DB, listingID int) ([]*model.SubscriptionPlan, error) {
	if tx == nil || listingID <= 0 {
		return nil, errors.New("invalid marketplace listing fulfillment reference")
	}
	var hints []model.SubscriptionPlan
	if err := tx.Where("service_scope = ? AND legacy_listing_id = ?", model.SubscriptionServiceChannel, listingID).
		Order("id ASC").Find(&hints).Error; err != nil {
		return nil, err
	}
	plans := make([]*model.SubscriptionPlan, 0, len(hints))
	planIDs := make([]int, 0, len(hints))
	for i := range hints {
		plan, err := model.LockSubscriptionPlan(tx, hints[i].Id)
		if err != nil {
			return nil, err
		}
		plans = append(plans, plan)
		planIDs = append(planIDs, plan.Id)
	}
	var orderIDs []int
	query := tx.Model(&model.MarketplaceOrder{}).
		Where("listing_id = ? AND mode = ? AND status = ?", listingID, constant.MarketplacePackageModeTime, constant.MarketplaceOrderStatusActive)
	if len(planIDs) > 0 {
		query = query.Where("subscription_plan_id = 0 OR subscription_plan_id IN ?", planIDs)
	} else {
		query = query.Where("subscription_plan_id = 0")
	}
	if err := query.Order("id ASC").Pluck("id", &orderIDs).Error; err != nil {
		return nil, err
	}
	for _, orderID := range orderIDs {
		if _, err := model.LockMarketplaceOrder(tx, orderID); err != nil {
			return nil, err
		}
	}
	return plans, nil
}

func transitionLegacyListingPackagePlansInTx(tx *gorm.DB, plans []*model.SubscriptionPlan, listingID int, status string, at int64) error {
	if status == model.PlanFulfillmentActive {
		var open int64
		if err := tx.Model(&model.MarketplaceDispute{}).
			Where("listing_id = ? AND status = ?", listingID, constant.MarketplaceDisputeStatusOpen).
			Count(&open).Error; err != nil {
			return err
		}
		if open > 0 {
			return nil
		}
	}
	for _, plan := range plans {
		switch status {
		case model.PlanFulfillmentSuspended:
			if plan.FulfillmentStatus != model.PlanFulfillmentActive {
				continue
			}
			if err := TransitionPackagePlanFulfillmentInTx(tx, plan, status, "legacy_listing", at); err != nil {
				return err
			}
		case model.PlanFulfillmentBanned:
			if plan.FulfillmentStatus == model.PlanFulfillmentBanned {
				continue
			}
			if err := TransitionPackagePlanFulfillmentInTx(tx, plan, status, "legacy_listing", at); err != nil {
				return err
			}
		case model.PlanFulfillmentActive:
			if plan.FulfillmentStatus != model.PlanFulfillmentSuspended || plan.FulfillmentSuspensionReason != "legacy_listing" {
				continue
			}
			var open int64
			if err := tx.Model(&model.MarketplaceDispute{}).
				Where("subscription_plan_id = ? AND status = ?", plan.Id, constant.MarketplaceDisputeStatusOpen).
				Count(&open).Error; err != nil {
				return err
			}
			if open > 0 {
				continue
			}
			if err := transitionPackagePlanFulfillmentInTx(tx, plan, status, "", at, true); err != nil {
				return err
			}
		default:
			return errors.New("invalid legacy listing package transition")
		}
	}
	return nil
}

// lockPackagePlanTimeOrders acquires all order locks before any income balance
// lock. Settling while still acquiring later orders can deadlock against a usage
// settlement which already owns that later order and is waiting for the balance.
func lockPackagePlanTimeOrders(tx *gorm.DB, planID int) ([]*model.MarketplaceOrder, error) {
	var hints []model.MarketplaceOrder
	if err := tx.Where("subscription_plan_id = ? AND mode = ? AND status = ?", planID,
		constant.MarketplacePackageModeTime, constant.MarketplaceOrderStatusActive).Order("id ASC").Find(&hints).Error; err != nil {
		return nil, err
	}
	orders := make([]*model.MarketplaceOrder, 0, len(hints))
	for i := range hints {
		order, err := model.LockMarketplaceOrder(tx, hints[i].Id)
		if err != nil {
			return nil, err
		}
		orders = append(orders, order)
	}
	return orders, nil
}

// SuspendPackagePlansForChannel stops every sold package on a failed channel,
// including unpublished/archived packages, without touching its sales state.
func SuspendPackagePlansForChannel(channelId int) (bool, error) {
	var plans []model.SubscriptionPlan
	if err := model.DB.Where("service_scope = ? AND channel_id = ? AND fulfillment_status IN ?", model.SubscriptionServiceChannel,
		channelId, []string{model.PlanFulfillmentActive, model.PlanFulfillmentSuspended}).Order("id ASC").Find(&plans).Error; err != nil {
		return false, err
	}
	changed := false
	for i := range plans {
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			plan, err := model.LockSubscriptionPlan(tx, plans[i].Id)
			if err != nil {
				return err
			}
			if plan.FulfillmentStatus == model.PlanFulfillmentBanned {
				return nil
			}
			return TransitionPackagePlanFulfillmentInTx(tx, plan, model.PlanFulfillmentSuspended, "channel", common.GetTimestamp())
		})
		if err != nil {
			return changed, err
		}
		model.InvalidateSubscriptionPlanCache(plans[i].Id)
		var ids []int
		if err := model.DB.Model(&model.MarketplaceOrder{}).Where("subscription_plan_id = ?", plans[i].Id).Pluck("id", &ids).Error; err != nil {
			return changed, err
		}
		for _, id := range ids {
			InvalidateMarketplaceOrder(id)
		}
		changed = true
	}
	return changed, nil
}

// invalidatePackagePlanOrders revokes every cached entitlement after a committed
// service transition; live fulfillment checks remain authoritative across nodes.
func invalidatePackagePlanOrders(planID int) {
	model.InvalidateSubscriptionPlanCache(planID)
	var ids []int
	if err := model.DB.Model(&model.MarketplaceOrder{}).Where("subscription_plan_id = ?", planID).Pluck("id", &ids).Error; err != nil {
		common.SysError(fmt.Sprintf("failed to invalidate package plan %d orders: %v", planID, err))
		return
	}
	for _, id := range ids {
		InvalidateMarketplaceOrder(id)
	}
}

// InvalidateMarketplaceListingFulfillmentCaches refreshes every migrated plan
// and order cache after a committed legacy listing transition.
func InvalidateMarketplaceListingFulfillmentCaches(listingID int) {
	if listingID <= 0 {
		return
	}
	var planIDs []int
	if err := model.DB.Model(&model.SubscriptionPlan{}).
		Where("service_scope = ? AND legacy_listing_id = ?", model.SubscriptionServiceChannel, listingID).
		Pluck("id", &planIDs).Error; err != nil {
		common.SysError(fmt.Sprintf("failed to load package plan caches for listing %d: %v", listingID, err))
		return
	}
	for _, planID := range planIDs {
		invalidatePackagePlanOrders(planID)
	}
}
