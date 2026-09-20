package service

import (
	"context"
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
	OrderId       int
	BuyerId       int
	SellerId      int
	RefundQuota   int64
	SellerDebt    int64 // 卖家余额不足以覆盖退款时的差额（负余额）
	AlreadyClosed bool
}

// RefundMarketplaceOrder 按 7.4 退款：
//
//	refund = floor(paid_quota × remain_quota / total_quota)
//
// 在同一事务内：
//  1. 锁定订单行，重算 refund（并发调用只有一次生效）
//  2. 把 refund 退回买家钱包
//  3. 从卖家 pending 扣 refund；pending 不足时继续从 available 扣；
//     两者都不足时允许 available 为负，负余额会阻止提现
//  4. 写 refund 流水，置订单为 refunded、remain_quota = 0，禁用市场 Token
//
// 订单已经处于终态时返回 AlreadyClosed，调用方据此做幂等处理。
func RefundMarketplaceOrder(orderId int) (MarketplaceRefundOutcome, error) {
	outcome := MarketplaceRefundOutcome{OrderId: orderId}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		order, err := model.LockMarketplaceOrder(tx, orderId)
		if err != nil {
			return err
		}
		outcome.BuyerId = order.BuyerId
		outcome.SellerId = order.SellerId
		// 只有 active 订单可以退款：已耗尽/已过期/已退款的订单余额为 0，
		// 无可退额度；重复退款也走这条分支，保证幂等。
		if order.Status != constant.MarketplaceOrderStatusActive {
			outcome.AlreadyClosed = true
			return nil
		}
		// 已耗尽/已过期的订单只剩 0 余额，退款额为 0；仍要走过记账以保证
		// remain/total 与账本一致。
		refund, err := model.MarketplaceRefundAmount(order.PaidQuota, order.RemainQuota, order.TotalQuota)
		if err != nil {
			return err
		}
		outcome.RefundQuota = refund

		if refund > 0 {
			// 1) 退回买家钱包，必须在同一事务内，否则回滚会留下已到账的钱包额度。
			//    退款额按 7.4 的公式全额退给买家，不受卖家余额限制。
			if err := model.IncreaseUserQuotaInTx(tx, order.BuyerId, int(refund)); err != nil {
				return err
			}
			// 2) 卖家侧冲回，分两层记账：
			//
			//    订单层（seller_pending）：只有 pending 会减少，减少量为
			//    min(refund, pending)。订单层的守恒式
			//    paid = pending + released + Σfee + Σrefund 因此保持成立。
			//
			//    余额层（账本）：refund 流水扣 pending，超出 pending 的部分用
			//    withdraw 流水扣 available。available 不足时允许为负，即计划 7.4
			//    要求的「记录负余额」，后续提现会被拒绝。
			//
			//    注意 seller_released 不变：它记录的是「实际释放过多少」，退款
			//    冲回的是余额而不是改变这段历史。
			fromPending := min(refund, max(order.SellerPending, 0))
			fromAvailable := refund - fromPending
			if err := model.AddMarketplaceSellerReleased(tx, order.Id, -fromPending, 0); err != nil {
				return err
			}
			if fromPending > 0 {
				if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
					UserId: order.SellerId, OrderId: order.Id,
					Type: constant.MarketplaceLedgerTypeRefund, Amount: -fromPending,
				}); err != nil {
					return err
				}
			}
			if fromAvailable > 0 {
				if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
					UserId: order.SellerId, OrderId: order.Id,
					Type: constant.MarketplaceLedgerTypeWithdraw, Amount: -fromAvailable,
				}); err != nil {
					return err
				}
			}
			outcome.SellerDebt = fromAvailable
		}

		// 3) 订单清空余额并进入退款终态。把整个余额记入 used_quota，使 7.5 的
		//    total_quota = remain_quota + used_quota 恒等式在退款后依然成立：
		//    used_quota 的含义是「已离开订单的额度」，包含消耗与退款两部分。
		if err := tx.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{
				"remain_quota": 0,
				"used_quota":   order.TotalQuota,
				"status":       constant.MarketplaceOrderStatusRefunded,
				"closed_time":  common.GetTimestamp(),
			}).Error; err != nil {
			return err
		}
		if order.TokenId > 0 {
			if err := tx.Model(&model.Token{}).Where("id = ?", order.TokenId).
				Update("status", common.TokenStatusDisabled).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return outcome, err
	}
	InvalidateMarketplaceOrder(orderId)
	return outcome, nil
}

// WithdrawMarketplaceBalance 把卖家的可提现余额转入平台钱包。
//
// 在事务内锁定余额行，available >= amount 才允许提现；余额为负（退款差额）
// 时一律拒绝。成功后写 withdraw 流水并增加钱包额度。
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
		return false
	}
	if listing.Status == constant.MarketplaceListingStatusPaused ||
		listing.Status == constant.MarketplaceListingStatusBanned {
		return false
	}
	// 只暂停已经上线的挂单；draft 挂单本来就不对外服务。
	if listing.Status != constant.MarketplaceListingStatusActive {
		return false
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
			Updates(map[string]any{
				"status":       constant.MarketplaceListingStatusPaused,
				"paused_time":  common.GetTimestamp(),
				"updated_time": common.GetTimestamp(),
			}).Error; err != nil {
			return err
		}
		// 渠道已被禁用，abilities 需要同步为不可路由。
		return tx.Model(&model.Ability{}).Where("channel_id = ?", channelId).
			Update("enabled", false).Error
	})
	if err != nil {
		common.SysError(fmt.Sprintf("failed to pause marketplace listing for disabled channel %d: %v", channelId, err))
		return false
	}
	notifyMarketplaceSellerListingPaused(listing, reason)
	return true
}

func notifyMarketplaceSellerListingPaused(listing *model.MarketplaceListing, reason string) {
	subject := fmt.Sprintf("市场挂单「%s」已下架", listing.Title)
	content := fmt.Sprintf("您的市场挂单「%s」（#%d）已因渠道异常下架，原因：%s。"+
		"买家可在挂单暂停后申请退款；挂单暂停超过配置时长后系统会自动退款。",
		listing.Title, listing.Id, common.LocalLogPreview(reason))
	gopool.Go(func() {
		user, err := model.GetUserById(listing.SellerId, false)
		if err != nil {
			common.SysError("failed to load marketplace seller for notify: " + err.Error())
			return
		}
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
