package service

import (
	"context"
	"errors"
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
	// marketplaceAccrualBatchSize 限制单次维护推进的时间订单数，避免一个周期
	// 里扫描并结算过多订单而拖长任务时间。
	marketplaceAccrualBatchSize = 200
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
	settledClosures := finalizeSettlingMarketplaceOrders(now, marketplaceExpireBatchSize)
	refunded := refundOverdueMarketplaceListings(now) + refundOverduePackagePlans(now)
	accrued := accrueDueMarketplaceTimeOrders(ctx, now, marketplaceAccrualBatchSize)
	unfrozen := unfreezeDueMarketplaceHolds(now)
	reclaimedTokens, reclaimedOrders := releaseStaleMarketplaceReservations(ctx, now)
	probed := probeDueMarketplaceListings(now)
	refreshMarketplaceListingStats()
	if total > 0 || settledClosures > 0 || refunded > 0 || accrued > 0 || unfrozen > 0 || probed > 0 || reclaimedOrders > 0 {
		logger.LogInfo(ctx, fmt.Sprintf(
			"marketplace maintenance finished: expired=%d settled_closures=%d auto_refunded=%d accrued=%d unfrozen=%d reclaimed_reservations=%d reclaimed_tokens=%d probed=%d",
			total, settledClosures, refunded, accrued, unfrozen, reclaimedOrders, reclaimedTokens, probed))
	}
}

// releaseStaleMarketplaceReservations 回收悬挂的 token 预留。
//
// 每笔请求自带硬截止时间与收尾宽限，因此回收按 receipt.expires_at 执行，不用订单
// 聚合时间戳推断某笔并发请求是否仍在运行。上游已开始或旧数据缺少期限时保留余额并
// 转入 unknown，等待可信用量或人工对账。
func releaseStaleMarketplaceReservations(ctx context.Context, now int64) (int64, int) {
	reclaimed, orders, err := model.ReleaseStaleMarketplaceOrderTokens(now, marketplaceAccrualBatchSize)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("marketplace stale reservation reclaim failed: %v", err))
		return 0, 0
	}
	if orders > 0 {
		logger.LogWarn(ctx, fmt.Sprintf(
			"marketplace reclaimed %d tokens across %d order(s) from requests proven not to have reached an upstream",
			reclaimed, orders))
	}
	return reclaimed, orders
}

// accrueDueMarketplaceTimeOrders 是时间套餐的收入推进任务。
//
// 时间套餐按「实际可服务秒数」线性确认卖家收入，而可服务秒数只有随时间流逝才能
// 算出，因此必须由周期性任务推进：每个活跃的时间订单按当前观察点算出本次新增的
// 可服务秒数，写回订单，再按累计目标结算一次收入。
//
// 幂等性由两道机制共同保证：
//
//  1. PlanMarketplaceTimeAccrual 只在观察点严格晚于 LastAccrualAt 时推进；
//  2. SettleMarketplaceOrderUsage 只入账「累计目标 − 已入账目标」的差额。
//
// 因此重复执行、乱序执行与进程重启都不会多记收入。挂单暂停期间时间照走但不计费
// （ListingActive=false 时增量为 0），恢复后从恢复时刻继续。
func accrueDueMarketplaceTimeOrders(ctx context.Context, now int64, batch int) int {
	if batch <= 0 {
		batch = marketplaceAccrualBatchSize
	}
	// 按 id 游标翻页，而不是每轮都取最小的 N 个订单。
	//
	// 固定取前 N 个会让长期 active 的订单永久占满批次：只要前 N 个订单始终存在，
	// 后面的订单就永远轮不到推进，它们的可服务时长和收入会一直不结算。游标保证
	// 单次维护遍历所有到期订单，同时把单轮工作量限制在 batch 之内。
	var (
		advanced int
		cursor   int
	)
	for {
		var orders []model.MarketplaceOrder
		err := model.DB.
			Where("mode = ? AND status = ? AND id > ?",
				constant.MarketplacePackageModeTime, constant.MarketplaceOrderStatusActive, cursor).
			Order("id").
			Limit(batch).
			Find(&orders).Error
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("marketplace time accrual query failed: %v", err))
			return advanced
		}
		if len(orders) == 0 {
			return advanced
		}
		cursor = orders[len(orders)-1].Id
		advanced += accrueMarketplaceTimeOrderBatch(ctx, now, orders)
		if len(orders) < batch {
			return advanced
		}
	}
}

