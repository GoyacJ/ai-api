package controller

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// These tests drive the real relay entry (TokenAuth -> channel selection ->
// upstream call -> settlement) for a marketplace order. The upstream is reached
// through the shared public fixture address redirected to a local stub, so the
// owned-channel protection is exercised rather than bypassed: the request really
// goes through the SSRF-checked transport, which is what allows a loopback stub
// to stand in for a provider without weakening the guard.

// marketplaceUsageStub serves an OpenAI-compatible completion reporting a fixed
// usage block, and counts how many requests actually reached it.
func marketplaceUsageStub(t *testing.T, promptTokens int, completionTokens int) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-e2e","object":"chat.completion","model":"gpt-4o",`+
			`"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`,
			promptTokens, completionTokens, promptTokens+completionTokens)
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

// seedMarketplaceRelayFixture wires a seller-owned channel whose base_url is the
// public fixture address, an active listing, an active order for the buyer, and
// the order's dedicated token.
func seedMarketplaceRelayFixture(t *testing.T, mode string, listingPackages string, packageSnapshot string, buyerQuota int, baseURL string) (*model.MarketplaceOrder, *model.Token) {
	t.Helper()
	// These are process-wide ratio tables. Save and restore them, or a later test
	// in the package would price or group models with this fixture's values.
	previousRatios := ratio_setting.ModelRatio2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))

	seller := &model.User{
		Username: "relay-seller", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "RELAYSELLER",
	}
	require.NoError(t, model.DB.Create(seller).Error)
	buyer := &model.User{
		Username: "relay-buyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "RELAYBUYER",
		Quota: buyerQuota,
	}
	require.NoError(t, model.DB.Create(buyer).Error)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-relay-stub", Name: "relay-owned",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
		OwnerUserId: seller.Id, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	if baseURL != "" {
		channel.BaseURL = &baseURL
	}
	require.NoError(t, model.DB.Create(channel).Error)

	listing := &model.MarketplaceListing{
		SellerId: seller.Id, ChannelId: channel.Id, Title: "relay listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":2.0,"output_price":8.0}]`,
		Packages:     listingPackages,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)

	// The listing grants the channel its marketplace route.
	channel.MarketplaceListingId = listing.Id
	require.NoError(t, channel.UpdateAbilities(model.DB))

	// Mirror the purchase path: a marketplace key is always limited to the models
	// captured in the listing snapshot. Leaving this out would make every relay test
	// run with a weaker key than production issues.
	boughtModels, err := model.ParseListingModels(listing.Models)
	require.NoError(t, err)
	boughtNames := make([]string, 0, len(boughtModels))
	for _, item := range boughtModels {
		boughtNames = append(boughtNames, item.Model)
	}
	token := &model.Token{
		UserId: buyer.Id, Key: "relaymarketkey", Status: common.TokenStatusEnabled,
		Name: "relay market", ExpiredTime: -1, UnlimitedQuota: true,
		ModelLimitsEnabled: true,
		ModelLimits:        strings.Join(boughtNames, ","),
		Group:              constant.MarketplaceGroup(listing.Id),
	}
	order := &model.MarketplaceOrder{
		ListingId: listing.Id, BuyerId: buyer.Id, SellerId: seller.Id,
		Mode: mode,
		// The snapshot is the single purchased package, exactly as the purchase
		// path stores it.
		PackageSnapshot: packageSnapshot,
		ModelsSnapshot:  listing.Models,
		PaidQuota:       1000, FeeRate: 0, SellerPending: 1000,
		Status: constant.MarketplaceOrderStatusActive,
	}
	switch mode {
	case "", constant.MarketplacePackageModeQuota:
		// A quota order is funded by its amount balance.
		order.TotalQuota = 100000
		order.RemainQuota = 100000
	case constant.MarketplacePackageModeTokens:
		// A tokens order is funded by its token balance, with the amount fields
		// deliberately left at zero so a stray quota fallback would be visible.
		order.TotalTokens = 100000
		order.RemainingTokens = 100000
	case constant.MarketplacePackageModeTime:
		// A time order has no metered balance: its validity period is the bound.
		order.ExpiredTime = common.GetTimestamp() + 3600
	}
	require.NoError(t, model.DB.Create(order).Error)
	token.MarketplaceOrderId = order.Id
	require.NoError(t, model.DB.Create(token).Error)
	order.TokenId = token.Id
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("token_id", token.Id).Error)
	// Order IDs restart from one in each throwaway database. Evict a same-ID entry
	// left by a prior fixture before the auth middleware reads the seeded order.
	service.InvalidateMarketplaceOrder(order.Id)
	return order, token
}

// runMarketplaceRelay drives TokenAuth and the real relay handler for one request
// and returns the recorded response body plus whether the handler ran.
func runMarketplaceRelay(t *testing.T, tokenKey string, body string) *httptest.ResponseRecorder {
	return runMarketplaceRelayWithContext(t, context.Background(), tokenKey, body)
}

func runMarketplaceRelayWithContext(t *testing.T, requestContext context.Context, tokenKey string, body string) *httptest.ResponseRecorder {
	t.Helper()
	// Use the production middleware chain verbatim: TokenAuth authenticates the
	// dedicated key, Distribute selects and binds the channel (it publishes the
	// resolved model name and group the pricing step reads), and Relay runs the
	// billing pipeline and the upstream call. Reproducing the real chain is what
	// makes this an end-to-end assertion rather than a unit test of the handler.
	engine := gin.New()
	engine.POST("/v1/chat/completions",
		middleware.TokenAuth(),
		middleware.Distribute(),
		func(c *gin.Context) {
			Relay(c, types.RelayFormatOpenAI)
		},
	)
	recorder := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(requestContext, http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tokenKey)
	engine.ServeHTTP(recorder, req)
	return recorder
}

func TestMarketplaceTimeOrderCancellationReachesUpstream(t *testing.T) {
	for _, testCase := range []struct {
		name           string
		cancelByClient bool
	}{
		{name: "order deadline"},
		{name: "client disconnect", cancelByClient: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			setupMarketplaceRelayTest(t)
			var hits atomic.Int64
			upstreamStarted := make(chan struct{}, 1)
			upstreamCancelled := make(chan struct{}, 1)
			stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				select {
				case upstreamStarted <- struct{}{}:
				default:
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				flusher := w.(http.Flusher)
				flusher.Flush()
				ticker := time.NewTicker(50 * time.Millisecond)
				defer ticker.Stop()
				for {
					if _, err := w.Write([]byte(" ")); err != nil {
						select {
						case upstreamCancelled <- struct{}{}:
						default:
						}
						return
					}
					flusher.Flush()
					select {
					case <-r.Context().Done():
						select {
						case upstreamCancelled <- struct{}{}:
						default:
						}
						return
					case <-ticker.C:
					}
				}
			}))
			t.Cleanup(stub.Close)

			order, token := seedMarketplaceRelayFixture(t,
				constant.MarketplacePackageModeTime,
				`[{"id":"deadline","mode":"time","duration_seconds":3600,"price":1000,"max_concurrency":1}]`,
				`{"id":"deadline","mode":"time","duration_seconds":3600,"price":1000,"max_concurrency":1}`,
				1000, ownedMarketplaceStubURL(t, stub))
			updates := map[string]any{"max_concurrency": 1}
			if !testCase.cancelByClient {
				// The real admission timer must terminate the in-flight relay at the
				// order's deadline while the upstream is waiting for cancellation.
				updates["expired_time"] = common.GetTimestamp() + 5
			}
			require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
				Updates(updates).Error)
			service.InvalidateMarketplaceOrder(order.Id)

			requestContext, cancelRequest := context.WithCancel(context.Background())
			t.Cleanup(cancelRequest)
			result := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				result <- runMarketplaceRelayWithContext(t, requestContext, token.Key,
					`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
			}()

			select {
			case <-upstreamStarted:
			case <-time.After(5 * time.Second):
				t.Fatal("the admitted request never reached the upstream")
			}
			if testCase.cancelByClient {
				cancelRequest()
			} else {
				blocked := runMarketplaceRelay(t, token.Key,
					`{"model":"gpt-4o","messages":[{"role":"user","content":"second request"}]}`)
				assert.Equal(t, http.StatusTooManyRequests, blocked.Code,
					"the live time-order relay must hold its only concurrency slot")
				assert.Equal(t, int64(1), hits.Load(),
					"the refused concurrent request must not reach the upstream")
			}

			select {
			case <-upstreamCancelled:
			case <-time.After(10 * time.Second):
				select {
				case recorder := <-result:
					t.Fatalf("relay returned HTTP %d while the upstream connection remained open", recorder.Code)
				default:
					t.Fatal("the upstream request continued after its cancellation trigger")
				}
			}
			select {
			case recorder := <-result:
				assert.NotEqual(t, http.StatusOK, recorder.Code,
					"a canceled upstream call must not produce a successful relay response")
			case <-time.After(5 * time.Second):
				t.Fatal("relay handler did not finish after its upstream call was canceled")
			}
			assert.Equal(t, int64(1), hits.Load(), "the controlled upstream must receive exactly one request")
		})
	}
}

