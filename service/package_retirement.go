package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

// RetirePersonalTokenPackages takes the token-quantity mode off the personal
// package market entirely.
//
// Personal packages now sell an amount quota or a service window, so:
//   - every personal plan that still sells tokens is unpublished and disabled,
//     which also makes it invalid to republish;
//   - every active personal token order is refunded by its unused token share
//     and closed, so buyers do not keep a contract the product no longer sells.
//
// The step is idempotent: publishing state is a plain update, and the refund
// path only acts on orders that are still active, so a second instance (or a
// restart) finds nothing left to do. Legacy listing-market token packages are
// untouched.
func RetirePersonalTokenPackages() error {
	if model.DB == nil {
		return errors.New("database is unavailable")
	}
	if err := model.DB.Model(&model.SubscriptionPlan{}).
		Where("service_scope = ? AND mode = ? AND (publication_status <> ? OR enabled = ?)",
			model.SubscriptionServiceChannel, constant.MarketplacePackageModeTokens, model.PlanPublicationUnpublished, true).
		Updates(map[string]any{"publication_status": model.PlanPublicationUnpublished, "enabled": false, "updated_at": common.GetTimestamp()}).Error; err != nil {
		return err
	}
	var orderIDs []int
	if err := model.DB.Model(&model.MarketplaceOrder{}).
		Where("subscription_plan_id > 0 AND mode = ? AND status = ?",
			constant.MarketplacePackageModeTokens, constant.MarketplaceOrderStatusActive).
		Order("id ASC").Pluck("id", &orderIDs).Error; err != nil {
		return err
	}
	for _, orderID := range orderIDs {
		outcome, err := RefundMarketplaceOrder(orderID)
		if err != nil && !errors.Is(err, ErrMarketplaceOrderSettlementPending) {
			// Keep going: one damaged order must not stop the rest from closing.
			common.SysError(fmt.Sprintf("failed to retire personal token package order %d: %v", orderID, err))
			continue
		}
		if outcome.RefundQuota > 0 {
			common.SysLog(fmt.Sprintf("retired personal token package order %d and refunded %d quota to buyer %d", orderID, outcome.RefundQuota, outcome.BuyerId))
		}
	}
	return nil
}
