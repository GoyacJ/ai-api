package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// setupMarketplaceSellerTest wires a throwaway SQLite database for the seller
// endpoints and returns the seller's user id.
func setupMarketplaceSellerTest(t *testing.T) int {
	t.Helper()
	gin.SetMode(gin.TestMode)

	path := filepath.Join(t.TempDir(), "marketplace-seller.db") +
		"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)

	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	model.DB = db
	// testChannel writes a consume log; keep it in the throwaway database.
	model.LOG_DB = db
	// The seller flow calls testChannel, which reads the user cache; keep it on
	// the database path so the fixture needs no Redis.
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.User{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{},
		&model.Log{},
	))

	seller := model.User{Username: "seller", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "MKTSELLER"}
	require.NoError(t, db.Create(&seller).Error)

	// testChannel prices the probe request through the shared ratio tables.
	previousRatios := ratio_setting.ModelRatio2JSONString()
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1,"gpt-4o-mini":1,"deepseek-chat":1,"deepseek-reasoner":1}`))
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios)) })

	// The marketplace is off by default; the seller handlers themselves do not
	// check the switch (the route middleware does), so no override is needed.
	return seller.Id
}

// marketplaceRequestContext builds a gin context carrying the authenticated user.
func marketplaceRequestContext(method, path, body string, userId int) (*gin.Context, *httptest.ResponseRecorder) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(method, path, bytes.NewBufferString(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("id", userId)
	ctx.Set("username", "seller")
	ctx.Set("role", common.RoleCommonUser)
	return ctx, recorder
}

func decodeMarketplaceResponse(t *testing.T, recorder *httptest.ResponseRecorder) (bool, string) {
	t.Helper()
	var response struct {
		Success bool            `json:"success"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response.Success, response.Message
}

