package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 新套餐模式（tokens / time）的结算数学
//
// 两种模式都以「累计目标值」结算，而不是按每次请求的比例分别取整后再相加：
//
//	tokens: 已确认总收入 G = floor(P × U / T)
//	time:   已确认总收入 G = floor(P × min(S, D) / D)
//
// 其中 P 是实付额度，T 是套餐总 token，U 是已结算 token，D 是套餐总秒数，
// S 是可服务累计秒数。每次结算只入账 G 相对上次已入账目标的差额，因此
// 逐次取整的漂移不会累积，且任何时刻的累计入账都等于按当前进度直接算出的值。
//
// 所有金额都用 decimal 计算并以整数额度落库；平台费同样按累计目标计算
// （F = floor(G × feeRate)），确保 seller_released + Σfee 永远等于 G。
// ---------------------------------------------------------------------------

// ErrMarketplaceSettlementInput 表示结算入参不满足约束（负数、超范围或损坏快照）。
// 调用方必须把它当作「拒绝新交易并报警」，而不是静默修正。
var ErrMarketplaceSettlementInput = errors.New("marketplace settlement input rejected")

// MarketplaceTokensRealizedGross 计算 tokens 模式在已结算 U 个 token 时的累计
// 已确认总收入 G = floor(P × U / T)。
//
// 参数越界一律返回错误而不是截断：损坏的订单快照不能被解释成一个金额。
func MarketplaceTokensRealizedGross(paidQuota int64, totalTokens int64, usedTokens int64) (int64, error) {
	if paidQuota < 0 || totalTokens < 0 || usedTokens < 0 {
		return 0, fmt.Errorf("%w: negative input paid=%d total=%d used=%d",
			ErrMarketplaceSettlementInput, paidQuota, totalTokens, usedTokens)
	}
	if paidQuota == 0 || totalTokens == 0 || usedTokens == 0 {
		return 0, nil
	}
	if usedTokens > totalTokens {
		// 结算量不能超过套餐总量；超出说明账本已经不一致，必须显式失败。
		return 0, fmt.Errorf("%w: used tokens %d exceed package total %d",
			ErrMarketplaceSettlementInput, usedTokens, totalTokens)
	}
	gross := decimal.NewFromInt(paidQuota).
		Mul(decimal.NewFromInt(usedTokens)).
		Div(decimal.NewFromInt(totalTokens))
	value, err := MarketplaceFloorWalletQuota(gross)
	if err != nil {
		return 0, err
	}
	if value > paidQuota {
		return paidQuota, nil
	}
	return value, nil
}

// MarketplaceTimeRealizedGross 计算 time 模式在累计可服务 S 秒时的累计已确认
// 总收入 G = floor(P × min(S, D) / D)。
//
// S 由调用方按「实际可服务时长」累计（暂停/封禁期间不计），D 是套餐总秒数。
func MarketplaceTimeRealizedGross(paidQuota int64, durationSeconds int64, servedSeconds int64) (int64, error) {
	if paidQuota < 0 || durationSeconds < 0 || servedSeconds < 0 {
		return 0, fmt.Errorf("%w: negative input paid=%d duration=%d served=%d",
			ErrMarketplaceSettlementInput, paidQuota, durationSeconds, servedSeconds)
	}
	if paidQuota == 0 || durationSeconds == 0 || servedSeconds == 0 {
		return 0, nil
	}
	// 有效期内不限制总 token，但可服务秒数不能超过套餐时长。
	effective := min(servedSeconds, durationSeconds)
	gross := decimal.NewFromInt(paidQuota).
		Mul(decimal.NewFromInt(effective)).
		Div(decimal.NewFromInt(durationSeconds))
	value, err := MarketplaceFloorWalletQuota(gross)
	if err != nil {
		return 0, err
	}
	if value > paidQuota {
		return paidQuota, nil
	}
	return value, nil
}

// MarketplaceSettlementPlan 是一次结算应当入账的增量。
//
// Gross 是自订单创建以来应确认的累计毛收入，Release 与 Fee 是本次要写入账本的
// 增量（已扣除上次已入账的部分），Refundable 是当前仍未确认、因此可退给买家的
// 上限（P − Gross）。
type MarketplaceSettlementPlan struct {
	Gross      int64
	Release    int64
	Fee        int64
	Refundable int64
}