// TestMarketplaceOrderRelayReachesUpstreamAndSettles is the A4/A5 core: a buyer's
// dedicated key really relays through the gateway to the upstream, and the order's
// usage and the seller's revenue move by the amount the upstream reported.
func TestMarketplaceOrderRelayReachesUpstreamAndSettles(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 1000, 500)
	// Point the owned-channel transport at the stub via the public fixture address,
	// so the SSRF-checked dialer is still the one in use.
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeQuota,
		`[{"id":"q1","mode":"quota","quota":100000,"duration_seconds":3600,"price":1000}]`,
		`{"id":"q1","mode":"quota","quota":100000,"duration_seconds":3600,"price":1000}`,
		1000, ownedMarketplaceStubURL(t, stub))

	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)

	assert.Equal(t, http.StatusOK, recorder.Code, "body=%s", recorder.Body.String())
	assert.Equal(t, int64(1), hits.Load(), "the upstream must actually receive the request")

	// The order consumed its own balance, and the seller's revenue was released
	// proportionally to that usage.
	var settled model.MarketplaceOrder
	require.NoError(t, model.DB.First(&settled, order.Id).Error)
	assert.Greater(t, settled.UsedQuota, int64(0), "the order must be charged for the usage")
	assert.Equal(t, order.TotalQuota, settled.RemainQuota+settled.UsedQuota,
		"the order balance must be conserved")
	assert.Greater(t, settled.SellerPending, int64(0))
	assert.Less(t, settled.SellerPending, int64(1000),
		"part of the pending revenue must have been released")
}

