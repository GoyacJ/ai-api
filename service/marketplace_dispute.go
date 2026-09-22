package service

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// OpenMarketplaceDispute 受理买家对一张市场订单的投诉（C3）。
//
// 投诉把挂单置为 disputed：路由效果等同 paused（渠道 abilities 不可用，存量订单
// 的请求被拒），同时开始 pause_refund_after_seconds 计时，因此管理员未及时裁定
// 时一期已有的自动退款链路会兜底保护买家。
//
// 同一订单只允许一条未结投诉：重复提交直接拒绝，避免管理员面对互相矛盾的裁定。
func OpenMarketplaceDispute(orderId int, buyerId int, reason string) (*model.MarketplaceDispute, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("投诉原因不能为空")
	}
	if runes := []rune(reason); len(runes) > 512 {
		reason = string(runes[:512])
	}

	var dispute *model.MarketplaceDispute
	var channelToRefresh *model.Channel
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		order, err := model.LockMarketplaceOrder(tx, orderId)
		if err != nil {
			return err
		}
		if order.BuyerId != buyerId {
			return gorm.ErrRecordNotFound
		}
		if order.Status != constant.MarketplaceOrderStatusActive {
			return errors.New("订单已结束，无法投诉")
		}
		var pending int64
		if err := tx.Model(&model.MarketplaceDispute{}).
			Where("order_id = ? AND status = ?", orderId, constant.MarketplaceDisputeStatusOpen).
			Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return errors.New("该订单已有待处理的投诉")
		}
		record := &model.MarketplaceDispute{
			OrderId:     order.Id,
			ListingId:   order.ListingId,
			BuyerId:     order.BuyerId,
			SellerId:    order.SellerId,
			Reason:      reason,
			Status:      constant.MarketplaceDisputeStatusOpen,
			CreatedTime: common.GetTimestamp(),
		}
		if err := tx.Create(record).Error; err != nil {
			return err
		}

		// 停服与投诉记录必须在同一事务里：否则 API 可能已经返回「投诉已受理」，
		// 而挂单仍在路由流量。已 paused/banned 的挂单保持原状（覆盖状态会丢掉
		// 封禁信息），它们本来就已停服。
		listing, err := model.LockMarketplaceListing(tx, order.ListingId)
		if err != nil {
			return err
		}
		if listing.Status == constant.MarketplaceListingStatusActive {
			var channel model.Channel
			if err := tx.Where("id = ?", listing.ChannelId).First(&channel).Error; err != nil {
				return err
			}
			if err := deactivateMarketplaceListingInTx(tx, listing, &channel, constant.MarketplaceListingStatusDisputed); err != nil {
				return err
			}
			channelToRefresh = &channel
		}
		dispute = record
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 缓存刷新放在提交之后：事务回滚时缓存不应提前反映未提交的状态。
	if channelToRefresh != nil {
		channelToRefresh.Group = constant.MarketplaceGroup(dispute.ListingId)
		channelToRefresh.Status = common.ChannelStatusManuallyDisabled
		model.CacheUpdateChannel(channelToRefresh)
	}
	return dispute, nil
}

// MarketplaceDisputeResolution 是一次投诉裁定的结果。
type MarketplaceDisputeResolution struct {
	Dispute *model.MarketplaceDispute
	Outcome MarketplaceRefundOutcome
}

