package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func configureTokenAutoGroupsTest(t *testing.T, maxCount string, autoGroups string) {
	t.Helper()
	originalMax := setting.GetMaxTokenAutoGroups()
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalRatios := ratio_setting.GroupRatio2JSONString()
	require.NoError(t, setting.UpdateMaxTokenAutoGroups(maxCount))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(autoGroups))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":1}`))
	t.Cleanup(func() {
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(stringInt(originalMax)))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalRatios))
	})
}

func stringInt(value int) string {
	return fmt.Sprintf("%d", value)
}

func setupTokenAutoGroupsControllerTest(t *testing.T) *model.User {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	user := &model.User{
		Id:       101,
		Username: "token-auto-user",
		Password: "password",
		Group:    "default",
		Status:   common.UserStatusEnabled,
	}
	require.NoError(t, db.Create(user).Error)
	return user
}

func baseAutoTokenRequest(name string) map[string]any {
	return map[string]any{
		"name":              name,
		"expired_time":      -1,
		"remain_quota":      0,
		"unlimited_quota":   true,
		"group":             "auto",
		"cross_group_retry": true,
	}
}

func newTokenAutoGroupsAuthenticatedContext(t *testing.T, method string, target string, body any, userID int) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	ctx, recorder := newAuthenticatedContext(t, method, target, body, userID)
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	return ctx, recorder
}

func TestAddTokenEmptyAutoGroupsInheritGlobalAuto(t *testing.T) {
	tests := []struct {
		name         string
		includeField bool
		value        any
	}{
		{name: "omitted"},
		{name: "null", includeField: true, value: nil},
		{name: "empty array", includeField: true, value: []string{}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("create-" + test.name)
			if test.includeField {
				request["auto_groups"] = test.value
			}

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)
			var token model.Token
			require.NoError(t, model.DB.Where("name = ?", request["name"]).First(&token).Error)
			assert.Empty(t, token.AutoGroups)
			assert.True(t, token.CrossGroupRetry)
			payload, err := common.Marshal(buildMaskedTokenResponse(&token))
			require.NoError(t, err)
			var responseData map[string]any
			require.NoError(t, common.Unmarshal(payload, &responseData))
			assert.Nil(t, responseData["auto_groups"])
		})
	}
}

