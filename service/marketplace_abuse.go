package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

// marketplaceAbuseKey builds the per seller-channel admission key. The owner id
// is part of the key so a channel id collision between instances cannot share a
// budget, and so the limit follows the seller rather than the channel row.
func marketplaceAbuseKey(channel *model.Channel) string {
	return fmt.Sprintf("marketplace:custom:%d:%d", channel.OwnerUserId, channel.Id)
}

// marketplaceAbuseRedis returns the shared Redis client when distributed
// admission is available. A nil result means the caller must use the
// process-local fallback.
func marketplaceAbuseRedis() *redis.Client {
	if !common.RedisEnabled || common.RDB == nil {
		return nil
	}
	return common.RDB
}

// marketplaceConcurrencyScript admits one in-flight request atomically. It
// increments the counter, applies the TTL that bounds leaked slots from crashed
// instances, and rejects when the counter exceeds the limit.
const marketplaceConcurrencyScript = `
local current = redis.call('INCR', KEYS[1])
if current == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
if current > tonumber(ARGV[1]) then
  redis.call('DECR', KEYS[1])
  return 0
end
return 1
`

// marketplaceDailyScript counts one request for the UTC day and reports whether
// the counter just crossed the alert threshold, so the warning is emitted once
// per seller-channel per day across all instances.
const marketplaceDailyScript = `
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
local threshold = tonumber(ARGV[1])
if count == threshold + 1 then
  return {count, 1}
end
return {count, 0}
`

// AdmitMarketplaceCustomRequest applies per seller-channel QPS and concurrency
// controls after a channel has been selected (C4). The returned release
// function is idempotent and must be called once for every accepted attempt,
// including attempts that fail before reaching the upstream.
//
// With Redis enabled the counters live in Redis so every gateway instance shares
// one budget; without Redis the same limits fall back to process-local state,
// which is the documented behaviour for single-instance deployments.
func AdmitMarketplaceCustomRequest(c *gin.Context, channel *model.Channel) (func(bool), *types.NewAPIError) {
	if channel == nil || channel.TrustLevel != constant.ChannelTrustLevelCustom {
		return func(bool) {}, nil
	}
	settings := marketplace_setting.GetMarketplaceSetting()
	key := marketplaceAbuseKey(channel)

	if settings.CustomChannelQPSLimit > 0 {
		allowed, err := marketplaceAllowQPS(c, key, settings.CustomChannelQPSLimit)
		if err != nil {
			// A limiter failure must not open an unbounded path, but it also must
			// not break the marketplace; fail closed with 429 and log loudly.
			common.SysError(fmt.Sprintf("marketplace custom qps check failed: %v", err))
			return nil, marketplaceAbuseError("自定义渠道请求频率校验失败")
		}
		if !allowed {
			return nil, marketplaceAbuseError("自定义渠道请求频率超过限制")
		}
	}

	released := false
	var once sync.Once
	if settings.CustomChannelConcurrencyLimit > 0 {
		admitted, err := marketplaceAcquireConcurrency(key, settings.CustomChannelConcurrencyLimit)
		if err != nil {
			common.SysError(fmt.Sprintf("marketplace custom concurrency check failed: %v", err))
			return nil, marketplaceAbuseError("自定义渠道并发校验失败")
		}
		if !admitted {
			return nil, marketplaceAbuseError("自定义渠道并发请求超过限制")
		}
		released = true
	}

	return func(success bool) {
		once.Do(func() {
			if released {
				if err := marketplaceReleaseConcurrency(key); err != nil {
					common.SysError(fmt.Sprintf("marketplace custom concurrency release failed: %v", err))
				}
			}
			marketplaceRecordDailyRequest(c, key, channel.Id, settings.CustomChannelDailyRequestAlert)
		})
	}, nil
}

func marketplaceAbuseError(message string) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		fmt.Errorf("%s", message),
		types.ErrorCodeInvalidRequest,
		http.StatusTooManyRequests,
		types.ErrOptionWithSkipRetry(),
	)
}

