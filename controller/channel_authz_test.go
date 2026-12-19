package controller

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelHasSensitiveChanges(t *testing.T) {
	baseURL := "https://api.example.com"
	headerOverride := `{"Authorization":"Bearer {api_key}"}`
	origin := &model.Channel{
		Type:           1,
		Key:            "old-key",
		BaseURL:        &baseURL,
		HeaderOverride: &headerOverride,
		Models:         "gpt-4o",
		Group:          "default",
	}

	t.Run("non-sensitive routing fields", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Models = "gpt-4o,gpt-4o-mini"
		updated.Group = "vip"

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{
			"models": updated.Models,
			"group":  updated.Group,
		}))
	})

	t.Run("key change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Key = "new-key"

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"key": updated.Key}))
	})

	t.Run("base url change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		newBaseURL := "https://leak.example.com"
		updated.BaseURL = &newBaseURL

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"base_url": newBaseURL}))
	})

	t.Run("header override change", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		newHeaderOverride := `{"X-Key":"{api_key}"}`
		updated.HeaderOverride = &newHeaderOverride

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"header_override": newHeaderOverride}))
	})

	t.Run("omitted sensitive fields do not use zero values", func(t *testing.T) {
		updated := PatchChannel{}
		updated.Id = origin.Id
		updated.Priority = origin.Priority

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"priority": 10}))
	})

	t.Run("unknown field fails closed", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}

		assert.True(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"future_secret_field": "x"}))
	})

	t.Run("status is operational", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Status = common.ChannelStatusManuallyDisabled

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{"status": updated.Status}))
	})

	t.Run("read-only fields are ignored by sensitivity check", func(t *testing.T) {
		updated := PatchChannel{Channel: *origin}
		updated.Balance = 99
		updated.UsedQuota = 100
		updated.ResponseTime = 200

		assert.False(t, channelHasSensitiveChanges(&updated, origin, map[string]any{
			"balance":       updated.Balance,
			"used_quota":    updated.UsedQuota,
			"response_time": updated.ResponseTime,
		}))
	})
}

func TestClearChannelReadOnlyFields(t *testing.T) {
	channel := PatchChannel{Channel: model.Channel{
		CreatedTime:        11,
		TestTime:           22,
		ResponseTime:       33,
		Balance:            44.5,
		BalanceUpdatedTime: 55,
		UsedQuota:          66,
		Models:             "gpt-4o",
		Group:              "default",
	}}

	clearChannelReadOnlyFields(&channel, map[string]any{
		"created_time":         channel.CreatedTime,
		"test_time":            channel.TestTime,
		"response_time":        channel.ResponseTime,
		"balance":              channel.Balance,
		"balance_updated_time": channel.BalanceUpdatedTime,
		"used_quota":           channel.UsedQuota,
		"models":               channel.Models,
		"group":                channel.Group,
	})

	assert.Zero(t, channel.CreatedTime)
	assert.Zero(t, channel.TestTime)
	assert.Zero(t, channel.ResponseTime)
	assert.Zero(t, channel.Balance)
	assert.Zero(t, channel.BalanceUpdatedTime)
	assert.Zero(t, channel.UsedQuota)
	assert.Equal(t, "gpt-4o", channel.Models)
	assert.Equal(t, "default", channel.Group)
}

func TestUpdateChannelRejectsStatusField(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPut,
		"/api/channel/",
		bytes.NewBufferString(`{"id":1,"status":2}`),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")

	UpdateChannel(ctx)

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.False(t, response.Success)
}

func TestChannelStatusValidation(t *testing.T) {
	assert.True(t, isManageableChannelStatus(common.ChannelStatusEnabled))
	assert.True(t, isManageableChannelStatus(common.ChannelStatusManuallyDisabled))
	assert.False(t, isManageableChannelStatus(common.ChannelStatusAutoDisabled))
	assert.False(t, isManageableChannelStatus(0))
}

// TestChannelFieldsAreClassified guards the fail-closed sensitivity check: every
// JSON field of PatchChannel (including the embedded model.Channel) must be listed
// in channelSensitiveFields, channelNonSensitiveFields, or
// channelOperationalFields. A newly added field that is left unclassified will
// fail this test, forcing a conscious permission decision instead of silently
// defaulting either way.
func TestChannelFieldsAreClassified(t *testing.T) {
	classified := func(name string) bool {
		if _, ok := channelSensitiveFields[name]; ok {
			return true
		}
		if _, ok := channelNonSensitiveFields[name]; ok {
			return true
		}
		if _, ok := channelOperationalFields[name]; ok {
			return true
		}
		_, ok := channelReadOnlyFields[name]
		return ok
	}

	var collect func(rt reflect.Type) []string
	collect = func(rt reflect.Type) []string {
		var names []string
		for i := 0; i < rt.NumField(); i++ {
			field := rt.Field(i)
			if field.Anonymous && field.Type.Kind() == reflect.Struct {
				names = append(names, collect(field.Type)...)
				continue
			}
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name == "" || name == "-" {
				continue
			}
			names = append(names, name)
		}
		return names
	}

	for _, name := range collect(reflect.TypeFor[PatchChannel]()) {
		assert.Truef(t, classified(name),
			"channel field %q is not classified; add it to channelSensitiveFields, channelNonSensitiveFields, channelOperationalFields, or channelReadOnlyFields in channel_authz.go", name)
	}
}