func TestAddTokenPersistsOrderedAutoGroupsSnapshot(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	request := baseAutoTokenRequest("ordered-snapshot")
	request["auto_groups"] = []string{"vip", "default"}

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var token model.Token
	require.NoError(t, model.DB.Where("name = ?", "ordered-snapshot").First(&token).Error)
	assert.JSONEq(t, `["vip","default"]`, token.AutoGroups)

	getCtx, getRecorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/"+stringInt(token.Id), nil, user.Id)
	getCtx.Params = append(getCtx.Params, gin.Param{Key: "id", Value: stringInt(token.Id)})
	GetToken(getCtx)
	getResponse := decodeAPIResponse(t, getRecorder)
	require.True(t, getResponse.Success)
	var data struct {
		AutoGroups []string `json:"auto_groups"`
	}
	require.NoError(t, common.Unmarshal(getResponse.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.AutoGroups)
}

func TestUpdateTokenAutoGroupsTriStateAndNonAutoCleanup(t *testing.T) {
	tests := []struct {
		name               string
		includeField       bool
		value              any
		group              string
		expectedAutoGroups string
		expectedRetry      bool
	}{
		{name: "omitted preserves", group: "auto", expectedAutoGroups: `["vip","default"]`, expectedRetry: true},
		{name: "null inherits", includeField: true, value: nil, group: "auto", expectedRetry: true},
		{name: "empty inherits", includeField: true, value: []string{}, group: "auto", expectedRetry: true},
		{name: "non auto clears and disables retry", includeField: true, value: []string{"vip"}, group: "default"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			token := seedToken(t, model.DB, user.Id, "update-auto", "update-auto-key")
			token.Group = "auto"
			token.CrossGroupRetry = true
			require.NoError(t, token.SetAutoGroups([]string{"vip", "default"}))
			require.NoError(t, model.DB.Save(token).Error)

			request := baseAutoTokenRequest("updated-auto")
			request["id"] = token.Id
			request["status"] = common.TokenStatusEnabled
			request["group"] = test.group
			if test.includeField {
				request["auto_groups"] = test.value
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", request, user.Id)
			UpdateToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.True(t, response.Success, response.Message)

			var updated model.Token
			require.NoError(t, model.DB.First(&updated, token.Id).Error)
			if test.expectedAutoGroups == "" {
				assert.Empty(t, updated.AutoGroups)
			} else {
				assert.JSONEq(t, test.expectedAutoGroups, updated.AutoGroups)
			}
			assert.Equal(t, test.expectedRetry, updated.CrossGroupRetry)
		})
	}
}

func TestAddTokenRejectsInvalidAutoGroups(t *testing.T) {
	tests := []struct {
		name     string
		maxCount string
		groups   []string
	}{
		{name: "over limit", maxCount: "1", groups: []string{"default", "vip"}},
		{name: "duplicate", maxCount: "5", groups: []string{"default", "default"}},
		{name: "auto pseudo group", maxCount: "5", groups: []string{"auto"}},
		{name: "unavailable", maxCount: "5", groups: []string{"missing"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, test.maxCount, `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			request := baseAutoTokenRequest("invalid-" + test.name)
			request["auto_groups"] = test.groups

			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)

			response := decodeAPIResponse(t, recorder)
			assert.False(t, response.Success)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestGetTokenAutoGroupsReturnsFullFilteredGlobalOrderAndLimit(t *testing.T) {
	configureTokenAutoGroupsTest(t, "1", `["vip","missing","default"]`)
	user := setupTokenAutoGroupsControllerTest(t)

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/auto-groups", nil, user.Id)
	GetTokenAutoGroups(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Groups   []string `json:"groups"`
		MaxCount int      `json:"max_count"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Equal(t, []string{"vip", "default"}, data.Groups)
	assert.Equal(t, 1, data.MaxCount)
}

// configureTokenRouteScopeTest wires the channel table the owned-group
// validation reads, plus the user the token belongs to.
func configureTokenRouteScopeTest(t *testing.T, userID int) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-owned", Name: "owned",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
		OwnerUserId: userID, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	// A second user owns an identically named group, which must not be usable.
	other := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-other", Name: "other",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
		OwnerUserId: userID + 1, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(other).Error)
}

func ownedTokenRequest(name string) map[string]any {
	return map[string]any{
		"name":            name,
		"expired_time":    -1,
		"remain_quota":    0,
		"unlimited_quota": true,
		"route_scope":     "owned",
		"owned_group":     "default",
	}
}

func TestAddTokenOwnedRouteScope(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scope      string
		otherOwner bool
		ownedGroup string
		wantOK     bool
	}{
		{name: "ungrouped personal channel", scope: model.ChannelResourceScopePersonal, wantOK: true},
		{name: "legacy owner classified personal", wantOK: true},
		{name: "callers platform channel denied", scope: model.ChannelResourceScopePlatform},
		{name: "foreign personal channel denied", scope: model.ChannelResourceScopePersonal, otherOwner: true},
		{name: "unknown resource scope denied", scope: "unknown"},
		{name: "channel and legacy group cannot coexist", scope: model.ChannelResourceScopePersonal, ownedGroup: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
			ownerID := user.Id
			if tc.otherOwner {
				ownerID++
			}
			channel := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Key: "test-only-owned-channel", Name: "personal",
				Models: "gpt-4o", Status: common.ChannelStatusEnabled,
				OwnerUserId: ownerID, ResourceScope: tc.scope,
			}
			require.NoError(t, model.DB.Create(channel).Error)
			request := baseAutoTokenRequest("owned")
			request["route_scope"] = "owned"
			request["owned_channel_id"] = channel.Id
			request["owned_group"] = tc.ownedGroup
			request["auto_groups"] = []string{"vip", "default"}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.Equal(t, tc.wantOK, response.Success, response.Message)

			var tokens []model.Token
			require.NoError(t, model.DB.Where("user_id = ?", user.Id).Find(&tokens).Error)
			if !tc.wantOK {
				assert.Empty(t, tokens, "a rejected channel pin must not create a token")
				return
			}
			require.Len(t, tokens, 1)
			token := tokens[0]
			assert.Equal(t, string(model.RouteScopeOwned), token.RouteScope)
			assert.Equal(t, channel.Id, token.OwnedChannelId)
			assert.Empty(t, token.OwnedGroup)
			assert.Empty(t, token.Group)
			assert.Empty(t, token.AutoGroups)
			assert.False(t, token.CrossGroupRetry)
		})
	}
}

