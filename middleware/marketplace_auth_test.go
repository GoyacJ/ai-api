package middleware

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// marketplaceAuthOrderSeq keeps seeded order/token ids unique across tests in
// this package so the process-wide order-state cache cannot serve a stale entry.
var marketplaceAuthOrderSeq atomic.Int64

// setupMarketplaceTokenAuthTest wires a throwaway database for the TokenAuth
// marketplace branch and returns the enabled buyer user.
func setupMarketplaceTokenAuthTest(t *testing.T) *model.User {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// The rejection paths build localized messages, so the catalog must be loaded
	// before any request can reach them. Without this the first rejection panics
	// inside the i18n localizer and takes the whole package's test binary down,
	// hiding every later test in the output.
	require.NoError(t, i18n.Init())
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	previousMain := common.MainDatabaseType()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	// Reserved-column quoting is derived from the database type, so refresh it
	// after switching to SQLite.
	model.ConfigureCommonColumns()
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.SetMainDatabaseType(previousMain)
		model.ConfigureCommonColumns()
	})

	require.NoError(t, db.AutoMigrate(
		&model.SubscriptionPlan{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{},
	))
	buyer := &model.User{
		Username: "buyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "MKTBUYER",
	}
	require.NoError(t, db.Create(buyer).Error)
	return buyer
}

// seedMarketplaceAuthFixture creates an active listing and order, returning the
// order and its marketplace token.
func seedMarketplaceAuthFixture(t *testing.T, buyer *model.User, orderStatus string, expiredTime int64) (*model.MarketplaceOrder, *model.Token) {
	return seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, orderStatus, expiredTime, expiredTime)
}

// seedMarketplaceAuthFixtureWithTokenExpiry seeds one listing, order and
// marketplace token, allowing the token's own expiry to differ from the order's
// so the order-validity check can be exercised on its own.
func seedMarketplaceAuthFixtureWithTokenExpiry(t *testing.T, buyer *model.User, orderStatus string, expiredTime int64, tokenExpiredTime int64) (*model.MarketplaceOrder, *model.Token) {
	t.Helper()
	listing := &model.MarketplaceListing{
		SellerId: 999, ChannelId: 555, Title: "listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	// The order-state cache is process-wide and keyed by order id, and each test
	// opens a fresh database whose ids restart at 1. Give every seeded order a
	// distinct id so a cached state from another test cannot be observed here.
	orderId := int(marketplaceAuthOrderSeq.Add(1)) + 100000
	order := &model.MarketplaceOrder{
		Id:        orderId,
		ListingId: listing.Id, BuyerId: buyer.Id, SellerId: 999, TokenId: 0,
		PackageSnapshot: `{"id":"p1","quota":100,"duration_seconds":100,"price":90}`,
		ModelsSnapshot:  listing.Models,
		TotalQuota:      100, RemainQuota: 100, PaidQuota: 90,
		Status: orderStatus, ExpiredTime: expiredTime,
	}
	require.NoError(t, model.DB.Create(order).Error)
	token := &model.Token{
		Id:     orderId + 500000,
		UserId: buyer.Id, Key: "marketplacekey", Status: common.TokenStatusEnabled,
		Name: "market", ExpiredTime: tokenExpiredTime, RemainQuota: 100,
		ModelLimitsEnabled: true, ModelLimits: "gpt-4o",
		Group:              constant.MarketplaceGroup(listing.Id),
		MarketplaceOrderId: order.Id,
		UnlimitedQuota:     false,
	}
	require.NoError(t, model.DB.Create(token).Error)
	order.TokenId = token.Id
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("token_id", token.Id).Error)
	return order, token
}

// runTokenAuth executes TokenAuth for a request carrying the given token key and
// reports whether the request reached the downstream handler.
func runTokenAuth(t *testing.T, tokenKey string) (*httptest.ResponseRecorder, bool) {
	t.Helper()
	reached := false
	engine := gin.New()
	engine.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) {
		reached = true
		c.Status(http.StatusOK)
	})
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+tokenKey)
	engine.ServeHTTP(recorder, req)
	return recorder, reached
}