// accrueMarketplaceTimeOrderBatch 推进一批时间订单，返回其中真正新增了可服务秒数的
// 订单数。
func accrueMarketplaceTimeOrderBatch(ctx context.Context, now int64, orders []model.MarketplaceOrder) int {
	advanced := 0
	for i := range orders {
		orderId := orders[i].Id
		var delta int64
		accrualErr := model.DB.Transaction(func(tx *gorm.DB) error {
			fulfillment, err := LockPackageOrderFulfillment(tx, &orders[i])
			if err != nil {
				return err
			}
			order := fulfillment.Order
			if order.Status != constant.MarketplaceOrderStatusActive {
				return nil
			}
			delta, err = advanceMarketplaceTimeOrderInTx(tx, order, now, fulfillment.Active)
			return err
		})
		if accrualErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("marketplace time order %d accrual failed: %v", orderId, accrualErr))
			continue
		}
		if delta > 0 {
			advanced++
		}
	}
	return advanced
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

// refundOverduePackagePlans uses service suspension, never publication, as the
// automatic refund clock. Archived/unpublished packages keep servicing normally.
func refundOverduePackagePlans(now int64) int {
	settings := marketplace_setting.GetMarketplaceSetting()
	if settings.PauseRefundAfterSeconds <= 0 {
		return 0
	}
	var plans []model.SubscriptionPlan
	if err := model.DB.Where("service_scope = ? AND fulfillment_status = ? AND fulfillment_stopped_at > 0 AND fulfillment_stopped_at <= ?", model.SubscriptionServiceChannel,
		model.PlanFulfillmentSuspended, now-settings.PauseRefundAfterSeconds).Order("id ASC").Limit(marketplacePauseRefundBatch).Find(&plans).Error; err != nil {
		common.SysError(fmt.Sprintf("failed to query overdue suspended package plans: %v", err))
		return 0
	}
	refunded := 0
	for i := range plans {
		var orders []model.MarketplaceOrder
		if err := model.DB.Where("subscription_plan_id = ? AND status = ?", plans[i].Id,
			constant.MarketplaceOrderStatusActive).Order("id ASC").Limit(marketplaceExpireBatchSize).Find(&orders).Error; err != nil {
			continue
		}
		for j := range orders {
			threshold := now - settings.PauseRefundAfterSeconds
			outcome, err := refundMarketplaceOrder(orders[j].Id, 0, &threshold)
			if err == nil && !outcome.AlreadyClosed {
				refunded++
			}
		}
	}
	return refunded
}

// ExpireDueMarketplaceOrders 关闭一批到期订单，返回处理数量。
//
// 每个订单在独立事务内结清，因此一个订单失败不会回滚其他订单。订单在事务内
// 先用 lockForUpdate 重新读取，避免与并发的用量结算重复释放卖家收入。
//
// 三种模式的到期语义不同，绝不能共用「把剩余 pending 全部释放给卖家」这一步：
//
//	quota  余额已按用量结算，剩余 pending 属于未使用额度，随退款还给买家；
//	tokens token 余额未用尽即未服务，未确认收入 P − G 退给买家；
//	time   先推进到最终可服务秒数再算 G，未服务时长按 P − G 退给买家。
//
// 旧实现对三种模式都执行「释放全部剩余 pending」，等价于把买家没消费掉的额度
// 送给卖家，因此这里改为：先按模式确认到应得的 G，再把 P − G 退回买家。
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
			fulfillment, err := LockPackageOrderFulfillment(tx, &candidates[i])
			if err != nil {
				return err
			}
			order := fulfillment.Order
			if order.Status != constant.MarketplaceOrderStatusActive {
				// 已被其他路径关闭（耗尽/退款/取消）。
				return nil
			}
			if order.ExpiredTime == 0 || order.ExpiredTime > now {
				return nil
			}
			if model.MarketplaceOrderMode(order) == constant.MarketplacePackageModeTokens {
				open, err := marketplaceOrderHasOpenTokenReservations(tx, order.Id)
				if err != nil {
					return err
				}
				if open {
					result := tx.Model(&model.MarketplaceOrder{}).
						Where("id = ? AND status = ?", order.Id, constant.MarketplaceOrderStatusActive).
						Update("status", constant.MarketplaceOrderStatusSettlingExpired)
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected != 1 {
						return errors.New("marketplace order changed while staging expiry")
					}
					if order.TokenId > 0 {
						if err := tx.Model(&model.Token{}).Where("id = ?", order.TokenId).
							Update("status", common.TokenStatusDisabled).Error; err != nil {
							return err
						}
					}
					return nil
				}
			}
			if err := closeExpiredMarketplaceOrder(tx, order, now, fulfillment.Active); err != nil {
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

func finalizeSettlingMarketplaceOrders(now int64, limit int) int {
	if limit <= 0 {
		limit = marketplaceExpireBatchSize
	}
	var candidates []model.MarketplaceOrder
	if err := model.DB.Where("status IN ?", []string{
		constant.MarketplaceOrderStatusSettlingRefund,
		constant.MarketplaceOrderStatusSettlingExpired,
	}).Order("id ASC").Limit(limit).Find(&candidates).Error; err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("marketplace settling order query failed: %v", err))
		return 0
	}
	finalized := 0
	for i := range candidates {
		candidate := candidates[i]
		finalizedNow := false
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			fulfillment, err := LockPackageOrderFulfillment(tx, &candidate)
			if err != nil {
				return err
			}
			order := fulfillment.Order
			if order.Status != constant.MarketplaceOrderStatusSettlingRefund &&
				order.Status != constant.MarketplaceOrderStatusSettlingExpired {
				return nil
			}
			open, err := marketplaceOrderHasOpenTokenReservations(tx, order.Id)
			if err != nil || open {
				return err
			}
			if order.Status == constant.MarketplaceOrderStatusSettlingRefund {
				refund, err := model.MarketplaceRefundableCeiling(order)
				if err != nil {
					return err
				}
				_, err = applyMarketplaceOrderRefund(tx, order, refund, true)
				finalizedNow = err == nil
				return err
			}
			if err := closeExpiredMarketplaceOrder(tx, order, now, false); err != nil {
				return err
			}
			if err := model.SetMarketplaceOrderStatus(tx, order.Id, order.TokenId, constant.MarketplaceOrderStatusExpired); err != nil {
				return err
			}
			finalizedNow = true
			return nil
		})
		if err != nil {
			logger.LogWarn(context.Background(), fmt.Sprintf("failed to finalize marketplace order %d: %v", candidate.Id, err))
			continue
		}
		InvalidateMarketplaceOrder(candidate.Id)
		if finalizedNow {
			finalized++
		}
	}
	return finalized
}

