package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// ---------------------------------------------------------------------------
// FundingSource — 资金来源接口（钱包 or 订阅）
// ---------------------------------------------------------------------------

// FundingSource 抽象了预扣费的资金来源。
type FundingSource interface {
	// Source 返回资金来源标识："wallet" 或 "subscription"
	Source() string
	// PreConsume 从该资金来源预扣 amount 额度
	PreConsume(amount int) error
	// Settle 根据差额调整资金来源（正数补扣，负数退还）
	Settle(delta int) error
	// Refund 退还所有预扣费
	Refund() error
}

// ---------------------------------------------------------------------------
// WalletFunding — 钱包资金来源实现
// ---------------------------------------------------------------------------

// ErrInsufficientWalletQuota 钱包原子预扣失败（余额不足），未发生任何扣减。
// BillingSession 据此映射为 ErrorCodeInsufficientUserQuota，
// 使 wallet_first 等计费偏好可以回退到订阅。
var ErrInsufficientWalletQuota = errors.New("wallet quota insufficient")

type WalletFunding struct {
	userId   int
	consumed int // 实际预扣的用户额度
}

func (w *WalletFunding) Source() string { return BillingSourceWallet }

func (w *WalletFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	reserved, err := model.TryReserveUserQuota(w.userId, amount)
	if err != nil {
		return err
	}
	if !reserved {
		return ErrInsufficientWalletQuota
	}
	w.consumed = amount
	return nil
}

func (w *WalletFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	if delta > 0 {
		return model.DecreaseUserQuota(w.userId, delta, false)
	}
	return model.IncreaseUserQuota(w.userId, -delta, false)
}

func (w *WalletFunding) Refund() error {
	if w.consumed <= 0 {
		return nil
	}
	// IncreaseUserQuota 是 quota += N 的非幂等操作，不能重试，否则会多退额度。
	// 订阅的 RefundSubscriptionPreConsume 有 requestId 幂等保护所以可以重试。
	return model.IncreaseUserQuota(w.userId, w.consumed, false)
}

// ---------------------------------------------------------------------------
// OrderFunding — 市场订单资金来源实现
// ---------------------------------------------------------------------------

// ErrInsufficientMarketplaceOrderQuota 订单余额不足，未发生任何扣减。
var ErrInsufficientMarketplaceOrderQuota = errors.New("marketplace order quota insufficient")

// OrderFunding 从市场订单余额预扣与结算，完全不触碰买家钱包（D2）。
type OrderFunding struct {
	orderId int
	// consumed 是实际预扣成功的额度，用于退款时精确回退。
	consumed int
	// shortfall 记录补扣时订单余额不足的部分，供调用方记 warn 与审计。
	shortfall int
}

func (o *OrderFunding) Source() string { return BillingSourceMarketplace }

func (o *OrderFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	consumed, err := model.TryConsumeMarketplaceOrderQuota(o.orderId, amount)
	if err != nil {
		return err
	}
	if !consumed {
		return ErrInsufficientMarketplaceOrderQuota
	}
	o.consumed = amount
	return nil
}

// Settle 按差额调整订单余额：delta > 0 补扣，delta < 0 退还。
// 补扣时余额不足只扣到 0 并记录 shortfall，订单余额不会变成负数。
func (o *OrderFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	applied, shortfall, err := model.SettleMarketplaceOrderQuota(o.orderId, delta)
	if err != nil {
		return err
	}
	if shortfall > 0 {
		o.shortfall += shortfall
		common.SysLog(fmt.Sprintf(
			"marketplace order %d settlement short by %d quota; the order balance was clamped to zero",
			o.orderId, shortfall,
		))
	}
	o.consumed += applied
	return nil
}

func (o *OrderFunding) Refund() error {
	if o.consumed <= 0 {
		return nil
	}
	// 只退回本会话实际扣减的部分，避免把已结算的用量退回去。
	if _, _, err := model.SettleMarketplaceOrderQuota(o.orderId, -o.consumed); err != nil {
		return err
	}
	o.consumed = 0
	return nil
}

// Shortfall 返回本次请求因订单余额不足而未能收取的额度。
func (o *OrderFunding) Shortfall() int {
	return o.shortfall
}

// ---------------------------------------------------------------------------
// SubscriptionFunding — 订阅资金来源实现
// ---------------------------------------------------------------------------

type SubscriptionFunding struct {
	requestId      string
	userId         int
	modelName      string
	amount         int64 // 预扣的订阅额度（subConsume）
	subscriptionId int
	preConsumed    int64
	// 以下字段在 PreConsume 成功后填充，供 RelayInfo 同步使用
	AmountTotal     int64
	AmountUsedAfter int64
	PlanId          int
	PlanTitle       string
}

func (s *SubscriptionFunding) Source() string { return BillingSourceSubscription }

func (s *SubscriptionFunding) PreConsume(_ int) error {
	// amount 参数被忽略，使用内部 s.amount（已在构造时根据 preConsumedQuota 计算）
	res, err := model.PreConsumeUserSubscription(s.requestId, s.userId, s.modelName, 0, s.amount)
	if err != nil {
		return err
	}
	s.subscriptionId = res.UserSubscriptionId
	s.preConsumed = res.PreConsumed
	s.AmountTotal = res.AmountTotal
	s.AmountUsedAfter = res.AmountUsedAfter
	// 获取订阅计划信息
	if planInfo, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId); err == nil && planInfo != nil {
		s.PlanId = planInfo.PlanId
		s.PlanTitle = planInfo.PlanTitle
	}
	return nil
}

func (s *SubscriptionFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	return model.PostConsumeUserSubscriptionDelta(s.subscriptionId, int64(delta))
}

func (s *SubscriptionFunding) Refund() error {
	if s.preConsumed <= 0 {
		return nil
	}
	return refundWithRetry(func() error {
		return model.RefundSubscriptionPreConsume(s.requestId)
	})
}

// refundWithRetry 尝试多次执行退款操作以提高成功率，只能用于基于事务的退款函数！！！！！！
// try to refund with retries, only for refund functions based on transactions!!!
func refundWithRetry(fn func() error) error {
	if fn == nil {
		return nil
	}
	const maxAttempts = 3
	var lastErr error
	for i := range maxAttempts {
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if i < maxAttempts-1 {
			time.Sleep(time.Duration(200*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