func TestMarketplaceTokenAuthAllowsActiveOrder(t *testing.T) {
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	order, token := seedMarketplaceAuthFixture(t, buyer, constant.MarketplaceOrderStatusActive, common.GetTimestamp()+3600)

	_, reached := runTokenAuth(t, token.Key)
	assert.True(t, reached, "an active order's marketplace token must be allowed")

	// The marketplace group must be selected as the using group so routing finds
	// the listing's abilities.
	engine := gin.New()
	var usingGroup string
	engine.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+token.Key)
	engine.ServeHTTP(httptest.NewRecorder(), req)
	assert.Equal(t, constant.MarketplaceGroup(order.ListingId), usingGroup,
		"a marketplace token must be pinned to its own marketplace group")
}

func TestMarketplaceTokenAuthRejectsUnusableOrders(t *testing.T) {
	for _, tc := range []struct {
		name             string
		orderStatus      string
		orderExpiredTime int64
		tokenExpiredTime int64
	}{
		// The order is past its expiry while the token itself is still valid, so
		// the order-validity check is what rejects the request.
		{"expired order", constant.MarketplaceOrderStatusActive, common.GetTimestamp() - 60, -1},
		// The token carries the same expiry as the order here; the token check
		// fires first (401), which is the pre-existing behaviour.
		{"expired token and order", constant.MarketplaceOrderStatusActive, common.GetTimestamp() - 60, common.GetTimestamp() - 60},
		{"refunded order", constant.MarketplaceOrderStatusRefunded, common.GetTimestamp() + 3600, -1},
		{"exhausted order", constant.MarketplaceOrderStatusExhausted, common.GetTimestamp() + 3600, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buyer := setupMarketplaceTokenAuthTest(t)
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
			_, token := seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, tc.orderStatus, tc.orderExpiredTime, tc.tokenExpiredTime)

			recorder, reached := runTokenAuth(t, token.Key)
			assert.False(t, reached, "the request must not reach the relay handler")
			assert.Contains(t, []int{http.StatusForbidden, http.StatusUnauthorized}, recorder.Code,
				"an unusable order must be rejected")
			// The failure message must not disclose the order or the listing.
			assert.NotContains(t, recorder.Body.String(), "order")
			assert.NotContains(t, recorder.Body.String(), "listing")
		})
	}
}

func TestMarketplaceTokenAuthRejectsPausedListing(t *testing.T) {
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	order, token := seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, constant.MarketplaceOrderStatusActive, common.GetTimestamp()+3600, -1)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", order.ListingId).
		Update("status", constant.MarketplaceListingStatusPaused).Error)
	service.InvalidateMarketplaceOrder(order.Id)

	_, reached := runTokenAuth(t, token.Key)
	assert.False(t, reached, "a paused listing must stop serving its purchased tokens")
}

func TestMarketplaceTokenAuthRejectsDisabledUser(t *testing.T) {
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	_, token := seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, constant.MarketplaceOrderStatusActive, common.GetTimestamp()+3600, -1)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", buyer.Id).
		Update("status", common.UserStatusDisabled).Error)

	_, reached := runTokenAuth(t, token.Key)
	assert.False(t, reached, "the marketplace branch must not bypass the user status check")
}

func TestMarketplaceTokenAuthRejectsDisabledToken(t *testing.T) {
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	_, token := seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, constant.MarketplaceOrderStatusActive, common.GetTimestamp()+3600, -1)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", token.Id).
		Update("status", common.TokenStatusDisabled).Error)

	_, reached := runTokenAuth(t, token.Key)
	assert.False(t, reached, "the marketplace branch must not bypass the token status check")
}

func TestOrdinaryTokenCannotUseMarketplaceGroup(t *testing.T) {
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	// A token that merely names a marketplace group must still be rejected by the
	// normal usable-group check; only system-created marketplace tokens skip it.
	token := &model.Token{
		UserId: buyer.Id, Key: "ordinarykey", Status: common.TokenStatusEnabled,
		Name: "ordinary", ExpiredTime: -1, RemainQuota: 100,
		Group: constant.MarketplaceGroup(4242), UnlimitedQuota: false,
	}
	require.NoError(t, model.DB.Create(token).Error)

	recorder, reached := runTokenAuth(t, token.Key)
	assert.False(t, reached, "an ordinary token must not gain access to a marketplace group")
	assert.Equal(t, http.StatusForbidden, recorder.Code)
}

