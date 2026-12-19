package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/bytedance/gopkg/util/gopool"
	"gorm.io/gorm"
)

// MarketplaceRefundOutcome 描述一次退款的结果，供接口层与审计记录。
type MarketplaceRefundOutcome struct {
	OrderId     int
	BuyerId     int
	SellerId    int
	RefundQuota int64
	SellerDebt  int64 // 卖家余额不足以覆盖退款时的差额（负余额）
	// RollbackRecovered 表示这张订单是旧版进程写下的损坏订单，本次按整额退还。
	RollbackRecovered bool
	AlreadyClosed     bool
	PendingSettlement bool
}

var ErrMarketplaceOrderSettlementPending = errors.New("marketplace order closure is waiting for in-flight token requests to settle")

func marketplaceOrderHasOpenTokenReservations(tx *gorm.DB, orderId int) (bool, error) {
	var count int64
	err := tx.Model(&model.MarketplaceTokenReservation{}).
		Where("order_id = ? AND status IN ?", orderId,
			[]string{model.MarketplaceTokenReservationReserved, model.MarketplaceTokenReservationUnknown}).
		Count(&count).Error
	return count > 0, err
}

// RefundMarketplaceOrder 退还订单中尚未确认归属卖家的额度。
//
// 可退上限按套餐模式计算（见 model.MarketplaceRefundableCeiling）：
//
//	quota  floor(paid × remain / total)              legacy 7.4
//	tokens P − floor(P × U / T)                      按已结算 token
//	time   P − floor(P × min(S, D) / D)              按累计可服务秒数
//
// 统一使用 P − G 而不是「把 quota 公式套到所有模式」是必需的：tokens 与 time
// 订单没有 legacy quota，旧公式会算出 0，随后仍然把订单关闭为 refunded，等于
// 「零退款地没收买家余额」。这就是本次修复的原始缺口。
//
// 订单已经处于终态时返回 AlreadyClosed，调用方据此做幂等处理。
func RefundMarketplaceOrder(orderId int) (MarketplaceRefundOutcome, error) {
	return refundMarketplaceOrder(orderId, 0, nil)
}

// RefundMarketplaceOrderForBuyer checks both ownership and the service failure
// condition under the same resource/order locks used for the refund itself.
func RefundMarketplaceOrderForBuyer(orderId, buyerId int) (MarketplaceRefundOutcome, error) {
	if buyerId <= 0 {
		return MarketplaceRefundOutcome{OrderId: orderId}, gorm.ErrRecordNotFound
	}
	return refundMarketplaceOrder(orderId, buyerId, nil)
}