func TestMarketplaceSellerChannelFieldWhitelist(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)

	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "base_url rejected in phase one",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","base_url":"https://evil.example"}`,
		},
		{
			name: "unknown field rejected",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","auto_ban":1}`,
		},
		{
			name: "param_override rejected",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","param_override":"{}"}`,
		},
		{
			name: "header_override rejected",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","header_override":"{}"}`,
		},
		{
			name: "model_mapping rejected",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","model_mapping":"{}"}`,
		},
		{
			name: "setting rejected",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","setting":"{}"}`,
		},
		{
			name: "status_code_mapping rejected",
			body: `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","status_code_mapping":"{}"}`,
		},
		{
			name: "disallowed channel type rejected",
			body: `{"type":4,"key":"sk-a","models":"gpt-4o","name":"c"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/channels", tc.body, userId)
			AddMarketplaceSellerChannel(ctx)
			success, message := decodeMarketplaceResponse(t, recorder)
			assert.False(t, success)
			assert.NotEmpty(t, message)
		})
	}
}

func TestMarketplaceSellerChannelCreationEnforcesServerManagedFields(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/channels",
		`{"type":43,"key":"sk-secret","models":" deepseek-chat , deepseek-chat ,deepseek-reasoner ","name":"my chan"}`, userId)
	AddMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var channel model.Channel
	require.NoError(t, model.DB.Where("owner_user_id = ?", userId).First(&channel).Error)
	assert.Equal(t, userId, channel.OwnerUserId)
	assert.Equal(t, constant.ChannelTrustLevelOfficial, channel.TrustLevel)
	assert.Equal(t, " mkt_pending", channel.Group, "an unpublished channel must not join any routable group")
	assert.Equal(t, common.ChannelStatusManuallyDisabled, channel.Status)
	require.NotNil(t, channel.AutoBan)
	assert.Equal(t, 1, *channel.AutoBan)
	assert.Equal(t, "deepseek-chat,deepseek-reasoner", channel.Models, "models are trimmed and de-duplicated")
	require.NotNil(t, channel.BaseURL)
	assert.Equal(t, "https://api.deepseek.com", *channel.BaseURL, "official endpoint comes from the channel type")
	// D9: none of these may carry a seller-supplied override. GORM normalizes
	// some of them to an empty string through their column default, so compare
	// on content rather than on pointer nilness.
	unsetChannelOverride := func(value *string) string {
		if value == nil {
			return ""
		}
		trimmed := strings.TrimSpace(*value)
		if trimmed == "{}" {
			return ""
		}
		return trimmed
	}
	assert.Empty(t, unsetChannelOverride(channel.ModelMapping))
	assert.Empty(t, unsetChannelOverride(channel.ParamOverride))
	assert.Empty(t, unsetChannelOverride(channel.HeaderOverride))
	assert.Empty(t, unsetChannelOverride(channel.StatusCodeMapping))
	assert.Empty(t, unsetChannelOverride(channel.Setting))

	// The response must never contain the raw key.
	var listed struct {
		Success bool `json:"success"`
		Data    []struct {
			KeyMasked string `json:"key_masked"`
			Key       string `json:"key"`
		} `json:"data"`
	}
	listCtx, listRecorder := marketplaceRequestContext(http.MethodGet, "/api/marketplace/seller/channels", "", userId)
	GetMarketplaceSellerChannels(listCtx)
	require.NoError(t, common.Unmarshal(listRecorder.Body.Bytes(), &listed))
	require.Len(t, listed.Data, 1)
	assert.NotEqual(t, "sk-secret", listed.Data[0].KeyMasked)
	assert.Empty(t, listed.Data[0].Key)
	assert.NotContains(t, listRecorder.Body.String(), "sk-secret")
}

func TestMarketplaceSellerChannelCrossUserAccessIsNotFound(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	other := model.User{Username: "other", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "MKTOTHER"}
	require.NoError(t, model.DB.Create(&other).Error)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-other", Name: "other", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: other.Id,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	// Handlers that respond 404 do so through a plain JSON body with an
	// unspecified status; assert on the body instead of the status code.
	for _, tc := range []struct {
		name string
		run  func(ctx *gin.Context, recorder *httptest.ResponseRecorder)
	}{
		{"update", func(ctx *gin.Context, recorder *httptest.ResponseRecorder) {
			UpdateMarketplaceSellerChannel(ctx)
		}},
		{"delete", func(ctx *gin.Context, recorder *httptest.ResponseRecorder) {
			DeleteMarketplaceSellerChannel(ctx)
		}},
		{"test", func(ctx *gin.Context, recorder *httptest.ResponseRecorder) {
			TestMarketplaceSellerChannel(ctx)
		}},
		{"fetch_models", func(ctx *gin.Context, recorder *httptest.ResponseRecorder) {
			FetchMarketplaceSellerChannelModels(ctx)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, recorder := marketplaceRequestContext(http.MethodPut,
				fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id), `{"name":"hijack"}`, userId)
			ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
			tc.run(ctx, recorder)
			success, _ := decodeMarketplaceResponse(t, recorder)
			assert.False(t, success, "another user's channel must not be accessible")

			var reloaded model.Channel
			require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
			assert.Equal(t, "other", reloaded.Name)
			assert.Equal(t, "sk-other", reloaded.Key)
		})
	}
}

func TestMarketplaceSellerChannelUpdateOnlyAllowsKeyModelsName(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-old", Name: "old", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	for _, tc := range []struct {
		name string
		body string
	}{
		{"type is not updatable", `{"type":14}`},
		{"base_url is not updatable", `{"base_url":"https://evil.example"}`},
		{"owner is not updatable", `{"owner_user_id":99}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, recorder := marketplaceRequestContext(http.MethodPut,
				fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id), tc.body, userId)
			ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
			UpdateMarketplaceSellerChannel(ctx)
			success, _ := decodeMarketplaceResponse(t, recorder)
			assert.False(t, success)
		})
	}

	ctx, recorder := marketplaceRequestContext(http.MethodPut,
		fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id),
		`{"key":"sk-new","name":"new","models":"gpt-4o,gpt-4o-mini"}`, userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	UpdateMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var reloaded model.Channel
	require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
	assert.Equal(t, "sk-new", reloaded.Key)
	assert.Equal(t, "new", reloaded.Name)
	assert.Equal(t, "gpt-4o,gpt-4o-mini", reloaded.Models)
	assert.Equal(t, constant.ChannelTrustLevelOfficial, reloaded.TrustLevel, "trust level stays server-managed")
	assert.Equal(t, userId, reloaded.OwnerUserId)
}

func TestMarketplaceSellerChannelDeleteRequiresNoListing(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodDelete,
		fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	DeleteMarketplaceSellerChannel(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a channel with a listing must not be deleted")

	var count int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Count(&count).Error)
	assert.Equal(t, int64(1), count)

	require.NoError(t, model.DB.Delete(&model.MarketplaceListing{}, listing.Id).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodDelete,
		fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	DeleteMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).Count(&count).Error)
	assert.Zero(t, count)
}

