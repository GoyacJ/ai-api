package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

// ---------------------------------------------------------------------------
// time 模式的「可服务秒数」推进
//
// 时间套餐按实际可服务的秒数线性确认卖家收入，因此必须能回答「这段时间该不该
// 计费」。规则（计划 P3）：
//
//   - 只有订单 active 且挂单 active 时才推进；
//   - 挂单暂停/封禁时在暂停时刻截断，恢复后从恢复时刻继续，暂停期间不计费；
//   - 订单到期后不再推进，且未服务的时长按比例退给买家。
//
// 推进以单调时间戳为准：重复任务、重启和乱序调用都只推进一次，因为每次调用都
// 要求传入的 at 严格大于上次推进时间；否则整段区间可能被重复计入。
// ---------------------------------------------------------------------------

// MarketplaceTimeAccrual 描述一次 time 订单可服务时长的推进请求。
type MarketplaceTimeAccrual struct {
	// OrderId 是目标订单。
	OrderId int
	// At 是本次推进的时间观察点（unix 秒）。
	At int64
	// ListingActive 表示此刻挂单是否处于可服务状态。
	ListingActive bool
	// ServedSeconds 是订单上已累计的可服务秒数。
	ServedSeconds int64
	// LastAccrualAt 是上次推进的时间观察点，0 表示从未推进过。
	LastAccrualAt int64
	// DurationSeconds 是套餐总秒数，0 表示无有效期限制。
	DurationSeconds int64
	// ExpiredTime 是订单到期时间，0 表示无到期。
	ExpiredTime int64
	// CreatedTime 是订单创建时刻，作为首轮推进的计费起点。
	CreatedTime int64
	// StoppedAt 是上次停止计费（挂单暂停/封禁/争议）的时刻，0 表示未处于停止状态。
	//
	// 它使暂停区间可以被精确扣除：维护任务可能在暂停期间运行（此时把 StoppedAt
	// 写到暂停时刻），也可能在恢复之后才运行（此时按 [LastAccrualAt, StoppedAt]
	// 只计恢复前的服务时长）。缺少它就只能按「当前是否 active」判断整个区间。
	StoppedAt int64
	// ResumedAt 是恢复计费的时刻，仅在与 StoppedAt 一起使用时有效。
	ResumedAt int64
}

// MarketplaceTimeAccrualResult 是一次推进的结果。
type MarketplaceTimeAccrualResult struct {
	// DeltaSeconds 是本次新增的可服务秒数，非负。
	DeltaSeconds int64
	// ServedSeconds 是推进后的累计可服务秒数，不超过 DurationSeconds。
	ServedSeconds int64
	// LastAccrualAt 是应当写回的时间观察点。
	LastAccrualAt int64
	// Expired 表示这次推进触达了订单到期时间。
	Expired bool
}

