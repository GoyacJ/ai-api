package service

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// setupOwnedRoutingTest wires a throwaway database holding the models the
// routing-group and route-scope rules read.
func setupOwnedRoutingTest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	previousMain := common.MainDatabaseType()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	model.ConfigureCommonColumns()
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.SetMainDatabaseType(previousMain)
		model.ConfigureCommonColumns()
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.User{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{},
	))
}

// seedOwnedChannel creates a user-owned channel with the given configured groups.
func seedOwnedChannel(t *testing.T, userId int, groups string, status int) *model.Channel {
	t.Helper()
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-owned", Name: "owned",
		Models: "gpt-4o", Group: groups, Status: status,
		OwnerUserId: userId, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	return channel
}

// TestOwnedChannelRoutingGroupsCoverSelfUseAndMarketplace covers the routing
// contract that makes publishing additive: a published channel must serve both
// its owner's private group and its marketplace group at the same time.
func TestOwnedChannelRoutingGroupsCoverSelfUseAndMarketplace(t *testing.T) {
	setupOwnedRoutingTest(t)
	const sellerId = 42

	// Unpublished: only the owner's private routing group, never the raw name.
	channel := seedOwnedChannel(t, sellerId, "default,vip", common.ChannelStatusEnabled)
	assert.Equal(t,
		[]string{constant.OwnedGroup(sellerId, "default"), constant.OwnedGroup(sellerId, "vip")},
		channel.GetRoutingGroups(),
		"a user-owned channel must route only on derived private groups")
	assert.NotContains(t, channel.GetRoutingGroups(), "default")

	// The private group must be scoped to the owner, so two users configuring the
	// same group name can never share a routing pool.
	other := seedOwnedChannel(t, 43, "default", common.ChannelStatusEnabled)
	assert.NotEqual(t, channel.GetRoutingGroups()[0], other.GetRoutingGroups()[0],
		"the same group name must not collide across owners")

	// Published: the marketplace group is added next to the private groups.
	channel.MarketplaceListingId = 7
	assert.Equal(t,
		[]string{constant.OwnedGroup(sellerId, "default"), constant.OwnedGroup(sellerId, "vip"), constant.MarketplaceGroup(7)},
		channel.GetRoutingGroups(),
		"publishing must add the marketplace group without dropping self-use")

	// Paused: the marketplace group disappears, the private groups remain.
	channel.MarketplaceListingId = 0
	assert.Equal(t,
		[]string{constant.OwnedGroup(sellerId, "default"), constant.OwnedGroup(sellerId, "vip")},
		channel.GetRoutingGroups(),
		"pausing must withdraw only the marketplace route")

	// Platform channels keep routing on their configured names.
	platform := &model.Channel{Group: "default,vip", Models: "gpt-4o"}
	assert.Equal(t, []string{"default", "vip"}, platform.GetRoutingGroups(),
		"a platform channel must keep routing on its configured groups")
}

// TestOwnedGroupIsNotAddressableByAnotherUser covers the isolation property of
// the derived private group: the value is bound to the owner id.
func TestOwnedGroupIsNotAddressableByAnotherUser(t *testing.T) {
	sellerGroup := constant.OwnedGroup(42, "default")
	assert.True(t, constant.IsOwnedGroup(sellerGroup))
	assert.False(t, constant.IsOwnedGroup("default"))
	// A different owner resolves the same configured name to a different pool.
	assert.NotEqual(t, sellerGroup, constant.OwnedGroup(43, "default"))
	assert.NotEqual(t, sellerGroup, constant.OwnedGroup(42, "vip"))
	// The raw configured name never leaks into the routing group.
	assert.NotContains(t, sellerGroup, "default")
}

