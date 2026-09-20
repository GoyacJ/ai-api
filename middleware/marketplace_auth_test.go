package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{},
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
