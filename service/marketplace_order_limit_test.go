package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedOrderLimitOrder creates an active order with the given limits.
func seedOrderLimitOrder(t *testing.T, id int, mode string, rateLimit int, concurrency int, expiredTime int64) *model.MarketplaceOrder {
	t.Helper()
	order := &model.MarketplaceOrder{
		Id: id, ListingId: 1, BuyerId: 2, SellerId: 3,
		// token_id carries a unique index, so each fixture order needs its own.
		TokenId:              id + 500000,
		Mode:                 mode,
		PackageSnapshot:      `{"id":"p1","mode":"time","duration_seconds":3600,"price":90}`,
		TotalQuota:           0,
		Status:               constant.MarketplaceOrderStatusActive,
		MaxRequestsPerMinute: rateLimit,
		MaxConcurrency:       concurrency,
		ExpiredTime:          expiredTime,
	}
	require.NoError(t, model.DB.Create(order).Error)
	return order
}

// orderLimitContext mirrors the context the auth middleware publishes for a
// marketplace time order: the mode is what lets admission control decide whether
// the per-order limits apply at all.
func orderLimitContext(mode string) *gin.Context {
	c, _ := gin.CreateTestContext(nil)
	common.SetContextKey(c, constant.ContextKeyMarketplaceMode, mode)
	return c
}

func setupOrderLimitTest(t *testing.T) {
	t.Helper()
	setupOwnedRoutingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceOrder{}, &model.SystemInstance{}))
	require.NoError(t, model.DB.Create(&model.MarketplaceListing{
		Id: 1, SellerId: 3, ChannelId: 1, Status: constant.MarketplaceListingStatusActive,
	}).Error)
	// The limiter refuses to run where per-process counters would be incorrect, so
	// the fixture declares this process as the only live instance. Redis is off in
	// tests, which is exactly the single-instance case the policy permits.
	require.NoError(t, model.DB.Create(&model.SystemInstance{
		NodeName: "test-node", LastSeenAt: common.GetTimestamp(), StartedAt: common.GetTimestamp(),
	}).Error)
}

// TestAdmitMarketplaceOrderRequestRateLimit covers the per-order request cap: the
// request that exceeds it must be refused before any upstream call, and the
// refusal must not be retried.
//
// The limit is expressed in requests per MINUTE, which is the unit the order
// stores, so the window under test is one minute. A one-second window would let
// this order through 60x the purchased allowance.
func TestAdmitMarketplaceOrderRequestRateLimit(t *testing.T) {
	setupOrderLimitTest(t)
	// Two admitted requests per minute, per order.
	order := seedOrderLimitOrder(t, 910001, constant.MarketplacePackageModeTime, 2, 0, common.GetTimestamp()+3600)
	_, _ = gin.CreateTestContext(nil)

	for attempt := range 2 {
		lease, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
		require.Nil(t, err, "attempt %d must be admitted", attempt)
		lease.Release()
	}

	_, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
	require.NotNil(t, err, "the third request in the same one-minute window must be refused")
	assert.Equal(t, http.StatusTooManyRequests, err.StatusCode)
}

// TestAdmitMarketplaceOrderRequestConcurrency covers the per-order concurrency
// cap: slots are held until released, and releasing makes them available again.
func TestAdmitMarketplaceOrderRequestConcurrency(t *testing.T) {
	setupOrderLimitTest(t)
	order := seedOrderLimitOrder(t, 910002, constant.MarketplacePackageModeTime, 0, 1, common.GetTimestamp()+3600)

	releaseFirst, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
	require.Nil(t, err, "the first request must be admitted")

	_, secondErr := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
	require.NotNil(t, secondErr, "a second concurrent request must be refused at the limit")
	assert.Equal(t, http.StatusTooManyRequests, secondErr.StatusCode)

	releaseFirst.Release()
	// Releasing is idempotent, so a double release must not hand out a free slot.
	releaseFirst.Release()
	releaseThird, thirdErr := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
	require.Nil(t, thirdErr, "the slot must be reusable after release")
	releaseThird.Release()
}