// TestLegacyOrderStillRelaysAfterMigration covers the plan's requirement that a
// migration preserve the usability of orders created by the previous implementation.
// Such an order has no `mode` column value and a package snapshot with no `mode`
// field; it must keep working under the legacy quota rules rather than being read as
// a zero-token package and refused — which is exactly what happens if an empty mode
// is misinterpreted instead of defaulting to quota.
func TestLegacyOrderStillRelaysAfterMigration(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 1000, 500)

	// An empty mode and a mode-less snapshot is precisely the legacy shape.
	order, token := seedMarketplaceRelayFixture(t, "",
		`[{"id":"q1","quota":100000,"duration_seconds":3600,"price":1000}]`,
		`{"id":"q1","quota":100000,"duration_seconds":3600,"price":1000}`,
		1000, ownedMarketplaceStubURL(t, stub))

	require.Empty(t, order.Mode, "the seeded order must have no mode, as the old schema stored it")
	require.Equal(t, constant.MarketplacePackageModeQuota, model.MarketplaceOrderMode(order),
		"an empty mode must resolve to the legacy quota mode, not to tokens")

	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	assert.Equal(t, http.StatusOK, recorder.Code,
		"a legacy order must still serve after the migration: %s", recorder.Body.String())
	assert.Equal(t, int64(1), hits.Load(), "the upstream must actually receive the request")

	var settled model.MarketplaceOrder
	require.NoError(t, model.DB.First(&settled, order.Id).Error)
	assert.Greater(t, settled.UsedQuota, int64(0),
		"a legacy order must be charged through the quota path")
	assert.Zero(t, settled.UsedTokens,
		"a legacy order must not be metered in tokens")
	assert.Equal(t, order.TotalQuota, settled.RemainQuota+settled.UsedQuota,
		"the legacy balance identity must hold after settlement")
}

