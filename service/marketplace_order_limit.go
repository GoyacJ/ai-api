package service

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

// ---------------------------------------------------------------------------
// 时间套餐（time 模式）的每订单限流与并发控制
//
// 时间套餐按「有效期」售卖，不限制总 token，因此速率与并发是这类订单唯一的
// 用量边界，必须在调用上游之前生效。限制值在购买时快照到订单上，之后卖家修改
// 挂单不会追溯已有订单。
//
// 计费语义与配额/令牌模式不同：时间模式下每次请求都从订单的有效期中"消耗"
// 时间，而不是消耗某个余额。因此这里只做准入控制（限流 / 并发），不扣减额度。
// ---------------------------------------------------------------------------

// marketplaceOrderLimitKey 为一张订单构造限流键。
//
// 键以订单 ID 为主，而不是买家用户 ID：同一买家可以持有多张时间套餐订单，
// 每张订单各自持有购买时快照的限制，不能互相借用额度。
func marketplaceOrderLimitKey(orderId int, suffix string) string {
	return fmt.Sprintf("marketplace:order:%d:%s", orderId, suffix)
}

// marketplaceOrderRedis 返回共享 Redis 客户端；nil 表示只能用进程内回退实现。
func marketplaceOrderRedis() *redis.Client {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return common.RDB
}

// marketplaceOrderLeaseScript 原子地占用一个并发槽位，并绑定一个有期限的租约。
//
// 与自定义渠道的并发控制不同，这里的成员带租约到期时间：长流会周期性续租
// （见 MarketplaceOrderLease.Renew），进程崩溃后槽位由 TTL 自动回收，不会
// 永久占满一张订单的并发额度。
//
//	KEYS[1] = 并发有序集合
//	ARGV[1] = 上限
//	ARGV[2] = 当前时间（毫秒）
//	ARGV[3] = 成员标识
//	ARGV[4] = 租约到期时间（毫秒）
//
// 返回 1 表示占用成功，0 表示达到上限。过期成员在同一脚本内先被清理，
// 因此崩溃实例留下的槽位不会阻塞后续请求。
const marketplaceOrderLeaseScript = `
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', tonumber(ARGV[2]))
local current = redis.call('ZCARD', KEYS[1])
if current >= tonumber(ARGV[1]) then
  return 0
end
redis.call('ZADD', KEYS[1], tonumber(ARGV[4]), ARGV[3])
redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[4]) - tonumber(ARGV[2]) + 1000)
return 1
`

// marketplaceOrderRateWindowSeconds 是每订单速率限制的窗口长度。
//
// 订单上保存的字段是 MaxRequestsPerMinute，因此窗口必须是一分钟。旧实现把这个
// 数字直接交给一秒窗口的计数器，等于把买家的每分钟额度放大约 60 倍：配置 60 次/分
// 的订单实际允许 60 次/秒。
const marketplaceOrderRateWindowSeconds = 60

// marketplaceOrderRateScript 用固定一分钟窗口计数，原子地判断是否超限。
const marketplaceOrderRateScript = `
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
if count > tonumber(ARGV[1]) then
  return 0
end
return 1
`

// OrderLease 是一次已占用的时间套餐请求槽位。
//
// 调用方必须在请求结束时调用 Release，且只能调用一次（重复调用安全）。长连接
// （流式响应、Responses WebSocket 会话）应周期性调用 Renew 续租：槽位带租约
// 到期时间，不续租就会被回收，于是同一张订单可能在会话仍在进行时被另一个请求
// 占满，实际并发超过购买时固定的上限。
type OrderLease struct {
	inner *marketplaceOrderLease
}

// Release 释放槽位。并发与重复调用都是安全的。
func (l *OrderLease) Release() {
	if l == nil {
		return
	}
	l.inner.Release()
}