// TestResolveOwnedTokenGroupRequiresTheOwnersConfiguredGroup covers the
// server-side derivation used at authentication time. The client only ever names
// a group; the private group and the owner id are reconstructed here, so a token
// cannot be pointed at another user's pool or at a marketplace route.
func TestResolveOwnedTokenGroupRequiresTheOwnersConfiguredGroup(t *testing.T) {
	setupOwnedRoutingTest(t)
	seller := &model.User{
		Username: "seller", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "OWNER1",
	}
	require.NoError(t, model.DB.Create(seller).Error)
	seedOwnedChannel(t, seller.Id, "default", common.ChannelStatusEnabled)

	// A group the owner really configured resolves to that owner's private group.
	group, err := ResolveOwnedTokenGroup(&model.Token{UserId: seller.Id, OwnedGroup: "default"})
	require.NoError(t, err)
	assert.Equal(t, constant.OwnedGroup(seller.Id, "default"), group)

	// A group nobody configured is refused, so a token cannot name a pool that
	// only exists in someone else's channel configuration.
	_, err = ResolveOwnedTokenGroup(&model.Token{UserId: seller.Id, OwnedGroup: "someone-elses"})
	assert.Error(t, err)

	// Another user's configured group is likewise refused: the same name only
	// resolves for the owner whose channel actually carries it.
	other := &model.User{
		Username: "other", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "OWNER2",
	}
	require.NoError(t, model.DB.Create(other).Error)
	_, err = ResolveOwnedTokenGroup(&model.Token{UserId: other.Id, OwnedGroup: "default"})
	assert.Error(t, err, "an unconfigured group must not resolve for another user")

	// Derived group shapes are refused outright, so a client cannot address a
	// private or marketplace pool by name.
	for _, forged := range []string{
		constant.OwnedGroup(seller.Id, "default"),
		constant.MarketplaceGroup(7),
	} {
		_, err := ResolveOwnedTokenGroup(&model.Token{UserId: seller.Id, OwnedGroup: forged})
		assert.Error(t, err, "forged group %q must be refused", forged)
	}

	// No group selected is an explicit error rather than a silent platform route.
	_, err = ResolveOwnedTokenGroup(&model.Token{UserId: seller.Id})
	assert.ErrorIs(t, err, ErrOwnedGroupRequired)
}