func TestAddTokenRejectsForgedOwnedGroup(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	configureTokenRouteScopeTest(t, user.Id)

	for _, tc := range []struct {
		name  string
		group string
	}{
		{"configured group is legacy only", "default"},
		{"derived private group", constant.OwnedGroup(user.Id, "default")},
		{"another user's private group", constant.OwnedGroup(user.Id+1, "default")},
		{"marketplace group", constant.MarketplaceGroup(3)},
		{"unconfigured group", "not-configured"},
		{"empty group", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.DB.Where("user_id = ?", user.Id).Delete(&model.Token{}).Error)
			request := ownedTokenRequest("forged")
			request["owned_group"] = tc.group
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
			AddToken(ctx)
			assert.False(t, decodeAPIResponse(t, recorder).Success,
				"a token must not be pointed at group %q", tc.group)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestAddTokenRejectsUnknownRouteScope(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	configureTokenRouteScopeTest(t, user.Id)

	request := ownedTokenRequest("bad-scope")
	request["route_scope"] = "everyone"
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	assert.False(t, decodeAPIResponse(t, recorder).Success)
}

// TestPlatformTokenClearsOwnedFields covers the default scope: an ordinary token
// must not carry owned-only state, so switching scope later cannot silently
// reuse a stale group.
func TestPlatformTokenClearsOwnedFields(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	configureTokenRouteScopeTest(t, user.Id)

	request := ownedTokenRequest("platform")
	request["route_scope"] = "platform"
	request["owned_channel_id"] = 123
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", request, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)

	var token model.Token
	require.NoError(t, model.DB.Where("user_id = ?", user.Id).First(&token).Error)
	assert.Equal(t, string(model.RouteScopePlatform), token.RouteScope)
	assert.Empty(t, token.OwnedGroup)
	assert.Zero(t, token.OwnedChannelId)
	assert.Equal(t, model.RouteScopePlatform, token.EffectiveRouteScope())

	// A request that omits the field entirely keeps the historical empty value
	// rather than being rewritten, so legacy tokens are not reported as changed
	// in the audit trail for no behavioural gain.
	omitted := ownedTokenRequest("omitted")
	delete(omitted, "route_scope")
	delete(omitted, "owned_group")
	ctx, recorder = newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", omitted, user.Id)
	AddToken(ctx)
	require.True(t, decodeAPIResponse(t, recorder).Success)
	var omittedToken model.Token
	require.NoError(t, model.DB.Where("user_id = ? AND name = ?", user.Id, "omitted").First(&omittedToken).Error)
	assert.Empty(t, omittedToken.RouteScope)
	assert.Empty(t, omittedToken.OwnedGroup)
	assert.Equal(t, model.RouteScopePlatform, omittedToken.EffectiveRouteScope(),
		"an absent scope must behave as the platform default")
}

// Existing group-routed tokens may retain precisely their persisted group, but
// neither a platform token nor a single-channel token may acquire group routing.
func TestUpdateTokenOwnedRouteScopeRequiresOwnersGroup(t *testing.T) {
	for _, tc := range []struct {
		name           string
		originalScope  string
		originalGroup  string
		originalPin    bool
		requestedGroup string
		requestedPin   string
		wantOK         bool
	}{
		{name: "legacy original group preserved", originalScope: "owned", originalGroup: "default", requestedGroup: "default", wantOK: true},
		{name: "legacy cannot expand to another configured group", originalScope: "owned", originalGroup: "default", requestedGroup: "vip"},
		{name: "legacy group must match database exactly", originalScope: "owned", originalGroup: "default", requestedGroup: " default "},
		{name: "legacy migrates to one personal channel", originalScope: "owned", originalGroup: "default", requestedPin: "personal", wantOK: true},
		{name: "platform token cannot acquire legacy group", requestedGroup: "default"},
		{name: "platform token migrates to personal channel", requestedPin: "personal", wantOK: true},
		{name: "legacy cannot pin callers platform channel", originalScope: "owned", originalGroup: "default", requestedPin: "platform"},
		{name: "legacy cannot pin foreign personal channel", originalScope: "owned", originalGroup: "default", requestedPin: "foreign"},
		{name: "single channel token cannot downgrade to group", originalScope: "owned", originalPin: true, requestedGroup: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
			user := setupTokenAutoGroupsControllerTest(t)
			configureTokenRouteScopeTest(t, user.Id)
			var personal model.Channel
			require.NoError(t, model.DB.Where("owner_user_id = ?", user.Id).First(&personal).Error)
			// Both groups are genuinely owned, so a rejected group expansion cannot
			// pass merely because the proposed group is absent or unauthorized.
			require.NoError(t, model.DB.Model(&personal).Update("group", "default,vip").Error)
			platform := &model.Channel{
				Type: constant.ChannelTypeOpenAI, Key: "test-only-platform-channel", Name: "platform",
				Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
				OwnerUserId: user.Id, ResourceScope: model.ChannelResourceScopePlatform,
			}
			require.NoError(t, model.DB.Create(platform).Error)
			var foreign model.Channel
			require.NoError(t, model.DB.Where("owner_user_id = ?", user.Id+1).First(&foreign).Error)

			existing := &model.Token{
				UserId: user.Id, Key: "test-only-existing-key", Status: common.TokenStatusEnabled,
				Name: "existing", ExpiredTime: -1, UnlimitedQuota: true,
				RouteScope: tc.originalScope, OwnedGroup: tc.originalGroup,
			}
			if tc.originalScope != "owned" {
				existing.Group = "default"
			}
			if tc.originalPin {
				existing.OwnedChannelId = personal.Id
			}
			require.NoError(t, model.DB.Create(existing).Error)

			update := baseAutoTokenRequest("updated")
			update["id"] = existing.Id
			update["route_scope"] = "owned"
			update["owned_group"] = tc.requestedGroup
			update["auto_groups"] = []string{"vip", "default"}
			requestedChannelID := 0
			switch tc.requestedPin {
			case "personal":
				requestedChannelID = personal.Id
			case "platform":
				requestedChannelID = platform.Id
			case "foreign":
				requestedChannelID = foreign.Id
			}
			update["owned_channel_id"] = requestedChannelID
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPut, "/api/token/", update, user.Id)
			UpdateToken(ctx)
			response := decodeAPIResponse(t, recorder)
			require.Equal(t, tc.wantOK, response.Success, response.Message)

			var reloaded model.Token
			require.NoError(t, model.DB.First(&reloaded, existing.Id).Error)
			if !tc.wantOK {
				assert.Equal(t, existing.Name, reloaded.Name)
				assert.Equal(t, existing.RouteScope, reloaded.RouteScope)
				assert.Equal(t, existing.OwnedGroup, reloaded.OwnedGroup)
				assert.Equal(t, existing.OwnedChannelId, reloaded.OwnedChannelId)
				assert.Equal(t, existing.Group, reloaded.Group)
				assert.Equal(t, existing.AutoGroups, reloaded.AutoGroups)
				assert.Equal(t, existing.CrossGroupRetry, reloaded.CrossGroupRetry)
				return
			}
			assert.Equal(t, "updated", reloaded.Name)
			assert.Equal(t, string(model.RouteScopeOwned), reloaded.RouteScope)
			assert.Equal(t, requestedChannelID, reloaded.OwnedChannelId)
			assert.Equal(t, tc.requestedGroup, reloaded.OwnedGroup)
			assert.Empty(t, reloaded.Group)
			assert.Empty(t, reloaded.AutoGroups)
			assert.False(t, reloaded.CrossGroupRetry)
		})
	}
}