// TestAdmitMarketplaceOrderRequestAppliesToBothFundedModes covers the scope of
// the limiter. Sellers publish per-minute and concurrency limits on quota and
// time packages alike, so both modes must honour them; only an order with both
// limits at zero is unlimited.
func TestAdmitMarketplaceOrderRequestAppliesToBothFundedModes(t *testing.T) {
	setupOrderLimitTest(t)

	t.Run("a zero limit means unlimited", func(t *testing.T) {
		order := seedOrderLimitOrder(t, 910005, constant.MarketplacePackageModeTime, 0, 0, common.GetTimestamp()+3600)
		for attempt := range 5 {
			lease, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
			require.Nil(t, err, "attempt %d must be admitted", attempt)
			lease.Release()
		}
	})

	for _, tc := range []struct {
		name string
		id   int
		mode string
	}{
		{name: "quota mode honours the per-order rate limit", id: 910004, mode: constant.MarketplacePackageModeQuota},
		{name: "time mode honours the per-order rate limit", id: 910003, mode: constant.MarketplacePackageModeTime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := seedOrderLimitOrder(t, tc.id, tc.mode, 1, 0, common.GetTimestamp()+3600)
			lease, err := AdmitMarketplaceOrderRequest(orderLimitContext(tc.mode), order.Id)
			require.Nil(t, err)
			lease.Release()
			_, err = AdmitMarketplaceOrderRequest(orderLimitContext(tc.mode), order.Id)
			require.NotNil(t, err, "the second request in the minute must be refused")
			assert.Equal(t, http.StatusTooManyRequests, err.StatusCode)
		})
	}
}

// TestAdmitMarketplaceOrderRequestRefusesUnusableOrders covers the fail-closed
// rule: an expired or missing order must not receive a slot, because time orders
// have no token ceiling to fall back on.
func TestAdmitMarketplaceOrderRequestRefusesUnusableOrders(t *testing.T) {
	setupOrderLimitTest(t)

	t.Run("expired order", func(t *testing.T) {
		order := seedOrderLimitOrder(t, 910006, constant.MarketplacePackageModeTime, 100, 0, common.GetTimestamp()-1)
		_, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
		require.NotNil(t, err, "an expired order must be refused")
		assert.Equal(t, http.StatusTooManyRequests, err.StatusCode)
	})

	t.Run("unknown order", func(t *testing.T) {
		_, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), 999999)
		require.NotNil(t, err, "an unreadable order must be refused rather than admitted")
	})

	t.Run("no marketplace order is a no-op", func(t *testing.T) {
		lease, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), 0)
		require.Nil(t, err)
		lease.Release()
	})
}

// TestLeaseRenewalStopsAtTheOrderDeadline covers the plan's rule that an existing
// long-lived request must follow an explicit deadline policy for a time package.
// Admission is decided once, when the request starts, so a stream that outlives its
// order would otherwise keep using an expired package for free. Renewal is the natural
// checkpoint: it already runs periodically for exactly the requests that can be long,
// and its existing failure path terminates the session.
func TestLeaseRenewalStopsAtTheOrderDeadline(t *testing.T) {
	setupOrderLimitTest(t)
	now := common.GetTimestamp()

	// The admission deadline must cancel an active request at the actual order
	// boundary, without waiting for the next periodic validity check.
	deadlineOrder := seedOrderLimitOrder(t, 911000, constant.MarketplacePackageModeTime, 0, 1, now+2)
	deadlineLease, deadlineErr := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), deadlineOrder.Id)
	require.Nil(t, deadlineErr)
	require.NotNil(t, deadlineLease)
	cancelled := make(chan struct{}, 1)
	deadlineLease.SetCancellation(func() { cancelled <- struct{}{} })
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("an active request lease must be canceled at its order deadline")
	}
	deadlineLease.Release()

	// A time order that is still valid: renewal must keep working.
	live := seedOrderLimitOrder(t, 911001, constant.MarketplacePackageModeTime, 0, 1, now+3600)
	lease, err := acquireMarketplaceOrderLease(live.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, lease)
	assert.True(t, lease.Renew(), "a valid order must keep renewing")
	lease.Release()

	// The same order once its deadline has passed: renewal must fail so the
	// long-lived request is cut off rather than served past the deadline.
	expired := seedOrderLimitOrder(t, 911002, constant.MarketplacePackageModeTime, 0, 1, now-1)
	expiredLease, err := acquireMarketplaceOrderLease(expired.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, expiredLease)
	assert.False(t, expiredLease.Renew(),
		"renewal must fail once the order's validity period has ended")
	expiredLease.Release()

	// A closed order must not renew either, whatever its deadline says.
	closed := seedOrderLimitOrder(t, 911003, constant.MarketplacePackageModeTime, 0, 1, now+3600)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", closed.Id).
		Update("status", constant.MarketplaceOrderStatusExpired).Error)
	closedLease, err := acquireMarketplaceOrderLease(closed.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, closedLease)
	assert.False(t, closedLease.Renew(), "a non-active order must not renew")
	closedLease.Release()
}