// TestChannelAllowedByRouteScope covers the authorization gate applied to every
// channel-selection path. It is the last line of defence against a forged group
// name or a guessed channel id.
func TestChannelAllowedByRouteScope(t *testing.T) {
	setupOwnedRoutingTest(t)
	const sellerId = 42
	const buyerId = 43

	owned := seedOwnedChannel(t, sellerId, "default", common.ChannelStatusEnabled)
	platform := &model.Channel{
		Group: "default", Models: "gpt-4o", Status: common.ChannelStatusEnabled,
	}
	listingChannel := seedOwnedChannel(t, sellerId, "default", common.ChannelStatusEnabled)
	listingChannel.MarketplaceListingId = 7

	newContext := func(ownedUserId, marketplaceOrderId int) *gin.Context {
		c, _ := gin.CreateTestContext(nil)
		if ownedUserId > 0 {
			common.SetContextKey(c, constant.ContextKeyOwnedUserId, ownedUserId)
		}
		if marketplaceOrderId > 0 {
			common.SetContextKey(c, constant.ContextKeyMarketplaceOrderId, marketplaceOrderId)
		}
		return c
	}

	t.Run("owned token reaches only its own channels", func(t *testing.T) {
		c := newContext(sellerId, 0)
		assert.True(t, ChannelAllowedByRouteScope(c, owned))
		assert.True(t, ChannelAllowedByRouteScope(c, listingChannel),
			"an owner may use their own channel whether or not it is published")
		assert.False(t, ChannelAllowedByRouteScope(c, platform),
			"a self-use token must not fall back to platform channels")
	})

	t.Run("owned token cannot reach another user's channel", func(t *testing.T) {
		c := newContext(buyerId, 0)
		assert.False(t, ChannelAllowedByRouteScope(c, owned),
			"a forged owner id or guessed channel id must be refused")
	})

	t.Run("explicit owned token binds one channel without groups", func(t *testing.T) {
		c := newContext(sellerId, 0)
		common.SetContextKey(c, constant.ContextKeyOwnedChannelId, owned.Id)
		assert.True(t, ChannelAllowedByRouteScope(c, owned))
		assert.False(t, ChannelAllowedByRouteScope(c, listingChannel))
		resolved, err := ResolveOwnedTokenChannel(&model.Token{UserId: sellerId, OwnedChannelId: owned.Id})
		require.NoError(t, err)
		assert.Equal(t, owned.Id, resolved.Id)
		assert.Error(t, ValidateOwnedChannelForUser(buyerId, owned.Id))
	})

	t.Run("platform purpose does not change when owned", func(t *testing.T) {
		platformOwned := *platform
		platformOwned.OwnerUserId = sellerId
		platformOwned.ResourceScope = model.ChannelResourceScopePlatform
		assert.True(t, ChannelAllowedByRouteScope(newContext(0, 0), &platformOwned))
		assert.False(t, ChannelAllowedByRouteScope(newContext(sellerId, 0), &platformOwned))
		assert.Equal(t, []string{"default"}, platformOwned.GetRoutingGroups())
	})

	t.Run("legacy owned pin cannot leave selected group", func(t *testing.T) {
		c := newContext(sellerId, 0)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, constant.OwnedGroup(sellerId, "vip"))
		assert.False(t, ChannelAllowedByRouteScope(c, owned))
	})

	t.Run("platform token reaches only platform channels", func(t *testing.T) {
		c := newContext(0, 0)
		assert.True(t, ChannelAllowedByRouteScope(c, platform))
		assert.False(t, ChannelAllowedByRouteScope(c, owned),
			"a platform token must never be routed to a user-owned channel")
		assert.False(t, ChannelAllowedByRouteScope(c, listingChannel),
			"a platform token must never reach a listed channel's marketplace route")
	})

	t.Run("marketplace order reaches only its listing's channel", func(t *testing.T) {
		c := newContext(0, 1)
		seedMarketplaceOrderForRouting(t, 1, 7, buyerId)
		assert.True(t, ChannelAllowedByRouteScope(c, listingChannel))
		assert.False(t, ChannelAllowedByRouteScope(c, owned),
			"an order must not reach the seller's other channels")
		assert.False(t, ChannelAllowedByRouteScope(c, platform))
	})

	t.Run("marketplace order with unknown listing fails closed", func(t *testing.T) {
		c := newContext(0, 2)
		assert.False(t, ChannelAllowedByRouteScope(c, listingChannel),
			"an unresolvable order must deny access rather than fall through")
	})

	t.Run("a disabled channel is refused on both routes", func(t *testing.T) {
		// The database selection path picks candidates from ability rows, so a
		// stale enabled ability must not be able to serve a disabled channel.
		disabled := seedOwnedChannel(t, sellerId, "default", common.ChannelStatusManuallyDisabled)
		disabled.MarketplaceListingId = 7
		assert.False(t, ChannelAllowedByRouteScope(newContext(sellerId, 0), disabled),
			"a disabled channel must not serve its owner's self-use route")
		assert.False(t, ChannelAllowedByRouteScope(newContext(0, 0), disabled),
			"a disabled channel must not be reachable as a platform channel")
	})

	t.Run("nil inputs are refused", func(t *testing.T) {
		assert.False(t, ChannelAllowedByRouteScope(nil, owned))
		assert.False(t, ChannelAllowedByRouteScope(newContext(0, 0), nil))
	})
}

// seedMarketplaceOrderForRouting creates an active order whose listing id is
// fixed, so the marketplace branch of the route-scope gate can be exercised.
func seedMarketplaceOrderForRouting(t *testing.T, orderId int, listingId int, buyerId int) {
	t.Helper()
	listing := &model.MarketplaceListing{
		Id: listingId, SellerId: 42, ChannelId: 900 + listingId, Title: "listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	order := &model.MarketplaceOrder{
		Id: orderId, ListingId: listingId, BuyerId: buyerId, SellerId: 42,
		PackageSnapshot: `{"id":"p1","quota":100,"duration_seconds":100,"price":90}`,
		ModelsSnapshot:  listing.Models,
		TotalQuota:      100, RemainQuota: 100, PaidQuota: 90,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(order).Error)
	InvalidateMarketplaceOrder(orderId)
	t.Cleanup(func() { InvalidateMarketplaceOrder(orderId) })
}