func refundMarketplaceOrder(orderId int, buyerId int, suspendedBefore *int64) (MarketplaceRefundOutcome, error) {
	outcome := MarketplaceRefundOutcome{OrderId: orderId}
	var hint model.MarketplaceOrder
	if err := model.DB.Where("id = ?", orderId).First(&hint).Error; err != nil {
		return outcome, err
	}
	pendingSettlement := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		fulfillment, err := LockPackageOrderFulfillment(tx, &hint)
		if err != nil {
			return err
		}
		order := fulfillment.Order
		if buyerId > 0 && order.BuyerId != buyerId {
			return gorm.ErrRecordNotFound
		}
		if suspendedBefore != nil && (fulfillment.Plan == nil || fulfillment.Plan.FulfillmentStatus != model.PlanFulfillmentSuspended || fulfillment.Plan.FulfillmentStoppedAt <= 0 || fulfillment.Plan.FulfillmentStoppedAt > *suspendedBefore) {
			outcome.AlreadyClosed = true
			return nil
		}
		outcome.BuyerId = order.BuyerId
		outcome.SellerId = order.SellerId
		if order.Status == constant.MarketplaceOrderStatusSettlingRefund ||
			order.Status == constant.MarketplaceOrderStatusSettlingExpired {
			outcome.PendingSettlement = true
			pendingSettlement = true
			return nil
		}
		// 只有 active 订单可以退款：已耗尽/已过期/已退款的订单余额为 0，
		// 无可退额度；重复退款也走这条分支，保证幂等。
		if order.Status != constant.MarketplaceOrderStatusActive {
			outcome.AlreadyClosed = true
			return nil
		}
		if buyerId > 0 {
			if fulfillment.Plan != nil {
				if fulfillment.Active {
					return errors.New("package service is active; refund is unavailable")
				}
			} else if fulfillment.Listing == nil || (fulfillment.Listing.Status != constant.MarketplaceListingStatusPaused && fulfillment.Listing.Status != constant.MarketplaceListingStatusDisputed && fulfillment.Listing.Status != constant.MarketplaceListingStatusBanned) {
				return errors.New("marketplace listing is not eligible for buyer refund")
			}
		}
		if model.MarketplaceOrderMode(order) == constant.MarketplacePackageModeTokens {
			open, err := marketplaceOrderHasOpenTokenReservations(tx, order.Id)
			if err != nil {
				return err
			}
			if open {
				// Commit a non-serving state before returning the pending result. New
				// reservations require active status; existing receipts may settle and
				// the maintenance finalizer will apply the refund afterwards.
				if err := tx.Model(&model.MarketplaceOrder{}).
					Where("id = ? AND status = ?", order.Id, constant.MarketplaceOrderStatusActive).
					Update("status", constant.MarketplaceOrderStatusSettlingRefund).Error; err != nil {
					return err
				}
				if order.TokenId > 0 {
					if err := tx.Model(&model.Token{}).Where("id = ?", order.TokenId).
						Update("status", common.TokenStatusDisabled).Error; err != nil {
						return err
					}
				}
				outcome.PendingSettlement = true
				pendingSettlement = true
				return nil
			}
		}
		if model.MarketplaceOrderMode(order) == constant.MarketplacePackageModeTime {
			if _, err := advanceMarketplaceTimeOrderInTx(tx, order, common.GetTimestamp(),
				fulfillment.Active); err != nil {
				return err
			}
			order, err = model.LockMarketplaceOrder(tx, orderId)
			if err != nil {
				return err
			}
		}
		refund, err := model.MarketplaceRefundableCeiling(order)
		if err != nil {
			return err
		}
		// 回滚损坏的订单必须整额退还。这类订单（旧版进程写下的、任何口径都没有
		// 授予数量）的判定与启动时的检测器共用同一个谓词，因此合法的 time 订单
		// （同样没有 quota 与 token 数量，但有有效期）不会被误伤。
		//
		// 判定先于金额计算：可退上限对这些订单通常已经等于全额（G 恒为 0），但
		// 把「这是回滚损坏」这一结论显式记录下来，运营者才能把这条退款与检测器
		// 的告警对应起来，而不是看到一笔来源不明的大额退款。金额取两者较大值，
		// 保证无论如何都不会少于全额退还。
		if model.IsMarketplaceRollbackDamagedOrder(order) {
			outcome.RollbackRecovered = true
			refund = max(refund, order.PaidQuota)
			common.SysError(common.LogText(
				"marketplace order %d is rollback-damaged (paid %d but grants nothing); refunding in full to buyer %d",
				order.Id, order.PaidQuota, order.BuyerId))
		}
		outcome.RefundQuota = refund
		debt, err := applyMarketplaceOrderRefund(tx, order, refund, true)
		if err != nil {
			return err
		}
		outcome.SellerDebt = debt
		return nil
	})
	if err != nil {
		return outcome, err
	}
	InvalidateMarketplaceOrder(orderId)
	if pendingSettlement {
		return outcome, ErrMarketplaceOrderSettlementPending
	}
	return outcome, nil
}

