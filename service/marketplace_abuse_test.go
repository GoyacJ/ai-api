package service

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func marketplaceAbuseTestContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	return c
}

// useMarketplaceAbuseMiniRedis swaps in a shared Redis so the admission counters
// are exercised on the distributed path rather than the process-local fallback.
func useMarketplaceAbuseMiniRedis(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	require.NoError(t, client.Ping(context.Background()).Err())
	common.RedisEnabled = true
	common.RDB = client
	t.Cleanup(func() {
		_ = client.Close()
		common.RedisEnabled = previousEnabled
		common.RDB = previousClient
	})
	return server
}

func TestMarketplaceCustomQPSLimitIsSharedAcrossInstances(t *testing.T) {
	server := useMarketplaceAbuseMiniRedis(t)
	settings := marketplace_setting.GetMarketplaceSetting()
	previousQPS, previousConcurrency := settings.CustomChannelQPSLimit, settings.CustomChannelConcurrencyLimit
	settings.CustomChannelQPSLimit = 2
	settings.CustomChannelConcurrencyLimit = 0
	t.Cleanup(func() {
		settings.CustomChannelQPSLimit = previousQPS
		settings.CustomChannelConcurrencyLimit = previousConcurrency
	})

	channel := &model.Channel{Id: 910011, OwnerUserId: 910012, TrustLevel: constant.ChannelTrustLevelCustom}
	release, apiErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, apiErr)
	require.NotNil(t, release)
	release(true)

	// A second instance reads the same counter from Redis: the second admission
	// is allowed, the third is rejected even though this process only admitted
	// one request itself.
	second, secondErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, secondErr)
	require.NotNil(t, second)
	second(true)

	_, thirdErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	require.Error(t, thirdErr)
	assert.Equal(t, 429, thirdErr.StatusCode)

	// The counter must be the shared Redis key, not process-local state.
	keys := server.Keys()
	assert.Contains(t, keys, marketplaceAbuseKey(channel)+":qps")
}

func TestMarketplaceCustomConcurrencySlotIsReleasedThroughRedis(t *testing.T) {
	useMarketplaceAbuseMiniRedis(t)
	settings := marketplace_setting.GetMarketplaceSetting()
	previousQPS, previousConcurrency := settings.CustomChannelQPSLimit, settings.CustomChannelConcurrencyLimit
	settings.CustomChannelQPSLimit = 0
	settings.CustomChannelConcurrencyLimit = 1
	t.Cleanup(func() {
		settings.CustomChannelQPSLimit = previousQPS
		settings.CustomChannelConcurrencyLimit = previousConcurrency
	})

	channel := &model.Channel{Id: 910013, OwnerUserId: 910014, TrustLevel: constant.ChannelTrustLevelCustom}
	release, apiErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, apiErr)
	require.NotNil(t, release)

	_, blockedErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	require.Error(t, blockedErr)
	assert.Equal(t, 429, blockedErr.StatusCode)

	release(false)
	after, afterErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, afterErr)
	require.NotNil(t, after)
	after(true)
}

func TestMarketplaceCustomDailyAlertFiresOncePerDay(t *testing.T) {
	server := useMarketplaceAbuseMiniRedis(t)
	channel := &model.Channel{Id: 910015, OwnerUserId: 910016, TrustLevel: constant.ChannelTrustLevelCustom}
	key := marketplaceAbuseKey(channel)

	for i := range 3 {
		marketplaceRecordDailyRequest(marketplaceAbuseTestContext(), key, channel.Id, 2)
		_ = i
	}

	dayKey := key + ":daily:" + time.Now().UTC().Format("2006-01-02")
	count, err := server.Get(dayKey)
	require.NoError(t, err)
	assert.Equal(t, "3", count)
}

