package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
		&model.MarketplaceListing{}, &model.SubscriptionPlan{}, &model.SubscriptionPlanModel{}, &model.MarketplaceDispute{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{}, &model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{},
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

func TestOwnedChannelManagementDatabaseMatrix(t *testing.T) {
	engines := []struct {
		name      string
		dialector gorm.Dialector
	}{
		{"SQLite", sqlite.Open(filepath.Join(t.TempDir(), "owned-channels.db"))},
	}
	if dsn := os.Getenv("TEST_MYSQL_DSN"); dsn != "" {
		engines = append(engines, struct {
			name      string
			dialector gorm.Dialector
		}{"MySQL", mysql.Open(dsn)})
	}
	if dsn := os.Getenv("TEST_POSTGRES_DSN"); dsn != "" {
		engines = append(engines, struct {
			name      string
			dialector gorm.Dialector
		}{"PostgreSQL", postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})})
	}
	for _, engine := range engines {
		t.Run(engine.name, func(t *testing.T) {
			previousDB, previousLogDB := model.DB, model.LOG_DB
			previousRedis := common.RedisEnabled
			common.RedisEnabled = false
			previousMainType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
			dbType := common.DatabaseTypeSQLite
			if engine.name == "MySQL" {
				dbType = common.DatabaseTypeMySQL
			}
			if engine.name == "PostgreSQL" {
				dbType = common.DatabaseTypePostgreSQL
			}
			common.SetMainDatabaseType(dbType)
			common.SetLogDatabaseType(dbType)
			model.ConfigureCommonColumns()
			db, err := gorm.Open(engine.dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			model.DB, model.LOG_DB = db, db
			t.Cleanup(func() {
				model.DB, model.LOG_DB = previousDB, previousLogDB
				common.RedisEnabled = previousRedis
				common.SetMainDatabaseType(previousMainType)
				common.SetLogDatabaseType(previousLogType)
				model.ConfigureCommonColumns()
				require.NoError(t, sqlDB.Close())
			})
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}, &model.Log{}, &model.AuditLog{}, &model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.SubscriptionPlan{}))
			seller := model.User{Username: "owned-channel-user", Password: "x", AffCode: "OWNEDCHANNEL", Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&seller).Error)
			t.Cleanup(func() { require.NoError(t, db.Unscoped().Where("id = ?", seller.Id).Delete(&model.User{}).Error) })
			peerTag := "same-tag"
			peer := model.Channel{Type: 1, Name: "peer", Key: "peer-secret", Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled, OwnerUserId: seller.Id + 1000, Tag: &peerTag}
			platform := model.Channel{Type: 1, Name: "platform", Key: "platform-secret", Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled, Tag: &peerTag}
			require.NoError(t, db.Create(&peer).Error)
			require.NoError(t, db.Create(&platform).Error)
			gin.SetMode(gin.TestMode)
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set("id", seller.Id)
				c.Set("role", common.RoleCommonUser)
				c.Set("username", seller.Username)
				c.Next()
			}, OwnedChannelAccess)
			router.POST("/channels", AddChannel)
			router.GET("/channels", GetOwnedChannels)
			router.GET("/channels/:id", GetChannel)
			router.PUT("/channels", UpdateChannel)
			router.POST("/channels/status/batch", BatchUpdateChannelStatus)
			router.POST("/channels/copy/:id", CopyChannel)
			router.POST("/channels/batch/tag", BatchSetChannelTag)
			router.POST("/channels/tag/disabled", OwnedChannelBulkAction)
			router.PUT("/channels/tag", OwnedChannelBulkAction)
			router.GET("/channels/tag/models", OwnedChannelBulkAction)
			router.DELETE("/channels/:id", DeleteChannel)
			router.DELETE("/channels/disabled", OwnedChannelBulkAction)
			router.POST("/channels/multi_key/manage", ManageMultiKeys)
			create := httptest.NewRecorder()
			router.ServeHTTP(create, httptest.NewRequest(http.MethodPost, "/channels", strings.NewReader(fmt.Sprintf(`{"mode":"multi_to_single","multi_key_mode":"polling","channel":{"type":1,"name":"owned","key":"owner-key-a\nowner-key-b","models":"gpt-4o","base_url":"https://93.184.216.34","tag":"same-tag","owner_user_id":%d,"trust_level":0,"model_mapping":"{\"alias\":\"gpt-4o\"}","param_override":"{\"temperature\":0}","header_override":"{\"X-Test\":\"value\"}"}}`, peer.OwnerUserId))))
			success, message := decodeMarketplaceResponse(t, create)
			require.True(t, success, message)
			var owned model.Channel
			require.NoError(t, db.Where("name = ? AND owner_user_id = ?", "owned", seller.Id).First(&owned).Error)
			assert.Equal(t, seller.Id, owned.OwnerUserId)
			assert.Equal(t, constant.ChannelTrustLevelCustom, owned.TrustLevel)
			assert.Empty(t, owned.Group)
			assert.Equal(t, model.ChannelResourceScopePersonal, owned.ResourceScope)
			var exposed int64
			require.NoError(t, db.Model(&model.Ability{}).Where(clause.Eq{Column: "channel_id", Value: owned.Id}).Where(clause.Eq{Column: "group", Value: "default"}).Count(&exposed).Error)
			assert.Zero(t, exposed)
			assert.True(t, owned.ChannelInfo.IsMultiKey)
			assert.Equal(t, 2, owned.ChannelInfo.MultiKeySize)
			assert.JSONEq(t, `{"temperature":0}`, *owned.ParamOverride)
			ids := []int{peer.Id, platform.Id, owned.Id}
			t.Cleanup(func() {
				var all []int
				require.NoError(t, db.Model(&model.Channel{}).Where("owner_user_id = ?", seller.Id).Pluck("id", &all).Error)
				all = append(all, ids...)
				require.NoError(t, db.Where("channel_id IN ?", all).Delete(&model.Ability{}).Error)
				require.NoError(t, db.Where("id IN ?", all).Delete(&model.Channel{}).Error)
			})
			list := httptest.NewRecorder()
			router.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/channels", nil))
			var response struct {
				Success bool
				Data    struct {
					Items []model.Channel
					Total int64
				}
			}
			require.NoError(t, common.Unmarshal(list.Body.Bytes(), &response))
			require.True(t, response.Success)
			require.Len(t, response.Data.Items, 1)
			assert.Equal(t, owned.Id, response.Data.Items[0].Id)
			assert.Empty(t, response.Data.Items[0].Key)
			assert.EqualValues(t, 1, response.Data.Total)

			sdkChannel := httptest.NewRecorder()
			router.ServeHTTP(sdkChannel, httptest.NewRequest(http.MethodPost, "/channels", strings.NewReader(fmt.Sprintf(`{"mode":"single","channel":{"type":%d,"name":"owned-aws","key":"access|secret|us-east-1","models":"claude"}}`, constant.ChannelTypeAws))))
			success, message = decodeMarketplaceResponse(t, sdkChannel)
			require.True(t, success, message)
			var sdkOwned model.Channel
			require.NoError(t, db.Where("name = ? AND owner_user_id = ?", "owned-aws", seller.Id).First(&sdkOwned).Error)
			assert.Equal(t, seller.Id, sdkOwned.OwnerUserId)
			for _, id := range []int{peer.Id, platform.Id} {
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/channels/%d", id), nil))
				assert.Equal(t, http.StatusNotFound, recorder.Code)
				assert.NotContains(t, recorder.Body.String(), "secret")
			}
			mixed := httptest.NewRecorder()
			router.ServeHTTP(mixed, httptest.NewRequest(http.MethodPost, "/channels/status/batch", strings.NewReader(fmt.Sprintf(`{"ids":[%d,%d],"status":2}`, owned.Id, peer.Id))))
			assert.Equal(t, http.StatusNotFound, mixed.Code)
			var untouched model.Channel
			require.NoError(t, db.First(&untouched, owned.Id).Error)
			assert.Equal(t, owned.Status, untouched.Status)
			update := httptest.NewRecorder()
			router.ServeHTTP(update, httptest.NewRequest(http.MethodPut, "/channels", strings.NewReader(fmt.Sprintf(`{"id":%d,"name":"renamed","owner_user_id":%d,"trust_level":0,"param_override":"{\"temperature\":0.5}"}`, owned.Id, peer.OwnerUserId))))
			success, message = decodeMarketplaceResponse(t, update)
			require.True(t, success, message)
			require.NoError(t, db.First(&untouched, owned.Id).Error)
			assert.Equal(t, seller.Id, untouched.OwnerUserId)
			assert.Equal(t, "renamed", untouched.Name)
			assert.JSONEq(t, `{"temperature":0.5}`, *untouched.ParamOverride)

			// Legacy abilities may still contain a platform group. Ownership must win
			// even before a user edits the channel or rebuilds its abilities.
			require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", platform.Id).Update("models", "gpt-4o,ownership-routing-probe").Error)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "ownership-routing-probe", ChannelId: owned.Id, Enabled: true}).Error)
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "ownership-routing-probe", ChannelId: platform.Id, Enabled: true}).Error)
			routed, err := model.GetChannel("default", "ownership-routing-probe", 0, nil)
			require.NoError(t, err)
			require.NotNil(t, routed)
			assert.Equal(t, platform.Id, routed.Id)
			keys := httptest.NewRecorder()
			router.ServeHTTP(keys, httptest.NewRequest(http.MethodPost, "/channels/multi_key/manage", strings.NewReader(fmt.Sprintf(`{"channel_id":%d,"action":"get_key_status"}`, owned.Id))))
			success, message = decodeMarketplaceResponse(t, keys)
			require.True(t, success, message)
			copy := httptest.NewRecorder()
			router.ServeHTTP(copy, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/channels/copy/%d", owned.Id), nil))
			success, message = decodeMarketplaceResponse(t, copy)
			require.True(t, success, message)

			invalidTag := httptest.NewRecorder()
			router.ServeHTTP(invalidTag, httptest.NewRequest(http.MethodPut, "/channels/tag", strings.NewReader(`{"tag":"same-tag","param_override":"{"}`)))
			success, _ = decodeMarketplaceResponse(t, invalidTag)
			assert.False(t, success)
			advancedTag := httptest.NewRecorder()
			router.ServeHTTP(advancedTag, httptest.NewRequest(http.MethodPut, "/channels/tag", strings.NewReader(`{"tag":"same-tag","param_override":"{\"temperature\":0.25}","header_override":"{\"X-Owner\":\"yes\"}"}`)))
			success, message = decodeMarketplaceResponse(t, advancedTag)
			require.True(t, success, message)
			untouched = model.Channel{}
			require.NoError(t, db.First(&untouched, owned.Id).Error)
			assert.JSONEq(t, `{"temperature":0.25}`, *untouched.ParamOverride)
			tagModels := httptest.NewRecorder()
			router.ServeHTTP(tagModels, httptest.NewRequest(http.MethodGet, "/channels/tag/models?tag=same-tag", nil))
			var modelsResponse struct {
				Success bool
				Data    string
			}
			require.NoError(t, common.Unmarshal(tagModels.Body.Bytes(), &modelsResponse))
			assert.Equal(t, "gpt-4o", modelsResponse.Data)
			listing := model.MarketplaceListing{SellerId: seller.Id, ChannelId: owned.Id, Title: "owned listing", Status: constant.MarketplaceListingStatusDraft, Models: `[{"model":"gpt-4o","input_price":1,"output_price":2}]`}
			require.NoError(t, db.Create(&listing).Error)
			t.Cleanup(func() { require.NoError(t, db.Delete(&model.MarketplaceListing{}, listing.Id).Error) })
			blockedDelete := httptest.NewRecorder()
			router.ServeHTTP(blockedDelete, httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/channels/%d", owned.Id), nil))
			success, _ = decodeMarketplaceResponse(t, blockedDelete)
			assert.False(t, success)
			require.NoError(t, db.First(&untouched, owned.Id).Error)
			var version string
			if engine.name == "SQLite" {
				require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
			} else {
				require.NoError(t, db.Raw("SELECT version()").Scan(&version).Error)
			}
			t.Logf("database version: %s", version)
			modelsUpdate := httptest.NewRecorder()
			router.ServeHTTP(modelsUpdate, httptest.NewRequest(http.MethodPut, "/channels", strings.NewReader(fmt.Sprintf(`{"id":%d,"models":"gpt-4o-mini"}`, owned.Id))))
			success, message = decodeMarketplaceResponse(t, modelsUpdate)
			require.True(t, success, message)
			require.NoError(t, db.First(&listing, listing.Id).Error)
			assert.JSONEq(t, `[]`, listing.Models)
			tag := httptest.NewRecorder()
			router.ServeHTTP(tag, httptest.NewRequest(http.MethodPost, "/channels/tag/disabled", strings.NewReader(`{"tag":"same-tag"}`)))
			success, message = decodeMarketplaceResponse(t, tag)
			require.True(t, success, message)
			untouched = model.Channel{}
			require.NoError(t, db.First(&untouched, peer.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, untouched.Status)
			untouched = model.Channel{}
			require.NoError(t, db.First(&untouched, platform.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, untouched.Status)
		})
	}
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

// TestMarketplaceSellerListingCrossUserAccessIsNotFound covers the listing side of
// the same IDOR class the channel test covers. A listing id is small and guessable, so
// the handlers must scope every lookup to the authenticated seller and answer "not
// found" rather than "forbidden" — a distinct refusal would confirm that somebody
// else's listing exists at that id.
func TestMarketplaceSellerListingCrossUserAccessIsNotFound(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	other := model.User{Username: "listing-other", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AffCode: "MKTOTHERL"}
	require.NoError(t, model.DB.Create(&other).Error)

	foreign := &model.MarketplaceListing{
		SellerId: other.Id, ChannelId: 9001, Title: "foreign listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":3600,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(foreign).Error)

	for _, tc := range []struct {
		name string
		run  func(ctx *gin.Context)
	}{
		{"detail", func(ctx *gin.Context) { GetMarketplaceSellerListing(ctx) }},
		{"update", func(ctx *gin.Context) { UpdateMarketplaceSellerListing(ctx) }},
		{"publish", func(ctx *gin.Context) { PublishMarketplaceSellerListing(ctx) }},
		{"pause", func(ctx *gin.Context) { PauseMarketplaceSellerListing(ctx) }},
		{"delete", func(ctx *gin.Context) { DeleteMarketplaceSellerListing(ctx) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, recorder := marketplaceRequestContext(http.MethodPost,
				fmt.Sprintf("/api/user/marketplace/listings/%d", foreign.Id), `{}`, userId)
			ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(foreign.Id)}}
			tc.run(ctx)
			success, _ := decodeMarketplaceResponse(t, recorder)
			assert.False(t, success, "another seller's listing must not be reachable")

			// The refusal must not have changed anything about the foreign listing.
			var reloaded model.MarketplaceListing
			require.NoError(t, model.DB.First(&reloaded, foreign.Id).Error)
			assert.Equal(t, other.Id, reloaded.SellerId)
			assert.Equal(t, "foreign listing", reloaded.Title)
			assert.Equal(t, constant.MarketplaceListingStatusActive, reloaded.Status)
		})
	}

	// A seller may still reach their own listing, so the refusal is scoping.
	own := &model.MarketplaceListing{
		SellerId: userId, ChannelId: 9002, Title: "own listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":3600,"price":90}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(own).Error)
	ctx, recorder := marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/user/marketplace/listings/%d", own.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(own.Id)}}
	GetMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	assert.True(t, success, message)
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