// startRenewer 为已占用的槽位启动后台续租。
//
// 槽位带 TTL（OrderLeaseTTL），这样崩溃的实例不会永久占住一张订单的并发额度。
// 代价是任何活过 TTL 的请求都必须续租，否则它会在会话仍在进行时被回收，同一张
// 订单随即可能被另一个请求占满，实际并发超过购买时固定的上限。续租放在槽位自身
// 而不是每个调用方，是因为流式响应、Responses WebSocket 会话和任务提交各自有
// 不同的循环，漏掉任何一处都会静默放宽并发上限。
func (l *marketplaceOrderLease) startRenewer() {
	if rdb := marketplaceOrderRedis(); rdb == nil {
		// 进程内实现没有租约到期概念，槽位由 Release 释放。
		return
	}
	l.renewOnce.Do(func() {
		l.stopRenew = make(chan struct{})
		stop := l.stopRenew
		interval := OrderLeaseTTL / 2
		gopool.Go(func() {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case <-ticker.C:
					if !l.Renew() {
						return
					}
				}
			}
		})
	})
}

func (l *marketplaceOrderLease) startValidityMonitor() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.stopped || l.stopValidity != nil {
		l.mu.Unlock()
		return
	}
	l.stopValidity = make(chan struct{})
	stop := l.stopValidity
	l.mu.Unlock()
	gopool.Go(func() {
		ticker := time.NewTicker(marketplaceOrderValidityInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				usable, err := marketplaceOrderRequestUsable(l.orderId)
				if err != nil || !usable {
					common.SysError(fmt.Sprintf("marketplace order %d stopped during an active request: err=%v", l.orderId, err))
					l.notifyLost()
					return
				}
			}
		}
	})
}

// marketplaceOrderRenewScript 原子地续租一个并发槽位，并延长整个集合的 TTL。
//
// 两步都必须在同一个脚本里完成，缺一不可：
//
//   - ZADD XX 的返回值为 0 表示成员已不在集合中（已被回收或已被别的实例清理），
//     此时续租失败，调用方必须停止服务该长流，而不是继续认为槽位仍归自己所有；
//
//   - 集合本身的 TTL 也必须随续租一起延长。只在占用时设置一次 TTL 的话，一个
//     超过该 TTL 的长流会让键在会话仍在进行时整体过期，槽位凭空消失，同一张订单
//     随即可以被超额占用。
//
//     KEYS[1] = 并发有序集合
//     ARGV[1] = 成员标识
//     ARGV[2] = 新的租约到期时间（毫秒）
//     ARGV[3] = 续租后的键 TTL（毫秒）
const marketplaceOrderRenewScript = `
if redis.call('ZSCORE', KEYS[1], ARGV[1]) == false then
  return 0
end
redis.call('ZADD', KEYS[1], tonumber(ARGV[2]), ARGV[1])
redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[3]))
return 1
`

// SetCancellation registers a function to invoke when the lease can no longer be
// held, so a long-lived upstream stream is cut off instead of continuing to serve
// a request whose concurrency slot was reclaimed.
//
// Without this the lease could be lost while the stream kept running: the relay
// only released the slot when the request finished, so an order could exceed its
// purchased concurrency with no way to stop the earlier stream. The callback runs
// at most once, from the renewal loop, and never blocks it.
func (l *OrderLease) SetCancellation(cancel func()) {
	if l == nil || cancel == nil {
		return
	}
	if l.inner == nil {
		return
	}
	l.inner.mu.Lock()
	if l.inner.lost {
		if l.inner.cancellationDelivered {
			l.inner.mu.Unlock()
			return
		}
		l.inner.cancellationDelivered = true
		l.inner.mu.Unlock()
		cancel()
		return
	}
	l.inner.onLost = cancel
	l.inner.mu.Unlock()
}

// Renew 延长租约。返回 false 表示槽位已不再持有（已释放或已被回收），调用方应
// 停止续租。非 Redis 路径没有租约到期概念，只要仍持有就返回 true。
func (l *OrderLease) Renew() bool {
	if l == nil {
		return false
	}
	return l.inner.Renew()
}

// marketplaceOrderLease 表示一次已占用的时间套餐请求槽位。
//
// Release 与 Renew 都是幂等的：Release 只会真正释放一次，之后 Renew 变成空操作，
// 避免请求结束后续租把槽位重新写回。
type marketplaceOrderLease struct {
	orderId int
	member  string
	limit   int

	mu                    sync.Mutex
	held                  bool
	stopped               bool
	lost                  bool
	cancellationDelivered bool
	// noop 标记这个租约没有占用任何槽位，仅用于让调用方统一处理返回值。
	noop          bool
	deadlineTimer *time.Timer
	// stopRenew 关闭后台续租循环。Release 会关闭它，因此续租不会在请求结束后
	// 把槽位重新写回。
	stopRenew    chan struct{}
	stopValidity chan struct{}
	// renewOnce 保证后台续租循环只启动一次。
	renewOnce sync.Once
	// onLost 在租约确认丢失时调用，用于切断仍在进行的上游长流。
	onLost func()
}