// ResolveMarketplaceDispute 管理员裁定投诉：按比例退款或驳回（C3）。
//
// 退款比例作用于 7.4 的可退额度，因此公式本身不变：
//
//	refund = floor(floor(paid_quota × remain_quota / total_quota) × refund_rate)
//
// 退款沿用与 7.4 完全相同的记账路径（见 applyMarketplaceOrderRefund），订单随之
// 进入 refunded 终态并禁用其市场 Token；未退的部分留在卖家侧，即裁定的惩罚比例。
// 7.5 的 paid = pending + released + Σfee + Σrefund 因此继续成立，其中 Σrefund
// 按订单统计 refund 与 withdraw 两类流水。
//
// 驳回不移动任何额度，只记录裁定结论。两种结果都会在挂单仍为 disputed 时恢复
// 上线：投诉已结案，挂单不应继续停服（探针与信誉回写会继续监控它）。
func ResolveMarketplaceDispute(disputeId int, reject bool, refundRate float64, resolution string, resolverId int64) (MarketplaceDisputeResolution, error) {
	result := MarketplaceDisputeResolution{}
	resolution = strings.TrimSpace(resolution)
	if runes := []rune(resolution); len(runes) > 512 {
		resolution = string(runes[:512])
	}
	if !reject && (refundRate < 0 || refundRate > 1) {
		return result, errors.New("退款比例必须在 0 到 1 之间")
	}

	var listingId int
	var channelToRefresh *model.Channel
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		dispute, err := model.LockMarketplaceDispute(tx, disputeId)
		if err != nil {
			return err
		}
		if dispute.Status != constant.MarketplaceDisputeStatusOpen {
			return errors.New("投诉已结案")
		}
		listingId = dispute.ListingId
		status := constant.MarketplaceDisputeStatusResolved
		refundQuota := int64(0)
		if reject {
			status = constant.MarketplaceDisputeStatusRejected
			refundRate = 0
		} else {
			order, err := model.LockMarketplaceOrder(tx, dispute.OrderId)
			if err != nil {
				return err
			}
			if order.Status == constant.MarketplaceOrderStatusActive {
				base, err := model.MarketplaceRefundAmount(order.PaidQuota, order.RemainQuota, order.TotalQuota)
				if err != nil {
					return err
				}
				refundQuota, err = scaleMarketplaceRefund(base, refundRate)
				if err != nil {
					return err
				}
				if refundQuota <= 0 {
					// A floor-to-zero ruling is a rejection, not a destructive terminal
					// refund: the buyer keeps the active order and its pending balance.
					status = constant.MarketplaceDisputeStatusRejected
					refundRate = 0
				} else {
					debt, err := applyMarketplaceOrderRefund(tx, order, refundQuota, false)
					if err != nil {
						return err
					}
					// Close only after releasing the non-refunded pending remainder;
					// otherwise a partial adjudication would strand seller_pending.
					if err := closeMarketplaceOrder(tx, order, constant.MarketplaceOrderStatusRefunded); err != nil {
						return err
					}
					result.Outcome = MarketplaceRefundOutcome{
						OrderId:     order.Id,
						BuyerId:     order.BuyerId,
						SellerId:    order.SellerId,
						RefundQuota: refundQuota,
						SellerDebt:  debt,
					}
				}
			}
		}
		if err := tx.Model(&model.MarketplaceDispute{}).Where("id = ?", dispute.Id).
			Updates(map[string]any{
				"status":        status,
				"refund_rate":   refundRate,
				"refund_quota":  refundQuota,
				"resolution":    resolution,
				"resolver_id":   resolverId,
				"resolved_time": common.GetTimestamp(),
			}).Error; err != nil {
			return err
		}
		dispute.Status = status
		dispute.RefundRate = refundRate
		dispute.RefundQuota = refundQuota
		dispute.Resolution = resolution
		dispute.ResolverId = resolverId
		dispute.ResolvedTime = common.GetTimestamp()
		result.Dispute = dispute
		// 恢复上线与裁定写入同一事务：并发封禁/探针下架把挂单改成别的状态时，
		// activate 的 status 谓词不匹配，事务回滚，裁定结果不会被半途覆盖。
		if status == constant.MarketplaceDisputeStatusRejected ||
			status == constant.MarketplaceDisputeStatusResolved {
			restored, err := restoreMarketplaceListingInTx(tx, dispute.ListingId)
			if err != nil {
				return err
			}
			channelToRefresh = restored
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	if channelToRefresh != nil {
		channelToRefresh.Group = constant.MarketplaceGroup(listingId)
		channelToRefresh.Status = common.ChannelStatusEnabled
		model.CacheUpdateChannel(channelToRefresh)
	}
	if result.Outcome.OrderId > 0 {
		InvalidateMarketplaceOrder(result.Outcome.OrderId)
	}
	return result, nil
}

// scaleMarketplaceRefund 按比例缩放可退额度，向下取整并夹在 [0, base] 内。
func scaleMarketplaceRefund(base int64, rate float64) (int64, error) {
	if base <= 0 || rate <= 0 {
		return 0, nil
	}
	if rate >= 1 {
		return base, nil
	}
	value, err := model.MarketplaceFloorWalletQuota(
		decimal.NewFromInt(base).Mul(decimal.NewFromFloat(rate)))
	if err != nil {
		return 0, err
	}
	return min(value, base), nil
}

// restoreMarketplaceListingInTx 在投诉结案后把 disputed 挂单恢复上线（同一事务内），
// 并返回需要在提交后刷新缓存的渠道；挂单不在 disputed 时返回 nil。
//
// 只有仍处于 disputed 的挂单会被恢复：并发封禁、卖家下架或探针暂停产生的状态
// 不会被这次裁定覆盖，那些情况下 activate 的谓词不匹配并返回状态变化错误，整个
// 裁定事务回滚，管理员会看到明确失败而不是一个被静默改写的挂单。
func restoreMarketplaceListingInTx(tx *gorm.DB, listingId int) (*model.Channel, error) {
	if listingId <= 0 {
		return nil, nil
	}
	listing, err := model.LockMarketplaceListing(tx, listingId)
	if err != nil {
		return nil, err
	}
	if listing.Status != constant.MarketplaceListingStatusDisputed {
		return nil, nil
	}
	var channel model.Channel
	if err := tx.Where("id = ?", listing.ChannelId).First(&channel).Error; err != nil {
		return nil, err
	}
	if err := activateMarketplaceListingInTx(tx, listing, &channel,
		[]string{constant.MarketplaceListingStatusDisputed}); err != nil {
		return nil, err
	}
	return &channel, nil
}