// marketplaceAllowQPS consumes one QPS token for the key.
func marketplaceAllowQPS(c *gin.Context, key string, limit int) (bool, error) {
	if rdb := marketplaceAbuseRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// Fixed one-second window: INCR is atomic, and the first increment owns
		// the expiry. This gives exactly `limit` admissions per wall-clock second
		// shared by every instance.
		count, err := rdb.Incr(ctx, key+":qps").Result()
		if err != nil {
			return false, err
		}
		if count == 1 {
			if err := rdb.Expire(ctx, key+":qps", time.Second).Err(); err != nil {
				return false, err
			}
		}
		return count <= int64(limit), nil
	}
	return marketplaceCustomRateLimiter.Request(key, limit, 1), nil
}

// marketplaceAcquireConcurrency reserves one in-flight slot for the key.
func marketplaceAcquireConcurrency(key string, limit int) (bool, error) {
	if rdb := marketplaceAbuseRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// The TTL bounds slots leaked by an instance that crashed mid-request;
		// a healthy instance releases its slot explicitly.
		result, err := rdb.Eval(ctx, marketplaceConcurrencyScript,
			[]string{key + ":conc"}, limit, (10 * time.Minute).Milliseconds()).Int()
		if err != nil {
			return false, err
		}
		return result == 1, nil
	}

	marketplaceCustomConcurrency.Lock()
	defer marketplaceCustomConcurrency.Unlock()
	if marketplaceCustomConcurrency.reservations[key] >= limit {
		return false, nil
	}
	marketplaceCustomConcurrency.reservations[key]++
	return true, nil
}

// marketplaceReleaseConcurrency frees one in-flight slot for the key.
func marketplaceReleaseConcurrency(key string) error {
	if rdb := marketplaceAbuseRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		count, err := rdb.Decr(ctx, key+":conc").Result()
		if err != nil {
			return err
		}
		if count <= 0 {
			return rdb.Del(ctx, key+":conc").Err()
		}
		return nil
	}

	marketplaceCustomConcurrency.Lock()
	defer marketplaceCustomConcurrency.Unlock()
	marketplaceCustomConcurrency.reservations[key]--
	if marketplaceCustomConcurrency.reservations[key] <= 0 {
		delete(marketplaceCustomConcurrency.reservations, key)
	}
	return nil
}

// marketplaceRecordDailyRequest counts one request for the current UTC day and
// emits a single warning when the configured threshold is crossed.
func marketplaceRecordDailyRequest(c *gin.Context, key string, channelId int, threshold int64) {
	if threshold <= 0 {
		return
	}
	if rdb := marketplaceAbuseRedis(); rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		now := time.Now().UTC()
		dayKey := key + ":daily:" + now.Format("2006-01-02")
		values, err := rdb.Eval(ctx, marketplaceDailyScript,
			[]string{dayKey}, threshold, (48 * time.Hour).Seconds()).Slice()
		if err != nil {
			common.SysError(fmt.Sprintf("marketplace custom daily counter failed: %v", err))
			return
		}
		if len(values) == 2 && redisFlag(values[1]) {
			logger.LogWarn(c, fmt.Sprintf(
				"marketplace custom channel daily request volume exceeded: channel_id=%d count=%d threshold=%d",
				channelId, redisInt(values[0]), threshold))
		}
		return
	}

	day := time.Now().UTC().Unix() / (24 * 60 * 60)
	marketplaceCustomDailyRequests.Lock()
	state := marketplaceCustomDailyRequests.states[key]
	if state.day != day {
		state = marketplaceDailyRequestState{day: day}
	}
	state.count++
	shouldAlert := state.count > threshold && !state.alerted
	if shouldAlert {
		state.alerted = true
	}
	marketplaceCustomDailyRequests.states[key] = state
	marketplaceCustomDailyRequests.Unlock()

	if shouldAlert {
		logger.LogWarn(c, fmt.Sprintf(
			"marketplace custom channel daily request volume exceeded: channel_id=%d count=%d threshold=%d",
			channelId, state.count, threshold))
	}
}

// redisInt coerces a Lua numeric reply into int64 across driver versions.
func redisInt(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case string:
		parsed, _ := strconv.ParseInt(typed, 10, 64)
		return parsed
	default:
		return 0
	}
}