// OrderLeaseTTL 是一个槽位在没有续租时的存活时间。长流会按这个周期续租；
// 进程崩溃后最多 TTL 时间槽位就会被回收。
const OrderLeaseTTL = 2 * time.Minute

const marketplaceOrderValidityInterval = 5 * time.Second

func marketplaceOrderRequestUsable(orderId int) (bool, error) {
	state, err := GetMarketplaceOrderState(orderId)
	if err != nil {
		return false, err
	}
	if !MarketplaceOrderUsable(state, common.GetTimestamp()) {
		return false, nil
	}
	if state.SubscriptionPlanId == 0 && state.ListingId > 0 {
		listing, err := model.GetMarketplaceListingById(state.ListingId)
		if err != nil {
			return false, err
		}
		if listing.Status != constant.MarketplaceListingStatusActive {
			return false, nil
		}
	}
	return true, nil
}

// marketplaceOrderLeaseSeq 为同一纳秒内的多次占用提供唯一成员标识。
var marketplaceOrderLeaseSeq atomic.Int64

// AdmitMarketplaceOrderRequest 在市场请求进入上游之前执行订单级准入控制。
//
// 额度与时间套餐都由卖家设置每分钟请求数与并发上限，因此两种模式都必须在这里
// 执行；只有两项都为 0 的订单才跳过。时间套餐没有总量上限，速率与并发是它唯一
// 的约束；额度套餐的余额由结算路径保证，但卖家承诺的速率与并发同样必须兑现。
//
// 返回的 lease 必须对每一次成功的准入恰好释放一次（包括最终失败的请求）；长连接
// 应周期性调用 lease.Renew()。返回的 error 非空时表示请求应在**不调用上游**的
// 情况下以 429 拒绝。
func AdmitMarketplaceOrderRequest(c *gin.Context, orderId int) (*OrderLease, *types.NewAPIError) {
	// 空操作租约：没有占用任何槽位，因此 Release 与 Renew 都必须是无害的。
	// 它代表「本次请求不受订单级限制约束」，而不是「槽位已释放」，所以 Renew
	// 返回 true 更贴近语义（调用方据此判断是否还需要续租）。
	noopLease := &OrderLease{inner: &marketplaceOrderLease{noop: true}}
	if orderId <= 0 {
		return noopLease, nil
	}
	if model.DB == nil {
		// 没有数据库就无法确认订单的限速快照；这类上下文不会走到真实 relay 路径，
		// 放行会掩盖配置错误，因此按未配置限流处理并记录。
		common.SysError(fmt.Sprintf(
			"marketplace order %d admission skipped: database is not available", orderId))
		return noopLease, nil
	}
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil || order == nil {
		// 订单读不到时不允许占用槽位：鉴权阶段已经校验过订单可用性，
		// 这里失败说明数据不一致，拒绝比放行安全。
		common.SysError(fmt.Sprintf("marketplace order %d could not be loaded for admission control: %v", orderId, err))
		return nil, marketplaceOrderDenied("市场订单不可用")
	}
	rateLimit := order.MaxRequestsPerMinute
	concurrency := order.MaxConcurrency
	if rateLimit <= 0 && concurrency <= 0 {
		return noopLease, nil
	}
	// 订单必须仍然可服务：过期或非 active 的订单不允许占用槽位。
	// 有效期本身是这类订单的边界，因此在这里一并校验。
	now := common.GetTimestamp()
	if order.Status != constant.MarketplaceOrderStatusActive ||
		(order.ExpiredTime > 0 && order.ExpiredTime <= now) {
		return nil, marketplaceOrderDenied("市场订单已过期或不可用")
	}

	// 时间套餐的速率与并发是全局约束（同一张订单可能被多个实例同时服务），
	// 因此只有能共享计数的地方才能正确执行它。Redis 不可用时：
	//
	//   - 单实例部署：进程内计数与全局计数等价，可以继续服务；
	//   - 多实例部署：各实例独立计数会成倍放宽买家的限制，等于把购买时固定的
	//     上限悄悄放大。计划明确要求这种情况拒绝新请求并返回可重试错误，而不是
	//     退化成「各自的实例都放行」。
	//
	// 额度/token 套餐不受影响：它们的边界是订单余额，由数据库原子扣减保证。
	if (rateLimit > 0 || concurrency > 0) && !marketplaceOrderLimitsEnforceable() {
		return nil, marketplaceOrderDenied("市场订单限流服务暂不可用，请稍后重试")
	}

	if rateLimit > 0 {
		allowed, err := marketplaceOrderAllowRate(order.Id, rateLimit)
		if err != nil {
			// 限流器不可用时不能放行：时间套餐没有 token 上限兜底，放行会
			// 让一张订单被无限使用。失败即拒绝并记录，避免故障扩散。
			common.SysError(fmt.Sprintf("marketplace order %d rate limit check failed: %v", order.Id, err))
			return nil, marketplaceOrderDenied("市场订单限流校验失败，请稍后重试")
		}
		if !allowed {
			return nil, marketplaceOrderDenied("市场订单请求频率超过限制")
		}
	}

	var lease *marketplaceOrderLease
	if concurrency > 0 {
		var err error
		lease, err = acquireMarketplaceOrderLease(order.Id, concurrency)
		if err != nil {
			common.SysError(fmt.Sprintf("marketplace order %d concurrency check failed: %v", order.Id, err))
			return nil, marketplaceOrderDenied("市场订单并发校验失败，请稍后重试")
		}
		if lease == nil {
			return nil, marketplaceOrderDenied("市场订单并发请求超过限制")
		}
	} else {
		lease = &marketplaceOrderLease{orderId: order.Id, noop: true}
	}
	if order.ExpiredTime > 0 {
		lease.deadlineTimer = time.AfterFunc(time.Until(time.Unix(order.ExpiredTime, 0)), lease.notifyLost)
	}
	lease.startValidityMonitor()

	return &OrderLease{inner: lease}, nil
}