// TestUserOwnsChannelGroupIgnoresUnrelatedGroups covers the membership query that
// backs owned-group validation: it must match the configured group exactly and
// must not treat a prefix or an unrelated group as a match.
func TestUserOwnsChannelGroupIgnoresUnrelatedGroups(t *testing.T) {
	setupOwnedRoutingTest(t)
	seller := &model.User{
		Username: "seller", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "OWNER3",
	}
	require.NoError(t, model.DB.Create(seller).Error)
	seedOwnedChannel(t, seller.Id, "default,vip", common.ChannelStatusEnabled)

	for _, group := range []string{"default", "vip"} {
		ok, err := model.UserOwnsChannelGroup(seller.Id, group)
		require.NoError(t, err)
		assert.True(t, ok, "configured group %q must be found", group)
	}
	// A prefix or a longer name must not match, and neither must another user.
	for _, group := range []string{"def", "default2", "v", "other"} {
		ok, err := model.UserOwnsChannelGroup(seller.Id, group)
		require.NoError(t, err)
		assert.False(t, ok, "group %q must not match", group)
	}
	other, err := model.UserOwnsChannelGroup(seller.Id+1, "default")
	require.NoError(t, err)
	assert.False(t, other, "another user must not own this group")
}

// TestChannelMarketplaceGroupFollowsListingState covers the derivation that keeps
// abilities in step with the listing state machine: only an active listing grants
// a marketplace route.
func TestChannelMarketplaceGroupFollowsListingState(t *testing.T) {
	setupOwnedRoutingTest(t)
	channel := seedOwnedChannel(t, 42, "default", common.ChannelStatusEnabled)

	for _, tc := range []struct {
		status     string
		published  bool
		wantGroups int
	}{
		{constant.MarketplaceListingStatusActive, true, 2},
		{constant.MarketplaceListingStatusPaused, false, 1},
		{constant.MarketplaceListingStatusBanned, false, 1},
		{constant.MarketplaceListingStatusPendingReview, false, 1},
		{constant.MarketplaceListingStatusDraft, false, 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			require.NoError(t, model.DB.Where("channel_id = ? OR 1 = 1", channel.Id).
				Delete(&model.MarketplaceListing{}).Error)
			listing := &model.MarketplaceListing{
				SellerId: 42, ChannelId: channel.Id, Title: "t",
				UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
				Models:       `[]`, Packages: `[]`, Status: tc.status,
			}
			require.NoError(t, model.DB.Create(listing).Error)

			byChannel, err := model.ActiveMarketplaceListingByChannel()
			require.NoError(t, err)
			channel.MarketplaceListingId = byChannel[channel.Id]
			groups := channel.GetRoutingGroups()
			assert.Len(t, groups, tc.wantGroups, "groups=%v", groups)
			hasMarketplace := false
			for _, group := range groups {
				if constant.IsMarketplaceGroup(group) {
					hasMarketplace = true
				}
			}
			assert.Equal(t, tc.published, hasMarketplace)
			assert.Contains(t, groups, constant.OwnedGroup(42, "default"),
				"the owner's private route must survive every listing state")
		})
	}
}

// TestMarketplaceEndpointEligibilityMatchesServerGate pins the published
// eligibility list against the endpoints the relay actually enforces, so the
// publish/purchase pages and the runtime gate cannot drift apart.
func TestMarketplaceEndpointEligibilityMatchesServerGate(t *testing.T) {
	eligibility := MarketplaceEndpointEligibilityFor()
	require.NotEmpty(t, eligibility)

	tokenModes := map[string]bool{}
	for _, entry := range eligibility {
		require.NotEmpty(t, entry.Endpoint)
		require.NotEmpty(t, entry.Modes, "every endpoint must list at least one sellable mode")
		for _, mode := range entry.Modes {
			assert.True(t, constant.IsMarketplacePackageMode(mode),
				"endpoint %q lists an unknown mode %q", entry.Endpoint, mode)
		}
		// Time packages sell only truly probeable endpoints, even though their
		// bound is validity rather than a metered quantity.
		assert.Contains(t, entry.Modes, constant.MarketplacePackageModeTime,
			"a time package may sell %q", entry.Endpoint)
		if slices.Contains(entry.Modes, constant.MarketplacePackageModeTokens) {
			tokenModes[entry.Endpoint] = true
			assert.Empty(t, entry.Reason, "a fully sellable endpoint needs no reason")
		} else {
			assert.NotEmpty(t, entry.Reason,
				"an endpoint a tokens package cannot sell must state why")
		}
	}

	advertised := make(map[string]bool, len(eligibility))
	for _, entry := range eligibility {
		advertised[entry.Endpoint] = true
		assert.True(t, IsMarketplaceEndpointProbeable(entry.Endpoint), "advertised values must be canonical keys accepted by publication")
	}
	assert.True(t, advertised["images"], "images have an actual generation probe")
	for _, endpoint := range []string{"audio", "tasks", "moderations", "completions", "realtime"} {
		assert.False(t, advertised[endpoint], "unverified endpoints must not be advertised as sellable")
	}
	// The text endpoints the relay admits for tokens mode must appear as sellable.
	for _, endpoint := range []string{MarketplaceEndpointChatCompletions, MarketplaceEndpointResponses, MarketplaceEndpointMessages, MarketplaceEndpointGeminiGenerate} {
		assert.True(t, tokenModes[endpoint],
			"%q is served by a tokens package and must be advertised as sellable", endpoint)
	}
	// Endpoints the relay refuses for tokens mode must be advertised as such.
	// moderations shares the OpenAI relay format with chat completions but returns
	// no token usage, so a format-level check would wrongly sell it.
	for _, endpoint := range []string{"images", "audio", "embeddings", "rerank", "tasks", "moderations"} {
		assert.False(t, tokenModes[endpoint],
			"%q has no token accounting and must not be advertised for a tokens package", endpoint)
	}
}