// applyMarketplaceOrderRefund 在事务内执行一次退款记账，返回卖家的负余额差额。
// 调用方必须已持有订单行锁。
//
// 分两层记账：
//
//	订单层（seller_pending / seller_released）：只有 pending 会减少，减少量为
//	min(refund, pending)。订单层的守恒式 paid = pending + released + Σfee + Σrefund
//	因此保持成立；seller_released 不变，它记录的是「实际释放过多少」，退款冲回
//	的是余额而不是改变这段历史。
//
//	余额层（账本）：refund 流水扣 pending，超出 pending 的部分用 withdraw 流水扣
//	available。available 不足时允许为负，即计划 7.4 要求的「记录负余额」，后续
//	提现会被拒绝。
//
// 被扣的这部分收入可能仍在 custom 冻结期内（在 held 而不在 available），因此
// 扣减前先按需解冻：否则 held 会留下一笔永远解不掉的死钱——它的 release 流水
// 已经被这笔退款扣走了。
func applyMarketplaceOrderRefund(tx *gorm.DB, order *model.MarketplaceOrder, refund int64, closeOrder bool) (int64, error) {
	if refund > order.PaidQuota {
		refund = order.PaidQuota
	}
	if refund > 0 {
		// 退回买家钱包，必须在同一事务内，否则回滚会留下已到账的钱包额度。
		// 退款额全额退给买家，不受卖家余额限制。
		if err := model.IncreaseUserQuotaInTx(tx, order.BuyerId, int(refund)); err != nil {
			return 0, err
		}
		fromPending := min(refund, max(order.SellerPending, 0))
		fromAvailable := refund - fromPending
		if err := model.AddMarketplaceSellerReleased(tx, order.Id, -fromPending, 0); err != nil {
			return 0, err
		}
		if fromPending > 0 {
			if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
				UserId: order.SellerId, OrderId: order.Id,
				Type: constant.MarketplaceLedgerTypeRefund, Amount: -fromPending,
			}); err != nil {
				return 0, err
			}
		}
		if fromAvailable > 0 {
			if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
				UserId: order.SellerId, OrderId: order.Id,
				Type: constant.MarketplaceLedgerTypeWithdraw, Amount: -fromAvailable,
			}); err != nil {
				return 0, err
			}
		}
	}

	if closeOrder {
		// 订单清空余额并进入退款终态。把整个余额记入 used_quota，使 7.5 的
		// total_quota = remain_quota + used_quota 恒等式在退款后依然成立。
		if err := tx.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{
				"remain_quota": 0,
				"used_quota":   order.TotalQuota,
				"status":       constant.MarketplaceOrderStatusRefunded,
				"closed_time":  common.GetTimestamp(),
			}).Error; err != nil {
			return 0, err
		}
		if order.TokenId > 0 {
			if err := tx.Model(&model.Token{}).Where("id = ?", order.TokenId).
				Update("status", common.TokenStatusDisabled).Error; err != nil {
				return 0, err
			}
		}
	}
	if refund <= 0 {
		return 0, nil
	}
	return refund - min(refund, max(order.SellerPending, 0)), nil
}

// WithdrawMarketplaceBalance 把卖家的可提现余额转入平台钱包。
//
// 在事务内锁定余额行，available >= amount 才允许提现；余额为负（退款差额）
// 时一律拒绝。成功后写 withdraw 流水并增加钱包额度。
//
// held 不属于 available（custom 释放先进入 held），因此这里只需比较
// available，冻结期内的额度天然不可提现。
func WithdrawMarketplaceBalance(sellerId int, amount int64) error {
	if amount <= 0 {
		return fmt.Errorf("提现额度必须大于 0")
	}
	if err := common.ValidateWalletQuota(int(amount)); err != nil {
		return err
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		balance, err := model.LockMarketplaceSellerBalance(tx, sellerId)
		if err != nil {
			return err
		}
		if balance.Available < amount {
			return fmt.Errorf("可提现余额不足")
		}
		// 必须用事务内版本：用全局 DB 的 helper 会在同一事务里再开一条连接，
		// SQLite 上直接死锁，MySQL/PostgreSQL 上则会让钱包变动逃出事务。
		if err := model.IncreaseUserQuotaInTx(tx, sellerId, int(amount)); err != nil {
			return err
		}
		return model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
			UserId: sellerId, OrderId: 0,
			Type: constant.MarketplaceLedgerTypeWithdraw, Amount: -amount,
		})
	})
}