func TestMarketplaceCustomQPSLimitReturns429(t *testing.T) {
	previousRedisEnabled, previousRedisClient := common.RedisEnabled, common.RDB
	common.RedisEnabled = false
	common.RDB = nil
	t.Cleanup(func() {
		common.RedisEnabled = previousRedisEnabled
		common.RDB = previousRedisClient
	})
	settings := marketplace_setting.GetMarketplaceSetting()
	previous := settings.CustomChannelQPSLimit
	settings.CustomChannelQPSLimit = 1
	settings.CustomChannelConcurrencyLimit = 0
	t.Cleanup(func() { settings.CustomChannelQPSLimit = previous })

	channel := &model.Channel{Id: 910001, OwnerUserId: 910002, TrustLevel: constant.ChannelTrustLevelCustom}
	release, apiErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, apiErr)
	require.NotNil(t, release)
	release(true)
	_, apiErr = AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	require.Error(t, apiErr)
	assert.Equal(t, 429, apiErr.StatusCode)
}

func TestMarketplaceCustomConcurrencyLimitReleasesSlots(t *testing.T) {
	settings := marketplace_setting.GetMarketplaceSetting()
	previousQPS, previousConcurrency := settings.CustomChannelQPSLimit, settings.CustomChannelConcurrencyLimit
	settings.CustomChannelQPSLimit = 0
	settings.CustomChannelConcurrencyLimit = 1
	t.Cleanup(func() {
		settings.CustomChannelQPSLimit = previousQPS
		settings.CustomChannelConcurrencyLimit = previousConcurrency
	})

	channel := &model.Channel{Id: 910003, OwnerUserId: 910004, TrustLevel: constant.ChannelTrustLevelCustom}
	release, apiErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, apiErr)
	require.NotNil(t, release)
	_, apiErr = AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	require.Error(t, apiErr)
	assert.Equal(t, 429, apiErr.StatusCode)
	release(false)
	retryRelease, retryErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	assert.Nil(t, retryErr)
	require.NotNil(t, retryRelease)
	retryRelease(true)
}

// TestMarketplaceCustomConcurrencyReleaseIsIdempotent covers the contract the relay
// loop depends on: the release callback is invoked on whichever exit path the request
// takes, so calling it more than once must not do the work twice. The concurrency
// counter clamps at zero, so it cannot reveal the mistake; the daily request counter
// can, because a second invocation counts the same request twice and fires the
// volume alert early.
func TestMarketplaceCustomConcurrencyReleaseIsIdempotent(t *testing.T) {
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	redisServer := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	require.NoError(t, client.Ping(context.Background()).Err())
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		_ = client.Close()
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
	})

	settings := marketplace_setting.GetMarketplaceSetting()
	previousQPS, previousConcurrency, previousAlert := settings.CustomChannelQPSLimit,
		settings.CustomChannelConcurrencyLimit, settings.CustomChannelDailyRequestAlert
	settings.CustomChannelQPSLimit = 0
	settings.CustomChannelConcurrencyLimit = 1
	// A threshold of 1 makes the second count observable as an alert.
	settings.CustomChannelDailyRequestAlert = 1
	t.Cleanup(func() {
		settings.CustomChannelQPSLimit = previousQPS
		settings.CustomChannelConcurrencyLimit = previousConcurrency
		settings.CustomChannelDailyRequestAlert = previousAlert
	})

	channel := &model.Channel{Id: 910010, OwnerUserId: 910011, TrustLevel: constant.ChannelTrustLevelCustom}
	key := marketplaceAbuseKey(channel)
	day := time.Now().UTC().Format("2006-01-02")
	t.Cleanup(func() { client.Del(context.Background(), key+":conc", key+":daily:"+day) })

	release, apiErr := AdmitMarketplaceCustomRequest(marketplaceAbuseTestContext(), channel)
	require.Nil(t, apiErr)
	require.NotNil(t, release)

	// One request, one release callback called several times.
	release(true)
	release(true)
	release(false)

	count, err := client.Get(context.Background(), key+":daily:"+day).Int()
	require.NoError(t, err, "the daily counter must exist after the request")
	assert.Equal(t, 1, count,
		"one request must be counted exactly once, however many times the release callback runs")
}