// marketplaceOrderDenied 构造一个 429 且不重试的错误。
//
// 不重试是有意的：限流与并发拒绝在重试时只会再次被拒绝，而重试还会让同一张
// 订单在短时间内产生更多上游压力。
func marketplaceOrderDenied(message string) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("%s", message),
		types.ErrorCodeInvalidRequest,
		http.StatusTooManyRequests,
		types.ErrOptionWithSkipRetry(),
	)
}

// CheckMarketplaceOrderRate counts an additional Responses WebSocket create
// event. The connection's admission lease already holds its concurrency slot,
// so subsequent events must count rate without acquiring another slot.
func CheckMarketplaceOrderRate(c *gin.Context, orderId int) *types.NewAPIError {
	if orderId <= 0 {
		return nil
	}
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil || order == nil {
		return marketplaceOrderDenied("市场订单不可用")
	}
	usable, err := marketplaceOrderRequestUsable(orderId)
	if err != nil || !usable {
		return marketplaceOrderDenied("市场订单已过期或不可用")
	}
	if order.MaxRequestsPerMinute <= 0 {
		return nil
	}
	if !marketplaceOrderLimitsEnforceable() {
		return marketplaceOrderDenied("市场订单限流服务暂不可用，请稍后重试")
	}
	allowed, err := marketplaceOrderAllowRate(order.Id, order.MaxRequestsPerMinute)
	if err != nil {
		common.SysError(fmt.Sprintf("marketplace order %d rate limit check failed: %v", order.Id, err))
		return marketplaceOrderDenied("市场订单限流校验失败，请稍后重试")
	}
	if !allowed {
		return marketplaceOrderDenied("市场订单请求频率超过限制")
	}
	return nil
}