// TestDatabaseSelectionKeepsCandidatesWhenMarketplaceSchemaIsAbsent covers the
// fail-safe behaviour of the database selection path: resolving the marketplace
// listing relation must only ever ADD a routing group. When the relation cannot
// be read (for example a deployment whose schema predates the marketplace), the
// pre-existing platform and private routes must survive instead of the whole
// candidate list being dropped.
func TestDatabaseSelectionKeepsCandidatesWhenMarketplaceSchemaIsAbsent(t *testing.T) {
	// A dedicated database WITHOUT the marketplace tables.
	gin.SetMode(gin.TestMode)
	previousDB := model.DB
	previousMain := common.MainDatabaseType()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	model.ConfigureCommonColumns()
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousMain)
		model.ConfigureCommonColumns()
	})
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))

	// A normal platform channel with a routable group.
	platform := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-plat", Name: "plat",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, db.Create(platform).Error)
	require.NoError(t, platform.UpdateAbilities(db))

	// Selection must still find it even though marketplace_listings is missing.
	channel, err := model.GetChannel("default", "gpt-4o", 0, nil)
	require.NoError(t, err)
	require.NotNil(t, channel, "a platform route must survive an unreadable marketplace relation")
	assert.Equal(t, platform.Id, channel.Id)
}