// TestMarketplaceOrderLeaseRenewStopsAfterRelease covers the long-stream lease
// contract: a stream renews its slot while it runs, and once the request is over
// a late renewal must not put the slot back.
func TestMarketplaceOrderLeaseRenewStopsAfterRelease(t *testing.T) {
	setupOrderLimitTest(t)
	order := seedOrderLimitOrder(t, 910007, constant.MarketplacePackageModeTime, 0, 1, common.GetTimestamp()+3600)

	lease, err := acquireMarketplaceOrderLease(order.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, lease)
	assert.True(t, lease.Renew(), "a held lease must be renewable")

	lease.Release()
	assert.False(t, lease.Renew(), "a released lease must not be renewable")

	// The slot is free again, so the released lease cannot be double-counted.
	second, err := acquireMarketplaceOrderLease(order.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, second, "the slot must be available after release")
	second.Release()
}

// TestMarketplaceOrderLeaseRespectsLimit covers the cap directly on the lease
// helper, including that a nil lease renew is safe to call.
func TestMarketplaceOrderLeaseRespectsLimit(t *testing.T) {
	setupOrderLimitTest(t)
	order := seedOrderLimitOrder(t, 910008, constant.MarketplacePackageModeTime, 0, 2, common.GetTimestamp()+3600)

	first, err := acquireMarketplaceOrderLease(order.Id, 2)
	require.NoError(t, err)
	second, err := acquireMarketplaceOrderLease(order.Id, 2)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.NotNil(t, second)

	third, err := acquireMarketplaceOrderLease(order.Id, 2)
	require.NoError(t, err)
	assert.Nil(t, third, "the third slot must not be granted at a limit of two")

	first.Release()
	second.Release()

	var nilLease *marketplaceOrderLease
	assert.False(t, nilLease.Renew(), "renewing a nil lease must be safe")
	nilLease.Release() // must not panic
}

// TestMarketplaceOrderLimitsEnforceable covers the Redis-outage policy: the
// per-order limits must only be applied where they can actually hold. A
// single-instance deployment is equivalent to the shared counter; a
// multi-instance deployment is not, and must refuse rather than silently grant
// each instance the full allowance.
func TestMarketplaceOrderLimitsEnforceable(t *testing.T) {
	setupOrderLimitTest(t)
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedis })

	// Start from exactly one reporting instance: the process-local counters are
	// then the whole picture.
	require.NoError(t, model.DB.Where("1 = 1").Delete(&model.SystemInstance{}).Error)
	require.NoError(t, model.DB.Create(&model.SystemInstance{
		NodeName: "node-a", LastSeenAt: common.GetTimestamp(),
	}).Error)
	assert.True(t, marketplaceOrderLimitsEnforceable(),
		"a single instance may enforce the limits with process-local counters")

	// A second live instance makes per-process counters incorrect.
	require.NoError(t, model.DB.Create(&model.SystemInstance{
		NodeName: "node-b", LastSeenAt: common.GetTimestamp(),
	}).Error)
	assert.False(t, marketplaceOrderLimitsEnforceable(),
		"multiple instances must not degrade to per-instance allowances")

	// A stale heartbeat is not a live instance and must not force a refusal.
	require.NoError(t, model.DB.Model(&model.SystemInstance{}).Where("node_name = ?", "node-b").
		Update("last_seen_at", common.GetTimestamp()-model.SystemInstanceStaleAfterSeconds-60).Error)
	assert.True(t, marketplaceOrderLimitsEnforceable(),
		"a stale heartbeat must not be counted as a live instance")
}

