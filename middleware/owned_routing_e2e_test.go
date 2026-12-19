package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive the authenticated relay path up to channel selection, so they
// exercise the real routing pool rather than calling the selection helpers
// directly. That is what proves gate G1: a self-use token reaches only its
// owner's channel, a platform token never reaches a user-owned channel, and a
// marketplace key reaches only the channel of the listing it was bought from.

// seedRoutingUser creates an enabled user with a usable group.
func seedRoutingUser(t *testing.T, username string, affCode string) *model.User {
	t.Helper()
	user := &model.User{
		Username: username, Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: affCode,
	}
	require.NoError(t, model.DB.Create(user).Error)
	return user
}

// seedRoutingChannel creates a channel that routes the given group for gpt-4o.
// ownedBy == 0 makes it a platform channel.
func seedRoutingChannel(t *testing.T, name string, group string, ownedBy int, listingId int) *model.Channel {
	t.Helper()
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-" + name, Name: name,
		Models: "gpt-4o", Group: group, Status: common.ChannelStatusEnabled,
		OwnerUserId: ownedBy, TrustLevel: constant.ChannelTrustLevelOfficial,
		MarketplaceListingId: listingId,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, channel.UpdateAbilities(model.DB))
	return channel
}

// seedRoutingToken creates an enabled token carrying the given routing scope.
func seedRoutingToken(t *testing.T, userId int, key string, group string, routeScope string, ownedGroup string, marketplaceOrderId int) *model.Token {
	t.Helper()
	token := &model.Token{
		UserId: userId, Key: key, Status: common.TokenStatusEnabled, Name: key,
		ExpiredTime: -1, UnlimitedQuota: true, Group: group,
		RouteScope: routeScope, OwnedGroup: ownedGroup,
		MarketplaceOrderId: marketplaceOrderId,
	}
	require.NoError(t, model.DB.Create(token).Error)
	return token
}

// runRelaySelection executes TokenAuth followed by channel selection and reports
// the channel that would serve the request, or an empty string when the request
// was rejected before reaching the upstream.
func runRelaySelection(t *testing.T, tokenKey string) (int, int) {
	t.Helper()
	selected := 0
	status := 0
	engine := gin.New()
	engine.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) {
		channel, _, selectErr := service.SelectChannelForRequest(c, "gpt-4o", &service.RetryParam{
			Ctx:         c,
			ModelName:   "gpt-4o",
			TokenGroup:  common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
			RequestPath: c.Request.URL.Path,
			Retry:       common.GetPointer(0),
		})
		if selectErr != nil {
			status = selectErr.StatusCode
			c.Status(selectErr.StatusCode)
			return
		}
		selected = channel.Id
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+tokenKey)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	// A rejection before the handler (TokenAuth) never sets the local status, so
	// fall back to the recorded code.
	if status == 0 {
		status = recorder.Code
	}
	return selected, status
}