// TestMarketplaceTokensOrderAccruesTokensEndToEnd is the A5 case for a token
// package: the order's token counters move by exactly the normalized usage the
// upstream reported, and the conservation identity holds.
func TestMarketplaceTokensOrderAccruesTokensEndToEnd(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 1000, 500)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTokens,
		`[{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}]`,
		`{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}`,
		1000, ownedMarketplaceStubURL(t, stub))
	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	assert.Equal(t, http.StatusOK, recorder.Code, "body=%s", recorder.Body.String())
	assert.Equal(t, int64(1), hits.Load(), "the upstream must actually receive the request")

	var settled model.MarketplaceOrder
	require.NoError(t, model.DB.First(&settled, order.Id).Error)
	assert.EqualValues(t, 1500, settled.UsedTokens,
		"the order must consume exactly the normalized input+output tokens reported upstream")
	assert.Zero(t, settled.ReservedTokens, "the reservation must be fully settled")
	assert.True(t, model.MarketplaceTokenOrderBalanced(&settled),
		"total = remaining + reserved + used must hold after settlement")
	assert.EqualValues(t, 98500, settled.RemainingTokens,
		"only the actual usage is deducted from the token balance")
	// Revenue is confirmed proportionally to the tokens consumed.
	assert.Greater(t, settled.RealizedGross, int64(0))
	assert.Less(t, settled.RealizedGross, int64(1000),
		"only the consumed share of the price is confirmed")
}

// TestMarketplaceTimeOrderRelayDoesNotDebitTheWallet covers the contract that
// makes a time package different from the other two modes: it is paid for once at
// purchase and billed by the passage of its validity period, so a served request
// must not consume the buyer's ordinary wallet, the order's quota, or any token
// allowance. Only the served seconds may move.
func TestMarketplaceTimeOrderRelayDoesNotDebitTheWallet(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 1000, 500)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTime,
		`[{"id":"d1","mode":"time","duration_seconds":3600,"price":1000}]`,
		`{"id":"d1","mode":"time","duration_seconds":3600,"price":1000}`,
		50000, ownedMarketplaceStubURL(t, stub))

	buyerBefore, err := model.GetUserQuota(order.BuyerId, false)
	require.NoError(t, err)

	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	assert.Equal(t, http.StatusOK, recorder.Code, "body=%s", recorder.Body.String())
	assert.Equal(t, int64(1), hits.Load(), "the upstream must actually serve the request")

	buyerAfter, err := model.GetUserQuota(order.BuyerId, false)
	require.NoError(t, err)
	assert.Equal(t, buyerBefore, buyerAfter,
		"a served time-package request must not debit the buyer's wallet; the package was paid for at purchase")

	var settled model.MarketplaceOrder
	require.NoError(t, model.DB.First(&settled, order.Id).Error)
	// A time order has no quota or token counters, and serving it must not invent any.
	assert.Zero(t, settled.UsedQuota, "a time order must not charge quota per request")
	assert.Zero(t, settled.TotalQuota, "a time order has no quota balance")
	assert.Zero(t, settled.TotalTokens, "a time order must not pretend to grant tokens")
	assert.Zero(t, settled.UsedTokens, "a time order must not meter tokens")
	assert.True(t, model.MarketplaceTokenOrderBalanced(&settled),
		"the token conservation identity must hold trivially (all zero) for a time order")
}