// TestOrderLeaseRenewIsSafeAfterRelease covers the ordering that a self-renewing
// lease depends on: renewal must never resurrect a released slot, and a stop
// channel must not be closed twice.
func TestOrderLeaseRenewIsSafeAfterRelease(t *testing.T) {
	setupOrderLimitTest(t)
	order := seedOrderLimitOrder(t, 910020, constant.MarketplacePackageModeTime, 0, 1, common.GetTimestamp()+3600)

	lease, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
	require.Nil(t, err)
	require.NotNil(t, lease)

	// A held lease is renewable.
	assert.True(t, lease.Renew())

	lease.Release()
	assert.False(t, lease.Renew(), "a released lease must not be renewable")
	// Releasing twice must be safe, matching the contract every call site relies on
	// (defer plus an explicit release on an early return).
	lease.Release()

	// The slot is genuinely free, so the released lease was not resurrected.
	second, err := AdmitMarketplaceOrderRequest(orderLimitContext(constant.MarketplacePackageModeTime), order.Id)
	require.Nil(t, err)
	require.NotNil(t, second, "the slot must be reusable after release")
	second.Release()

	// A nil handle must be safe for both operations.
	var nilLease *OrderLease
	nilLease.Release()
	assert.False(t, nilLease.Renew())
}

// TestAdmitMarketplaceOrderRequestSkipsNonTimeModesWithoutDatabase covers the
// mode short-circuit: a tokens or quota order must not require the per-order
// limiter at all, so admission control must return a usable no-op lease without
// touching the database. That keeps the text path free of an extra query per
// request and keeps the limiter safe in contexts where the order table is not
// reachable.
func TestAdmitMarketplaceOrderRequestSkipsNonTimeModesWithoutDatabase(t *testing.T) {
	previousDB := model.DB
	model.DB = nil
	t.Cleanup(func() { model.DB = previousDB })

	for _, mode := range []string{
		constant.MarketplacePackageModeTokens,
		constant.MarketplacePackageModeQuota,
		"",
	} {
		lease, err := AdmitMarketplaceOrderRequest(orderLimitContext(mode), 4242)
		require.Nil(t, err, "mode %q must not need the limiter", mode)
		require.NotNil(t, lease)
		lease.Release() // must be safe on the no-op lease
		assert.True(t, lease.Renew(), "a no-op lease stays renewable")
	}
}