// TestOwnedTokenRoutesToOwnChannelOnly is the core of gate G1.
func TestOwnedTokenRoutesToOwnChannelOnly(t *testing.T) {
	// The rejection paths translate their message, so the catalog must be loaded
	// before any negative case runs.
	require.NoError(t, i18n.Init())
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	seedRoutingUser(t, "seller", "OWNERSELLER1")
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))

	// The seller's own channel, configured on the ordinary group name.
	seller := &model.User{}
	require.NoError(t, model.DB.Where("username = ?", "seller").First(seller).Error)
	sellerChannel := seedRoutingChannel(t, "seller-owned", "default", seller.Id, 0)
	// A platform channel serving the same model and group.
	platformChannel := seedRoutingChannel(t, "platform", "default", 0, 0)
	// Another user's channel configured on the same group name.
	otherUser := seedRoutingUser(t, "other-user", "OWNEROTHER1")
	otherChannel := seedRoutingChannel(t, "other-owned", "default", otherUser.Id, 0)

	t.Run("owned token reaches only its owner's channel", func(t *testing.T) {
		seedRoutingToken(t, seller.Id, "ownedkey", "", string(model.RouteScopeOwned), "default", 0)
		selected, status := runRelaySelection(t, "ownedkey")
		require.Equal(t, http.StatusOK, status, "the owner's token must be able to call its own channel")
		assert.Equal(t, sellerChannel.Id, selected)
		assert.NotEqual(t, platformChannel.Id, selected, "self-use must not fall back to platform channels")
		assert.NotEqual(t, otherChannel.Id, selected, "self-use must never reach another user's channel")
	})

	t.Run("owned token keeps working while the channel is published", func(t *testing.T) {
		listing := &model.MarketplaceListing{
			SellerId: seller.Id, ChannelId: sellerChannel.Id, Title: "t",
			UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
			Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
			Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
			Status:       constant.MarketplaceListingStatusActive,
		}
		require.NoError(t, model.DB.Create(listing).Error)
		// The listing relation is derived, not a column, so it is applied the way
		// the cache sync applies it.
		reloaded, err := model.GetChannelById(sellerChannel.Id, true)
		require.NoError(t, err)
		reloaded.MarketplaceListingId = listing.Id
		require.NoError(t, reloaded.UpdateAbilities(model.DB))

		// The same self-use token still routes, which is the property the old
		// implementation broke by rewriting the channel group.
		selected, status := runRelaySelection(t, "ownedkey")
		require.Equal(t, http.StatusOK, status, "publishing must not break self-use")
		assert.Equal(t, sellerChannel.Id, selected)

		// The channel now serves both routing groups at once.
		abilities := model.GetAllEnableAbilities()
		var groups []string
		for _, ability := range abilities {
			if ability.ChannelId == sellerChannel.Id && ability.Model == "gpt-4o" {
				groups = append(groups, ability.Group)
			}
		}
		assert.Contains(t, groups, constant.OwnedGroup(seller.Id, "default"))
		assert.Contains(t, groups, constant.MarketplaceGroup(listing.Id))
	})

	t.Run("platform token cannot reach a user-owned channel", func(t *testing.T) {
		seedRoutingToken(t, buyer.Id, "platformkey", "default", "", "", 0)
		selected, status := runRelaySelection(t, "platformkey")
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, platformChannel.Id, selected,
			"a platform token must only see platform channels")
		assert.NotEqual(t, sellerChannel.Id, selected)
		assert.NotEqual(t, otherChannel.Id, selected)
	})

	t.Run("another user's token cannot reach the seller's channel", func(t *testing.T) {
		// A forged owned scope naming the seller's group must not resolve,
		// because the group must exist on the requesting user's own channels.
		seedRoutingToken(t, buyer.Id, "forgedkey", "", string(model.RouteScopeOwned), "default", 0)
		selected, status := runRelaySelection(t, "forgedkey")
		assert.NotEqual(t, sellerChannel.Id, selected,
			"another user must not be routed to the seller's channel")
		assert.NotEqual(t, http.StatusOK, status)
	})

	t.Run("a forged private group name in a normal token is refused", func(t *testing.T) {
		seedRoutingToken(t, buyer.Id, "privategroupkey", constant.OwnedGroup(seller.Id, "default"), "", "", 0)
		selected, _ := runRelaySelection(t, "privategroupkey")
		assert.Zero(t, selected, "a token naming a private routing group must not be routed")
	})

	t.Run("a marketplace group in a normal token is refused", func(t *testing.T) {
		seedRoutingToken(t, buyer.Id, "mktgroupkey", constant.MarketplaceGroup(4242), "", "", 0)
		selected, status := runRelaySelection(t, "mktgroupkey")
		assert.Zero(t, selected, "an ordinary token must not gain marketplace routing")
		assert.Equal(t, http.StatusForbidden, status)
	})
}