func TestMarketplaceSellerChannelUpdateReportsListingImpactAndPausesWhenLastPricedModelRemoved(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Group: "default",
		Type:  constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o,gpt-4o-mini",
		Status: common.ChannelStatusEnabled, OwnerUserId: userId,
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
	require.NoError(t, channel.UpdateAbilities(model.DB))

	ctx, recorder := marketplaceRequestContext(http.MethodPut,
		fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id),
		`{"models":"gpt-4o-mini","name":"a"}`, userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	UpdateMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var response struct {
		Data marketplaceChannelResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.Data.ListingImpact)
	assert.Equal(t, listing.Id, response.Data.ListingId)
	assert.Equal(t, []string{"gpt-4o"}, response.Data.ListingImpact.RemovedModels)
	assert.True(t, response.Data.ListingImpact.AutoPaused)
	assert.Equal(t, constant.MarketplaceListingStatusActive, response.Data.ListingImpact.StatusBefore)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, response.Data.ListingImpact.StatusAfter)

	var updatedListing model.MarketplaceListing
	require.NoError(t, model.DB.First(&updatedListing, listing.Id).Error)
	assert.Equal(t, `[]`, updatedListing.Models)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, updatedListing.Status)
	assert.NotZero(t, updatedListing.PausedTime)

	var updatedChannel model.Channel
	require.NoError(t, model.DB.First(&updatedChannel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, updatedChannel.Status,
		"auto-pausing the listing must not disable the seller's own channel")
	assert.Equal(t, "default", updatedChannel.Group,
		"the owner's configured group is never rewritten to a marketplace group")
	// Only the marketplace route is withdrawn; the seller's private route stays.
	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1)
	assert.Equal(t, constant.OwnedGroup(userId, "default"), abilities[0].Group)
	assert.True(t, abilities[0].Enabled)
}