// PlanMarketplaceTimeAccrual 计算一次推进应增加的可服务秒数。
//
// 返回错误的唯一情形是入参本身不合法（负数或明显损坏的观察点）。业务上「没有
// 新增秒数」用 DeltaSeconds == 0 表达，而不是错误：长期未服务的订单在恢复后
// 依然应当能正常推进。
func PlanMarketplaceTimeAccrual(in MarketplaceTimeAccrual) (MarketplaceTimeAccrualResult, error) {
	if in.ServedSeconds < 0 || in.LastAccrualAt < 0 || in.DurationSeconds < 0 || in.ExpiredTime < 0 ||
		in.CreatedTime < 0 || in.StoppedAt < 0 || in.ResumedAt < 0 {
		return MarketplaceTimeAccrualResult{}, fmt.Errorf(
			"%w: time accrual input has a negative field: served=%d last=%d duration=%d expired=%d created=%d stopped=%d resumed=%d",
			ErrMarketplaceSettlementInput, in.ServedSeconds, in.LastAccrualAt, in.DurationSeconds,
			in.ExpiredTime, in.CreatedTime, in.StoppedAt, in.ResumedAt)
	}
	if in.At <= 0 {
		return MarketplaceTimeAccrualResult{}, fmt.Errorf("%w: invalid accrual time %d", ErrMarketplaceSettlementInput, in.At)
	}

	result := MarketplaceTimeAccrualResult{
		ServedSeconds: in.ServedSeconds,
		LastAccrualAt: in.LastAccrualAt,
	}
	// 首轮推进的起点是订单自己的起始时刻，而不是首次观察点。
	//
	// 旧实现只把首次观察点记为基准、不计任何秒数，于是「购买到首次维护任务运行」
	// 这段真实可服务时间被永久丢弃——订单买得越早、任务跑得越晚，卖家损失越多，
	// 而买家已经用这段时间发过请求。用订单创建时间作为起点，这段就能被正常计入。
	// 起点取 CreatedTime 与 LastAccrualAt 的较大者，让已经推进过的订单不受影响。
	start := in.LastAccrualAt
	if start == 0 {
		start = in.CreatedTime
	}
	if start <= 0 {
		// 没有可信起点（历史订单缺 CreatedTime）：只能建立基准，不追溯计费。
		result.LastAccrualAt = in.At
		return result, nil
	}
	// 时间倒流（时钟回拨、乱序任务）不推进，也不写回更早的时间戳。
	if in.At <= start {
		result.LastAccrualAt = max(in.LastAccrualAt, start)
		return result, nil
	}
	result.LastAccrualAt = in.At

	// 计费区间由可服务子区间组成。维护可能晚于暂停发生；即使停止时刻早
	// 于本次区间起点，只要挂单仍暂停，本轮也不能把整段当作服务时间。
	end := in.At
	if in.ExpiredTime > 0 && end > in.ExpiredTime {
		end = in.ExpiredTime
		result.Expired = true
	}
	segments := make([][2]int64, 0, 2)
	switch {
	case !in.ListingActive:
		// 当前仍暂停，只能计到停止时刻。没有可信停止点时不追收整段。
		if in.StoppedAt > start {
			segments = append(segments, [2]int64{start, min(in.StoppedAt, end)})
		}
	case in.StoppedAt == 0:
		if in.ResumedAt != 0 {
			return MarketplaceTimeAccrualResult{}, fmt.Errorf("%w: resume time without a stop time", ErrMarketplaceSettlementInput)
		}
		segments = append(segments, [2]int64{start, end})
	case in.StoppedAt < start && in.ResumedAt > 0 && in.ResumedAt <= start:
		// 已结清的旧暂停完全落在观察区间之前。
		segments = append(segments, [2]int64{start, end})
	case in.StoppedAt < start && in.ResumedAt == 0:
		// 停止早于上次观察点且没有恢复记录。若当前仍 active，状态快照矛盾；
		// 不能凭猜测继续确认收入。
		return MarketplaceTimeAccrualResult{}, fmt.Errorf("%w: active listing has an unresolved stop time", ErrMarketplaceSettlementInput)
	default:
		if in.ResumedAt > 0 && in.ResumedAt < in.StoppedAt {
			return MarketplaceTimeAccrualResult{}, fmt.Errorf("%w: resume time precedes stop time", ErrMarketplaceSettlementInput)
		}
		if in.StoppedAt > start {
			segments = append(segments, [2]int64{start, min(in.StoppedAt, end)})
		}
		if in.ResumedAt > 0 && in.ResumedAt < end {
			segments = append(segments, [2]int64{max(in.ResumedAt, start), end})
		}
		if in.ResumedAt == 0 && in.StoppedAt < in.At {
			return MarketplaceTimeAccrualResult{}, fmt.Errorf("%w: active listing has an unresolved stop time", ErrMarketplaceSettlementInput)
		}
	}

	remaining := int64(-1)
	if in.DurationSeconds > 0 {
		remaining = in.DurationSeconds - in.ServedSeconds
		if remaining < 0 {
			remaining = 0
		}
	}
	for _, segment := range segments {
		if remaining == 0 {
			break
		}
		from, to := segment[0], segment[1]
		if from >= to {
			continue
		}
		delta := to - from
		if remaining > 0 && delta > remaining {
			delta = remaining
		}
		result.DeltaSeconds += delta
		result.ServedSeconds += delta
		if remaining > 0 {
			remaining -= delta
		}
	}
	return result, nil
}

// MarketplaceTimeOrderRemainingSeconds 返回 time 订单在给定时刻剩余的可用秒数。
//
// 它用于展示与到期判定：剩余时间既受套餐时长约束，也受订单到期时间约束，取更小
// 的一个；两者都为 0 时返回 0 表示不再可用。
func MarketplaceTimeOrderRemainingSeconds(order *MarketplaceOrder, now int64) int64 {
	if order == nil || order.Mode != constant.MarketplacePackageModeTime {
		return 0
	}
	duration := MarketplaceOrderDurationSeconds(order)
	if duration <= 0 {
		return 0
	}
	remaining := duration - order.ServedSeconds
	if remaining < 0 {
		remaining = 0
	}
	if order.ExpiredTime > 0 {
		if wall := order.ExpiredTime - now; wall < remaining {
			remaining = max(wall, 0)
		}
	}
	return remaining
}

// MarketplaceOrderDurationSeconds returns the validity period of a time-mode
// order.
//
// The order has no dedicated duration column: the purchase snapshots the whole
// package into package_snapshot, and the same number also drives ExpiredTime.
// Reading the snapshot keeps the accounting tied to what the buyer actually
// bought even if the seller later edits the listing.
func MarketplaceOrderDurationSeconds(order *MarketplaceOrder) int64 {
	if order == nil {
		return 0
	}
	var pkg MarketplacePackage
	if err := common.UnmarshalJsonStr(order.PackageSnapshot, &pkg); err != nil {
		return 0
	}
	if pkg.DurationSeconds < 0 {
		return 0
	}
	return pkg.DurationSeconds
}

// MarketplaceOrderServiceWindowSeconds is the validity of an order that buys
// access to a fixed service window: from the moment the plan's window opened
// (or the purchase, if it happened later) until the window closes.
//
// Time-mode income is released over served seconds, so the denominator must be
// the window the buyer actually receives. New plans snapshot started_at, and a
// missing started_at keeps the historical duration semantics.
func MarketplaceOrderServiceWindowSeconds(order *MarketplaceOrder) int64 {
	if order == nil {
		return 0
	}
	var pkg MarketplacePackage
	if err := common.UnmarshalJsonStr(order.PackageSnapshot, &pkg); err != nil {
		return 0
	}
	if pkg.StartedAt <= 0 || order.ExpiredTime <= 0 {
		return MarketplaceOrderDurationSeconds(order)
	}
	start := max(pkg.StartedAt, order.CreatedTime)
	if order.ExpiredTime <= start {
		return 0
	}
	return order.ExpiredTime - start
}