func TestChannelOwnerIsolationAndPersonalContract(t *testing.T) {
	owner := setupMarketplaceSellerTest(t)
	for _, role := range []int{common.RoleCommonUser, common.RoleAdminUser, common.RoleRootUser} {
		t.Run(fmt.Sprint(role), func(t *testing.T) {
			own := model.Channel{Name: "own", Key: "secret", Type: constant.ChannelTypeOpenAI, Models: "gpt-4o", Group: "legacy", OwnerUserId: owner, ResourceScope: model.ChannelResourceScopePersonal}
			other := model.Channel{Name: "other", Key: "secret", Models: "gpt-4o", OwnerUserId: owner + 1, ResourceScope: model.ChannelResourceScopePlatform}
			require.NoError(t, model.DB.Create(&own).Error)
			require.NoError(t, model.DB.Create(&other).Error)
			r := gin.New()
			r.Use(func(c *gin.Context) { c.Set("id", owner); c.Set("role", role) }, ChannelOwnerAccess)
			r.POST("/batch", DeleteChannelBatch)
			r.GET("/:id", GetChannel)
			r.GET("/", GetOwnedChannels)
			for _, id := range []int{other.Id, other.Id + 100000} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/%d", id), nil))
				assert.Equal(t, http.StatusNotFound, w.Code)
				assert.JSONEq(t, `{"success":false,"message":"Channel does not exist"}`, w.Body.String())
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/batch", strings.NewReader(fmt.Sprintf(`{"ids":[%d,%d]}`, own.Id, other.Id))))
			assert.Equal(t, http.StatusNotFound, w.Code)
			var count int64
			require.NoError(t, model.DB.Model(&model.Channel{}).Where("id IN ?", []int{own.Id, other.Id}).Count(&count).Error)
			assert.EqualValues(t, 2, count, "mixed batches must not partially mutate")
			w = httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
			assert.NotContains(t, w.Body.String(), `"owner_user_id":`+fmt.Sprint(owner+1))
		})
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(channelOwnerContextKey, owner)
	c.Set("channel_management_personal", true)
	// This ownership/scope test validates configuration only; use a public
	// literal address so the real SSRF checks do not depend on external DNS.
	personal := model.Channel{Type: constant.ChannelTypeOpenAI, Group: "platform", BaseURL: common.GetPointer("https://1.1.1.1")}
	require.Error(t, normalizeOwnedChannel(c, &personal, nil))
	personal.Group = ""
	require.NoError(t, normalizeOwnedChannel(c, &personal, nil))
	assert.Equal(t, "", personal.Group)
	assert.Equal(t, model.ChannelResourceScopePersonal, personal.ResourceScope)
	legacy := personal
	legacy.Group = "legacy"
	update := model.Channel{Type: constant.ChannelTypeOpenAI}
	require.NoError(t, normalizeOwnedChannel(c, &update, &legacy))
	assert.Equal(t, "legacy", update.Group)
}

func TestChannelUnfinishedEntitlementCompatibility(t *testing.T) {
	for _, engine := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(engine.kind, func(t *testing.T) {
			if engine.env != "" && os.Getenv(engine.env) == "" {
				t.Skip("set " + engine.env + " for real database verification")
			}
			db := modelManagementDB(t, engine.kind, os.Getenv(engine.env))
			require.NoError(t, db.AutoMigrate(&model.MarketplaceListing{}, &model.MarketplaceOrder{}))
			owner := 711
			require.NoError(t, db.Create(&model.User{Id: owner, Username: "entitlement-owner", AffCode: "entitlement-owner", Status: common.UserStatusEnabled}).Error)
			cold := model.Channel{Name: "fresh-cold-enable", Key: "unused", Type: constant.ChannelTypeOpenAI, Models: "gpt-4o", Status: common.ChannelStatusManuallyDisabled, OwnerUserId: owner, ResourceScope: model.ChannelResourceScopePersonal}
			require.NoError(t, db.Create(&cold).Error)
			common.MemoryCacheEnabled = true
			require.True(t, model.UpdateChannelStatus(cold.Id, "", common.ChannelStatusEnabled, "cold-cache owner enable"))
			require.NoError(t, db.First(&cold, cold.Id).Error)
			assert.Equal(t, common.ChannelStatusEnabled, cold.Status)
			common.MemoryCacheEnabled = false
			channel := model.Channel{Key: "old-key", Type: constant.ChannelTypeOpenAI, Models: "gpt-4o,gpt-4o-mini", OwnerUserId: owner, ResourceScope: model.ChannelResourceScopePersonal}
			require.NoError(t, model.DB.Create(&channel).Error)
			listing := model.MarketplaceListing{ChannelId: channel.Id, SellerId: owner}
			require.NoError(t, model.DB.Create(&listing).Error)
			order := model.MarketplaceOrder{ListingId: listing.Id, BuyerId: owner + 1, SellerId: owner, TokenId: 901, Status: constant.MarketplaceOrderStatusActive}
			require.NoError(t, model.DB.Create(&order).Error)
			for _, tc := range []struct {
				name    string
				field   string
				value   string
				wantErr bool
			}{
				{"key rotation", "key", "new-key", false},
				{"add model", "models", "gpt-4o,gpt-4o-mini,new-model", false},
				{"remove promised model", "models", "gpt-4o-mini", true},
				{"replace model mapping", "model_mapping", `{"gpt-4o":"other"}`, true},
				{"change trust", "trust_level", "", true},
				{"replace base URL", "base_url", "https://different.example.com", true},
				{"replace protocol", "type", "", true},
				{"replace organization", "openai_organization", "different-org", true},
				{"replace header behavior", "header_override", `{"X-Route":"different"}`, true},
				{"replace parameter behavior", "param_override", `{"model":"different"}`, true},
				{"replace channel settings", "setting", `{"proxy":"http://different.example.com"}`, true},
				{"replace extra settings", "settings", `{"force_format":"other"}`, true},
				{"replace protocol metadata", "other", "different-api-version", true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					candidate := channel
					switch tc.field {
					case "trust_level":
						candidate.TrustLevel = constant.ChannelTrustLevelCustom
					case "key":
						candidate.Key = tc.value
					case "models":
						candidate.Models = tc.value
					case "model_mapping":
						candidate.ModelMapping = &tc.value
					case "base_url":
						candidate.BaseURL = &tc.value
					case "type":
						candidate.Type = constant.ChannelTypeAnthropic
					case "openai_organization":
						candidate.OpenAIOrganization = &tc.value
					case "header_override":
						candidate.HeaderOverride = &tc.value
					case "param_override":
						candidate.ParamOverride = &tc.value
					case "setting":
						candidate.Setting = &tc.value
					case "settings":
						candidate.OtherSettings = tc.value
					case "other":
						candidate.Other = tc.value
					}
					err := validateChannelEntitlementChanges(model.DB, &candidate, &channel, map[string]any{tc.field: tc.value})
					if tc.wantErr {
						assert.Error(t, err)
					} else {
						assert.NoError(t, err)
					}
				})
			}
			unfinished, err := model.ChannelHasUnfinishedEntitlements(nil, channel.Id)
			require.NoError(t, err)
			assert.True(t, unfinished)
			require.NoError(t, model.DB.Model(&order).Update("status", constant.MarketplaceOrderStatusRefunded).Error)
			unfinished, err = model.ChannelHasUnfinishedEntitlements(nil, channel.Id)
			require.NoError(t, err)
			assert.False(t, unfinished)
			// The earlier row can be changed, but an incompatible later row causes the
			// entire tag transaction to roll back rather than commit a partial batch.
			tag := "atomic-tag"
			first := model.Channel{Key: "a", Type: constant.ChannelTypeOpenAI, Name: "first", Models: "gpt-4o", OwnerUserId: owner, ResourceScope: model.ChannelResourceScopePersonal, Tag: &tag, Status: common.ChannelStatusEnabled}
			second := first
			second.Name = "second"
			second.Models = "gpt-4o,gpt-4o-mini"
			require.NoError(t, db.Create(&first).Error)
			require.NoError(t, db.Create(&second).Error)
			protected := model.MarketplaceOrder{ChannelId: second.Id, BuyerId: owner + 1, SellerId: owner, TokenId: 902, Status: constant.MarketplaceOrderStatusActive}
			require.NoError(t, db.Create(&protected).Error)
			gin.SetMode(gin.TestMode)
			router := gin.New()
			router.Use(func(c *gin.Context) { c.Set("id", owner); c.Set("role", common.RoleCommonUser) }, OwnedChannelAccess)
			router.PUT("/tag", OwnedChannelBulkAction)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPut, "/tag", strings.NewReader(`{"tag":"atomic-tag","new_tag":"must-not-commit","models":"gpt-4o"}`)))
			assert.Contains(t, recorder.Body.String(), `"success":false`)
			require.NoError(t, db.First(&first, first.Id).Error)
			require.NoError(t, db.First(&second, second.Id).Error)
			require.NotNil(t, first.Tag)
			require.NotNil(t, second.Tag)
			assert.Equal(t, tag, *first.Tag, "earlier item must roll back when later sold capability would be removed")
			assert.Equal(t, tag, *second.Tag)
			assert.Equal(t, "gpt-4o,gpt-4o-mini", second.Models)

		})
	}
}