func TestMarketplaceSellerChannelUpdateKeepsListingActiveWhenPricedModelsRemain(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o,gpt-4o-mini",
		Status: common.ChannelStatusEnabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2},{"model":"gpt-4o-mini","input_price":3,"output_price":4}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
		PausedTime:   1234,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPut,
		fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id),
		`{"models":"gpt-4o-mini"}`, userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	UpdateMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var updated model.MarketplaceListing
	require.NoError(t, model.DB.First(&updated, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusActive, updated.Status)
	assert.Equal(t, int64(1234), updated.PausedTime, "model edits must not reset the pause/refund timer")
	assert.Contains(t, updated.Models, "gpt-4o-mini")
	assert.NotContains(t, updated.Models, `"model":"gpt-4o"`)
}

func TestMarketplaceSellerChannelUpdateRollsBackWhenListingModelDataIsInvalid(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o,gpt-4o-mini",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `invalid`,
		Packages:     `[]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPut,
		fmt.Sprintf("/api/marketplace/seller/channels/%d", channel.Id),
		`{"models":"gpt-4o-mini"}`, userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	UpdateMarketplaceSellerChannel(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success)

	var unchanged model.Channel
	require.NoError(t, model.DB.First(&unchanged, channel.Id).Error)
	assert.Equal(t, "gpt-4o,gpt-4o-mini", unchanged.Models)
}

func TestMarketplaceSellerChannelDeleteRequiresNoListing(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o", Group: "default",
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

// TestMarketplaceSellerListingPackageModes covers the three package modes on
// the seller write path: the accepted shapes, the mutual-exclusion rejects, the
// zero-price time reject and the new per-mode limits.
func TestMarketplaceSellerListingPackageModes(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	settings := marketplace_setting.GetMarketplaceSetting()
	models := `[{"model":"gpt-4o","input_price":0,"output_price":0}]`

	createListing := func(t *testing.T, packages string) (bool, string) {
		t.Helper()
		body := fmt.Sprintf(`{"title":"t","channel_id":%d,"models":%s,"packages":%s}`,
			channel.Id, models, packages)
		ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", body, userId)
		CreateMarketplaceSellerListing(ctx)
		success, message := decodeMarketplaceResponse(t, recorder)
		if success {
			var listing model.MarketplaceListing
			require.NoError(t, model.DB.Where("seller_id = ?", userId).First(&listing).Error)
			t.Cleanup(func() { require.NoError(t, model.DB.Delete(&model.MarketplaceListing{}, listing.Id).Error) })
		}
		return success, message
	}

	t.Run("accepted modes are stored with an explicit mode", func(t *testing.T) {
		success, message := createListing(t,
			`[{"id":"legacy","quota":100,"duration_seconds":3600,"price":10},
			  {"id":"tok","mode":"tokens","total_tokens":50000,"price":20},
			  {"id":"tm","mode":"time","duration_seconds":7200,"price":30,"max_requests_per_minute":100,"max_concurrency":5}]`)
		require.True(t, success, message)

		var listing model.MarketplaceListing
		require.NoError(t, model.DB.Where("seller_id = ?", userId).First(&listing).Error)
		packages, err := model.ParseListingPackages(listing.Packages)
		require.NoError(t, err)
		require.Len(t, packages, 3)
		// The legacy package without a mode is normalized to an explicit quota.
		assert.Equal(t, constant.MarketplacePackageModeQuota, packages[0].Mode)
		assert.Equal(t, constant.MarketplacePackageModeTokens, packages[1].Mode)
		assert.Equal(t, constant.MarketplacePackageModeTime, packages[2].Mode)
		assert.Equal(t, int64(50000), packages[1].TotalTokens)
		assert.Equal(t, 100, packages[2].MaxRequestsPerMinute)
		assert.Equal(t, 5, packages[2].MaxConcurrency)
	})

	for _, tc := range []struct {
		name     string
		packages string
	}{
		{"unknown mode", `[{"id":"p","mode":"bytes","total_tokens":10,"price":1}]`},
		{"zero-price time", `[{"id":"p","mode":"time","duration_seconds":60,"price":0}]`},
		{"tokens with a duration", `[{"id":"p","mode":"tokens","total_tokens":10,"duration_seconds":60,"price":1}]`},
		{"tokens with a quota", `[{"id":"p","mode":"tokens","total_tokens":10,"quota":100,"price":1}]`},
		{"time with a quota", `[{"id":"p","mode":"time","duration_seconds":60,"quota":100,"price":1}]`},
		{"quota with tokens", `[{"id":"p","mode":"quota","quota":10,"duration_seconds":60,"total_tokens":5,"price":1}]`},
		{"tokens over max_package_tokens", fmt.Sprintf(
			`[{"id":"p","mode":"tokens","total_tokens":%d,"price":1}]`, settings.MaxPackageTokens+1)},
		{"time rate over the platform cap", fmt.Sprintf(
			`[{"id":"p","mode":"time","duration_seconds":60,"price":1,"max_requests_per_minute":%d}]`,
			settings.MaxPackageRequestsPerMinute+1)},
		{"time concurrency over the platform cap", fmt.Sprintf(
			`[{"id":"p","mode":"time","duration_seconds":60,"price":1,"max_concurrency":%d}]`,
			settings.MaxPackageMaxConcurrency+1)},
		{"duplicate ids", `[{"id":"p","mode":"tokens","total_tokens":10,"price":1},
			{"id":"p","mode":"time","duration_seconds":60,"price":1}]`},
	} {
		t.Run("rejected/"+tc.name, func(t *testing.T) {
			success, _ := createListing(t, tc.packages)
			assert.False(t, success)
		})
	}

	// A listing whose packages are only tokens/time is publishable: the model
	// table is still required to name which models are for sale, but no positive
	// legacy unit price is demanded for the new modes.
	t.Run("new-mode-only listing keeps a required model table", func(t *testing.T) {
		body := fmt.Sprintf(`{"title":"nm","channel_id":%d,
			"models":%s,
			"packages":[{"id":"tok","mode":"tokens","total_tokens":1000,"price":5}]}`, channel.Id, models)
		ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", body, userId)
		CreateMarketplaceSellerListing(ctx)
		success, message := decodeMarketplaceResponse(t, recorder)
		require.True(t, success, message)

		// An empty model table is still refused.
		emptyBody := fmt.Sprintf(`{"title":"nm2","channel_id":%d,"models":[],
			"packages":[{"id":"tok","mode":"tokens","total_tokens":1000,"price":5}]}`, channel.Id)
		ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/marketplace/seller/listings", emptyBody, userId)
		CreateMarketplaceSellerListing(ctx)
		success, _ = decodeMarketplaceResponse(t, recorder)
		assert.False(t, success, "a listing still needs at least one model")
	})
}

func TestMarketplaceSellerPublishPauseAbilityLifecycle(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	channel := &model.Channel{
		Group: "default",
		Type:  constant.ChannelTypeOpenAI, Key: "sk-a", Name: "a", Models: "gpt-4o",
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
		Updates(map[string]any{"base_url": ownedMarketplaceStubURL(t, stub), "key": "sk-stub"}).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/marketplace/seller/listings/%d/publish", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	group := constant.MarketplaceGroup(listing.Id)
	ownedGroup := constant.OwnedGroup(userId, "default")
	var reloaded model.Channel
	require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
	assert.Equal(t, "default", reloaded.Group,
		"publishing must not rewrite the group the owner configured")
	assert.Equal(t, common.ChannelStatusEnabled, reloaded.Status)

	// Publishing adds the marketplace routing group next to the owner's private
	// group, so the seller keeps the self-use route while the listing is live.
	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 2)
	abilitiesByGroup := map[string]model.Ability{}
	for _, ability := range abilities {
		abilitiesByGroup[ability.Group] = ability
	}
	marketplaceAbility, ok := abilitiesByGroup[group]
	require.True(t, ok, "publish must create the marketplace routing ability")
	assert.Equal(t, "gpt-4o", marketplaceAbility.Model)
	assert.True(t, marketplaceAbility.Enabled)
	ownedAbility, ok := abilitiesByGroup[ownedGroup]
	require.True(t, ok, "publish must keep the owner's private routing ability")
	assert.True(t, ownedAbility.Enabled, "self-use must stay enabled while published")

	var reloadedListing model.MarketplaceListing
	require.NoError(t, model.DB.First(&reloadedListing, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusActive, reloadedListing.Status)

	// Pause withdraws the marketplace route. The channel stays enabled so the
	// seller's own tokens keep working, and only the marketplace ability goes
	// away; the private group survives.
	ctx, recorder = marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/marketplace/seller/listings/%d/pause", listing.Id), "", userId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PauseMarketplaceSellerListing(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1, "pausing must remove the marketplace route")
	assert.Equal(t, ownedGroup, abilities[0].Group)
	assert.True(t, abilities[0].Enabled, "pausing a listing must not disable self-use")
	require.NoError(t, model.DB.First(&reloaded, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, reloaded.Status,
		"pausing a listing must not disable the channel itself")
	require.NoError(t, model.DB.First(&reloadedListing, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, reloadedListing.Status)
	assert.NotZero(t, reloadedListing.PausedTime)
}

// TestMarketplaceSellerResumeRevalidatesAndRestoresTheRoute covers the second half
// of the pause/resume cycle, which the lifecycle test above leaves untested. The plan
// requires that relisting re-validates: a listing that was paused while its upstream
// was healthy must not be able to come back on the strength of its earlier approval
// if the channel has since stopped working, and when it is healthy again the
// marketplace route must return while self-use was never interrupted.
func TestMarketplaceSellerResumeRevalidatesAndRestoresTheRoute(t *testing.T) {
	previousMemoryCache := common.MemoryCacheEnabled
	t.Cleanup(func() {
		common.MemoryCacheEnabled = previousMemoryCache
		model.InitChannelCache()
	})
	userId := setupMarketplaceSellerTest(t)
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-resume", Name: "resume", Models: "gpt-4o", Group: "default",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: userId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := model.MarketplaceListing{
		SellerId: userId, ChannelId: channel.Id, Title: "resume",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	stub := newMarketplaceChannelStub(t)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Updates(map[string]any{"base_url": ownedMarketplaceStubURL(t, stub), "key": "sk-stub"}).Error)

	marketplaceGroup := constant.MarketplaceGroup(listing.Id)
	ownedGroup := constant.OwnedGroup(userId, "default")
	assertCachedRoute := func(group string, wantChannel bool) {
		t.Helper()
		selected, err := model.GetRandomSatisfiedChannel(group, "gpt-4o", 0, nil)
		require.NoError(t, err)
		if wantChannel {
			require.NotNil(t, selected, "expected a cached route for group %q", group)
			assert.Equal(t, channel.Id, selected.Id)
			return
		}
		assert.Nil(t, selected, "group %q must have no cached route", group)
	}

	publish := func() (bool, string) {
		ctx, recorder := marketplaceRequestContext(http.MethodPost,
			fmt.Sprintf("/api/marketplace/seller/listings/%d/publish", listing.Id), "", userId)
		ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
		PublishMarketplaceSellerListing(ctx)
		return decodeMarketplaceResponse(t, recorder)
	}
	pause := func() {
		ctx, recorder := marketplaceRequestContext(http.MethodPost,
			fmt.Sprintf("/api/marketplace/seller/listings/%d/pause", listing.Id), "", userId)
		ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
		PauseMarketplaceSellerListing(ctx)
		success, message := decodeMarketplaceResponse(t, recorder)
		require.True(t, success, message)
	}

	success, message := publish()
	require.True(t, success, message)
	assertCachedRoute(marketplaceGroup, true)
	assertCachedRoute(ownedGroup, true)
	pause()
	assertCachedRoute(marketplaceGroup, false)
	assertCachedRoute(ownedGroup, true)
	model.InitChannelCache()
	assertCachedRoute(marketplaceGroup, false)
	assertCachedRoute(ownedGroup, true)

	var listingRow model.MarketplaceListing
	require.NoError(t, model.DB.First(&listingRow, listing.Id).Error)
	require.Equal(t, constant.MarketplaceListingStatusPaused, listingRow.Status)

	// The upstream is now broken: relisting must be refused rather than trusted on
	// the strength of the earlier publish.
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Update("base_url", "http://127.0.0.1:1").Error)
	success, _ = publish()
	require.False(t, success, "relisting must re-run the channel test, not reuse the earlier approval")
	require.NoError(t, model.DB.First(&listingRow, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, listingRow.Status,
		"a refused relisting must leave the listing paused")

	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	for _, ability := range abilities {
		assert.False(t, constant.IsMarketplaceGroup(ability.Group),
			"a paused listing must not expose a marketplace route")
	}

	// Restoring the upstream lets it come back, and the marketplace route returns.
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Update("base_url", ownedMarketplaceStubURL(t, stub)).Error)
	success, message = publish()
	require.True(t, success, message)
	assertCachedRoute(marketplaceGroup, true)
	assertCachedRoute(ownedGroup, true)
	model.InitChannelCache()
	assertCachedRoute(marketplaceGroup, true)
	assertCachedRoute(ownedGroup, true)

	require.NoError(t, model.DB.First(&listingRow, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusActive, listingRow.Status)
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	hasMarketplace := false
	for _, ability := range abilities {
		if constant.IsMarketplaceGroup(ability.Group) && ability.Enabled {
			hasMarketplace = true
		}
	}
	assert.True(t, hasMarketplace, "resuming must restore the marketplace route")

	// The channel is not disabled by any of this: pause touches only the listing.
	var reloadedChannel model.Channel
	require.NoError(t, model.DB.First(&reloadedChannel, channel.Id).Error)
	assert.NotEqual(t, common.ChannelStatusManuallyDisabled, reloadedChannel.Status,
		"pause and resume must not disable the seller's own channel")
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

type marketplaceStubTransport struct {
	target   *url.URL
	fallback http.RoundTripper
}

func (t marketplaceStubTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Host != "93.184.216.34" {
		return t.fallback.RoundTrip(request)
	}
	request = request.Clone(request.Context())
	address := *request.URL
	address.Scheme, address.Host = t.target.Scheme, t.target.Host
	request.URL = &address
	return http.DefaultTransport.RoundTrip(request)
}

// Only the public fixture address is redirected to the local upstream. Other
// destinations still exercise the real owned-channel protection.
func ownedMarketplaceStubURL(t *testing.T, server *httptest.Server) string {
	t.Helper()
	client, err := service.GetOwnedChannelHTTPClient(dto.ChannelSettings{})
	require.NoError(t, err)
	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	original := client.Transport
	client.Transport = marketplaceStubTransport{target, original}
	t.Cleanup(func() { client.Transport = original })
	return "http://93.184.216.34"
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
	channel.OwnerUserId = 0
	result = testChannel(context.Background(), channel, userId, "gpt-4o", "", false)
	require.NoError(t, result.localErr)
}

// TestMarketplaceSellerChannelModelDiscovery covers the seller-side upstream
// model discovery endpoint: it reads the saved channel, so the key never leaves
// the gateway, and it returns the upstream model names. Custom channels keep the
// marketplace SSRF policy, and a failure never echoes the key back.
func TestMarketplaceSellerChannelTestCanProbeOneModelWithoutLeakingCredentials(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"credential sk-seller-secret rejected"}}`))
	}))
	t.Cleanup(upstream.Close)
	baseURL := upstream.URL
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-seller-secret", Name: "test channel",
		Models: "gpt-4o,gpt-4o-mini", Status: common.ChannelStatusManuallyDisabled,
		OwnerUserId: userId, TrustLevel: constant.ChannelTrustLevelOfficial,
		BaseURL: &baseURL,
	}
	require.NoError(t, model.DB.Create(channel).Error)

	ctx, recorder := marketplaceRequestContext(
		http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/channels/%d/test?model=gpt-4o-mini", channel.Id),
		"",
		userId,
	)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	TestMarketplaceSellerChannel(ctx)

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			SuccessAll bool              `json:"success_all"`
			Results    map[string]string `json:"results"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.False(t, response.Data.SuccessAll)
	require.Len(t, response.Data.Results, 1)
	assert.Contains(t, response.Data.Results, "gpt-4o-mini")
	assert.NotContains(t, response.Data.Results["gpt-4o-mini"], "sk-seller-secret")
	assert.NotContains(t, recorder.Body.String(), "sk-seller-secret")

	ctx, recorder = marketplaceRequestContext(
		http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/channels/%d/test?model=not-in-channel", channel.Id),
		"",
		userId,
	)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(channel.Id)}}
	TestMarketplaceSellerChannel(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success)
	assert.NotEmpty(t, message)
}

func TestMarketplaceSellerChannelModelDiscovery(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"}]}`))
	}))
	t.Cleanup(upstream.Close)

	officialBaseURL := ownedMarketplaceStubURL(t, upstream)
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
	require.NoError(t, i18n.Init())
	setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.Create(&model.MarketplaceOrder{Id: 1, SnapshotVersion: 0}).Error)
	custom := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, TrustLevel: constant.ChannelTrustLevelCustom}

	gate := func(path string, format types.RelayFormat, channel *model.Channel, orderId int) *types.NewAPIError {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
		common.SetContextKey(ctx, constant.ContextKeyChannelTrustLevel, channel.TrustLevel)
		return rejectUnsupportedMarketplaceCustomEndpoint(ctx, &relaycommon.RelayInfo{MarketplaceOrderId: orderId}, format, channel)
	}

	missingOrderErr := gate("/v1/chat/completions", types.RelayFormatOpenAI, custom, 999)
	require.NotNil(t, missingOrderErr)
	assert.Equal(t, http.StatusForbidden, missingOrderErr.StatusCode, "missing order must fail closed")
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

	// Non-text endpoints are refused on a custom channel. The endpoint key is
	// derived from the real path, so each case carries the path it represents.
	for _, tc := range []struct {
		path   string
		format types.RelayFormat
	}{
		{"/v1/images/generations", types.RelayFormatOpenAIImage},
		{"/v1/embeddings", types.RelayFormatEmbedding},
		{"/v1/rerank", types.RelayFormatRerank},
		{"/v1/audio/speech", types.RelayFormatOpenAIAudio},
		{"/v1/moderations", types.RelayFormatOpenAI},
		{"/v1/whatever", types.RelayFormatOpenAI},
	} {
		gateErr := gate(tc.path, tc.format, custom, 1)
		require.NotNil(t, gateErr, "path %s must be rejected on a custom channel", tc.path)
		assert.Equal(t, http.StatusBadRequest, gateErr.StatusCode)
	}

	// An official listing keeps every endpoint, and a custom channel outside a
	// marketplace order is not gated at all.
	official := &model.Channel{Id: 4, Type: constant.ChannelTypeOpenAI, TrustLevel: constant.ChannelTrustLevelOfficial}
	assert.Nil(t, gate("/v1/images/generations", types.RelayFormatOpenAIImage, official, 1))
	// A request outside a marketplace order is not gated at all.
	assert.Nil(t, gate("/v1/embeddings", types.RelayFormatEmbedding, custom, 0))
}