// TestMarketplaceOrderLimitRedisPaths exercises the Redis-backed limiter scripts
// against a REAL Redis server, not the process-local fallback. Lua is only truly
// validated by an engine that runs it.
func TestMarketplaceOrderLimitRedisPaths(t *testing.T) {
	setupOrderLimitTest(t)
	order := seedOrderLimitOrder(t, 990001, constant.MarketplacePackageModeTime, 0, 2, common.GetTimestamp()+3600)
	// Initialize the shared order-state cache without a short-lived test client;
	// lease admission below still uses the real Redis server.
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = false, nil
	_, err := GetMarketplaceOrderState(order.Id)
	common.RedisEnabled, common.RDB = previousEnabled, previousClient
	require.NoError(t, err)
	addr := "127.0.0.1:56379"
	client := redis.NewClient(&redis.Options{Addr: addr})
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Skipf("real Redis not available at %s: %v", addr, err)
	}
	otherInstanceClient := redis.NewClient(&redis.Options{Addr: addr})
	require.NoError(t, otherInstanceClient.Ping(context.Background()).Err())
	previousEnabled, previousClient = common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		_ = client.Close()
		_ = otherInstanceClient.Close()
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
	})

	// Two independent Redis clients model two gateway instances sharing the same
	// order. The second instance sees the first one's slot, and their combined
	// admissions must still respect the purchased limit.
	orderId := 990001
	first, err := acquireMarketplaceOrderLease(orderId, 2)
	require.NoError(t, err)
	require.NotNil(t, first, "the first lease must be granted")
	common.RDB = otherInstanceClient
	second, err := acquireMarketplaceOrderLease(orderId, 2)
	require.NoError(t, err)
	require.NotNil(t, second, "the second lease must be granted")
	third, err := acquireMarketplaceOrderLease(orderId, 2)
	require.NoError(t, err)
	assert.Nil(t, third, "the limit must be enforced by the Lua script")

	assert.True(t, first.Renew(), "a held lease must renew against Redis")
	first.Release()
	second.Release()

	// Releasing must free the slot for reuse.
	again, err := acquireMarketplaceOrderLease(orderId, 2)
	require.NoError(t, err)
	require.NotNil(t, again, "a released slot must be reusable")
	again.Release()

	// The fixed-window rate script must count across the same two clients within
	// one second.
	common.RDB = client
	allowed, err := marketplaceOrderAllowRate(orderId, 1)
	require.NoError(t, err)
	assert.True(t, allowed, "the first request in the window must pass")
	common.RDB = otherInstanceClient
	allowed, err = marketplaceOrderAllowRate(orderId, 1)
	require.NoError(t, err)
	assert.False(t, allowed, "the second request in the same window must be refused")

	// Clean up this order's keys so a rerun starts fresh.
	common.RDB = client
	client.Del(context.Background(), marketplaceOrderLimitKey(orderId, "conc"), marketplaceOrderLimitKey(orderId, "rate"))
}

// TestCrashedInstanceLeaseIsReclaimed covers the G3 requirement that a lease held
// by a crashed instance must be recovered with a determinate outcome. A slot whose
// holder dies never calls Release, so the only thing that can free it is the lease
// expiry: the acquire script prunes expired members before counting, and a crashed
// holder's member stops being renewed. Without that, one crash would consume an
// order's concurrency permanently and every later request would be refused.
func TestCrashedInstanceLeaseIsReclaimed(t *testing.T) {
	setupOrderLimitTest(t)
	order := seedOrderLimitOrder(t, 995501, constant.MarketplacePackageModeTime, 0, 1, common.GetTimestamp()+3600)
	// Warm the process-local status cache before enabling this test's Redis
	// client. Other tests may have initialized the shared cache with a client
	// that they later close; this keeps this fixture independent of that handle.
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled = false
	_, err := GetMarketplaceOrderState(order.Id)
	common.RedisEnabled, common.RDB = previousEnabled, previousClient
	require.NoError(t, err)
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:56379"})
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Skipf("real Redis not available: %v", err)
	}
	previousEnabled, previousClient = common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		_ = client.Close()
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
	})

	const orderId = 995501
	ctx := context.Background()
	key := marketplaceOrderLimitKey(orderId, "conc")
	client.Del(ctx, key)
	t.Cleanup(func() { client.Del(ctx, key) })

	// A crashed holder: the slot exists in the sorted set but nobody will renew it.
	// Its score is its expiry, already in the past.
	expired := time.Now().Add(-time.Minute).UnixMilli()
	require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(expired), Member: "crashed-instance"}).Err())

	// The prune runs inside the acquire script, so the very next request must be
	// admitted rather than refused: a crash recovers on the next use.
	lease, err := acquireMarketplaceOrderLease(orderId, 1)
	require.NoError(t, err, "acquiring after a crash must not error")
	require.NotNil(t, lease, "an expired lease must be reclaimed, not block the order forever")
	assert.True(t, lease.Renew(), "the recovered lease must be renewable")
	lease.Release()

	// A live holder must still be protected: a non-expired member is not pruned.
	live := time.Now().Add(OrderLeaseTTL).UnixMilli()
	require.NoError(t, client.ZAdd(ctx, key, &redis.Z{Score: float64(live), Member: "live-instance"}).Err())
	blocked, err := acquireMarketplaceOrderLease(orderId, 1)
	require.NoError(t, err)
	assert.Nil(t, blocked, "a live lease must keep its slot")

	// Draining the key restores the order for later runs.
	client.Del(ctx, key)
}