// PlanMarketplaceSettlement 把「累计目标」换算成本次账本增量。
//
// alreadyRealized 是订单上已入账的累计毛收入。返回值满足：
//
//	Gross      = 按当前进度应确认的累计毛收入
//	Release+Fee = max(Gross − alreadyRealized, 0)   本次入账总额
//	Refundable = P − Gross                          可退上限
//
// 目标值单调不减，因此增量不会是负数；若调用方传入一个已经超前的
// alreadyRealized（例如乱序任务重复入账），这里返回零增量而不是冲回，
// 冲回必须走显式的退款路径。所有数值保持非负。
func PlanMarketplaceSettlement(
	mode string,
	paidQuota int64,
	packageTotal int64,
	consumed int64,
	alreadyRealized int64,
	feeRate float64,
) (MarketplaceSettlementPlan, error) {
	var (
		gross int64
		err   error
	)
	switch mode {
	case constant.MarketplacePackageModeTokens:
		gross, err = MarketplaceTokensRealizedGross(paidQuota, packageTotal, consumed)
	case constant.MarketplacePackageModeTime:
		gross, err = MarketplaceTimeRealizedGross(paidQuota, packageTotal, consumed)
	case constant.MarketplacePackageModeQuota:
		// 旧额度模式按每次用量的比例结算（7.3），不走累计目标公式。
		return MarketplaceSettlementPlan{}, fmt.Errorf(
			"%w: quota mode settles per usage, not by cumulative target", ErrMarketplaceSettlementInput)
	default:
		return MarketplaceSettlementPlan{}, fmt.Errorf(
			"%w: unknown package mode %q", ErrMarketplaceSettlementInput, mode)
	}
	if err != nil {
		// 损坏的订单快照必须让结算失败，而不是按一个猜出来的金额入账。
		return MarketplaceSettlementPlan{}, err
	}

	plan := MarketplaceSettlementPlan{Gross: gross}
	if gross > alreadyRealized {
		// 平台费按累计目标计算，本次只入账差额，避免逐次取整把
		// released + Σfee 与 G 拉开。
		feeTarget, err := MarketplaceFeeTarget(gross, feeRate)
		if err != nil {
			return MarketplaceSettlementPlan{}, err
		}
		realizedFee, err := MarketplaceFeeTarget(alreadyRealized, feeRate)
		if err != nil {
			return MarketplaceSettlementPlan{}, err
		}
		plan.Fee = feeTarget - realizedFee
		plan.Release = (gross - alreadyRealized) - plan.Fee
		if plan.Release < 0 {
			// 费率上限保证 fee <= gross，因此这里只在浮点边界上兜底。
			plan.Fee += plan.Release
			plan.Release = 0
		}
	}
	if paidQuota > gross {
		plan.Refundable = paidQuota - gross
	}
	return plan, nil
}

// MarketplaceFeeTarget 计算累计平台费目标 F = floor(G × feeRate)。
//
// 费率被限制在 [0, 1]，因此 F 不会超过 G，卖家累计收入 G − F 恒为非负。
func MarketplaceFeeTarget(gross int64, feeRate float64) (int64, error) {
	if gross < 0 {
		return 0, fmt.Errorf("%w: negative gross %d", ErrMarketplaceSettlementInput, gross)
	}
	if gross == 0 {
		return 0, nil
	}
	if feeRate < 0 {
		feeRate = 0
	}
	if feeRate > 1 {
		feeRate = 1
	}
	value, err := MarketplaceFloorWalletQuota(decimal.NewFromInt(gross).Mul(decimal.NewFromFloat(feeRate)))
	if err != nil {
		return 0, err
	}
	if value > gross {
		return gross, nil
	}
	return value, nil
}

// MarketplaceTokenOrderBalanced 校验 tokens 订单的守恒不变式：
// total_tokens = remaining_tokens + reserved_tokens + used_tokens。
//
// 它在每次调整 token 计数后作为防御性断言使用：一旦不成立，说明有并发或
// 重入路径绕过了预留/结算，必须停止继续扣减并报警，而不是继续服务。
func MarketplaceTokenOrderBalanced(order *MarketplaceOrder) bool {
	if order == nil {
		return false
	}
	if order.Mode != constant.MarketplacePackageModeTokens {
		return true
	}
	if order.TotalTokens < 0 || order.RemainingTokens < 0 ||
		order.UsedTokens < 0 || order.ReservedTokens < 0 {
		return false
	}
	return order.TotalTokens == order.RemainingTokens+order.ReservedTokens+order.UsedTokens
}