// closeExpiredMarketplaceOrder 在到期事务内结清一张订单的卖家收入与买家退款。
//
// 两种模式的到期语义不同，必须分开处理：
//
//	quota  legacy：沿用原规则，余额已按用量结算，到期时把剩余 pending 释放给卖家。
//	       「旧挂单、旧订单和旧令牌继续按原规则工作」是计划的硬要求，因此这里
//	       不改动它的分配结果。
//	tokens/time：按累计目标确认收入到实际服务进度为止，未服务的部分 P − G 退回
//	       买家。旧实现对这两种模式同样执行「释放全部剩余 pending」，等价于把买家
//	       没消费掉的额度送给卖家：time 订单哪怕一秒都没服务过也会全额归属卖家，
//	       从而绕过 G = floor(P × min(S,D) / D) 这条公式。
//
// 调用方持有订单行锁。
func closeExpiredMarketplaceOrder(tx *gorm.DB, order *model.MarketplaceOrder, now int64, listingActive bool) error {
	mode := model.MarketplaceOrderMode(order)
	if mode == constant.MarketplacePackageModeQuota {
		// legacy 路径：结清剩余 pending，不回退买家。
		remaining := max(order.SellerPending, 0)
		release, fee, err := model.MarketplaceSplitGross(remaining, order.FeeRate)
		if err != nil {
			return err
		}
		return releaseMarketplaceIncome(tx, order, release, fee)
	}

	// time 模式先把可服务秒数推进到最终上界：否则到期时尚未被维护任务计入的
	// 服务时长会被当成未服务部分退给买家，卖家为这段时间提供的服务就白做了。
	if mode == constant.MarketplacePackageModeTime {
		if _, err := advanceMarketplaceTimeOrderInTx(tx, order, min(now, order.ExpiredTime), listingActive); err != nil {
			return err
		}
		fresh, err := model.LockMarketplaceOrder(tx, order.Id)
		if err != nil {
			return err
		}
		order = fresh
	}

	// 可退金额是尚未确认的收入 P − G，而不是「剩余 pending」。
	//
	// 两者在 tokens / time 模式下不等价：pending 里可能仍含有按公式已归属卖家、
	// 只是尚未释放的增量，用 pending 作为退款额会让买家拿到本应属于卖家的钱。
	refund, err := model.MarketplaceRefundableCeiling(order)
	if err != nil {
		return err
	}
	if refund > 0 {
		if _, err := applyMarketplaceOrderRefund(tx, order, refund, false); err != nil {
			return err
		}
	}
	// 退款后仍留在订单上的 pending 是卖家已确认但未释放的收入，按同一费率结清。
	if order, err = model.LockMarketplaceOrder(tx, order.Id); err != nil {
		return err
	}
	remaining := max(order.SellerPending, 0)
	release, fee, err := model.MarketplaceSplitGross(remaining, order.FeeRate)
	if err != nil {
		return err
	}
	return releaseMarketplaceIncome(tx, order, release, fee)
}