// redisFlag reports whether a Lua reply is the numeric 1 flag.
func redisFlag(value any) bool {
	return redisInt(value) == 1
}

var (
	marketplaceCustomConcurrency = struct {
		sync.Mutex
		reservations map[string]int
	}{reservations: make(map[string]int)}

	marketplaceCustomDailyRequests = struct {
		sync.Mutex
		states map[string]marketplaceDailyRequestState
	}{states: make(map[string]marketplaceDailyRequestState)}

	marketplaceCustomRateLimiter common.InMemoryRateLimiter
)

type marketplaceDailyRequestState struct {
	day     int64
	count   int64
	alerted bool
}

func init() {
	marketplaceCustomRateLimiter.Init(time.Minute)
}

// SuspendMarketplaceUpstreamForOverrun 在「上游实际用量突破已验证请求上界、且订单
// 余量不足以补扣」时暂停该上游的新购买。
//
// 单笔 shortfall 只说明这一张订单收不回全部用量；但同样的请求上界被突破意味着预扣
// 模型对这个上游不再成立——继续放行新购买会让更多买家买到一张注定收不回成本的
// 订单。因此这里按探针失败的既有处置方式把挂单下架（paused），保留存量订单的
// 正常结算与退款通道，等待人工核查后再上架。
//
// 幂等：挂单已不在 active 时直接返回，重复调用不会覆盖封禁等其他终态。
func SuspendMarketplaceUpstreamForOverrun(orderId int, shortfall int) {
	if orderId <= 0 || shortfall <= 0 {
		return
	}
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil || order == nil {
		common.SysError(common.LogText(
			"marketplace order %d overran its reserved tokens by %d but could not be loaded for suspension: %v",
			orderId, shortfall, err))
		return
	}
	if order.SubscriptionPlanId > 0 {
		common.SysError(fmt.Sprintf("marketplace package upstream overrun: order %d plan %d channel %d shortfall %d", order.Id, order.SubscriptionPlanId, order.ChannelId, shortfall))
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			plan, err := model.LockSubscriptionPlan(tx, order.SubscriptionPlanId)
			if err != nil {
				return err
			}
			if plan.ServiceScope != model.SubscriptionServiceChannel || plan.OwnerUserId != order.SellerId || plan.ChannelId != order.ChannelId {
				return fmt.Errorf("package overrun service reference mismatch")
			}
			if plan.FulfillmentStatus == model.PlanFulfillmentBanned {
				return nil
			}
			return TransitionPackagePlanFulfillmentInTx(tx, plan, model.PlanFulfillmentSuspended, "overrun", common.GetTimestamp())
		})
		if err != nil {
			common.SysError(fmt.Sprintf("failed to suspend package plan %d after overrun: %v", order.SubscriptionPlanId, err))
			return
		}
		invalidatePackagePlanOrders(order.SubscriptionPlanId)
		return
	}
	listing, err := model.GetMarketplaceListingById(order.ListingId)
	if err != nil || listing == nil {
		common.SysError(common.LogText(
			"marketplace order %d overran its reserved tokens by %d but its listing %d could not be loaded: %v",
			orderId, shortfall, order.ListingId, err))
		return
	}
	// 审计先行：暂停可能因为并发状态变化而失败，但这次超界必须留下痕迹。
	common.SysError(common.LogText(
		"marketplace upstream overrun: order %d (listing %d, channel %d) served %d tokens beyond its reserved upper bound and the order balance could not cover it; suspending the listing from new purchases",
		orderId, listing.Id, listing.ChannelId, shortfall))
	if listing.Status != constant.MarketplaceListingStatusActive {
		return
	}
	channel, err := model.GetChannelById(listing.ChannelId, false)
	if err != nil || channel == nil {
		common.SysError(common.LogText(
			"marketplace listing %d could not be paused after an overrun: channel %d unavailable: %v",
			listing.Id, listing.ChannelId, err))
		return
	}
	if err := DeactivateMarketplaceListing(listing, channel, constant.MarketplaceListingStatusPaused); err != nil {
		common.SysError(common.LogText(
			"failed to pause marketplace listing %d after a token overrun: %v", listing.Id, err))
	}
}