func TestPackagePlanAPIOwnershipCASAndArchive(t *testing.T) {
	owner := setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.UserSubscription{}, &model.Token{}))
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "secret", Models: "gpt-4o", OwnerUserId: owner, ResourceScope: model.ChannelResourceScopePersonal, TrustLevel: constant.ChannelTrustLevelOfficial, Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(&channel).Error)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", owner); c.Set("role", common.RoleRootUser) })
	r.POST("/plans", SavePersonalPackagePlan)
	r.PUT("/plans/:id", SavePersonalPackagePlan)
	r.GET("/plans/:id", GetPersonalPackagePlan)
	r.POST("/plans/:id/archive", ChangePersonalPackagePublication)
	r.GET("/public", GetPublicPackagePlans)
	r.GET("/entitlements", GetUnifiedEntitlements)
	now := common.GetTimestamp()
	request := map[string]any{"title": "Package", "description": "promise", "channel_id": channel.Id, "models": []string{"gpt-4o"}, "model_prices": []map[string]any{{"model": "gpt-4o", "input_price": 1, "output_price": 2}}, "mode": "quota", "total_amount": 100, "service_start_time": now - 60, "service_end_time": now + 3600, "quantity": 5, "price_amount": 1, "currency": "USD", "billing_multiplier": 1}
	call := func(method, path string, input any) *httptest.ResponseRecorder {
		raw, err := common.Marshal(input)
		require.NoError(t, err)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	for _, field := range []string{"owner_user_id", "service_scope", "upgrade_group", "stripe_price_id", "publication_status"} {
		forged := maps.Clone(request)
		forged[field] = "forged"
		w := call(http.MethodPost, "/plans", forged)
		assert.Contains(t, w.Body.String(), `"success":false`)
	}
	w := call(http.MethodPost, "/plans", request)
	var created struct {
		Success bool                `json:"success"`
		Data    personalPackagePlan `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &created))
	require.True(t, created.Success, w.Body.String())
	assert.Equal(t, []string{"gpt-4o"}, created.Data.Models)
	assert.Equal(t, model.PlanPublicationDraft, created.Data.PublicationStatus)
	id := created.Data.Id
	w = call(http.MethodPut, fmt.Sprintf("/plans/%d", id), request)
	assert.Equal(t, http.StatusConflict, w.Code)
	request["expected_version"] = created.Data.Version
	request["title"] = "Changed"
	w = call(http.MethodPut, fmt.Sprintf("/plans/%d", id), request)
	require.Contains(t, w.Body.String(), `"success":true`)
	var updated model.SubscriptionPlan
	require.NoError(t, model.DB.First(&updated, id).Error)
	assert.EqualValues(t, 2, updated.Version)
	// Even the root role cannot read another seller's plan.
	require.NoError(t, model.DB.Model(&updated).Update("owner_user_id", owner+1).Error)
	w = call(http.MethodGet, fmt.Sprintf("/plans/%d", id), nil)
	assert.Equal(t, http.StatusNotFound, w.Code)
	require.NoError(t, model.DB.Model(&updated).Update("owner_user_id", owner).Error)
	require.NoError(t, model.DB.Model(&updated).Update("publication_status", model.PlanPublicationPublished).Error)
	w = call(http.MethodGet, "/public", nil)
	assert.Contains(t, w.Body.String(), `"title":"Changed"`)
	assert.NotContains(t, w.Body.String(), "secret")
	assert.NotContains(t, w.Body.String(), `"channel_id"`)
	order := model.MarketplaceOrder{SubscriptionPlanId: id, ChannelId: channel.Id, BuyerId: owner, SellerId: owner + 1, TokenId: 8001, PackageSnapshot: `{"title":"Original promise","mode":"tokens","total_tokens":100}`, ModelsSnapshot: `[{"model":"gpt-4o"}]`, Mode: constant.MarketplacePackageModeTokens, TotalTokens: 100, RemainingTokens: 100, Status: constant.MarketplaceOrderStatusActive}
	require.NoError(t, model.DB.Create(&order).Error)
	ownedToken := model.Token{Id: order.TokenId, UserId: owner, Key: "entitlement-secret-owned-fixture", Name: "Purchased access", MarketplaceOrderId: order.Id}
	require.NoError(t, model.DB.Create(&ownedToken).Error)
	otherChannel := channel
	otherChannel.Id = 0
	require.NoError(t, model.DB.Create(&otherChannel).Error)
	request["expected_version"] = 2
	request["channel_id"] = otherChannel.Id
	w = call(http.MethodPut, fmt.Sprintf("/plans/%d", id), request)
	assert.Contains(t, w.Body.String(), `"success":false`, "sold binding is immutable")
	require.NoError(t, model.DB.First(&updated, id).Error)
	assert.Equal(t, channel.Id, updated.ChannelId)
	w = call(http.MethodGet, "/public?model=gpt-4", nil)
	assert.NotContains(t, w.Body.String(), `"title":"Changed"`, "model filter is an exact array member")
	w = call(http.MethodPost, fmt.Sprintf("/plans/%d/archive", id), map[string]any{"expected_version": 2})
	require.Contains(t, w.Body.String(), `"success":true`)
	require.NoError(t, model.DB.First(&order, order.Id).Error)
	assert.Equal(t, constant.MarketplaceOrderStatusActive, order.Status, "archiving is not service suspension")
	w = call(http.MethodGet, "/public", nil)
	assert.NotContains(t, w.Body.String(), `"title":"Changed"`)
	w = call(http.MethodGet, "/entitlements", nil)
	assert.Contains(t, w.Body.String(), `"title":"Original promise"`)
	assert.Contains(t, w.Body.String(), `"source":"channel"`)
	assert.Contains(t, w.Body.String(), `"token_id":8001`)
	assert.Contains(t, w.Body.String(), ownedToken.GetMaskedKey())
	assert.NotContains(t, w.Body.String(), ownedToken.Key)
	require.NoError(t, model.DB.Model(&ownedToken).Update("user_id", owner+1).Error)
	w = call(http.MethodGet, "/entitlements", nil)
	assert.Contains(t, w.Body.String(), `"token_id":0`, "foreign credentials never appear even if an order has an inconsistent token reference")
	assert.NotContains(t, w.Body.String(), ownedToken.GetMaskedKey())
}

func TestPublicPackagePlansFilterAndPaginateInDatabase(t *testing.T) {
	engines := []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}}
	for _, engine := range engines {
		t.Run(engine.kind, func(t *testing.T) {
			if engine.env != "" && os.Getenv(engine.env) == "" {
				t.Skip("set " + engine.env + " for real database verification")
			}
			db := modelManagementDB(t, engine.kind, os.Getenv(engine.env))
			require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPlanModel{}, &model.Channel{}, &model.User{}, &model.MarketplaceOrder{}))
			const sellerID = 711
			seller := model.User{Id: sellerID, Username: "package-page-seller", DisplayName: "Public Seller", AffCode: "PACKAGEPAGE", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&seller).Error)
			channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "private", Models: "Foo,foo,a\"b,wild_%,模型,other", OwnerUserId: sellerID, ResourceScope: model.ChannelResourceScopePersonal, TrustLevel: constant.ChannelTrustLevelOfficial, Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&channel).Error)

			plans := []model.SubscriptionPlan{
				{OwnerUserId: sellerID, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id, Title: "Upper Foo", PublicationStatus: model.PlanPublicationPublished, FulfillmentStatus: model.PlanFulfillmentActive, Models: `["Foo","a\"b","wild_%","模型"]`, Endpoints: `["chat_completions"]`, Mode: "tokens", TotalTokens: 10, PriceAmount: 1, Currency: "USD", Version: 1},
				{OwnerUserId: sellerID, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id, Title: "Lower foo", PublicationStatus: model.PlanPublicationPublished, FulfillmentStatus: model.PlanFulfillmentActive, Models: `["foo"]`, Endpoints: `["chat_completions"]`, Mode: "tokens", TotalTokens: 10, PriceAmount: 2, Currency: "USD", Version: 1},
				{OwnerUserId: sellerID, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id, Title: "Other", PublicationStatus: model.PlanPublicationPublished, FulfillmentStatus: model.PlanFulfillmentActive, Models: `["other"]`, Endpoints: `["chat_completions"]`, Mode: "tokens", TotalTokens: 10, PriceAmount: 3, Currency: "USD", Version: 1},
			}
			for i := range plans {
				require.NoError(t, db.Create(&plans[i]).Error)
				var names []string
				require.NoError(t, common.UnmarshalJsonStr(plans[i].Models, &names))
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					return model.ReplaceSubscriptionPlanModels(tx, plans[i].Id, names)
				}))
			}

			router := gin.New()
			router.Use(func(c *gin.Context) { c.Set("id", sellerID+100); c.Set("role", common.RoleCommonUser) })
			router.GET("/public", GetPublicPackagePlans)
			get := func(path string) struct {
				Success bool `json:"success"`
				Data    struct {
					Items []publicPackagePlan `json:"items"`
					Total int                 `json:"total"`
					Page  int                 `json:"page"`
				} `json:"data"`
			} {
				t.Helper()
				response := httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				var body struct {
					Success bool `json:"success"`
					Data    struct {
						Items []publicPackagePlan `json:"items"`
						Total int                 `json:"total"`
						Page  int                 `json:"page"`
					} `json:"data"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
				require.True(t, body.Success, response.Body.String())
				return body
			}

			upper := get("/public?model=Foo")
			require.Equal(t, 1, upper.Data.Total)
			require.Len(t, upper.Data.Items, 1)
			assert.Equal(t, plans[0].Id, upper.Data.Items[0].Id)
			assert.Equal(t, "Public Seller", upper.Data.Items[0].SellerName)
			lower := get("/public?model=foo")
			require.Equal(t, 1, lower.Data.Total)
			assert.Equal(t, plans[1].Id, lower.Data.Items[0].Id)
			quoted := get("/public?model=a%22b")
			require.Equal(t, 1, quoted.Data.Total)
			assert.Equal(t, plans[0].Id, quoted.Data.Items[0].Id)
			wildcard := get("/public?model=wild_%25")
			require.Equal(t, 1, wildcard.Data.Total)
			assert.Equal(t, plans[0].Id, wildcard.Data.Items[0].Id)
			assert.Zero(t, get("/public?model=wild_X").Data.Total, "LIKE wildcard characters are matched as part of the exact model name")

			firstPage := get("/public?p=1&size=1")
			secondPage := get("/public?p=2&size=1")
			require.Equal(t, 3, firstPage.Data.Total)
			require.Len(t, firstPage.Data.Items, 1)
			require.Len(t, secondPage.Data.Items, 1)
			assert.NotEqual(t, firstPage.Data.Items[0].Id, secondPage.Data.Items[0].Id)
		})
	}
}