// TestGetTokenOwnedGroupsListsOnlyCallersConfiguredGroups covers the selector
// source: only the caller's own configured group names are offered, and derived
// private groups are never exposed.
func TestGetTokenOwnedGroupsListsOnlyCallersConfiguredGroups(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	configureTokenRouteScopeTest(t, user.Id)
	// A second channel of the caller carrying another group.
	second := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-owned2", Name: "owned2",
		Models: "gpt-4o", Group: "vip,default", Status: common.ChannelStatusEnabled,
		OwnerUserId: user.Id, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(second).Error)
	// A channel of another user must not contribute options.
	foreign := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-foreign", Name: "foreign",
		Models: "gpt-4o", Group: "foreign-group", Status: common.ChannelStatusEnabled,
		OwnerUserId: user.Id + 7, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(foreign).Error)

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/owned-groups", nil, user.Id)
	GetTokenOwnedGroups(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Groups []string `json:"groups"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Equal(t, []string{"default", "vip"}, data.Groups,
		"only the caller's own configured groups are offered, sorted and de-duplicated")
	for _, group := range data.Groups {
		assert.NotContains(t, group, "owner_", "derived private groups must not be exposed")
		assert.NotContains(t, group, "mkt_", "marketplace groups must not be exposed")
	}
}

// TestGetTokenOwnedGroupsHidesPendingMigrationMarker covers the legacy migration
// handoff: a channel whose original group could not be recovered must not offer
// its placeholder as a selectable group.
func TestGetTokenOwnedGroupsHidesPendingMigrationMarker(t *testing.T) {
	configureTokenAutoGroupsTest(t, "5", `["default","vip"]`)
	user := setupTokenAutoGroupsControllerTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-legacy", Name: "legacy",
		Models: "gpt-4o", Group: "mkt_5", Status: common.ChannelStatusEnabled,
		OwnerUserId: user.Id, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.MigrateLegacyMarketplaceChannelGroups())

	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t, http.MethodGet, "/api/token/owned-groups", nil, user.Id)
	GetTokenOwnedGroups(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Groups []string `json:"groups"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	assert.Empty(t, data.Groups, "a channel awaiting a group must not offer a selectable group")
}