// TestMarketplaceTokensModeEndpointGate pins the token-package endpoint rule: a
// tokens package is metered in normalized input+output tokens, so an endpoint
// that produces no token count (or a different unit) must be refused for every
// trust level, not only for custom upstreams. Otherwise a buyer could purchase a
// token package and consume an endpoint that never decrements it.
func TestMarketplaceTokensModeEndpointGate(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.Create(&model.MarketplaceOrder{Id: 1, SnapshotVersion: 0}).Error)
	// Deliberately an OFFICIAL channel: the tokens rule must not depend on trust.
	official := &model.Channel{Id: 1, Type: constant.ChannelTypeOpenAI, TrustLevel: constant.ChannelTrustLevelOfficial}

	// The OpenAI format is a broad category, so the path decides whether the
	// endpoint is token-metered.
	gateAt := func(path string, format types.RelayFormat, mode string, orderId int) *types.NewAPIError {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPost, path, nil)
		common.SetContextKey(ctx, constant.ContextKeyChannelTrustLevel, official.TrustLevel)
		return rejectUnsupportedMarketplaceCustomEndpoint(ctx, &relaycommon.RelayInfo{
			MarketplaceOrderId: orderId,
			MarketplaceMode:    mode,
		}, format, official)
	}
	// The endpoint key is derived from the real path (the format is a category,
	// not an endpoint), so each case carries the path it represents.
	gate := func(path string, format types.RelayFormat, mode string, orderId int) *types.NewAPIError {
		return gateAt(path, format, mode, orderId)
	}

	missingOrderErr := gateAt("/v1/chat/completions", types.RelayFormatOpenAI, constant.MarketplacePackageModeTokens, 999)
	require.NotNil(t, missingOrderErr)
	assert.Equal(t, http.StatusForbidden, missingOrderErr.StatusCode, "missing order must fail closed")

	// Token-metered text endpoints stay available on a tokens package. The
	// OpenAI-format entry is exercised with a real path, because that format is a
	// category rather than a single endpoint.
	assert.Nil(t, gateAt("/v1/chat/completions", types.RelayFormatOpenAI, constant.MarketplacePackageModeTokens, 1))
	for _, tc := range []struct {
		path   string
		format types.RelayFormat
	}{
		{"/v1/messages", types.RelayFormatClaude},
		{"/v1/responses", types.RelayFormatOpenAIResponses},
		{"/v1/alpha/search", types.RelayFormatOpenAIAlphaSearch},
	} {
		assert.Nil(t, gate(tc.path, tc.format, constant.MarketplacePackageModeTokens, 1),
			"a token-metered endpoint (%s) must stay sellable in a tokens package", tc.path)
	}

	// Realtime reports token usage, but there is no way to probe-verify the endpoint
	// before offering it for sale. The plan requires every sellable endpoint to have
	// real relay and ledger coverage first, so it stays out of the sellable range
	// rather than being sold on an unverified promise.
	require.NotContains(t, service.MarketplaceTokenMeteredEndpoints(), service.MarketplaceEndpointRealtime,
		"an endpoint with no probe path must not be advertised as sellable")

	// The Gemini format is selected by path shape, so it covers both generation and
	// embedding actions. Only generation is token-metered: the embedding handler
	// derives its "usage" by estimating tokens from the response body, and an
	// embedding response is a vector rather than text. A tokens package must not be
	// sold for it, or the buyer would be charged a fabricated amount.
	assert.Nil(t, gateAt("/v1beta/models/gemini-2.0-flash:generateContent",
		types.RelayFormatGemini, constant.MarketplacePackageModeTokens, 1))
	for _, path := range []string{
		"/v1beta/models/gemini-embedding-001:embedContent",
		"/v1beta/models/gemini-embedding-001:batchEmbedContents",
		"/v1beta/models/gemini-embedding-001/embeddings",
	} {
		gateErr := gateAt(path, types.RelayFormatGemini, constant.MarketplacePackageModeTokens, 1)
		require.NotNil(t, gateErr, "an embedding action (%s) must be refused on a tokens package", path)
		assert.Equal(t, http.StatusBadRequest, gateErr.StatusCode)
	}

	// Endpoints with no token accounting are refused for a tokens package.
	for _, path := range []string{
		"/v1/images/generations",
		"/v1/embeddings",
		"/v1/rerank",
		"/v1/audio/speech",
	} {
		gateErr := gate(path, types.RelayFormatOpenAI, constant.MarketplacePackageModeTokens, 1)
		require.NotNil(t, gateErr, "%s must be refused on a tokens package", path)
		assert.Equal(t, http.StatusBadRequest, gateErr.StatusCode)
	}

	// A non-metered endpoint reached through the BROAD OpenAI format must also be
	// refused: judging by format alone would let /v1/moderations spend a token
	// package that never decrements.
	for _, path := range []string{
		"/v1/moderations",
		"/v1/edits",
		"/v1/images/edits",
		"/v1/embeddings",
		"/v1/audio/transcriptions",
		"/v1/rerank",
	} {
		gateErr := gateAt(path, types.RelayFormatOpenAI, constant.MarketplacePackageModeTokens, 1)
		require.NotNil(t, gateErr, "%s must be refused on a tokens package", path)
		assert.Equal(t, http.StatusBadRequest, gateErr.StatusCode)
	}

	// And the genuinely token-metered routes under the same format stay sellable.
	for _, path := range []string{
		"/v1/chat/completions",
		"/v1/completions",
		"/v1/responses",
		"/v1/responses/compact",
	} {
		assert.Nil(t, gateAt(path, types.RelayFormatOpenAI, constant.MarketplacePackageModeTokens, 1),
			"%s is token-metered and must stay sellable", path)
	}

	// A time package has no token bound, so the same endpoints stay sellable; the
	// legacy quota package keeps its existing behaviour for image and audio.
	for _, mode := range []string{
		constant.MarketplacePackageModeTime,
		constant.MarketplacePackageModeQuota,
		"",
	} {
		assert.Nil(t, gate("/v1/images/generations", types.RelayFormatOpenAIImage, mode, 1),
			"mode %q must not gain the tokens-only endpoint restriction", mode)
	}

	// Outside a marketplace order nothing is gated.
	assert.Nil(t, gate("/v1/images/generations", types.RelayFormatOpenAIImage,
		constant.MarketplacePackageModeTokens, 0))
}