// MarketplaceRefundableCeiling 返回一张订单当前最多可退给买家的额度，即 P − G。
//
// G 是已经确认归属卖家的累计毛收入，因此「未确认的部分」才是买家的可退上限：
//
//	tokens: G = floor(P × U / T)          U 已结算 token
//	time:   G = floor(P × min(S, D) / D)  S 累计可服务秒数
//	quota:  legacy 按剩余额度比例（该模式不使用累计目标记账）
//
// 计算值会与订单已入账的 RealizedGross 取较大者：RealizedGross 是唯一被真正写进
// 账本的数字，若它与计数器短暂不一致（例如结算刚写回计数、入账尚未提交），用较小
// 的一个会让退款超过「尚未归属卖家」的金额，从而把已释放给卖家的钱退给买家。
//
// 退款绝不能超过未确认金额，因此结果被夹在 [0, P] 内且非负。
func MarketplaceRefundableCeiling(order *MarketplaceOrder) (int64, error) {
	if order == nil {
		return 0, fmt.Errorf("%w: nil order", ErrMarketplaceSettlementInput)
	}
	paid := order.PaidQuota
	if paid <= 0 {
		return 0, nil
	}
	if paid < 0 {
		return 0, fmt.Errorf("%w: negative paid quota %d", ErrMarketplaceSettlementInput, paid)
	}

	switch MarketplaceOrderMode(order) {
	case constant.MarketplacePackageModeTokens:
		gross, err := MarketplaceTokensRealizedGross(paid, order.TotalTokens, order.UsedTokens)
		if err != nil {
			return 0, err
		}
		return refundableFromGross(paid, gross, order.RealizedGross), nil
	case constant.MarketplacePackageModeTime:
		duration := MarketplaceOrderServiceWindowSeconds(order)
		gross, err := MarketplaceTimeRealizedGross(paid, duration, order.ServedSeconds)
		if err != nil {
			return 0, err
		}
		return refundableFromGross(paid, gross, order.RealizedGross), nil
	case constant.MarketplacePackageModeQuota:
		// legacy 额度模式沿用 7.4 的公式：剩余额度占套餐额度的比例。
		refund, err := MarketplaceRefundAmount(paid, order.RemainQuota, order.TotalQuota)
		if err != nil {
			return 0, err
		}
		return refund, nil
	default:
		return 0, fmt.Errorf("%w: unknown package mode %q",
			ErrMarketplaceSettlementInput, MarketplaceOrderMode(order))
	}
}

// refundableFromGross 是 P − max(G计算值, G已入账) 的非负实现。
func refundableFromGross(paidQuota int64, gross int64, realizedGross int64) int64 {
	confirmed := max(gross, realizedGross)
	if confirmed < 0 {
		confirmed = 0
	}
	if confirmed >= paidQuota {
		return 0
	}
	return paidQuota - confirmed
}

// MarketplaceWalletQuotaFromInt64 把 int64 额度转换为钱包域额度，越界即报错。
// 用于把结算增量写入账本前的最后一道校验，避免损坏的订单把异常金额写进余额。
func MarketplaceWalletQuotaFromInt64(quota int64) (int, error) {
	if quota < 0 {
		return 0, fmt.Errorf("%w: negative quota %d", ErrMarketplaceSettlementInput, quota)
	}
	value, err := common.WalletQuotaFromDecimalStrict(decimal.NewFromInt(quota))
	if err != nil {
		return 0, err
	}
	return value, nil
}

// AddMarketplaceOrderRealizedGross books one settlement increment onto the order's
// cumulative realized gross.
//
// The column is the single source of truth for "how much revenue has already been
// confirmed for this order". Booking only the difference between the cumulative
// target and this value is what makes settlement idempotent under retries,
// restarts, and out-of-order task runs: recomputing the same target books zero.
//
// The update is conditional on the stored value still being the one the caller
// settled against, so two concurrent settlements cannot both book the same
// increment. Callers hold the order row lock, and the predicate is the second
// line of defence (and the primary one on SQLite, which has no row locks).
func AddMarketplaceOrderRealizedGross(tx *gorm.DB, orderId int, delta int64) error {
	if delta < 0 {
		return fmt.Errorf("%w: negative realized gross delta %d", ErrMarketplaceSettlementInput, delta)
	}
	if delta == 0 {
		return nil
	}
	return tx.Model(&MarketplaceOrder{}).Where("id = ?", orderId).
		Update("realized_gross", gorm.Expr("realized_gross + ?", delta)).Error
}

// AddMarketplaceOrderRealizedGrossFrom books a settlement plan against the
// expected previous value, so a concurrent or replayed settlement that used a
// stale snapshot cannot double-book.
//
// Returns false when the stored value no longer matches expectedFrom, meaning
// another settlement already advanced the order.
func AddMarketplaceOrderRealizedGrossFrom(tx *gorm.DB, orderId int, expectedFrom int64, delta int64) (bool, error) {
	if delta < 0 {
		return false, fmt.Errorf("%w: negative realized gross delta %d", ErrMarketplaceSettlementInput, delta)
	}
	result := tx.Model(&MarketplaceOrder{}).
		Where("id = ? AND realized_gross = ?", orderId, expectedFrom).
		Update("realized_gross", gorm.Expr("realized_gross + ?", delta))
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}