// marketplaceOrderLimitsEnforceable reports whether the per-order rate and
// concurrency limits can be enforced correctly right now.
//
// With Redis available every instance shares one counter, so the limits hold
// globally. Without Redis the counters are process-local, which is only
// equivalent when this process is the only one serving marketplace traffic; in a
// multi-instance deployment each process would grant the full allowance.
//
// The instance count comes from the heartbeat table every node writes, so the
// decision follows the deployment rather than a static configuration flag.
func marketplaceOrderLimitsEnforceable() bool {
	if marketplaceOrderRedis() != nil {
		return true
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		// Unable to establish how many instances are running: refuse rather than
		// assume the permissive case, because over-admission is silent.
		common.SysError(fmt.Sprintf("marketplace order limits: instance list unavailable: %v", err))
		return false
	}
	// Heartbeats older than the staleness window are pruned on write; count what
	// is currently reporting.
	active := 0
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		if common.GetTimestamp()-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds {
			active++
		}
	}
	return active <= 1
}

// marketplaceOrderAllowRate 在固定一分钟窗口内计数。
func marketplaceOrderAllowRate(orderId int, limit int) (bool, error) {
	key := marketplaceOrderLimitKey(orderId, "rate")
	if rdb := marketplaceOrderRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		allowed, err := rdb.Eval(ctx, marketplaceOrderRateScript,
			[]string{key}, limit, marketplaceOrderRateWindowSeconds*1000).Int()
		if err != nil {
			return false, err
		}
		return allowed == 1, nil
	}
	// 进程内回退同样使用一分钟窗口：限流器本身就以一分钟初始化，这里显式传入
	// 同一长度，避免两处窗口假设分叉。
	return marketplaceOrderRateLimiter.Request(key, limit, marketplaceOrderRateWindowSeconds), nil
}

// acquireMarketplaceOrderLease 占用一个带租约的并发槽位。
// 返回 (nil, nil) 表示已达到并发上限。
func acquireMarketplaceOrderLease(orderId int, limit int) (*marketplaceOrderLease, error) {
	// 成员标识只需要在并发槽位内唯一：纳秒时间戳加一个进程内计数器即可，
	// 不引入随机数以保持可复现。
	member := fmt.Sprintf("%d-%d", time.Now().UnixNano(), marketplaceOrderLeaseSeq.Add(1))
	lease := &marketplaceOrderLease{orderId: orderId, member: member, limit: limit}

	if rdb := marketplaceOrderRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		now := time.Now()
		admitted, err := rdb.Eval(ctx, marketplaceOrderLeaseScript,
			[]string{marketplaceOrderLimitKey(orderId, "conc")},
			limit, now.UnixMilli(), member, now.Add(OrderLeaseTTL).UnixMilli()).Int()
		if err != nil {
			return nil, err
		}
		if admitted != 1 {
			return nil, nil
		}
		lease.held = true
		lease.startRenewer()
		return lease, nil
	}

	if !marketplaceOrderAcquireLocalConcurrency(orderId, limit) {
		return nil, nil
	}
	lease.held = true
	return lease, nil
}

// Release 释放槽位。并发调用与重复调用都是安全的。
func (l *marketplaceOrderLease) Release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return
	}
	held := l.held
	l.held = false
	l.stopped = true
	if l.stopRenew != nil {
		close(l.stopRenew)
		l.stopRenew = nil
	}
	if l.stopValidity != nil {
		close(l.stopValidity)
		l.stopValidity = nil
	}
	deadlineTimer := l.deadlineTimer
	l.deadlineTimer = nil
	l.mu.Unlock()
	if deadlineTimer != nil {
		deadlineTimer.Stop()
	}
	if !held {
		return
	}

	if rdb := marketplaceOrderRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := rdb.ZRem(ctx, marketplaceOrderLimitKey(l.orderId, "conc"), l.member).Err(); err != nil {
			common.SysError(fmt.Sprintf("marketplace order %d concurrency release failed: %v", l.orderId, err))
		}
		return
	}
	marketplaceOrderReleaseLocalConcurrency(l.orderId)
}

