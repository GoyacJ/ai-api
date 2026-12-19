package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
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
	// Shortfall 返回本次请求已服务、但因资金来源不足而未能收取的数量（额度或
	// token，取决于实现）。调用方用它写审计：服务已经发生却收不到钱是财务异常，
	// 必须可关联，不能静默丢弃。
	Shortfall() int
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

// Shortfall 恒为 0：钱包扣减失败会让请求失败，不存在「服务了但收不到钱」。
func (w *WalletFunding) Shortfall() int { return 0 }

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

// ErrInsufficientMarketplaceOrderTokens tokens 订单余量不足，未发生任何扣减。
var ErrInsufficientMarketplaceOrderTokens = errors.New("marketplace order tokens insufficient")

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
// OrderTokenFunding — tokens 模式市场订单的资金来源
// ---------------------------------------------------------------------------

// TokensFunding 从 tokens 模式订单的 token 余额预留与结算。
//
// 与额度模式的区别在于计量单位：这类订单没有金额余额，买家的用量以归一化
// token 计数（输入 + 输出）为准，订单的 token 余额就是资金来源。因此
//
//   - 调用上游前按请求上界预留 token（PreConsume）；
//   - 上游返回后按实际用量结算差额（Settle），归还多预留的部分；
//   - 请求失败时退还未使用的预留（Refund）。
//
// 订单余额不变式为 total = remaining + reserved + used，每次调整后都会断言，
// 一旦不成立立即停止结算并报警，而不是继续扣减。
type TokensFunding struct {
	orderId int
	// relayInfo 提供本次请求的归一化 token 用量。结算必须按 token 数量而不是
	// 额度增量进行：FundingSource.Settle 的入参在别的实现里是额度差额，把它当
	// 成 token 数会按错误的量纲扣减订单。
	relayInfo *relaycommon.RelayInfo
	// reserved 是本会话实际预留成功的 token 数。
	reserved int
	// settled 是本会话已按实际用量结算的 token 数，用于 Refund 的精确回退。
	settled int
	// shortfall 记录上游用量超出预留、且订单余量也不足的部分，供审计。
	shortfall int
	// usageId 是本会话的逐请求标识，也是预留言据的主键。
	// 预留、结算与归还全部以它为幂等边界。缺失时生成新的服务端 ID；生产 relay
	// 会优先沿用 RelayInfo.RequestId，不再回退到订单级聚合预留。
	usageId   string
	expiresAt int64
	// reservationHeld 表示本会话当前持有一笔预留，无论它是新建的还是复用的。
	reservationHeld bool
	// heldUpperBound 记录本会话预留过的 token 上界，结算后仍然保留，用于判断
	// 上游实际用量是否突破了预留。
	heldUpperBound int
}

func (t *TokensFunding) Source() string { return BillingSourceMarketplace }

// PreConsume 预留 amount 个 token。amount <= 0 时不预留。
func (t *TokensFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	if t.usageId == "" {
		if t.relayInfo != nil && t.relayInfo.RequestId != "" {
			t.usageId = t.relayInfo.RequestId
		} else {
			t.usageId = common.NewRequestId()
		}
		if t.relayInfo != nil {
			t.relayInfo.RequestId = t.usageId
		}
	}
	if t.expiresAt == 0 {
		t.expiresAt = model.MarketplaceTokenReservationExpiry(common.GetTimestamp())
	}
	outcome, err := model.ReserveMarketplaceOrderTokensForUsageUntil(t.orderId, t.usageId, amount, t.expiresAt)
	if err != nil {
		return err
	}
	if outcome == model.MarketplaceTokenReserveInsufficient {
		return ErrInsufficientMarketplaceOrderTokens
	}
	// Replaying an existing receipt must not increase the amount that this
	// session may later return; the existing balance is already reserved.
	if outcome == model.MarketplaceTokenReserveCreated {
		t.reserved = amount
	}
	t.heldUpperBound = amount
	t.reservationHeld = true
	return nil
}

// Settle 把预留调整为实际用量：used <= reserved 时把差额归还订单余量，
// used > reserved 时按订单余量补扣，最多扣到 0 并记录 shortfall。
//
// delta 的语义沿用 FundingSource：正数表示需要更多，负数表示退回。调用方传入的
// 是额度差额，但 tokens 模式的结算量由本方法自己换算，因此这里以 token 计。
func (t *TokensFunding) Settle(_ int) error {
	// 忽略入参：它是额度差额，与 token 数量不是同一个量纲。真实用量由
	// relayInfo 携带的归一化 token 数（输入 + 输出）决定。
	usedTokens := 0
	if t.relayInfo != nil {
		usedTokens = t.relayInfo.MarketplaceActualTokens
	}
	if usedTokens < 0 {
		return fmt.Errorf("%w: negative used tokens %d", model.ErrMarketplaceSettlementInput, usedTokens)
	}
	if t.usageId != "" {
		shortfall, err := model.SettleMarketplaceOrderTokensForUsage(t.usageId, usedTokens)
		if err != nil {
			return err
		}
		t.shortfall += shortfall
		t.settled = usedTokens
		t.reserved = 0
		t.reservationHeld = false
		return nil
	}
	reserved := t.reserved
	if reserved == 0 && usedTokens == 0 {
		return nil
	}
	shortfall, err := model.ReleaseMarketplaceOrderTokens(t.orderId, reserved, usedTokens)
	if err != nil {
		return err
	}
	t.shortfall += shortfall
	t.settled = usedTokens
	t.reserved = 0
	t.reservationHeld = false
	return nil
}