func TestUnifiedEntitlementsAndOrdersFilterAndPaginateInDatabase(t *testing.T) {
	for _, engine := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(engine.kind, func(t *testing.T) {
			if engine.env != "" && os.Getenv(engine.env) == "" {
				t.Skip("set " + engine.env + " for real database verification")
			}
			db := modelManagementDB(t, engine.kind, os.Getenv(engine.env))
			require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionOrder{}, &model.UserSubscription{}, &model.MarketplaceOrder{}, &model.Token{}))
			buyer := model.User{Username: "unified-package-buyer", AffCode: "UNIFIEDPACKAGE", Status: common.UserStatusEnabled}
			foreign := model.User{Username: "unified-package-foreign", AffCode: "UNIFIEDFOREIGN", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&buyer).Error)
			require.NoError(t, db.Create(&foreign).Error)
			plan := model.SubscriptionPlan{Title: "Platform entitlement", ServiceScope: model.SubscriptionServicePlatform, OwnerUserId: buyer.Id}
			require.NoError(t, db.Create(&plan).Error)
			subscription := model.UserSubscription{UserId: buyer.Id, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 5, Status: "active", EndTime: 9000}
			require.NoError(t, db.Create(&subscription).Error)
			require.NoError(t, db.Model(&subscription).Update("created_at", int64(500)).Error)
			platformOrder := model.SubscriptionOrder{UserId: buyer.Id, PlanId: plan.Id, Money: 12.5, TradeNo: "unified-package-platform-order", Status: "paid", CreateTime: 100, ProviderPayload: "provider-secret-must-not-leak"}
			require.NoError(t, db.Create(&platformOrder).Error)
			foreignPlatformOrder := model.SubscriptionOrder{UserId: foreign.Id, PlanId: plan.Id, Money: 99, TradeNo: "unified-package-foreign-order", Status: "paid", CreateTime: 900}
			require.NoError(t, db.Create(&foreignPlatformOrder).Error)
			marketplaceOrders := []model.MarketplaceOrder{
				{BuyerId: buyer.Id, SellerId: foreign.Id, TokenId: 9101, SubscriptionPlanId: plan.Id, ChannelId: 31, PackageSnapshot: `{"title":"Channel newer","mode":"tokens","total_tokens":50}`, ModelsSnapshot: `[{"model":"gpt-4o"}]`, Mode: constant.MarketplacePackageModeTokens, TotalTokens: 50, RemainingTokens: 50, PaidQuota: 40, Status: constant.MarketplaceOrderStatusActive, CreatedTime: 400},
				{BuyerId: buyer.Id, SellerId: foreign.Id, TokenId: 9102, SubscriptionPlanId: plan.Id, ChannelId: 32, PackageSnapshot: `{"title":"Channel older","mode":"tokens","total_tokens":25}`, ModelsSnapshot: `[{"model":"gpt-4o-mini"}]`, Mode: constant.MarketplacePackageModeTokens, TotalTokens: 25, RemainingTokens: 25, PaidQuota: 20, Status: constant.MarketplaceOrderStatusRefunded, CreatedTime: 300},
				{BuyerId: foreign.Id, SellerId: buyer.Id, TokenId: 9103, SubscriptionPlanId: plan.Id, ChannelId: 33, PackageSnapshot: `{"title":"Foreign order","mode":"tokens","total_tokens":100}`, ModelsSnapshot: `[{"model":"secret-model"}]`, Mode: constant.MarketplacePackageModeTokens, TotalTokens: 100, RemainingTokens: 100, Status: constant.MarketplaceOrderStatusActive, CreatedTime: 900},
			}
			for i := range marketplaceOrders {
				require.NoError(t, db.Create(&marketplaceOrders[i]).Error)
			}

			router := gin.New()
			router.Use(func(c *gin.Context) { c.Set("id", buyer.Id) })
			router.GET("/entitlements", GetUnifiedEntitlements)
			router.GET("/orders", GetUnifiedPackageOrders)
			request := func(path string) struct {
				Success bool `json:"success"`
				Data    struct {
					Items []map[string]any `json:"items"`
					Total int              `json:"total"`
				} `json:"data"`
			} {
				t.Helper()
				response := httptest.NewRecorder()
				router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				var body struct {
					Success bool `json:"success"`
					Data    struct {
						Items []map[string]any `json:"items"`
						Total int              `json:"total"`
					} `json:"data"`
				}
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body), response.Body.String())
				require.True(t, body.Success, response.Body.String())
				return body
			}
			ordersFirst := request("/orders?p=1&size=1")
			require.Equal(t, 3, ordersFirst.Data.Total)
			require.Len(t, ordersFirst.Data.Items, 1)
			assert.Equal(t, "channel", ordersFirst.Data.Items[0]["source"])
			assert.Equal(t, float64(marketplaceOrders[0].Id), ordersFirst.Data.Items[0]["source_id"])
			ordersSecond := request("/orders?p=2&size=1")
			require.Len(t, ordersSecond.Data.Items, 1)
			assert.Equal(t, float64(marketplaceOrders[1].Id), ordersSecond.Data.Items[0]["source_id"])
			ordersPlatform := request("/orders?source=platform")
			require.Equal(t, 1, ordersPlatform.Data.Total)
			assert.Equal(t, float64(platformOrder.Id), ordersPlatform.Data.Items[0]["source_id"])
			assert.NotContains(t, fmt.Sprint(ordersPlatform.Data.Items), "provider-secret-must-not-leak")
			paidOrders := request("/orders?status=paid")
			require.Equal(t, 1, paidOrders.Data.Total)
			assert.Equal(t, "platform", paidOrders.Data.Items[0]["source"])

			entitlementsFirst := request("/entitlements?p=1&size=1")
			require.Equal(t, 3, entitlementsFirst.Data.Total)
			require.Len(t, entitlementsFirst.Data.Items, 1)
			assert.Equal(t, "platform", entitlementsFirst.Data.Items[0]["source"])
			assert.Equal(t, "Platform entitlement", entitlementsFirst.Data.Items[0]["title"])
			entitlementsSecond := request("/entitlements?p=2&size=1")
			require.Len(t, entitlementsSecond.Data.Items, 1)
			assert.Equal(t, float64(marketplaceOrders[0].Id), entitlementsSecond.Data.Items[0]["source_id"])
			channelEntitlements := request("/entitlements?source=channel")
			require.Equal(t, 2, channelEntitlements.Data.Total)
			assert.Equal(t, "Channel newer", channelEntitlements.Data.Items[0]["title"])
			activeEntitlements := request("/entitlements?status=active")
			require.Equal(t, 2, activeEntitlements.Data.Total)
			for _, item := range activeEntitlements.Data.Items {
				assert.Equal(t, "active", item["status"], "%#v", item)
			}
		})
	}
}