func TestMarketplaceTokenAuthEnforcesModelLimits(t *testing.T) {
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	_, token := seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, constant.MarketplaceOrderStatusActive, common.GetTimestamp()+3600, -1)

	// SetupContextForToken must publish the listing model set as the token limit,
	// so the existing distributor-level model check still applies.
	engine := gin.New()
	var limits map[string]bool
	var limitsEnabled bool
	engine.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) {
		limitsEnabled = c.GetBool("token_model_limit_enabled")
		if value, ok := c.Get("token_model_limit"); ok {
			limits, _ = value.(map[string]bool)
		}
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+token.Key)
	engine.ServeHTTP(httptest.NewRecorder(), req)

	assert.True(t, limitsEnabled, "marketplace tokens always enforce model limits")
	assert.True(t, limits["gpt-4o"])
	assert.False(t, limits["gpt-4o-mini"], "models outside the listing must stay blocked")
}

// TestPackageRuntimeAuthorization exercises the real TokenAuth/Distribute chain.
// The last handler forwards only to the selected loopback mock; it deliberately
// does not reproduce authorization logic or invoke paid upstreams.
func TestPackageRuntimeAuthorization(t *testing.T) {
	for _, memoryCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("memory_cache_%t", memoryCache), func(t *testing.T) {
			buyer := setupMarketplaceTokenAuthTest(t)
			previousMemory := common.MemoryCacheEnabled
			common.MemoryCacheEnabled = memoryCache
			t.Cleanup(func() { common.MemoryCacheEnabled = previousMemory })
			previousModelRatios, previousGroupRatios := ratio_setting.ModelRatio2JSONString(), ratio_setting.GroupRatio2JSONString()
			t.Cleanup(func() {
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModelRatios))
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
			})
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1,"gpt-4o-mini":1}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
			seller := seedRoutingUser(t, "package-seller", "PKGSELLER")
			other := seedRoutingUser(t, "package-other", "PKGOTHER")
			var upstreamCalls atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"mock_upstream":true}`)
			}))
			t.Cleanup(upstream.Close)
			channel := seedRoutingChannel(t, "package-frozen", "default", seller.Id, 0)
			otherChannel := seedRoutingChannel(t, "package-other-channel", "default", seller.Id, 0)
			platform := seedRoutingChannel(t, "package-platform", "default", seller.Id, 0)
			require.NoError(t, model.DB.Model(platform).Update("resource_scope", model.ChannelResourceScopePlatform).Error)
			platform.ResourceScope = model.ChannelResourceScopePlatform
			require.NoError(t, platform.UpdateAbilities(model.DB))
			for _, candidate := range []*model.Channel{channel, otherChannel, platform} {
				require.NoError(t, model.DB.Model(candidate).Updates(map[string]any{"base_url": upstream.URL, "models": "gpt-4o,gpt-4o-mini"}).Error)
			}
			plan := &model.SubscriptionPlan{OwnerUserId: seller.Id, ServiceScope: model.SubscriptionServiceChannel,
				ChannelId: channel.Id, Title: "Package authorization", PublicationStatus: model.PlanPublicationPublished,
				FulfillmentStatus: model.PlanFulfillmentActive, Models: `["gpt-4o"]`, Endpoints: `["chat_completions"]`}
			require.NoError(t, model.DB.Create(plan).Error)
			id := int(marketplaceAuthOrderSeq.Add(1)) + 200000
			pricing, err := common.Marshal(service.PackagePricingSnapshot{SchemaVersion: 1, QuotaPerUnit: common.QuotaPerUnit,
				Models: []service.PackageModelPricing{{ModelName: "gpt-4o", UpstreamModelName: "gpt-4o"}}})
			require.NoError(t, err)
			order := &model.MarketplaceOrder{Id: id, SubscriptionPlanId: plan.Id, ChannelId: channel.Id, SellerId: seller.Id,
				BuyerId: buyer.Id, SnapshotVersion: 1, Mode: constant.MarketplacePackageModeTime, PricingSnapshot: string(pricing),
				ExpiredTime: common.GetTimestamp() + 3600, PackageSnapshot: `{"mode":"time","duration_seconds":3600}`,
				PaidQuota: 1000, Status: constant.MarketplaceOrderStatusActive,
				ModelsSnapshot: `[{"model":"gpt-4o","input_price":1,"output_price":2}]`, EndpointsSnapshot: `["chat_completions"]`}
			require.NoError(t, model.DB.Create(order).Error)
			token := seedRoutingToken(t, buyer.Id, "packagefixturekey", "", "", "", order.Id)
			require.NoError(t, model.DB.Model(order).Update("token_id", token.Id).Error)
			owned := seedRoutingToken(t, seller.Id, "ownedfixturekey", "", string(model.RouteScopeOwned), "", 0)
			require.NoError(t, model.DB.Model(owned).Updates(map[string]any{"owned_channel_id": channel.Id, "model_limits_enabled": true, "model_limits": "gpt-4o"}).Error)
			legacy := seedRoutingToken(t, seller.Id, "legacyfixturekey", "", string(model.RouteScopeOwned), "default", 0)
			platformToken := seedRoutingToken(t, buyer.Id, "platformfixturekey", "default", "", "", 0)
			foreign := seedRoutingToken(t, other.Id, "foreignfixturekey", "", "", "", order.Id)
			duplicate := seedRoutingToken(t, buyer.Id, "duplicatefixturekey", "", "", "", order.Id)
			model.InitChannelCache()
			selected := 0
			engine := gin.New()
			engine.POST("/v1/*endpoint", TokenAuth(), Distribute(), func(c *gin.Context) {
				selected = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
				base := common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl)
				response, err := http.Post(base+c.Request.URL.Path, "application/json", strings.NewReader(`{"mock":true}`))
				if err != nil {
					c.Status(http.StatusBadGateway)
					return
				}
				defer response.Body.Close()
				data, err := io.ReadAll(response.Body)
				if err != nil {
					c.Status(http.StatusBadGateway)
					return
				}
				c.Data(response.StatusCode, "application/json", data)
			})
			call := func(t *testing.T, key, path, body string, allowed bool, wantChannel int) {
				t.Helper()
				selected = 0
				before := upstreamCalls.Load()
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+key)
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, req)
				if allowed {
					require.Equal(t, http.StatusOK, recorder.Code, "%s", recorder.Body.String())
					assert.Contains(t, recorder.Body.String(), `"mock_upstream":true`)
					if wantChannel > 0 {
						assert.Equal(t, wantChannel, selected)
					}
					assert.Equal(t, before+1, upstreamCalls.Load())
				} else {
					assert.Equal(t, http.StatusForbidden, recorder.Code, "%s", recorder.Body.String())
					assert.Zero(t, selected, "rejected request must not enter relay handler")
					assert.Equal(t, before, upstreamCalls.Load(), "rejected request must not reach upstream")
				}
			}
			body := `{"model":"gpt-4o","messages":[]}`
			t.Run("listing_free_frozen_route", func(t *testing.T) {
				call(t, token.Key, "/v1/chat/completions", `{"model":"gpt-4o","channel_id":999,"marketplace_order_id":999,"seller_id":999}`, true, channel.Id)
			})
			t.Run("buyer_and_token_binding", func(t *testing.T) {
				call(t, foreign.Key, "/v1/chat/completions", body, false, 0)
				call(t, duplicate.Key, "/v1/chat/completions", body, false, 0)
				require.NoError(t, model.DB.Model(order).Update("buyer_id", other.Id).Error)
				call(t, token.Key, "/v1/chat/completions", body, false, 0)
				require.NoError(t, model.DB.Model(order).Update("buyer_id", buyer.Id).Error)
			})
			t.Run("snapshot_model_and_endpoint", func(t *testing.T) {
				// Seller edits to the live plan never broaden the frozen order.
				require.NoError(t, model.DB.Model(plan).Updates(map[string]any{"models": `["gpt-4o","gpt-4o-mini"]`, "endpoints": `["chat_completions","responses"]`}).Error)
				call(t, token.Key, "/v1/chat/completions", `{"model":"gpt-4o-mini"}`, false, 0)
				call(t, token.Key, "/v1/responses", body, false, 0)
			})
			t.Run("invalid_snapshot_fails_closed", func(t *testing.T) {
				for _, fields := range []map[string]any{
					{"endpoints_snapshot": ""}, {"endpoints_snapshot": "not-json"}, {"endpoints_snapshot": "[]"},
					{"models_snapshot": ""}, {"models_snapshot": "not-json"}, {"snapshot_version": 99},
					{"pricing_snapshot": ""}, {"pricing_snapshot": "not-json"},
				} {
					require.NoError(t, model.DB.Model(order).Updates(fields).Error)
					call(t, token.Key, "/v1/chat/completions", body, false, 0)
					require.NoError(t, model.DB.Model(order).Updates(map[string]any{"snapshot_version": 1,
						"models_snapshot": `[{"model":"gpt-4o","input_price":1,"output_price":2}]`, "endpoints_snapshot": `["chat_completions"]`, "pricing_snapshot": string(pricing)}).Error)
				}
			})
			t.Run("sales_state_does_not_revoke", func(t *testing.T) {
				for _, publication := range []string{model.PlanPublicationUnpublished, model.PlanPublicationArchived} {
					require.NoError(t, model.DB.Model(plan).Update("publication_status", publication).Error)
					call(t, token.Key, "/v1/chat/completions", body, true, channel.Id)
				}
			})
			t.Run("cross_instance_revocation", func(t *testing.T) {
				for _, status := range []string{model.PlanFulfillmentSuspended, model.PlanFulfillmentBanned} {
					call(t, token.Key, "/v1/chat/completions", body, true, channel.Id)
					_, err := service.GetMarketplaceOrderState(order.Id)
					require.NoError(t, err)
					require.NoError(t, model.DB.Model(plan).Update("fulfillment_status", status).Error)
					call(t, token.Key, "/v1/chat/completions", body, false, 0)
					require.NoError(t, model.DB.Model(plan).Update("fulfillment_status", model.PlanFulfillmentActive).Error)
				}
				call(t, token.Key, "/v1/chat/completions", body, true, channel.Id)
				require.NoError(t, model.DB.Model(order).Update("status", constant.MarketplaceOrderStatusRefunded).Error)
				call(t, token.Key, "/v1/chat/completions", body, false, 0)
				require.NoError(t, model.DB.Model(order).Update("status", constant.MarketplaceOrderStatusActive).Error)
				call(t, token.Key, "/v1/chat/completions", body, true, channel.Id)
				require.NoError(t, model.DB.Model(channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
				call(t, token.Key, "/v1/chat/completions", body, false, 0)
				require.NoError(t, model.DB.Model(channel).Update("status", common.ChannelStatusEnabled).Error)
			})
			t.Run("live_ownership_scope_isolation", func(t *testing.T) {
				for _, mutation := range []struct {
					target          any
					fields, restore map[string]any
				}{
					{plan, map[string]any{"owner_user_id": other.Id}, map[string]any{"owner_user_id": seller.Id}},
					{plan, map[string]any{"service_scope": model.SubscriptionServicePlatform}, map[string]any{"service_scope": model.SubscriptionServiceChannel}},
					{channel, map[string]any{"owner_user_id": other.Id}, map[string]any{"owner_user_id": seller.Id}},
					{channel, map[string]any{"resource_scope": model.ChannelResourceScopePlatform}, map[string]any{"resource_scope": model.ChannelResourceScopePersonal}},
				} {
					call(t, token.Key, "/v1/chat/completions", body, true, channel.Id)
					require.NoError(t, model.DB.Model(mutation.target).Updates(mutation.fields).Error)
					call(t, token.Key, "/v1/chat/completions", body, false, 0)
					require.NoError(t, model.DB.Model(mutation.target).Updates(mutation.restore).Error)
				}
			})
			t.Run("owned_pin_and_model_limit", func(t *testing.T) {
				call(t, owned.Key, "/v1/chat/completions", body, true, channel.Id)
				call(t, owned.Key, "/v1/chat/completions", `{"model":"gpt-4o-mini"}`, false, 0)
				call(t, owned.Key+fmt.Sprintf("-%d", otherChannel.Id), "/v1/chat/completions", body, false, 0)
				require.NoError(t, model.DB.Model(seller).Update("role", common.RoleAdminUser).Error)
				// Competing administrator pin cannot replace the token-bound channel.
				call(t, owned.Key+fmt.Sprintf("-%d", otherChannel.Id), "/v1/chat/completions", body, true, channel.Id)
				require.NoError(t, model.DB.Model(seller).Update("role", common.RoleCommonUser).Error)
				call(t, legacy.Key, "/v1/chat/completions", body, true, 0)
				assert.Contains(t, []int{channel.Id, otherChannel.Id}, selected, "legacy group remains owner-scoped")
			})
			t.Run("owned_bound_channel_has_no_fallback", func(t *testing.T) {
				call(t, owned.Key, "/v1/chat/completions", body, true, channel.Id)
				require.NoError(t, model.DB.Model(channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
				call(t, owned.Key, "/v1/chat/completions", body, false, 0)
				require.NoError(t, model.DB.Model(channel).Update("status", common.ChannelStatusEnabled).Error)
			})
			t.Run("platform_scope", func(t *testing.T) {
				call(t, platformToken.Key, "/v1/chat/completions", body, true, platform.Id)
			})
		})
	}
}
