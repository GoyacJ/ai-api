package service

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"gorm.io/gorm"
)

const (
	marketplaceExpireTickInterval = 5 * time.Minute
	marketplaceExpireBatchSize    = 200
	marketplacePauseRefundBatch   = 50
	marketplaceHeldUnfreezeBatch  = 100
)

var marketplaceExpireRunning atomic.Bool

// RunMarketplaceMaintenanceOnceForSystemTask runs one leased marketplace maintenance pass.
func RunMarketplaceMaintenanceOnceForSystemTask() { runMarketplaceMaintenanceOnce() }

// StartMarketplaceOrderExpireTask is retained for compatibility; the system-task
// scheduler is the authoritative multi-instance entry point.
func StartMarketplaceOrderExpireTask() {
	return
}

func runMarketplaceMaintenanceOnce() {
	if !marketplaceExpireRunning.CompareAndSwap(false, true) {
		return
	}
	defer marketplaceExpireRunning.Store(false)

	ctx := context.Background()
	now := common.GetTimestamp()
	total := 0
	for {
		expired, err := ExpireDueMarketplaceOrders(now, marketplaceExpireBatchSize)
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("marketplace order expire task failed: %v", err))
			break
		}
		total += expired
		if expired < marketplaceExpireBatchSize {
			break
		}
	}
	refunded := refundOverdueMarketplaceListings(now)
	unfrozen := unfreezeDueMarketplaceHolds(now)
	probed := probeDueMarketplaceListings(now)
	refreshMarketplaceListingStats()
	if total > 0 || refunded > 0 || unfrozen > 0 || probed > 0 {
		logger.LogInfo(ctx, fmt.Sprintf(
			"marketplace maintenance finished: expired=%d auto_refunded=%d unfrozen=%d probed=%d",
			total, refunded, unfrozen, probed))
	}
}

// unfreezeDueMarketplaceHolds 是 marketplace_release_hold 任务：解冻到期的
// custom 释放，把额度从卖家 held 转回 available，返回解冻的额度总量。
//
// 每个卖家在独立事务内处理，一个卖家失败不影响其他卖家；卖家自身的选择以
// 余额行锁串行化，因此并发跑两次维护不会重复解冻。
func unfreezeDueMarketplaceHolds(now int64) int64 {
	sellerIds, err := model.QueryMarketplaceHeldSellers(now, marketplaceHeldUnfreezeBatch)
	if err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("failed to query frozen marketplace holds: %v", err))
		return 0
	}
	var total int64
	for _, sellerId := range sellerIds {
		unfrozen := int64(0)
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			value, err := model.UnfreezeMarketplaceHeld(tx, sellerId, now)
			if err != nil {
				return err
			}
			unfrozen = value
			return nil
		})
		if err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to unfreeze marketplace holds for seller %d: %v", sellerId, err))
			continue
		}
		total += unfrozen
	}
	return total
}

// refundOverdueMarketplaceListings 对暂停或投诉超时的挂单执行自动退款，返回退款订单数。
func refundOverdueMarketplaceListings(now int64) int {
	settings := marketplace_setting.GetMarketplaceSetting()
	if settings.PauseRefundAfterSeconds <= 0 {
		return 0
	}
	threshold := now - settings.PauseRefundAfterSeconds
	var listings []model.MarketplaceListing
	if err := model.DB.
		Where("status IN ? AND paused_time > 0 AND paused_time <= ?",
			[]string{constant.MarketplaceListingStatusPaused, constant.MarketplaceListingStatusDisputed}, threshold).
		Order("id ASC").Limit(marketplacePauseRefundBatch).Find(&listings).Error; err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("failed to query overdue paused listings: %v", err))
		return 0
	}
	refunded := 0
	for i := range listings {
		count, err := MarketplacePauseRefundListing(listings[i].Id, now)
		if err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to auto-refund listing %d: %v", listings[i].Id, err))
			continue
		}
		refunded += count
	}
	return refunded
}

// ExpireDueMarketplaceOrders 关闭一批到期订单，返回处理数量。
//
// 每个订单在独立事务内结清，因此一个订单失败不会回滚其他订单。订单在事务内
// 先用 lockForUpdate 重新读取，避免与并发的用量结算重复释放卖家收入。
func ExpireDueMarketplaceOrders(now int64, limit int) (int, error) {
	var candidates []model.MarketplaceOrder
	if err := model.DB.
		Where("status = ? AND expired_time > 0 AND expired_time <= ?", constant.MarketplaceOrderStatusActive, now).
		Order("id ASC").Limit(limit).Find(&candidates).Error; err != nil {
		return 0, err
	}
	if len(candidates) == 0 {
		return 0, nil
	}

	processed := 0
	for i := range candidates {
		orderId := candidates[i].Id
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			order, err := model.LockMarketplaceOrder(tx, orderId)
			if err != nil {
				return err
			}
			if order.Status != constant.MarketplaceOrderStatusActive {
				// 已被其他路径关闭（耗尽/退款/取消）。
				return nil
			}
			if order.ExpiredTime == 0 || order.ExpiredTime > now {
				return nil
			}
			// 结清剩余 pending：按同一费率释放给卖家，手续费归平台。
			// 复用正向释放路径，custom 挂单的这部分收入同样进入冻结期。
			remaining := max(order.SellerPending, 0)
			release, fee, err := model.MarketplaceSplitGross(remaining, order.FeeRate)
			if err != nil {
				return err
			}
			if err := releaseMarketplaceIncome(tx, order, release, fee); err != nil {
				return err
			}
			return model.SetMarketplaceOrderStatus(tx, order.Id, order.TokenId, constant.MarketplaceOrderStatusExpired)
		})
		if err != nil {
			logger.LogWarn(context.Background(), fmt.Sprintf("failed to expire marketplace order %d: %v", orderId, err))
			continue
		}
		InvalidateMarketplaceOrder(orderId)
		processed++
	}
	return processed, nil
}