// TestUpdateAbilitiesPreservesMarketplaceRouteForDatabaseLoadedChannel covers the
// destructive-edit hazard: UpdateAbilities deletes a channel's abilities and
// rebuilds them from the channel's routing groups. The marketplace group is
// derived from the listing relation rather than stored on the channel row, so a
// channel read straight from the database would rebuild WITHOUT it and silently
// drop a live listing's route on the next unrelated edit.
func TestUpdateAbilitiesPreservesMarketplaceRouteForDatabaseLoadedChannel(t *testing.T) {
	setupOwnedRoutingTest(t)
	const sellerId = 42

	channel := seedOwnedChannel(t, sellerId, "default", common.ChannelStatusEnabled)
	listing := &model.MarketplaceListing{
		SellerId: sellerId, ChannelId: channel.Id, Title: "live",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[]`, Status: constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)

	// Simulate a caller that loaded the channel from the database and never
	// resolved the listing relation (an unrelated edit, a tag change, an
	// upstream-model refresh).
	loaded, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Zero(t, loaded.MarketplaceListingId, "a plain database read does not carry the relation")
	require.NoError(t, loaded.UpdateAbilities(model.DB))

	groups := map[string]bool{}
	for _, ability := range model.GetAllEnableAbilities() {
		if ability.ChannelId == channel.Id && ability.Model == "gpt-4o" {
			groups[ability.Group] = true
		}
	}
	assert.True(t, groups[constant.OwnedGroup(sellerId, "default")],
		"the owner's private route must survive the rebuild")
	assert.True(t, groups[constant.MarketplaceGroup(listing.Id)],
		"a live listing's marketplace route must survive an unrelated channel edit")

	// Once the listing stops being active the route is correctly withdrawn.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("status", constant.MarketplaceListingStatusPaused).Error)
	require.NoError(t, loaded.UpdateAbilities(model.DB))
	for _, ability := range model.GetAllEnableAbilities() {
		if ability.ChannelId == channel.Id {
			assert.False(t, constant.IsMarketplaceGroup(ability.Group),
				"a paused listing must not keep a marketplace route")
		}
	}
}

// TestImageBillingRefusesMarketplaceOrders covers the pricing-coherence rule: a
// marketplace order is priced exclusively from its own snapshot, which carries no
// image-quantity unit. Reaching the platform image path would leave the computed
// charge at zero and overwrite the snapshot reservation with nothing, so the
// request must be refused instead of being served unbilled.
func TestImageBillingRefusesMarketplaceOrders(t *testing.T) {
	setupOwnedRoutingTest(t)
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name        string
		orderId     int
		wantRefused bool
	}{
		{name: "marketplace order is refused", orderId: 99, wantRefused: true},
		{name: "non-marketplace request is unaffected", orderId: 0, wantRefused: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			info := &relaycommon.RelayInfo{MarketplaceOrderId: tc.orderId}
			apiErr := PrepareImageBillingForRequest(c, info, 1)
			if tc.wantRefused {
				require.NotNil(t, apiErr, "a marketplace image request must be refused")
				assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			} else {
				// Without a marketplace order the call proceeds into the normal
				// platform pricing path, which is out of scope here: the assertion
				// is only that it is not refused by this guard.
				if apiErr != nil {
					assert.NotContains(t, apiErr.Error(), "marketplace orders cannot be billed per image")
				}
			}
		})
	}
}

// TestListingStateTransitionsPreserveTheSellersConfiguredGroup is the D9 guard:
// approving a listing and disputing it must not rewrite the channel's configured
// Group. The marketplace route is derived from the listing relation, so overwriting
// the configured name destroys the seller's own routing pool — their self-use tokens
// stop resolving while the channel still appears published.
func TestListingStateTransitionsPreserveTheSellersConfiguredGroup(t *testing.T) {
	orderId, _, buyerId, _ := setupMarketplaceRefundTest(t, 0, 1000, 0.1, 0)

	var listing model.MarketplaceListing
	require.NoError(t, model.DB.First(&listing).Error)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", listing.ChannelId).
		Update("group", "default").Error)

	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, listing.ChannelId).Error)
	require.Equal(t, "default", channel.Group)

	// A dispute takes the listing off the marketplace but must leave the channel's
	// configured group, its status, and therefore the owner's private route intact.
	_, err := OpenMarketplaceDispute(orderId, buyerId, "not as advertised")
	require.NoError(t, err)

	var afterDispute model.Channel
	require.NoError(t, model.DB.First(&afterDispute, listing.ChannelId).Error)
	assert.Equal(t, "default", afterDispute.Group,
		"disputing a listing must not rewrite the seller's configured group")
	assert.Equal(t, common.ChannelStatusEnabled, afterDispute.Status,
		"a dispute only withdraws the marketplace route; the owner's own channel stays enabled")
	assert.Contains(t, afterDispute.GetRoutingGroups(), constant.OwnedGroup(afterDispute.OwnerUserId, "default"),
		"the seller's private route must survive the dispute")
	assert.NotContains(t, afterDispute.GetRoutingGroups(), constant.MarketplaceGroup(listing.Id),
		"the marketplace route must be withdrawn while the dispute is open")

	// Resolving the dispute restores the marketplace route without touching the
	// configured group either.
	disputes, _, err := model.QueryMarketplaceDisputes(model.MarketplaceDisputeQuery{OrderId: orderId, Limit: 1})
	require.NoError(t, err)
	require.Len(t, disputes, 1)
	_, err = ResolveMarketplaceDispute(disputes[0].Id, true, 0, "rejected", 1)
	require.NoError(t, err)

	var afterResolve model.Channel
	require.NoError(t, model.DB.First(&afterResolve, listing.ChannelId).Error)
	assert.Equal(t, "default", afterResolve.Group,
		"resolving a dispute must not rewrite the seller's configured group")
	assert.Contains(t, afterResolve.GetRoutingGroups(), constant.OwnedGroup(afterResolve.OwnerUserId, "default"),
		"the seller's private route must still be reachable after the listing returns")
}