// TestLeaseRenewalKeepsTheSlotAndDetectsLoss is the D8 guard, run against a real
// Redis protocol engine (miniredis) so the Lua is actually executed.
//
// Two independent defects are covered:
//
//  1. Renewal must refresh the set TTL. Setting it only at acquire time lets a
//     long stream outlive the key, after which the slot vanishes mid-session.
//  2. Renewal must notice that its member is gone. `ZADD XX` reports that through
//     its return value; treating "no error" as success silently keeps serving a
//     request whose slot was reclaimed, breaking the purchased concurrency cap.
func TestLeaseRenewalKeepsTheSlotAndDetectsLoss(t *testing.T) {
	setupOrderLimitTest(t)
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	require.NoError(t, client.Ping(context.Background()).Err())
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
		_ = client.Close()
	})

	order := seedOrderLimitOrder(t, 910030, constant.MarketplacePackageModeTime, 0, 1, common.GetTimestamp()+3600)
	lease, err := acquireMarketplaceOrderLease(order.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, lease)
	t.Cleanup(lease.Release)

	key := marketplaceOrderLimitKey(order.Id, "conc")
	initialTTL := redisServer.TTL(key)
	require.Positive(t, initialTTL, "acquiring a slot must set a TTL on the set")

	// Advancing time past the TTL makes the key expire: the slot is now stale.
	redisServer.FastForward(OrderLeaseTTL + time.Second)
	require.True(t, redisServer.Exists(key) == false || redisServer.TTL(key) <= 0,
		"the slot must expire without renewal, which is what reclaims a crashed instance")

	// Renewal after the loss must report failure instead of pretending the slot
	// is still ours. It must not silently recreate the member either.
	assert.False(t, lease.Renew(), "a lost slot must not renew")

	// A live slot that is renewed before expiry keeps both its member and its TTL.
	fresh, err := acquireMarketplaceOrderLease(order.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, fresh)
	t.Cleanup(fresh.Release)
	assert.True(t, fresh.Renew(), "a held slot must renew")
	members, zErr := client.ZRange(context.Background(), key, 0, -1).Result()
	require.NoError(t, zErr)
	assert.Equal(t, []string{fresh.member}, members, "renewal must keep exactly the held member")
	assert.Positive(t, redisServer.TTL(key), "renewal must refresh the set TTL")

	// Losing the concurrency slot must trigger the registered cancellation so the
	// long-lived upstream stream is actually cut off.
	cancelled := make(chan struct{})
	fresh.onLost = func() { close(cancelled) }
	require.NoError(t, client.ZRem(context.Background(), key, fresh.member).Err())
	assert.False(t, fresh.Renew(), "renewal must fail once the member is gone")
	select {
	case <-cancelled:
	default:
		t.Fatal("losing the slot must cancel the long-lived request")
	}
}

func TestLeaseRenewalRedisErrorCancelsInFlightRequest(t *testing.T) {
	setupOrderLimitTest(t)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
		_ = client.Close()
	})
	order := seedOrderLimitOrder(t, 987602, constant.MarketplacePackageModeTime, 0, 1, common.GetTimestamp()+3600)
	lease, err := acquireMarketplaceOrderLease(order.Id, 1)
	require.NoError(t, err)
	require.NotNil(t, lease)
	t.Cleanup(lease.Release)
	requestContext, cancelRequest := context.WithCancel(context.Background())
	t.Cleanup(cancelRequest)
	(&OrderLease{inner: lease}).SetCancellation(cancelRequest)
	require.NoError(t, client.Close())
	assert.False(t, lease.Renew())
	assert.ErrorIs(t, requestContext.Err(), context.Canceled,
		"renewal failure must cancel the request context before its slot expires")
}

func TestOrderLeaseCancellationRegisteredAfterLossRunsOnce(t *testing.T) {
	lease := &marketplaceOrderLease{}
	lease.notifyLost()
	cancelled := 0
	wrapped := &OrderLease{inner: lease}
	wrapped.SetCancellation(func() { cancelled++ })
	wrapped.SetCancellation(func() { cancelled++ })
	assert.Equal(t, 1, cancelled,
		"a cancellation callback registered after the loss must run immediately, and only once")
}