// TestOwnedRouteIsIdenticalWithMemoryCacheEnabled covers gate G1's requirement
// that the routing result does not depend on which cache path serves the
// request. The memory cache builds its own group index, so a group-derivation
// bug could hide on either side.
// TestForgedChannelPinCannotReachAnotherUsersChannel covers the G1 requirement that
// an arbitrary channel pin must not let a self-use token reach the seller. A pin is
// the most direct attempt: the client supplies the target's channel id itself, so
// the ownership check must run before the pin is honoured rather than after.
func TestForgedChannelPinCannotReachAnotherUsersChannel(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))

	seller := seedRoutingUser(t, "pin-seller", "PINSELECTR1")
	attacker := seedRoutingUser(t, "pin-attacker", "PINATTACKR1")
	sellerChannel := seedRoutingChannel(t, "pin-seller-owned", "default", seller.Id, 0)
	attackerChannel := seedRoutingChannel(t, "pin-attacker-owned", "default", attacker.Id, 0)

	// The attacker's own self-use token, configured on the group both users share.
	seedRoutingToken(t, attacker.Id, "pinattackkey", "", string(model.RouteScopeOwned), "default", 0)

	pinTo := func(t *testing.T, channelId int) (int, int) {
		t.Helper()
		selected := 0
		status := 0
		engine := gin.New()
		engine.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) {
			// Add the pin exactly the way the auth middleware does for an
			// administrator-supplied channel id, so the selector sees a real pin.
			service.GetChannelConstraints(c).AddPin(dto.ChannelPin{
				ChannelId: channelId,
				Source:    dto.PinSourceToken,
				Rank:      dto.PinRankToken,
				RetryMode: dto.PinRetrySingleAttempt,
			})
			channel, _, selectErr := service.SelectChannelForRequest(c, "gpt-4o", &service.RetryParam{
				Ctx:         c,
				ModelName:   "gpt-4o",
				TokenGroup:  common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
				RequestPath: c.Request.URL.Path,
				Retry:       common.GetPointer(0),
			})
			if selectErr != nil {
				status = selectErr.StatusCode
				c.Status(selectErr.StatusCode)
				return
			}
			selected = channel.Id
			c.Status(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req.Header.Set("Authorization", "Bearer pinattackkey")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, req)
		if status == 0 {
			status = recorder.Code
		}
		return selected, status
	}

	t.Run("pinning the seller's channel is refused", func(t *testing.T) {
		selected, status := pinTo(t, sellerChannel.Id)
		assert.NotEqual(t, sellerChannel.Id, selected,
			"a forged pin must never select another user's channel")
		assert.NotEqual(t, http.StatusOK, status,
			"a forged pin must be refused rather than served")
	})

	t.Run("pinning the attacker's own channel still works", func(t *testing.T) {
		selected, status := pinTo(t, attackerChannel.Id)
		assert.Equal(t, http.StatusOK, status,
			"the ownership check must not break a legitimate pin to one's own channel")
		assert.Equal(t, attackerChannel.Id, selected)
	})
}

func TestOwnedRouteIsIdenticalWithMemoryCacheEnabled(t *testing.T) {
	require.NoError(t, i18n.Init())
	previous := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() {
		common.MemoryCacheEnabled = previous
		model.InitChannelCache()
	})

	setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))

	seller := seedRoutingUser(t, "cache-seller", "OWNERCACHE1")
	sellerChannel := seedRoutingChannel(t, "cache-owned", "default", seller.Id, 0)
	platformChannel := seedRoutingChannel(t, "cache-platform", "default", 0, 0)
	otherUser := seedRoutingUser(t, "cache-other", "OWNERCACHE2")
	otherChannel := seedRoutingChannel(t, "cache-other-owned", "default", otherUser.Id, 0)
	seedRoutingToken(t, seller.Id, "cacheownedkey", "", string(model.RouteScopeOwned), "default", 0)
	seedRoutingToken(t, seller.Id+100000, "cacheplatformkey", "default", "", "", 0)

	model.InitChannelCache()

	selected, status := runRelaySelection(t, "cacheownedkey")
	require.Equal(t, http.StatusOK, status, "the cached path must serve the owner's own channel")
	assert.Equal(t, sellerChannel.Id, selected)
	assert.NotEqual(t, platformChannel.Id, selected)
	assert.NotEqual(t, otherChannel.Id, selected)
}

// TestOwnedTokenFailsWhenChannelIsDisabled covers the other half of gate G1: the
// channel's own status remains the single gate for self-use.
func TestOwnedTokenFailsWhenChannelIsDisabled(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	seller := seedRoutingUser(t, "disabled-seller", "OWNERDISABLED1")
	channel := seedRoutingChannel(t, "to-disable", "default", seller.Id, 0)
	seedRoutingToken(t, seller.Id, "disablekey", "", string(model.RouteScopeOwned), "default", 0)
	// A platform channel exists so the failure cannot be blamed on an empty pool.
	seedRoutingChannel(t, "platform-fallback", "default", 0, 0)

	selected, status := runRelaySelection(t, "disablekey")
	require.Equal(t, http.StatusOK, status, "sanity: the owned route works while enabled")
	require.Equal(t, channel.Id, selected)

	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Update("status", common.ChannelStatusManuallyDisabled).Error)
	model.InitChannelCache()

	selected, _ = runRelaySelection(t, "disablekey")
	assert.Zero(t, selected,
		"a disabled channel must not serve self-use, and must not fall back to platform channels")
}