// TestMarketplaceTimeOrderRateLimitStopsUpstreamCall covers the A5 rule that a
// time package's per-minute limit must be enforced BEFORE the upstream is called.
// Counting after the fact would let the buyer exceed the limit they paid for and
// would bill the seller's channel for traffic the order does not cover.
func TestMarketplaceTimeOrderRateLimitStopsUpstreamCall(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 10, 10)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTime,
		`[{"id":"d1","mode":"time","duration_seconds":3600,"price":1000,"max_requests_per_minute":1}]`,
		`{"id":"d1","mode":"time","duration_seconds":3600,"price":1000,"max_requests_per_minute":1}`,
		50000, ownedMarketplaceStubURL(t, stub))
	// The limit is snapshotted on the order at purchase.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("max_requests_per_minute", 1).Error)
	service.InvalidateMarketplaceOrder(order.Id)

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`

	// The first request in the window is admitted and served.
	first := runMarketplaceRelay(t, token.Key, body)
	require.Equal(t, http.StatusOK, first.Code, "body=%s", first.Body.String())
	require.Equal(t, int64(1), hits.Load(), "the admitted request must reach the upstream")

	// The second request in the same window must be refused without calling upstream.
	second := runMarketplaceRelay(t, token.Key, body)
	assert.Equal(t, http.StatusTooManyRequests, second.Code,
		"a request beyond the purchased rate must be refused, body=%s", second.Body.String())
	assert.Equal(t, int64(1), hits.Load(),
		"a rate-limited request must not reach the upstream; the limit has to be enforced before the call")
}

// TestDedicatedKeyCannotCallModelOutsideTheSnapshot covers A4's rule that a
// purchased key is limited to the models captured at purchase. Without the limit a
// buyer could spend a package bought for a cheap model on an expensive one, paying
// the seller's snapshot price but consuming a model the seller never agreed to sell.
func TestDedicatedKeyCannotCallModelOutsideTheSnapshot(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 10, 10)
	// The snapshot sells only gpt-4o; the cheap model is priced globally but is not
	// part of what the buyer purchased.
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1,"gpt-4o-mini":1}`))
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeQuota,
		`[{"id":"q1","mode":"quota","quota":100000,"duration_seconds":3600,"price":1000}]`,
		`{"id":"q1","mode":"quota","quota":100000,"duration_seconds":3600,"price":1000}`,
		100000, ownedMarketplaceStubURL(t, stub))

	var stored model.Token
	require.NoError(t, model.DB.First(&stored, token.Id).Error)
	require.True(t, stored.ModelLimitsEnabled, "a marketplace key must carry model limits")
	require.Equal(t, "gpt-4o", stored.ModelLimits, "the limits are the purchase snapshot")

	// The purchased model works.
	allowed := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, allowed.Code, "body=%s", allowed.Body.String())
	require.Equal(t, int64(1), hits.Load())

	// A model outside the snapshot must be refused before reaching the upstream.
	blocked := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`)
	assert.NotEqual(t, http.StatusOK, blocked.Code,
		"a model outside the purchased snapshot must be refused: %s", blocked.Body.String())
	assert.Equal(t, int64(1), hits.Load(),
		"an off-snapshot request must not reach the upstream")

	after, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	assert.True(t, model.MarketplaceTokenOrderBalanced(after))
}

// TestMarketplaceOrderRejectsRequestWithoutOrderBalance covers the funding gate:
// an exhausted token order must be refused before the upstream is called, because
// a token package has no other funding source to fall back on.
func TestMarketplaceOrderRejectsRequestWithoutOrderBalance(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 10, 10)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTokens,
		`[{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}]`,
		`{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}`,
		1000, ownedMarketplaceStubURL(t, stub))
	// The order has no tokens left.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Updates(map[string]any{
			"total_tokens": 100000, "remaining_tokens": 0, "used_tokens": 100000,
			"total_quota": 0, "remain_quota": 0,
		}).Error)

	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)

	assert.NotEqual(t, http.StatusOK, recorder.Code,
		"an exhausted token order must not serve the request")
	assert.Zero(t, hits.Load(),
		"the upstream must never be called once the order has no balance left")
}

// TestMarketplaceTimeOrderConcurrencyStopsUpstreamCall covers the time-package
// admission rule: while the order's concurrency limit is fully held, a further
// request is refused and the upstream is not called.
//
// Concurrency is the deterministic half of the admission policy to assert here:
// the rate limit uses a one-second window, so a second request issued a moment
// later may legitimately fall into the next window. Concurrency is held until
// release, so a concurrent request is refused regardless of timing.
func TestMarketplaceTimeOrderConcurrencyStopsUpstreamCall(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 10, 10)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTime,
		`[{"id":"d1","mode":"time","duration_seconds":3600,"price":1000,"max_requests_per_minute":0,"max_concurrency":1}]`,
		`{"id":"d1","mode":"time","duration_seconds":3600,"price":1000,"max_requests_per_minute":0,"max_concurrency":1}`,
		1000, ownedMarketplaceStubURL(t, stub))
	// The limit is snapshotted on the order at purchase.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("max_concurrency", 1).Error)
	service.InvalidateMarketplaceOrder(order.Id)

	// Hold the single concurrency slot the order sold.
	lease, leaseErr := service.AdmitMarketplaceOrderRequest(orderLimitContextFor(order.Id), order.Id)
	require.Nil(t, leaseErr, "the first slot must be granted")
	require.NotNil(t, lease)
	defer lease.Release()

	body := `{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`
	blocked := runMarketplaceRelay(t, token.Key, body)
	assert.Equal(t, http.StatusTooManyRequests, blocked.Code,
		"a request beyond the purchased concurrency must be refused, body=%s", blocked.Body.String())
	assert.Zero(t, hits.Load(),
		"a request refused for concurrency must not reach the upstream")

	// Releasing the slot lets the next request through, which proves the refusal
	// came from the limit rather than from an unrelated failure.
	lease.Release()
	allowed := runMarketplaceRelay(t, token.Key, body)
	assert.Equal(t, http.StatusOK, allowed.Code, "body=%s", allowed.Body.String())
	assert.Equal(t, int64(1), hits.Load(), "the upstream must receive the admitted request")

	// Simulate the gateway recognizing that shared Redis is unavailable while
	// multiple nodes are active. This exercises the fail-closed multi-node path;
	// the service tests separately exercise a live Redis client failing during a
	// lease renewal.
	previousRedisEnabled := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previousRedisEnabled })
	require.NoError(t, model.DB.Create(&model.SystemInstance{
		NodeName: "relay-test-node-b", LastSeenAt: common.GetTimestamp(), StartedAt: common.GetTimestamp(),
	}).Error)
	refusedWithoutRedis := runMarketplaceRelay(t, token.Key, body)
	assert.Equal(t, http.StatusTooManyRequests, refusedWithoutRedis.Code,
		"multiple live gateway instances must fail closed when shared Redis is unavailable")
	assert.Equal(t, int64(1), hits.Load(), "the Redis-outage refusal must not reach the upstream")
}

// orderLimitContextFor mirrors the context the auth middleware publishes for a
// marketplace order, which is what admission control keys on.
func orderLimitContextFor(orderId int) *gin.Context {
	c, _ := gin.CreateTestContext(nil)
	common.SetContextKey(c, constant.ContextKeyMarketplaceMode, constant.MarketplacePackageModeTime)
	common.SetContextKey(c, constant.ContextKeyMarketplaceOrderId, orderId)
	return c
}

// setupMarketplaceRelayTest wires a throwaway database for full relay runs. It
// needs the tables the billing path touches: channels and abilities for
// selection, tokens for auth, orders and ledger for settlement, and logs for the
// consume record.
func setupMarketplaceRelayTest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	previousMain := common.MainDatabaseType()
	previousMemoryCache := common.MemoryCacheEnabled

	// The rejection paths translate their message, so the catalog must be loaded
	// before any negative case runs.
	require.NoError(t, i18n.Init())

	db := openMarketplaceRelayTestDB(t)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	// This fixture drives selection through the database path, which is
	// deterministic for a throwaway database. The memory-cache flag is forced off
	// because the shared group index belongs to whichever database is installed
	// process-wide: leaving it enabled would make both this test and the next one
	// read a stale channel map.
	common.MemoryCacheEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	model.ConfigureCommonColumns()
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.MemoryCacheEnabled = previousMemoryCache
		common.SetMainDatabaseType(previousMain)
		model.ConfigureCommonColumns()
		// Rebuild the index against whatever database the next test installs.
		model.InitChannelCache()
	})

	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.User{}, &model.Token{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{},
		&model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{},
		&model.Log{}, &model.SystemInstance{},
	))
	// The per-order limiter only enforces where the counters are authoritative;
	// this fixture is the single-instance case.
	require.NoError(t, db.Create(&model.SystemInstance{
		NodeName: "relay-test-node", LastSeenAt: common.GetTimestamp(),
	}).Error)
	model.InitChannelCache()
}

func openMarketplaceRelayTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	path := t.TempDir() + "/marketplace-relay.db?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=txlock=immediate"
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return db
}

// TestPurchasedTokenKeepsWorkingAfterMarketplaceIsDisabled covers the deployment
// gate's requirement that an operator who halts new purchases still leaves a safe
// handling channel for tokens already bought. The kill switch closes the
// management surface; it must not strand a buyer who already paid, because that
// would turn a reversible operational action into an irreversible loss.
func TestPurchasedTokenKeepsWorkingAfterMarketplaceIsDisabled(t *testing.T) {
	setupMarketplaceRelayTest(t)
	stub, hits := marketplaceUsageStub(t, 1000, 500)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTokens,
		`[{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}]`,
		`{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}`,
		1000, ownedMarketplaceStubURL(t, stub))

	// The operator halts new purchases through the real settings path, so the case
	// covers whatever that path does beyond flipping the flag.
	previousEnabled := marketplace_setting.GetMarketplaceSetting().Enabled
	t.Cleanup(func() { marketplace_setting.GetMarketplaceSetting().Enabled = previousEnabled })
	// The settings path persists the switch through the option map, so both the
	// table and the in-memory map must exist (the map is normally built by
	// model.InitOptionMap at startup).
	require.NoError(t, model.DB.AutoMigrate(&model.Option{}))
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptionMap })
	halted := false
	require.NoError(t, service.UpdateMarketplaceSettings(service.MarketplaceSettingsUpdate{Enabled: &halted}))
	require.False(t, marketplace_setting.GetMarketplaceSetting().Enabled,
		"the halt switch must actually be off for this case to mean anything")

	// The already-purchased token must still be served and still be metered.
	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	assert.Equal(t, http.StatusOK, recorder.Code,
		"halting new purchases must not strand a token the buyer already paid for: %s",
		recorder.Body.String())
	assert.Equal(t, int64(1), hits.Load(), "the upstream must still receive the request")

	var settled model.MarketplaceOrder
	require.NoError(t, model.DB.First(&settled, order.Id).Error)
	assert.EqualValues(t, 1500, settled.UsedTokens,
		"a request served after the halt must still be metered against the order")
	assert.True(t, model.MarketplaceTokenOrderBalanced(&settled),
		"settlement must keep the order's conservation identity intact")
}

func TestMarketplaceTokensRejectsUnboundedPromptBeforeUpstream(t *testing.T) {
	setupMarketplaceRelayTest(t)
	previous := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = previous })
	stub, hits := marketplaceUsageStub(t, 10000, 1)
	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTokens,
		`[{"id":"t1","mode":"tokens","total_tokens":6000,"price":1000}]`,
		`{"id":"t1","mode":"tokens","total_tokens":6000,"price":1000}`,
		1000, ownedMarketplaceStubURL(t, stub))
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Updates(map[string]any{"total_tokens": 6000, "remaining_tokens": 6000}).Error)
	request := fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"user","content":%q}],"max_tokens":1}`,
		strings.Repeat("hello ", 10000))
	result := runMarketplaceRelay(t, token.Key, request)
	assert.NotEqual(t, http.StatusOK, result.Code, "an input larger than the purchased balance must fail pre-consume")
	assert.Zero(t, hits.Load(), "an unfunded prompt must not reach the upstream")
}