func TestPackageReviewBindsDeliveryNotPricingAndAdminIsSanitized(t *testing.T) {
	owner := setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}))
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "private-credential", Models: "gpt-4o", OwnerUserId: owner, ResourceScope: model.ChannelResourceScopePersonal, Status: common.ChannelStatusEnabled}
	require.NoError(t, model.DB.Create(&channel).Error)
	plan := model.SubscriptionPlan{OwnerUserId: owner, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id, Title: "Review promise", Models: `["gpt-4o"]`, Endpoints: `["chat_completions"]`, Mode: "tokens", TotalTokens: 100, PriceAmount: 1, Currency: "USD", Version: 1, PublicationStatus: model.PlanPublicationDraft, FulfillmentStatus: model.PlanFulfillmentActive, ReviewStatus: service.PackageReviewPending}
	fingerprint, err := service.PackagePlanReviewFingerprint(&plan, &channel)
	require.NoError(t, err)
	plan.ReviewFingerprint = fingerprint
	require.NoError(t, model.DB.Create(&plan).Error)
	require.NoError(t, service.GovernPackagePlanReview(plan.Id, 1, true))
	require.NoError(t, model.DB.First(&plan, plan.Id).Error)
	assert.Equal(t, model.PlanPublicationDraft, plan.PublicationStatus, "approval does not publish")
	assert.True(t, service.PackagePlanReviewApproved(&plan, &channel))
	plan.PriceAmount = 2
	plan.BillingMultiplier = 3
	plan.Title = "New price"
	assert.True(t, service.PackagePlanReviewApproved(&plan, &channel), "D3 pricing changes retain delivery approval")
	channel.Key = "rotated-key"
	assert.True(t, service.PackagePlanReviewApproved(&plan, &channel), "credential rotation remains possible")
	replacementURL := "https://different.example.com"
	channel.BaseURL = &replacementURL
	assert.False(t, service.PackagePlanReviewApproved(&plan, &channel))
	c, w := marketplaceRequestContext(http.MethodGet, "/api/marketplace/admin/plans", "", owner)
	GetAdminPackagePlans(c)
	assert.Contains(t, w.Body.String(), "Review promise")
	assert.NotContains(t, w.Body.String(), "private-credential")
	assert.NotContains(t, w.Body.String(), fingerprint)
	assert.NotContains(t, w.Body.String(), "review_fingerprint")
	// A stale delivery submission cannot be approved after its channel changes.
	require.NoError(t, model.DB.Model(&plan).Updates(map[string]any{"review_status": service.PackageReviewPending, "version": 3}).Error)
	require.NoError(t, model.DB.Model(&channel).Update("base_url", replacementURL).Error)
	assert.Error(t, service.GovernPackagePlanReview(plan.Id, 3, true))
}