// TestGetMarketplaceSellableEndpoints publishes the endpoint eligibility contract
// the seller drawer renders: every entry lists at least one mode, and an endpoint a
// token package cannot sell states why.
func TestGetMarketplaceSellableEndpoints(t *testing.T) {
	ctx, recorder := marketplaceRequestContext(http.MethodGet, "/api/user/marketplace/endpoints", "", 1)
	GetMarketplaceSellableEndpoints(ctx)

	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var data struct {
		Endpoints []struct {
			Endpoint string   `json:"endpoint"`
			Modes    []string `json:"modes"`
			Reason   string   `json:"reason"`
		} `json:"endpoints"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &data))
	require.NotEmpty(t, data.Endpoints)

	tokenSellable := 0
	for _, entry := range data.Endpoints {
		assert.NotEmpty(t, entry.Endpoint)
		assert.NotEmpty(t, entry.Modes)
		if slices.Contains(entry.Modes, "tokens") {
			tokenSellable++
		} else {
			assert.NotEmpty(t, entry.Reason,
				"an endpoint a token package cannot sell must state why")
		}
	}
	assert.NotZero(t, tokenSellable, "at least the text endpoints must be sellable in a token package")
}

// TestAddTokenIgnoresServerManagedMarketplaceFields covers the plan's rule that the
// token endpoints must not accept client-supplied marketplace identity: not
// `owner_user_id`, not a private or marketplace group, and not another buyer's order
// id. A token carrying a forged order id would be treated as that order's dedicated
// key everywhere downstream — the relay, the order limits, and the settlement — so a
// buyer could spend somebody else's package, or consume their own listing's orders.
func TestAddTokenIgnoresServerManagedMarketplaceFields(t *testing.T) {
	setupTokenAutoGroupsControllerTest(t)

	body := map[string]any{
		"name":            "forged",
		"expired_time":    -1,
		"unlimited_quota": true,
		"group":           "default",
		// Server-managed fields a client must not be able to set.
		"marketplace_order_id": 4242,
		"owner_user_id":        999,
	}
	ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t,
		http.MethodPost, "/api/token/", body, 101)
	AddToken(ctx)

	var response struct {
		Success bool `json:"success"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))

	// Whether the call succeeds or is refused, no token may carry the forged values.
	var stored []model.Token
	require.NoError(t, model.DB.Where("user_id = ?", 101).Find(&stored).Error)
	for _, token := range stored {
		assert.Zero(t, token.MarketplaceOrderId,
			"a client must not be able to bind its own token to a marketplace order")
	}
}