// Refund 退还未结算的预留，用于请求在上游失败时把 token 还给订单。
func (t *TokensFunding) Refund() error {
	if t.usageId != "" {
		if err := model.ReleaseMarketplaceOrderTokensForUsage(t.usageId); err != nil {
			return err
		}
		t.reserved = 0
		t.reservationHeld = false
		return nil
	}
	if t.reserved <= 0 {
		return nil
	}
	// 未结算时全部预留都归还：reserved 个 token 一个都没用掉。
	// ReleaseMarketplaceOrderTokens 已保证不会让任何计数变成负数。
	shortfall, err := model.ReleaseMarketplaceOrderTokens(t.orderId, t.reserved, 0)
	if err != nil {
		return err
	}
	if shortfall != 0 {
		common.SysError(fmt.Sprintf(
			"marketplace tokens order %d refund reported shortfall %d; the order counters were inconsistent",
			t.orderId, shortfall))
	}
	t.reserved = 0
	t.reservationHeld = false
	return nil
}

// HasOutstandingReservation 报告本会话是否仍持有一笔未结算的 token 预留。
//
// BillingSession 用它判断「失败请求是否需要归还预留」：tokens 订单的预扣量记在
// token 数量上，tokenConsumed 仍为 0，因此旧的判断只看金额与订阅会直接跳过退款，
// 把那笔预留留在订单上。
func (t *TokensFunding) HasOutstandingReservation() bool {
	if t == nil {
		return false
	}
	if t.usageId != "" {
		return t.reservationHeld
	}
	return t.reserved > 0
}

// ReservedUpperBound 返回本会话预留的 token 上界（未结算时是预留量，已结算后是
// 当时预留过的量），用于判断上游用量是否突破了预留。
func (t *TokensFunding) ReservedUpperBound() int {
	if t == nil {
		return 0
	}
	if t.usageId != "" {
		return t.heldUpperBound
	}
	return t.reserved
}

// SettledTokens 返回本会话最终结算的实际 token 用量。
func (t *TokensFunding) SettledTokens() int {
	if t == nil {
		return 0
	}
	return t.settled
}

// RelayedBeyondReservation 报告本次请求的实际用量是否超过了预留的请求上界。
//
// 用于「预扣模型对这个上游已不可信」的审计与封购：超出上界说明我们对请求规模的
// 估计不成立，与订单余量是否够补扣无关。
func (t *TokensFunding) RelayedBeyondReservation() bool {
	if t == nil || t.settled <= 0 {
		return false
	}
	return t.settled > t.ReservedUpperBound()
}

// Shortfall 返回本次请求因订单余量不足而未能收取的 token 数。
func (t *TokensFunding) Shortfall() int {
	return t.shortfall
}

// OrderFundingSourceFor selects the funding implementation for a marketplace
// order according to its package mode.
//
// quota 模式按金额额度出资，tokens 模式按 token 数量出资。time 模式没有总量
// 上限（有效期就是边界），因此它不需要预留任何数量：订单状态、有效期与速率/
// 并发限制由准入控制负责，这里返回一个不预留的实现，让结算路径保持统一。
// 未知模式一律回退到 quota，与 ResolveMarketplaceOrderMode 的历史数据语义一致。
func OrderFundingSourceFor(order *model.MarketplaceOrder, relayInfo *relaycommon.RelayInfo) FundingSource {
	if order == nil {
		return &OrderFunding{}
	}
	switch model.MarketplaceOrderMode(order) {
	case constant.MarketplacePackageModeTokens:
		// 逐请求幂等的预留需要请求标识。relayInfo.RequestId 在鉴权阶段生成并
		// 贯穿整个请求（含重试），因此同一次请求的重放会命中同一张字据。
		usageId := ""
		if relayInfo != nil {
			usageId = relayInfo.RequestId
		}
		return &TokensFunding{
			orderId: order.Id, relayInfo: relayInfo, usageId: usageId,
			expiresAt: model.MarketplaceTokenReservationExpiry(common.GetTimestamp()),
		}
	case constant.MarketplacePackageModeTime:
		return &TimeFunding{orderId: order.Id}
	default:
		return &OrderFunding{orderId: order.Id}
	}
}

// TimeFunding 是 time 模式订单的资金来源：它不预留也不扣减任何数量。
//
// 时间套餐按有效期的流逝计费（ServedSeconds 推进与卖家的累计目标结算），
// 单次请求不改变买家的可用时长，因此 PreConsume/Settle/Refund 都是空操作。
// 保留一个真实的 FundingSource 可以避免在计费会话里到处判断模式，也让
// 「时间套餐不限制总 token」这条契约在资金层显式可见。
type TimeFunding struct {
	orderId int
}

func (t *TimeFunding) Source() string { return BillingSourceMarketplace }

// Shortfall 恒为 0：时间套餐按有效期计费，单次请求不结算任何数量。
func (t *TimeFunding) Shortfall() int { return 0 }

func (t *TimeFunding) PreConsume(int) error { return nil }

func (t *TimeFunding) Settle(int) error { return nil }

func (t *TimeFunding) Refund() error { return nil }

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

// Shortfall 恒为 0：订阅额度不足会退回钱包，超支部分由钱包承担。
func (s *SubscriptionFunding) Shortfall() int { return 0 }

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