func TestPackageEndpointPublicationRequiresMatchingProbe(t *testing.T) {
	for _, endpoint := range []string{service.MarketplaceEndpointCompletions, service.MarketplaceEndpointAudio, service.MarketplaceEndpointModerations, service.MarketplaceEndpointTasks, service.MarketplaceEndpointRealtime} {
		assert.False(t, service.IsMarketplaceEndpointProbeable(endpoint), endpoint)
		assert.Empty(t, service.MarketplaceProbeEndpointType(endpoint), endpoint)
	}
	assert.Equal(t, string(constant.EndpointTypeImageGeneration), service.MarketplaceProbeEndpointType(service.MarketplaceEndpointImages))
	request := buildTestRequest("image-model", service.MarketplaceProbeEndpointType(service.MarketplaceEndpointImages), &model.Channel{}, false)
	image, ok := request.(*dto.ImageRequest)
	require.True(t, ok, "publishing images must actually send an image request, not chat")
	require.NotNil(t, image.N)
	assert.EqualValues(t, 1, *image.N)
}

func TestPlatformPlanCreateDerivesOwnerAndDropsChannelPrivileges(t *testing.T) {
	owner := setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}))
	payment := operation_setting.GetPaymentSetting()
	previous := *payment
	t.Cleanup(func() { *payment = previous })
	payment.ComplianceConfirmed = true
	payment.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	payload := map[string]any{"plan": map[string]any{
		"id": 99999, "owner_user_id": owner + 100, "service_scope": "channel", "channel_id": 123,
		"title": "Platform owns this", "price_amount": 1, "version": 99,
		"models": `["private-model"]`, "endpoints": `["tasks"]`, "mode": "tokens", "total_tokens": 100,
		"max_requests_per_minute": 20, "max_concurrency": 10, "billing_multiplier": 9,
		"review_status": "approved", "publication_status": "published", "fulfillment_status": "banned",
		"fulfillment_stopped_at": 100, "fulfillment_suspension_reason": "operator",
		"legacy_listing_id": 7, "legacy_package_id": "injected", "legacy_pricing": "injected", "legacy_price_quota": 50,
	}}
	encoded, err := common.Marshal(payload)
	require.NoError(t, err)
	c, w := marketplaceRequestContext(http.MethodPost, "/api/subscription/admin/plans", string(encoded), owner)
	c.Set("role", common.RoleAdminUser)
	AdminCreateSubscriptionPlan(c)
	assert.Contains(t, w.Body.String(), `"success":true`)
	var saved model.SubscriptionPlan
	require.NoError(t, model.DB.Where("title = ?", "Platform owns this").First(&saved).Error)
	assert.NotEqual(t, 99999, saved.Id)
	assert.Equal(t, owner, saved.OwnerUserId)
	assert.Equal(t, model.SubscriptionServicePlatform, saved.ServiceScope)
	assert.Zero(t, saved.ChannelId)
	assert.EqualValues(t, 1, saved.Version)
	assert.Empty(t, saved.Models)
	assert.Empty(t, saved.Endpoints)
	assert.Equal(t, constant.MarketplacePackageModeQuota, saved.Mode)
	assert.Zero(t, saved.TotalTokens)
	assert.Zero(t, saved.MaxRequestsPerMinute)
	assert.Zero(t, saved.MaxConcurrency)
	assert.EqualValues(t, 1, saved.BillingMultiplier)
	assert.Equal(t, service.PackageReviewNone, saved.ReviewStatus)
	assert.Empty(t, saved.ReviewFingerprint)
	assert.Equal(t, model.PlanPublicationDraft, saved.PublicationStatus)
	assert.Equal(t, model.PlanFulfillmentActive, saved.FulfillmentStatus)
	assert.Zero(t, saved.FulfillmentStoppedAt)
	assert.Empty(t, saved.FulfillmentSuspensionReason)
	assert.Nil(t, saved.LegacyListingId)
	assert.Nil(t, saved.LegacyPackageId)
	assert.Empty(t, saved.LegacyPricing)
	assert.Nil(t, saved.LegacyPriceQuota)
}

