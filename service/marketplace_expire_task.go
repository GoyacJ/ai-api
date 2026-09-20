package service

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	marketplaceExpireTickInterval = 5 * time.Minute
	marketplaceExpireBatchSize    = 200
	marketplacePauseRefundBatch   = 50
)

var (
	marketplaceExpireOnce    sync.Once
	marketplaceExpireRunning atomic.Bool
)

// StartMarketplaceOrderExpireTask 每 5 分钟执行两项市场维护：
//  1. 到期订单置 expired、结清剩余 pending 并禁用其市场 Token；
//  2. 暂停超过 pause_refund_after_seconds 的挂单，对其 active 订单自动退款。
//
// 仅在主节点运行。
func StartMarketplaceOrderExpireTask() {
	marketplaceExpireOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(),
				fmt.Sprintf("marketplace order expire task started: tick=%s", marketplaceExpireTickInterval))
			ticker := time.NewTicker(marketplaceExpireTickInterval)
			defer ticker.Stop()

			runMarketplaceMaintenanceOnce()
			for range ticker.C {
				runMarketplaceMaintenanceOnce()
			}
		})
	})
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
	if total > 0 || refunded > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("marketplace maintenance finished: expired=%d auto_refunded=%d", total, refunded))
	}
}

// refundOverdueMarketplaceListings 对暂停超时的挂单执行自动退款，返回退款订单数。
func refundOverdueMarketplaceListings(now int64) int {
	settings := marketplace_setting.GetMarketplaceSetting()
	if settings.PauseRefundAfterSeconds <= 0 {
		return 0
	}
	threshold := now - settings.PauseRefundAfterSeconds
	var listings []model.MarketplaceListing
	if err := model.DB.
		Where("status = ? AND paused_time > 0 AND paused_time <= ?",
			constant.MarketplaceListingStatusPaused, threshold).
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
			remaining := max(order.SellerPending, 0)
			release, fee, err := model.MarketplaceSplitGross(remaining, order.FeeRate)
			if err != nil {
				return err
			}
			if release > 0 {
				if err := model.AddMarketplaceSellerReleased(tx, order.Id, -(release + fee), release); err != nil {
					return err
				}
				if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
					UserId: order.SellerId, OrderId: order.Id,
					Type: constant.MarketplaceLedgerTypeRelease, Amount: -release,
				}); err != nil {
					return err
				}
			}
			if fee > 0 {
				if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
					UserId: order.SellerId, OrderId: order.Id,
					Type: constant.MarketplaceLedgerTypeFee, Amount: -fee,
				}); err != nil {
					return err
				}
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