// TestOwnedTokenStopsWorkingAfterItsGroupIsReconfigured covers the plan's rule that
// revoking or modifying a channel restricts old self-use tokens. The self-use group
// is validated per request against the owner's current channel configuration, so
// renaming a channel's group must immediately stop a token that still names the old
// one — it must not keep working from a cached decision, and it must not silently
// fall back to the platform pool.
func TestOwnedTokenStopsWorkingAfterItsGroupIsReconfigured(t *testing.T) {
	require.NoError(t, i18n.Init())
	setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"premium":1}`))

	seller := seedRoutingUser(t, "reconfig-seller", "OWNERRECONF1")
	channel := seedRoutingChannel(t, "reconfig-owned", "default", seller.Id, 0)
	seedRoutingToken(t, seller.Id, "reconfigkey", "", string(model.RouteScopeOwned), "default", 0)
	// A platform channel on the old group name, so a silent fallback would be visible.
	seedRoutingChannel(t, "reconfig-platform", "default", 0, 0)

	selected, status := runRelaySelection(t, "reconfigkey")
	require.Equal(t, http.StatusOK, status, "sanity: the token works while its group is configured")
	require.Equal(t, channel.Id, selected)

	// The seller reconfigures the channel onto a different group.
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Update("group", "premium").Error)
	model.InitChannelCache()

	selected, status = runRelaySelection(t, "reconfigkey")
	assert.Zero(t, selected,
		"a token naming a group the owner no longer configures must not resolve a channel")
	assert.NotEqual(t, http.StatusOK, status,
		"the request must be refused rather than served by another pool")

	// A group the owner has never configured is refused even earlier, by the
	// ownership check itself, rather than by finding an empty routing pool.
	seedRoutingToken(t, seller.Id, "unconfiguredkey", "", string(model.RouteScopeOwned), "never-configured", 0)
	selected, status = runRelaySelection(t, "unconfiguredkey")
	assert.Zero(t, selected)
	assert.Equal(t, http.StatusForbidden, status,
		"a group the owner never configured must be refused by the ownership check")

	// The token becomes usable again once the owner configures the new group, which
	// shows the rule is a live check rather than a permanent invalidation. Rebuilding
	// the channel's abilities is part of reconfiguring it: the routing pool is
	// derived from them, so without this step the group exists but has no route.
	reconfigured, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.NoError(t, reconfigured.UpdateAbilities(model.DB))
	require.NoError(t, model.DB.Model(&model.Token{}).
		Where("user_id = ? AND key = ?", seller.Id, "reconfigkey").
		Update("owned_group", "premium").Error)
	selected, status = runRelaySelection(t, "reconfigkey")
	assert.Equal(t, http.StatusOK, status,
		"pointing the token at the owner's current group must work again")
	assert.Equal(t, channel.Id, selected)
}

// TestMarketplaceTokenCannotCallManagementAPI covers the plan's "marketplace
// dedicated tokens must not call management endpoints" rule. Management routes are
// guarded by UserAuth, which authenticates dashboard sessions and personal access
// tokens; a relay API key presented as a bearer token must therefore be rejected
// rather than acting as the buyer.
func TestMarketplaceTokenCannotCallManagementAPI(t *testing.T) {
	require.NoError(t, i18n.Init())
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	_, token := seedMarketplaceAuthFixtureWithTokenExpiry(t, buyer, constant.MarketplaceOrderStatusActive, common.GetTimestamp()+3600, -1)

	reached := false
	engine := gin.New()
	// A representative management endpoint: reading the buyer's own tokens.
	engine.GET("/api/token/", UserAuth(), func(c *gin.Context) {
		reached = true
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/api/token/", nil)
	req.Header.Set("Authorization", "Bearer "+token.Key)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)

	assert.False(t, reached,
		"a marketplace relay key must not authenticate a management endpoint")
	assert.NotEqual(t, http.StatusOK, recorder.Code)
}