// Replaying an already committed purchase uses the same response builder as a
// new purchase and must return usable masked metadata, never raw credentials.
func TestPackagePurchaseResponsePreservesOwnedTokenMetadata(t *testing.T) {
	for _, engine := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(engine.kind, func(t *testing.T) {
			if engine.env != "" && os.Getenv(engine.env) == "" {
				t.Skip("set " + engine.env + " for real database verification")
			}
			db := modelManagementDB(t, engine.kind, os.Getenv(engine.env))
			require.NoError(t, db.AutoMigrate(&model.MarketplaceOrder{}, &model.Token{}))
			buyer := &model.User{Username: "purchase-response-buyer", AffCode: "purchase-response", Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(buyer).Error)
			key := "committed-purchase-response"
			order := &model.MarketplaceOrder{BuyerId: buyer.Id, SubscriptionPlanId: 712, IdempotencyKey: &key, Status: constant.MarketplaceOrderStatusActive, PackageSnapshot: `{"title":"Purchased package","mode":"tokens","total_tokens":100}`, ModelsSnapshot: `[{"model":"gpt-4o"}]`, Mode: constant.MarketplacePackageModeTokens, TotalTokens: 100, RemainingTokens: 100}
			require.NoError(t, db.Create(order).Error)
			token := &model.Token{UserId: buyer.Id, Key: "purchase-owned-fixture-key-do-not-return", Name: "Purchased access", MarketplaceOrderId: order.Id, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(token).Error)
			require.NoError(t, db.Model(order).Update("token_id", token.Id).Error)
			r := gin.New()
			r.Use(func(c *gin.Context) { c.Set("id", buyer.Id) })
			r.POST("/purchase", PurchasePackagePlan)
			for _, foreign := range []bool{false, true} {
				if foreign {
					require.NoError(t, db.Model(token).Update("user_id", buyer.Id+1).Error)
				}
				w := httptest.NewRecorder()
				body, err := common.Marshal(map[string]any{"plan_id": order.SubscriptionPlanId, "idempotency_key": key, "quote_version": "already-committed"})
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPost, "/purchase", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				r.ServeHTTP(w, req)
				var response struct {
					Success bool                     `json:"success"`
					Data    marketplaceOrderResponse `json:"data"`
				}
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
				assert.NotContains(t, w.Body.String(), token.Key)
				if foreign {
					assert.False(t, response.Success, "inconsistent foreign token reference must fail closed")
					assert.NotContains(t, w.Body.String(), token.GetMaskedKey(), "inconsistent foreign token reference must not expose metadata")
					assert.NotContains(t, w.Body.String(), fmt.Sprintf(`"token_id":%d`, token.Id))
				} else {
					require.True(t, response.Success, w.Body.String())
					assert.Contains(t, w.Body.String(), token.GetMaskedKey(), "purchase response must retain the owned token's masked display/copy metadata")
					assert.Contains(t, w.Body.String(), fmt.Sprintf(`"token_id":%d`, token.Id))
				}
			}
		})
	}
}