// Renew 延长租约，供长流在传输过程中周期性调用。
//
// 请求已结束（Release 过）或槽位已不再持有时返回 false，调用方据此停止续租。
func (l *marketplaceOrderLease) Renew() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	if l.noop {
		l.mu.Unlock()
		return true
	}
	if !l.held || l.stopped || l.lost {
		l.mu.Unlock()
		return false
	}
	l.mu.Unlock()

	// 续租同时是「订单是否仍然有效」的检查点。
	//
	// 时间套餐的边界是有效期，准入只在请求开始时判定一次，因此一个已经建立的
	// 长流（流式响应、Responses WebSocket 会话）可以跨过订单到期时刻继续使用。
	// 让续租在到期后失败，就把截止点交给了既有的续租循环：流会在下一次续租时
	// 停止，而不是无限期地免费使用一张已经到期的订单。
	if usable, err := marketplaceOrderRequestUsable(l.orderId); err != nil {
		common.SysError(fmt.Sprintf("marketplace order %d validity check failed during lease renewal: %v", l.orderId, err))
		l.notifyLost()
		return false
	} else if !usable {
		common.SysLog(fmt.Sprintf(
			"marketplace order %d is no longer usable at lease renewal; the long-lived request is being cut off",
			l.orderId))
		l.notifyLost()
		return false
	}

	if rdb := marketplaceOrderRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		until := time.Now().Add(OrderLeaseTTL).UnixMilli()
		// 续租与「集合 TTL 延长」必须在同一个脚本里：ZADD XX 的返回值直接说明
		// 成员是否还在集合中，只看 error 会把「成员已丢失」当成续租成功。
		renewed, err := rdb.Eval(ctx, marketplaceOrderRenewScript,
			[]string{marketplaceOrderLimitKey(l.orderId, "conc")},
			l.member, until, OrderLeaseTTL.Milliseconds()+1000).Int()
		if err != nil {
			common.SysError(fmt.Sprintf("marketplace order %d lease renew failed: %v", l.orderId, err))
			l.notifyLost()
			return false
		}
		if renewed != 1 {
			// 槽位已被回收（进程暂停过久、Redis 侧清理或另一个实例接手）：
			// 订单的并发额度可能已授予他人，继续服务这条流会突破购买时的上限。
			common.SysError(fmt.Sprintf(
				"marketplace order %d lost its concurrency slot; the long-lived request is being cut off", l.orderId))
			l.notifyLost()
			return false
		}
		return true
	}
	// 进程内实现没有租约到期概念，槽位由 Release 释放。
	return true
}

// notifyLost 在租约确认丢失时调用一次取消回调，切断仍在进行的上游长流。
//
// 回调在锁外执行：它通常会取消一个 context，可能触发下游清理逻辑，持锁调用会
// 让续租循环与 Release 相互阻塞。
func (l *marketplaceOrderLease) notifyLost() {
	if l == nil {
		return
	}
	l.mu.Lock()
	var cancel func()
	if !l.lost {
		l.lost = true
		cancel = l.onLost
		l.onLost = nil
		l.cancellationDelivered = cancel != nil
		if l.stopRenew != nil {
			close(l.stopRenew)
			l.stopRenew = nil
		}
		if l.stopValidity != nil {
			close(l.stopValidity)
			l.stopValidity = nil
		}
	}
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ---------------------------------------------------------------------------
// 无 Redis 时的进程内回退
//
// 单实例部署下与 Redis 路径语义一致；多实例部署下每个实例各自计数，
// 这是既有的 marketplace 滥用控制所采用并记录过的降级行为。
// ---------------------------------------------------------------------------

var (
	// marketplaceOrderRateLimiter 复用项目共享的进程内限流器，与自定义渠道
	// 的 QPS 回退实现保持同一套窗口语义。
	marketplaceOrderRateLimiter common.InMemoryRateLimiter

	marketplaceOrderConcurrency = struct {
		sync.Mutex
		reservations map[int]int
	}{reservations: make(map[int]int)}
)

func init() {
	marketplaceOrderRateLimiter.Init(time.Minute)
}

func marketplaceOrderAcquireLocalConcurrency(orderId int, limit int) bool {
	marketplaceOrderConcurrency.Lock()
	defer marketplaceOrderConcurrency.Unlock()
	if marketplaceOrderConcurrency.reservations[orderId] >= limit {
		return false
	}
	marketplaceOrderConcurrency.reservations[orderId]++
	return true
}

func marketplaceOrderReleaseLocalConcurrency(orderId int) {
	marketplaceOrderConcurrency.Lock()
	defer marketplaceOrderConcurrency.Unlock()
	marketplaceOrderConcurrency.reservations[orderId]--
	if marketplaceOrderConcurrency.reservations[orderId] <= 0 {
		delete(marketplaceOrderConcurrency.reservations, orderId)
	}
}