// MarketplaceDisableListing 由渠道禁用联动触发：把关联挂单置为 paused 并通知卖家。
// 返回是否确实发生了暂停（渠道不属于任何挂单时为 false）。
func MarketplaceDisableListing(channelId int, reason string) bool {
	listing, err := model.GetMarketplaceListingByChannelId(channelId)
	if err != nil || listing == nil {
		plansSuspended, suspendErr := SuspendPackagePlansForChannel(channelId)
		if suspendErr != nil {
			common.SysError(fmt.Sprintf("failed to suspend package plans for disabled channel %d: %v", channelId, suspendErr))
		}
		return plansSuspended
	}
	paused := false
	if listing.Status == constant.MarketplaceListingStatusActive {
		pausedInTx := false
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			locked, err := model.LockMarketplaceListing(tx, listing.Id)
			if err != nil {
				return err
			}
			if locked.Status != constant.MarketplaceListingStatusActive {
				return nil
			}
			var channel model.Channel
			if err := tx.Where("id = ?", channelId).First(&channel).Error; err != nil {
				return err
			}
			if err := DeactivateMarketplaceListingInTx(tx, locked, &channel, constant.MarketplaceListingStatusPaused); err != nil {
				return err
			}
			pausedInTx = true
			return nil
		})
		if err != nil {
			common.SysError(fmt.Sprintf("failed to pause marketplace listing for disabled channel %d: %v", channelId, err))
		} else {
			paused = pausedInTx
		}
	}
	plansSuspended, suspendErr := SuspendPackagePlansForChannel(channelId)
	if suspendErr != nil {
		common.SysError(fmt.Sprintf("failed to suspend package plans for disabled channel %d: %v", channelId, suspendErr))
	}
	if paused {
		RefreshChannelRouting(channelId, false)
		InvalidateMarketplaceListingFulfillmentCaches(listing.Id)
		notifyMarketplaceSellerListingPaused(listing, reason)
	}
	return paused || plansSuspended
}

func notifyMarketplaceSellerListingPaused(listing *model.MarketplaceListing, reason string) {
	subject := fmt.Sprintf("市场挂单「%s」已下架", listing.Title)
	content := fmt.Sprintf("您的市场挂单「%s」（#%d）已因渠道异常下架，原因：%s。"+
		"买家可在挂单暂停后申请退款；挂单暂停超过配置时长后系统会自动退款。",
		listing.Title, listing.Id, common.LocalLogPreview(reason))
	user, err := model.GetUserById(listing.SellerId, false)
	if err != nil {
		common.SysError(common.LogText("failed to load marketplace seller for notify: %s", err.Error()))
		return
	}
	// Capture the recipient before dispatching the asynchronous notification.
	// No database query should outlive the operation that found this listing.
	gopool.Go(func() {
		if err := NotifyUser(user.Id, user.Email, user.GetSetting(),
			dto.NewNotify(dto.NotifyTypeChannelUpdate, subject, content, nil)); err != nil {
			common.SysError("failed to notify marketplace seller: " + err.Error())
		}
	})
}

// MarketplacePauseRefundListing 对暂停超时的挂单执行自动退款，返回退款订单数。
func MarketplacePauseRefundListing(listingId int, now int64) (int, error) {
	orders, _, err := model.QueryMarketplaceOrders(model.MarketplaceOrderQuery{
		ListingId: listingId,
		Status:    constant.MarketplaceOrderStatusActive,
		Limit:     100,
	})
	if err != nil {
		return 0, err
	}
	refunded := 0
	for i := range orders {
		outcome, err := RefundMarketplaceOrder(orders[i].Id)
		if err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to auto-refund marketplace order %d: %v", orders[i].Id, err))
			continue
		}
		if !outcome.AlreadyClosed {
			refunded++
		}
	}
	return refunded, nil
}

// BanMarketplaceListing 管理员封禁挂单：禁用渠道、把挂单置为 banned。
// abilities 同步置为不可路由，避免被封禁的挂单继续接单。
func BanMarketplaceListing(listing *model.MarketplaceListing) error {
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Channel{}).Where("id = ?", listing.ChannelId).
			Update("status", common.ChannelStatusManuallyDisabled).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Ability{}).Where("channel_id = ?", listing.ChannelId).
			Update("enabled", false).Error; err != nil {
			return err
		}
		return tx.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
			Updates(map[string]any{
				"status":       constant.MarketplaceListingStatusBanned,
				"paused_time":  common.GetTimestamp(),
				"updated_time": common.GetTimestamp(),
			}).Error
	})
	if err != nil {
		return err
	}
	// 让渠道缓存立即反映禁用状态。
	if channel, cacheErr := model.GetChannelById(listing.ChannelId, true); cacheErr == nil {
		channel.Status = common.ChannelStatusManuallyDisabled
		model.CacheUpdateChannel(channel)
	}
	return nil
}