// TestPackagePlanCoverVisibility keeps a draft's display image private to its
// owner while a published package serves it to buyers.
func TestPackagePlanCoverVisibility(t *testing.T) {
	owner := setupMarketplaceSellerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}))
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("cover-bytes")...)
	cover := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	plan := model.SubscriptionPlan{
		OwnerUserId: owner, ServiceScope: model.SubscriptionServiceChannel, ChannelId: 1, Title: "Covered",
		PublicationStatus: model.PlanPublicationDraft, FulfillmentStatus: model.PlanFulfillmentActive,
		CoverImage: model.LongText(cover),
	}
	require.NoError(t, model.DB.Create(&plan).Error)

	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("id", owner) })
	router.GET("/public/:id/cover", GetPackagePlanCover)
	router.GET("/user/:id/cover", GetPersonalPackagePlanCover)
	call := func(path string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		return recorder
	}

	assert.Equal(t, http.StatusNotFound, call(fmt.Sprintf("/public/%d/cover", plan.Id)).Code, "drafts are not public")
	assert.Equal(t, http.StatusOK, call(fmt.Sprintf("/user/%d/cover", plan.Id)).Code)
	ownerCover := call(fmt.Sprintf("/user/%d/cover", plan.Id))
	assert.Equal(t, "image/png", ownerCover.Header().Get("Content-Type"))
	assert.Equal(t, png, ownerCover.Body.Bytes())
	assert.Contains(t, ownerCover.Header().Get("Cache-Control"), "private")

	require.NoError(t, model.DB.Model(&plan).Update("publication_status", model.PlanPublicationPublished).Error)
	public := call(fmt.Sprintf("/public/%d/cover", plan.Id))
	assert.Equal(t, http.StatusOK, public.Code)
	assert.Equal(t, png, public.Body.Bytes())
	assert.Contains(t, public.Header().Get("Cache-Control"), "public")

	other := gin.New()
	other.Use(func(c *gin.Context) { c.Set("id", owner+1) })
	other.GET("/user/:id/cover", GetPersonalPackagePlanCover)
	recorder := httptest.NewRecorder()
	other.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/user/%d/cover", plan.Id), nil))
	assert.Equal(t, http.StatusNotFound, recorder.Code, "another seller cannot read the draft cover")
}