func TestMarketplaceSellerListingLifecycle(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o,gpt-4o-mini",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	body := fmt.Sprintf(`{"title":"my listing","description":"d","channel_id":%d,
		"models":[{"model":"gpt-4o","input_price":2.5,"output_price":10}],
		"packages":[{"id":"p1","quota":5000000,"duration_seconds":2592000,"price":4000000}]}`, channel.Id)
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", body, userId)
	CreateMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var listing model.MarketplaceListing
	require.NoError(t, model.DB.Where("seller_id = ?", userId).First(&listing).Error)
	assert.Equal(t, constant.MarketplaceListingStatusDraft, listing.Status)
	assert.Equal(t, marketplace_setting.GetMarketplaceSetting().FeeRate, listing.FeeRate, "the platform fee rate is snapshotted at creation")
	assert.Equal(t, constant.MarketplaceUpstreamModeOfficial, listing.UpstreamMode)

	// A model outside the channel model list is rejected.
	badBody := fmt.Sprintf(`{"title":"bad","channel_id":%d,
		"models":[{"model":"not-in-channel","input_price":1,"output_price":1}],
		"packages":[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]}`, channel.Id)
	require.NoError(t, model.DB.Delete(&model.MarketplaceListing{}, listing.Id).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", badBody, userId)
	CreateMarketplaceSellerListing(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success)

	// Package limits are enforced server-side.
	require.NoError(t, model.DB.Create(&listing).Error)
	overLimit := fmt.Sprintf(`{"title":"over","channel_id":%d,
		"models":[{"model":"gpt-4o","input_price":1,"output_price":1}],
		"packages":[{"id":"p1","quota":%d,"duration_seconds":100,"price":90}]}`,
		channel.Id, marketplace_setting.GetMarketplaceSetting().MaxPackageQuota+1)
	ctx, recorder = marketplaceRequestContext(http.MethodPut,
		fmt.Sprintf("/api/marketplace/seller/listings/%d", listing.Id), overLimit, userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	UpdateMarketplaceSellerListing(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a package above max_package_quota must be rejected")

	// One channel can only back one listing.
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", body, userId)
	CreateMarketplaceSellerListing(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "one channel may only have one listing")
}

func TestMarketplaceSellerPublishPauseAbilityLifecycle(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	// Publishing requires every listing model to pass a live channel test. Point
	// the channel at a local stub so the test does not need an upstream provider.
	stub := newMarketplaceChannelStub(t)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Updates(map[string]any{"base_url": stub.URL, "key": "sk-stub"}).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/marketplace/seller/listings/%d/publish", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	group := constant.MarketplaceGroup(listing.Id)
	var reloaded model.Channel
	require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
	assert.Equal(t, group, reloaded.Group)
	assert.Equal(t, common.ChannelStatusEnabled, reloaded.Status)

	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1)
	assert.Equal(t, group, abilities[0].Group)
	assert.Equal(t, "gpt-4o", abilities[0].Model)
	assert.True(t, abilities[0].Enabled)

	var reloadedListing model.MarketplaceListing
	require.NoError(t, model.DB.First(&reloadedListing, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusActive, reloadedListing.Status)

	// Pause disables routing without dropping the ability row or the channel.
	ctx, recorder = marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/marketplace/seller/listings/%d/pause", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PauseMarketplaceSellerListing(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1)
	assert.False(t, abilities[0].Enabled, "pause must disable the routing ability")
	require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, reloaded.Status)
	require.NoError(t, model.DB.First(&reloadedListing, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, reloadedListing.Status)
	assert.NotZero(t, reloadedListing.PausedTime)
}

func TestMarketplaceSellerPublishRejectsFailingChannelTest(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-bad", Name: "bad", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	failingBaseURL := "http://127.0.0.1:1"
	channel.BaseURL = &failingBaseURL
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/marketplace/seller/listings/%d/publish", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "publish must fail when the channel test fails")

	var reloadedListing model.MarketplaceListing
	require.NoError(t, model.DB.First(&reloadedListing, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusDraft, reloadedListing.Status)
	var abilityCount int64
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id = ?", channel.Id).Count(&abilityCount).Error)
	assert.Zero(t, abilityCount, "a failed publish must not leave routing abilities behind")
}

func TestMarketplaceSellerListingDeleteRequiresNoActiveOrders(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
		Status: common.ChannelStatusEnabled, OwnerUserId: userId, Group: constant.MarketplaceGroup(1),
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(&listing).Error)
	order := model.MarketplaceOrder{
		ListingId: listing.Id, BuyerId: 999, SellerId: userId, TokenId: 12345,
		TotalQuota: 100, RemainQuota: 100, PaidQuota: 100,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(&order).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodDelete,
		fmt.Sprintf("/api/marketplace/seller/listings/%d", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	DeleteMarketplaceSellerListing(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a listing with an active order must not be deleted")

	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("status", constant.MarketplaceOrderStatusRefunded).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodDelete,
		fmt.Sprintf("/api/marketplace/seller/listings/%d", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	DeleteMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var listingCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).Count(&listingCount).Error)
	assert.Zero(t, listingCount)
	var reloaded model.Channel
	require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, reloaded.Status)
}

func TestMarketplaceSellerIsRejectedFromAdminChannelApi(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	// /api/channel/* is AdminAuth-guarded; a plain user must not reach it.
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("id", userId)
		c.Set("role", common.RoleCommonUser)
		c.Set("username", "seller")
		c.Next()
	})
	engine.GET("/api/channel/:id", middleware.AdminAuth(), GetChannel)
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/%d", channel.Id), nil)
	engine.ServeHTTP(recorder, req)
	assert.NotEqual(t, http.StatusOK, recorder.Code)
}

// newMarketplaceChannelStub starts a minimal OpenAI-compatible upstream so the
// publish flow can run a real channel test without an external provider.
func newMarketplaceChannelStub(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// ---------------------------------------------------------------------------
// C1: custom upstream mode
// ---------------------------------------------------------------------------

// withMarketplaceCustomEnabled flips the custom switch for one test.
func withMarketplaceCustomEnabled(t *testing.T, enabled bool) {
	t.Helper()
	settings := marketplace_setting.GetMarketplaceSetting()
	original := *settings
	t.Cleanup(func() { *settings = original })
	settings.CustomEnabled = enabled
}

func TestMarketplaceSellerCustomChannelRequiresCustomSwitchAndType(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)

	for _, tc := range []struct {
		name    string
		enabled bool
		body    string
	}{
		{
			name:    "custom disabled rejects base_url",
			enabled: false,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom","base_url":"https://93.184.216.34"}`,
		},
		{
			name:    "custom mode requires base_url",
			enabled: true,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom"}`,
		},
		{
			name:    "custom mode rejects non https base_url",
			enabled: true,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom","base_url":"http://93.184.216.34"}`,
		},
		{
			name:    "custom mode rejects private base_url",
			enabled: true,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom","base_url":"https://127.0.0.1"}`,
		},
		{
			name:    "custom mode rejects metadata endpoint",
			enabled: true,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom","base_url":"https://169.254.169.254"}`,
		},
		{
			name:    "custom mode rejects non 443 port",
			enabled: true,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom","base_url":"https://93.184.216.34:8443"}`,
		},
		{
			name:    "custom mode rejects unsupported channel type",
			enabled: true,
			body:    `{"type":43,"key":"sk-a","models":"deepseek-chat","name":"c","upstream_mode":"custom","base_url":"https://93.184.216.34"}`,
		},
		{
			name:    "official mode still rejects base_url",
			enabled: true,
			body:    `{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"official","base_url":"https://93.184.216.34"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withMarketplaceCustomEnabled(t, tc.enabled)
			ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/channels", tc.body, userId)
			AddMarketplaceSellerChannel(ctx)
			success, message := decodeMarketplaceResponse(t, recorder)
			assert.False(t, success)
			assert.NotEmpty(t, message)
		})
	}

	var channelCount int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("owner_user_id = ?", userId).Count(&channelCount).Error)
	assert.Zero(t, channelCount, "no rejected request may leave a channel behind")
}

func TestMarketplaceSellerCustomChannelStoresTrustLevelAndBaseURL(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/channels",
		`{"type":1,"key":"sk-custom","models":"gpt-4o","name":"custom chan","upstream_mode":"custom","base_url":"https://93.184.216.34/v1/"}`,
		userId)
	AddMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var channel model.Channel
	require.NoError(t, model.DB.Where("owner_user_id = ?", userId).First(&channel).Error)
	assert.Equal(t, constant.ChannelTrustLevelCustom, channel.TrustLevel)
	require.NotNil(t, channel.BaseURL)
	assert.Equal(t, "https://93.184.216.34/v1", *channel.BaseURL, "the trailing slash is normalized away")

	// The seller may read the base_url back, but never the key.
	var listed struct {
		Data []struct {
			BaseURL    string `json:"base_url"`
			TrustLevel int    `json:"trust_level"`
			KeyMasked  string `json:"key_masked"`
		} `json:"data"`
	}
	listCtx, listRecorder := marketplaceRequestContext(http.MethodGet, "/api/marketplace/seller/channels", "", userId)
	GetMarketplaceSellerChannels(listCtx)
	require.NoError(t, common.Unmarshal(listRecorder.Body.Bytes(), &listed))
	require.Len(t, listed.Data, 1)
	assert.Equal(t, "https://93.184.216.34/v1", listed.Data[0].BaseURL)
	assert.Equal(t, constant.ChannelTrustLevelCustom, listed.Data[0].TrustLevel)
	assert.NotContains(t, listRecorder.Body.String(), "sk-custom")
}

func TestMarketplaceListingUpstreamModeFollowsChannelTrustLevel(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	customChannel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-custom", Name: "custom", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelCustom,
	}
	baseURL := "https://93.184.216.34/v1"
	customChannel.BaseURL = &baseURL
	require.NoError(t, model.DB.Create(customChannel).Error)

	body := fmt.Sprintf(`{"title":"t","channel_id":%d,"models":[{"model":"gpt-4o","input_price":1,"output_price":2}],"packages":[{"id":"p1","quota":1000,"price":1,"duration_seconds":3600}]}`, customChannel.Id)
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", body, userId)
	CreateMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var listing model.MarketplaceListing
	require.NoError(t, model.DB.Where("channel_id = ?", customChannel.Id).First(&listing).Error)
	assert.Equal(t, constant.MarketplaceUpstreamModeCustom, listing.UpstreamMode,
		"a custom channel may not be packaged as an official listing")
}

// C1: D9 stays in force for custom channels. A seller may supply base_url, but
// no override/header/setting field may appear in the request body at all.
func TestMarketplaceSellerCustomChannelStillRejectsOverrideFields(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	for _, field := range []string{
		"model_mapping", "param_override", "header_override", "setting",
		"status_code_mapping", "auto_ban", "group", "owner_user_id", "trust_level",
	} {
		t.Run(field, func(t *testing.T) {
			body := fmt.Sprintf(
				`{"type":1,"key":"sk-a","models":"gpt-4o","name":"c","upstream_mode":"custom","base_url":"https://93.184.216.34","%s":"x"}`,
				field)
			ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/channels", body, userId)
			AddMarketplaceSellerChannel(ctx)
			success, message := decodeMarketplaceResponse(t, recorder)
			assert.False(t, success, "field %s must be rejected", field)
			assert.NotEmpty(t, message)
		})
	}
}

// C1: publishing a custom listing must not be possible while the operator has
// the custom switch off, even for a listing that already exists.
func TestMarketplaceSellerPublishCustomListingRequiresCustomSwitch(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, false)

	baseURL := "https://93.184.216.34/v1"
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelCustom, BaseURL: &baseURL,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeCustom,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/marketplace/seller/listings/%d/publish", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success)
	assert.NotEmpty(t, message)

	var reloaded model.MarketplaceListing
	require.NoError(t, model.DB.First(&reloaded, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusDraft, reloaded.Status)
}

// C1: the channel test (and therefore the publish probe) must run custom
// channels through the same SSRF protection as a relay request. A custom channel
// pointed at a loopback address must fail its test instead of reaching the local
// service.
func TestMarketplaceChannelTestUsesSSRFProtectionForCustomChannels(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer local.Close()

	// httptest listens on 127.0.0.1; the custom channel points straight at it.
	baseURL := local.URL
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "custom", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelCustom, BaseURL: &baseURL,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	result := testChannel(context.Background(), channel, userId, "gpt-4o", "", false)
	require.Error(t, result.localErr, "a loopback custom upstream must not pass the channel test")

	// The same address is reachable for a platform channel, proving the failure
	// comes from the custom-channel SSRF policy rather than from the stub.
	channel.TrustLevel = constant.ChannelTrustLevelPlatform
	result = testChannel(context.Background(), channel, userId, "gpt-4o", "", false)
	require.NoError(t, result.localErr)
}

// TestMarketplaceSellerChannelModelDiscovery covers the seller-side upstream
// model discovery endpoint: it reads the saved channel, so the key never leaves
// the gateway, and it returns the upstream model names. Custom channels keep the
// marketplace SSRF policy, and a failure never echoes the key back.
func TestMarketplaceSellerChannelModelDiscovery(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`))
	}))
	t.Cleanup(upstream.Close)

	officialBaseURL := upstream.URL
	official := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-official-secret", Name: "official", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial, BaseURL: &officialBaseURL,
	}
	require.NoError(t, model.DB.Create(official).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/channels/%d/fetch_models", official.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(official.Id)}}
	FetchMarketplaceSellerChannelModels(ctx)

	var response struct {
		Success bool     `json:"success"`
		Message string   `json:"message"`
		Data    []string `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success, response.Message)
	assert.Equal(t, []string{"gpt-4o", "gpt-4o-mini"}, response.Data)
	assert.NotContains(t, recorder.Body.String(), "sk-official-secret")

	// The custom channel points at the same loopback stub, but the marketplace
	// custom client must refuse it before the request leaves the gateway.
	customBaseURL := upstream.URL
	custom := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-custom-secret", Name: "custom", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelCustom, BaseURL: &customBaseURL,
	}
	require.NoError(t, model.DB.Create(custom).Error)

	ctx, recorder = marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/channels/%d/fetch_models", custom.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(custom.Id)}}
	FetchMarketplaceSellerChannelModels(ctx)

	success, message := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a loopback custom upstream must not be fetched")
	assert.NotEmpty(t, message)
	assert.NotContains(t, message, "sk-custom-secret")
	assert.NotContains(t, recorder.Body.String(), "sk-custom-secret")
}

// TestMarketplaceCustomChannelEndpointGate pins the C2 endpoint rule: a custom
// marketplace channel prices text input/output tokens only, so non-text relay
// formats must be refused before dispatch instead of falling back to platform
// pricing. Official listings keep every endpoint.
func TestMarketplaceCustomChannelEndpointGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	custom := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, TrustLevel: constant.ChannelTrustLevelCustom}

	gate := func(path string, format types.RelayFormat, channel *model.Channel, orderId int) *types.NewAPIError {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
		common.SetContextKey(ctx, constant.ContextKeyChannelTrustLevel, channel.TrustLevel)
		return rejectUnsupportedMarketplaceCustomEndpoint(ctx, &relaycommon.RelayInfo{MarketplaceOrderId: orderId}, format, channel)
	}

	assert.Nil(t, gate("/v1/chat/completions", types.RelayFormatOpenAI, custom, 1))

	anthropic := &model.Channel{Id: 2, Type: constant.ChannelTypeAnthropic, TrustLevel: constant.ChannelTrustLevelCustom}
	assert.Nil(t, gate("/v1/messages", types.RelayFormatClaude, anthropic, 1))
	// A Claude-format request on a non-Anthropic custom channel has no defined
	// text protocol to count.
	require.NotNil(t, gate("/v1/messages", types.RelayFormatClaude, custom, 1))

	gemini := &model.Channel{Id: 3, Type: constant.ChannelTypeGemini, TrustLevel: constant.ChannelTrustLevelCustom}
	assert.Nil(t, gate("/v1beta/models/gemini-2.0-flash:generateContent", types.RelayFormatGemini, gemini, 1))
	require.NotNil(t, gate("/v1beta/models/gemini-embedding-001:embedContent", types.RelayFormatGemini, gemini, 1))
	require.NotNil(t, gate("/v1beta/models/gemini-2.0-flash:generateContent", types.RelayFormatGemini, custom, 1))

	for _, format := range []types.RelayFormat{
		types.RelayFormatOpenAIImage,
		types.RelayFormatEmbedding,
		types.RelayFormatRerank,
		types.RelayFormatOpenAIAudio,
		types.RelayFormatOpenAIRealtime,
		types.RelayFormatOpenAIResponsesCompaction,
		types.RelayFormatOpenAIAlphaSearch,
	} {
		gateErr := gate("/v1/whatever", format, custom, 1)
		require.NotNil(t, gateErr, "format %s must be rejected on a custom channel", format)
		assert.Equal(t, http.StatusBadRequest, gateErr.StatusCode)
		assert.Contains(t, gateErr.Error(), "仅支持文本对话类端点")
	}

	// An official listing keeps every endpoint, and a custom channel outside a
	// marketplace order is not gated at all.
	official := &model.Channel{Id: 4, Type: constant.ChannelTypeOpenAI, TrustLevel: constant.ChannelTrustLevelOfficial}
	assert.Nil(t, gate("/v1/images/generations", types.RelayFormatOpenAIImage, official, 1))
	assert.Nil(t, gate("/v1/embeddings", types.RelayFormatEmbedding, custom, 0))
}
