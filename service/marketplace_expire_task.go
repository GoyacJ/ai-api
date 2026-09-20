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

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

const (
	marketplaceExpireTickInterval = 5 * time.Minute
	marketplaceExpireBatchSize    = 200
)

var (
	marketplaceExpireOnce    sync.Once
	marketplaceExpireRunning atomic.Bool
)

// StartMarketplaceOrderExpireTask 每 5 分钟把到期订单置为 expired、结清剩余
// pending 并禁用其市场 Token。仅在主节点运行。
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

			runMarketplaceOrderExpireOnce()
			for range ticker.C {
				runMarketplaceOrderExpireOnce()
			}
		})
	})
}

func runMarketplaceOrderExpireOnce() {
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
			return
		}
		total += expired
		if expired < marketplaceExpireBatchSize {
			break
		}
	}
	if total > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("marketplace order expire task finished: expired=%d", total))
	}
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