// TestAddTokenRejectsDerivedGroupNames covers the other half: the derived group
// shapes are server-side concepts, so a client naming one must be refused rather
// than silently stored. Accepting `owner_<uid>:<digest>` or `mkt_<id>` would let a
// client address a pool by name.
//
// Three independent checks refuse these names, which is why the assertion holds even
// if one is removed: normalizeTokenRouteScope rejects the derived shapes,
// ValidateOwnedGroupForUser rejects them again, and the ownership lookup finds no
// channel configured with that literal group. The last one is the durable guarantee,
// because it holds for any name a client could invent.
func TestAddTokenRejectsDerivedGroupNames(t *testing.T) {
	setupTokenAutoGroupsControllerTest(t)

	for _, derived := range []string{
		constant.OwnedGroup(101, "default"),
		constant.MarketplaceGroup(7),
	} {
		t.Run(derived, func(t *testing.T) {
			body := map[string]any{
				"name":            "derived",
				"expired_time":    -1,
				"unlimited_quota": true,
				"group":           "default",
				"route_scope":     string(model.RouteScopeOwned),
				"owned_group":     derived,
			}
			ctx, recorder := newTokenAutoGroupsAuthenticatedContext(t,
				http.MethodPost, "/api/token/", body, 101)
			AddToken(ctx)

			assert.NotContains(t, recorder.Body.String(), `"success":true`,
				"the request must be refused rather than accepted")

			var stored []model.Token
			require.NoError(t, model.DB.Where("user_id = ? AND name = ?", 101, "derived").Find(&stored).Error)
			assert.Empty(t, stored,
				"a client-supplied derived group name must not be stored on a token")
		})
	}
}

// TestMarketplaceTokenRejectsClientRouteScope covers the plan's rule that a
// marketplace token is defined by its order alone. Ownership of routing is already
// decided by MarketplaceOrderId in the auth path, so a contradictory scope cannot
// currently grant access — but storing "marketplace token with a self-use group" is
// a self-contradictory state that would mislead auditing and any later analysis by
// scope. It is refused at the boundary instead of being silently ignored.
func TestMarketplaceTokenRejectsClientRouteScope(t *testing.T) {
	setupTokenAutoGroupsControllerTest(t)

	for _, tc := range []struct {
		name     string
		scope    string
		ownedGrp string
		wantOK   bool
	}{
		{name: "owned scope is refused", scope: string(model.RouteScopeOwned), ownedGrp: "default", wantOK: false},
		{name: "platform scope is cleared", scope: string(model.RouteScopePlatform), wantOK: true},
		{name: "absent scope is cleared", scope: "", wantOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := &model.Token{
				MarketplaceOrderId: 4242,
				RouteScope:         tc.scope,
				OwnedGroup:         tc.ownedGrp,
			}
			ctx, _ := newTokenAutoGroupsAuthenticatedContext(t, http.MethodPost, "/api/token/", nil, 101)
			ok := normalizeTokenRouteScope(ctx, token)
			assert.Equal(t, tc.wantOK, ok)
			// A marketplace token never keeps a user-editable routing field, whether
			// the request was accepted or refused.
			assert.Empty(t, token.RouteScope)
			assert.Empty(t, token.OwnedGroup)
		})
	}
}
