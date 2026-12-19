package controller

import (
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// This file holds the G4 acceptance cases. They require a real, controlled,
// PUBLIC HTTPS/443 upstream whose certificate validates through the production
// DNS/SSRF checks; point G4_UPSTREAM_URL at one to run them, otherwise they skip.
//
// A loopback or plain-HTTP stub deliberately does NOT satisfy these cases: the
// plan forbids relaxing the marketplace address rules to accommodate one, so the
// only honest way to exercise publish and custom-listing relay is over the real
// address family the feature is meant to serve.

// TestG4TimePackageRealCall covers the second half of the plan's acceptance rule:
// both a token package and a TIME package must each be exercised with a real external
// call. A time package is billed by the passage of its validity period, so the
// assertions differ from the token case in a way that matters: the request must reach
// the upstream, the order must record served time, and the buyer's wallet must be
// untouched, because the package was paid for once at purchase.
func TestG4TimePackageRealCall(t *testing.T) {
	raw := os.Getenv("G4_UPSTREAM_URL")
	if raw == "" {
		t.Skip("G4_UPSTREAM_URL not set")
	}
	require.NoError(t, i18n.Init())
	// These two tables are process-wide. Overwriting the group ratios with only
	// "default" would remove "vip"/"svip" for every later test in the package, so
	// save and restore them here rather than relying on a fixture to do it.
	previousRatios := ratio_setting.ModelRatio2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))

	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)
	sellerId := listing.SellerId

	customSettings := marketplace_setting.GetMarketplaceSetting()
	previousCustom, previousReview, previousAge := customSettings.CustomEnabled, customSettings.CustomRequireReview, customSettings.CustomSellerMinAccountAge
	customSettings.CustomEnabled = true
	customSettings.CustomRequireReview = false
	customSettings.CustomSellerMinAccountAge = 0
	t.Cleanup(func() {
		customSettings.CustomEnabled = previousCustom
		customSettings.CustomRequireReview = previousReview
		customSettings.CustomSellerMinAccountAge = previousAge
	})
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", sellerId).
		Update("email", "g4-time-seller@example.com").Error)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-g4-time", Name: "g4-time",
		Models: "gpt-4o", Group: "default",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelCustom,
	}
	channel.BaseURL = &raw
	require.NoError(t, model.DB.Create(channel).Error)

	listing.ChannelId = channel.Id
	listing.UpstreamMode = constant.MarketplaceUpstreamModeCustom
	listing.Models = `[{"model":"gpt-4o","input_price":2.0,"output_price":8.0}]`
	// A time package: validity plus per-order limits, and no token or amount balance.
	listing.Packages = `[{"id":"d1","mode":"time","duration_seconds":3600,"price":1000,"max_requests_per_minute":0,"max_concurrency":0}]`
	listing.Status = constant.MarketplaceListingStatusDraft
	require.NoError(t, model.DB.Save(listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/listings/%d/publish", listing.Id), "", sellerId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, "publish must succeed against the public upstream: %s", message)

	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"d1","consent":true,"consent_time":%d}`,
			listing.Id, common.GetTimestamp()), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, "purchase must succeed: %s", message)

	var purchased struct {
		Data struct {
			Id              int    `json:"id"`
			TokenId         int    `json:"token_id"`
			Mode            string `json:"mode"`
			DurationSeconds int64  `json:"duration_seconds"`
			TotalTokens     int64  `json:"total_tokens"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &purchased))
	assert.Equal(t, constant.MarketplacePackageModeTime, purchased.Data.Mode)
	assert.EqualValues(t, 3600, purchased.Data.DurationSeconds)
	assert.Zero(t, purchased.Data.TotalTokens, "a time package grants no token balance")

	buyerBefore, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)

	var token model.Token
	require.NoError(t, model.DB.First(&token, purchased.Data.TokenId).Error)
	relay := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, relay.Code,
		"a time package must serve over the real upstream: %s", relay.Body.String())

	// The wallet is untouched: a time package is paid for once, at purchase.
	buyerAfter, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)
	assert.Equal(t, buyerBefore, buyerAfter,
		"a served time-package request must not debit the wallet")

	order, err := model.GetMarketplaceOrderById(purchased.Data.Id)
	require.NoError(t, err)
	assert.Zero(t, order.UsedTokens, "a time order must never meter tokens")
	assert.Zero(t, order.UsedQuota, "a time order must not charge quota per request")
	assert.True(t, model.MarketplaceTokenOrderBalanced(order),
		"the token conservation identity holds trivially for a time order")
}

// TestG4CustomListingPublishReachable runs the real publish path against a public
// HTTPS/443 upstream and reports the exact failure when it is refused.
func TestG4CustomListingPublishReachable(t *testing.T) {
	raw := os.Getenv("G4_UPSTREAM_URL")
	if raw == "" {
		t.Skip("G4_UPSTREAM_URL not set")
	}
	sellerId := setupMarketplaceSellerTest(t)

	// Custom upstreams are an operator switch; this acceptance case exercises that
	// mode, so it must be on. Review is off so publish activates immediately.
	customSettings := marketplace_setting.GetMarketplaceSetting()
	previousCustom, previousReview := customSettings.CustomEnabled, customSettings.CustomRequireReview
	previousAge := customSettings.CustomSellerMinAccountAge
	customSettings.CustomEnabled = true
	customSettings.CustomRequireReview = false
	// The seller-account-age gate is an operator trust policy, not part of what this
	// case verifies; the subject here is the public HTTPS/443 upstream check.
	customSettings.CustomSellerMinAccountAge = 0
	t.Cleanup(func() {
		customSettings.CustomEnabled = previousCustom
		customSettings.CustomRequireReview = previousReview
		customSettings.CustomSellerMinAccountAge = previousAge
	})

	// Binding an email is another operator trust gate for custom sellers.
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", sellerId).
		Update("email", "g4-seller@example.com").Error)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-g4", Name: "g4-custom",
		Models: "gpt-4o", Group: "default",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelCustom,
	}
	channel.BaseURL = &raw
	require.NoError(t, model.DB.Create(channel).Error)

	listing := model.MarketplaceListing{
		SellerId: sellerId, ChannelId: channel.Id, Title: "g4",
		UpstreamMode: constant.MarketplaceUpstreamModeCustom,
		Models:       `[{"model":"gpt-4o","input_price":2.0,"output_price":8.0}]`,
		Packages:     `[{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}]`,
		Status:       constant.MarketplaceListingStatusDraft,
	}
	require.NoError(t, model.DB.Create(&listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/listings/%d/publish", listing.Id), "", sellerId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	t.Logf("publish success=%v message=%s body=%s", success, message, recorder.Body.String())
	require.True(t, success, "publish against a public HTTPS/443 upstream must succeed: %s", message)
}

// TestG4CustomListingPurchaseAndRelay completes A3/A4 for a CUSTOM listing: the
// buyer purchases the published token package and relays through the dedicated
// key over the public HTTPS/443 upstream, with the order settling on the real
// usage the provider reported.
func TestG4CustomListingPurchaseAndRelay(t *testing.T) {
	raw := os.Getenv("G4_UPSTREAM_URL")
	if raw == "" {
		t.Skip("G4_UPSTREAM_URL not set")
	}
	// The relay path translates several messages; load the catalog before any
	// negative branch can run.
	require.NoError(t, i18n.Init())
	// Publish runs a live channel test, which prices the probe request through the
	// shared ratio tables.
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)
	sellerId := listing.SellerId

	// Publish a custom listing whose channel points at the public upstream.
	customSettings := marketplace_setting.GetMarketplaceSetting()
	previousCustom, previousReview, previousAge := customSettings.CustomEnabled, customSettings.CustomRequireReview, customSettings.CustomSellerMinAccountAge
	customSettings.CustomEnabled = true
	customSettings.CustomRequireReview = false
	customSettings.CustomSellerMinAccountAge = 0
	t.Cleanup(func() {
		customSettings.CustomEnabled = previousCustom
		customSettings.CustomRequireReview = previousReview
		customSettings.CustomSellerMinAccountAge = previousAge
	})
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", sellerId).
		Update("email", "g4-seller@example.com").Error)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-g4", Name: "g4-custom",
		Models: "gpt-4o", Group: "default",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelCustom,
	}
	channel.BaseURL = &raw
	require.NoError(t, model.DB.Create(channel).Error)

	listing.ChannelId = channel.Id
	listing.UpstreamMode = constant.MarketplaceUpstreamModeCustom
	listing.Models = `[{"model":"gpt-4o","input_price":2.0,"output_price":8.0}]`
	// The package must cover the request's reserved upper bound: a tokens order
	// reserves that bound before calling upstream, so a package smaller than it is
	// refused outright rather than served and partially collected.
	//
	// The bound is max(prompt estimate, PreConsumedQuota=500) plus a conservative
	// output allowance of 4096 when the request declares no max_tokens (see
	// relay/helper/price_marketplace.go) — about 4596 for this short request. The
	// total must exceed that, yet stay small enough that the handful of locally
	// counted tokens produce a non-zero confirmed revenue:
	// floor(price × used / total) > 0.
	listing.Packages = `[{"id":"t1","mode":"tokens","total_tokens":5000,"price":1000}]`
	listing.Status = constant.MarketplaceListingStatusDraft
	require.NoError(t, model.DB.Save(listing).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		fmt.Sprintf("/api/user/marketplace/listings/%d/publish", listing.Id), "", sellerId)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	PublishMarketplaceSellerListing(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, "custom publish must succeed against the public upstream: %s", message)

	// A4: the buyer purchases the token package.
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"t1","consent":true,"consent_time":%d}`,
			listing.Id, common.GetTimestamp()), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, "purchase must succeed: %s", message)

	var purchased struct {
		Data struct {
			Id              int    `json:"id"`
			TokenId         int    `json:"token_id"`
			Mode            string `json:"mode"`
			TotalTokens     int64  `json:"total_tokens"`
			RemainingTokens int64  `json:"remaining_tokens"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &purchased))
	require.Equal(t, constant.MarketplacePackageModeTokens, purchased.Data.Mode)
	require.EqualValues(t, 5000, purchased.Data.TotalTokens)

	// The dedicated key really calls the public upstream through the gateway.
	var token model.Token
	require.NoError(t, model.DB.First(&token, purchased.Data.TokenId).Error)
	require.Equal(t, buyer.Id, token.UserId)
	require.Equal(t, purchased.Data.Id, token.MarketplaceOrderId)

	relay := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, relay.Code, "body=%s", relay.Body.String())

	// A5: the order consumed exactly the billed quantity and stayed conserved.
	//
	// A CUSTOM upstream is billed by LOCAL token counting, not by the usage the
	// provider reports (D12): the upstream is seller-controlled, so its usage
	// block is not trusted for money. The reported 1500 tokens are logged for
	// comparison but must not drive the charge.
	settled, err := model.GetMarketplaceOrderById(purchased.Data.Id)
	require.NoError(t, err)
	assert.Greater(t, settled.UsedTokens, int64(0),
		"the order must be charged for the locally counted usage")
	assert.Less(t, settled.UsedTokens, int64(1500),
		"a custom upstream is billed by local counting, not by the reported usage")
	assert.True(t, model.MarketplaceTokenOrderBalanced(settled),
		"total = remaining + reserved + used must hold after settlement")
	assert.EqualValues(t, settled.TotalTokens-settled.UsedTokens, settled.RemainingTokens)
	assert.LessOrEqual(t, settled.UsedTokens, settled.TotalTokens)
	assert.Greater(t, settled.RealizedGross, int64(0),
		"the seller's revenue must be confirmed for the served share")
	assert.Less(t, settled.RealizedGross, settled.PaidQuota,
		"only the served share of the price is confirmed")

}

// TestG4SelfUseRelayOverPublicUpstream covers A2 and the G1 self-use leg against a
// REAL public HTTPS/443 upstream: the seller's own ordinary token, scoped to their
// own channel, relays successfully both before and after the channel is published,
// and never touches a platform channel.
func TestG4SelfUseRelayOverPublicUpstream(t *testing.T) {
	raw := os.Getenv("G4_UPSTREAM_URL")
	if raw == "" {
		t.Skip("G4_UPSTREAM_URL not set")
	}
	require.NoError(t, i18n.Init())
	setupMarketplaceRelayTest(t)
	// A self-use request is funded by the ordinary wallet, so the subscription
	// fallback tables must exist even though no subscription is used here.
	require.NoError(t, model.DB.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPlan{}))
	// These two tables are process-wide. The relay fixture saves and restores the
	// ratios it writes, but these writes happen after that cleanup is registered, so
	// they need their own: overwriting the group ratios with only "default" would
	// remove "vip"/"svip" for every later test in the package.
	previousRatios := ratio_setting.ModelRatio2JSONString()
	previousGroupRatios := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))

	seller := &model.User{
		Username: "g4-self-seller", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "G4SELFSELLER",
		Quota: 100000000,
	}
	require.NoError(t, model.DB.Create(seller).Error)

	ownedChannel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-self-g4", Name: "self-g4",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
		OwnerUserId: seller.Id, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	ownedChannel.BaseURL = &raw
	require.NoError(t, model.DB.Create(ownedChannel).Error)
	require.NoError(t, ownedChannel.UpdateAbilities(model.DB))

	// A platform channel exists so a fallback would be visible rather than failing.
	platformChannel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-platform-g4", Name: "platform-g4",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, model.DB.Create(platformChannel).Error)
	require.NoError(t, platformChannel.UpdateAbilities(model.DB))

	// An ordinary self-use token: route_scope=owned, addressing the configured group.
	token := &model.Token{
		UserId: seller.Id, Key: "g4selfusekey", Status: common.TokenStatusEnabled,
		Name: "self-use", ExpiredTime: -1, UnlimitedQuota: true,
		RouteScope: string(model.RouteScopeOwned), OwnedGroup: "default",
	}
	require.NoError(t, model.DB.Create(token).Error)

	relay := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, relay.Code,
		"the seller's self-use token must relay over the real upstream: %s", relay.Body.String())

	// A2: the request was billed to the seller's ordinary wallet, not to any order.
	var consumeLog model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", seller.Id, model.LogTypeConsume).
		Order("id desc").First(&consumeLog).Error)
	assert.Zero(t, consumeLog.MarketplaceOrderId,
		"self-use must not create or consume a marketplace order")
	assert.Equal(t, ownedChannel.Id, consumeLog.ChannelId,
		"self-use must be served by the owner's own channel, not a platform one")

	// G1: publishing the same channel must not break the seller's own access.
	listing := &model.MarketplaceListing{
		SellerId: seller.Id, ChannelId: ownedChannel.Id, Title: "g4 self",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":2.0,"output_price":8.0}]`,
		Packages:     `[{"id":"t1","mode":"tokens","total_tokens":1000,"price":1000}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)

	published, err := model.GetChannelById(ownedChannel.Id, true)
	require.NoError(t, err)
	published.MarketplaceListingId = listing.Id
	require.NoError(t, published.UpdateAbilities(model.DB))

	afterPublish := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	assert.Equal(t, http.StatusOK, afterPublish.Code,
		"publishing the channel must not revoke the seller's self-use access: %s",
		afterPublish.Body.String())

	var afterLog model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", seller.Id, model.LogTypeConsume).
		Order("id desc").First(&afterLog).Error)
	assert.Zero(t, afterLog.MarketplaceOrderId,
		"the seller's own token must keep using their wallet after publishing")
	assert.Equal(t, ownedChannel.Id, afterLog.ChannelId)
}

// TestG4RealPublicHttpsUpstream is the G4 acceptance case: a seller channel whose
// base_url is a real public HTTPS/443 host, reached over the network through the
// production SSRF/DNS checks, with the relay and settlement following.
func TestG4RealPublicHttpsUpstream(t *testing.T) {
	raw := os.Getenv("G4_UPSTREAM_URL")
	if raw == "" {
		t.Skip("G4_UPSTREAM_URL not set")
	}
	setupMarketplaceRelayTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))

	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTokens,
		`[{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}]`,
		`{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}`,
		1000, raw)

	recorder := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, recorder.Code, "body=%s", recorder.Body.String())

	var settled model.MarketplaceOrder
	require.NoError(t, model.DB.First(&settled, order.Id).Error)
	assert.EqualValues(t, 1500, settled.UsedTokens,
		"the order consumes the normalized tokens the real upstream reported")
	assert.True(t, model.MarketplaceTokenOrderBalanced(&settled))
}

// TestG4RealUpstreamEnforcesOrderBoundaries is the A5/A7 acceptance case against
// the real upstream: the order's own limits hold even when the network path is
// fully real. It asserts the token balance, the conservation identity and that an
// exhausted order never reaches the provider.
func TestG4RealUpstreamEnforcesOrderBoundaries(t *testing.T) {
	raw := os.Getenv("G4_UPSTREAM_URL")
	if raw == "" {
		t.Skip("G4_UPSTREAM_URL not set")
	}
	setupMarketplaceRelayTest(t)

	order, token := seedMarketplaceRelayFixture(t,
		constant.MarketplacePackageModeTokens,
		`[{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}]`,
		`{"id":"t1","mode":"tokens","total_tokens":100000,"price":1000}`,
		1000, raw)

	// A1/A2: the channel is reachable and the dedicated key relays successfully.
	first := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, first.Code, "body=%s", first.Body.String())

	settled, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	require.EqualValues(t, 1500, settled.UsedTokens)
	require.True(t, model.MarketplaceTokenOrderBalanced(settled))

	// A5: exhaust the order, then confirm the buyer cannot keep calling.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Updates(map[string]any{
			"remaining_tokens": 0, "reserved_tokens": 0,
			"used_tokens": settled.TotalTokens,
		}).Error)
	service.InvalidateMarketplaceOrder(order.Id)

	after, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	require.True(t, model.MarketplaceTokenOrderBalanced(after),
		"the exhausted order still satisfies the conservation identity")

	empty := runMarketplaceRelay(t, token.Key,
		`{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}]}`)
	assert.NotEqual(t, http.StatusOK, empty.Code,
		"an exhausted order must be refused before reaching the provider")

	// A7: the dedicated key cannot be repointed at a model outside its snapshot.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Updates(map[string]any{
			"remaining_tokens": settled.TotalTokens, "used_tokens": 0,
		}).Error)
	service.InvalidateMarketplaceOrder(order.Id)
	offSnapshot := runMarketplaceRelay(t, token.Key,
		`{"model":"not-in-snapshot","messages":[{"role":"user","content":"hi"}]}`)
	assert.NotEqual(t, http.StatusOK, offSnapshot.Code,
		"a model outside the purchased snapshot must be refused")
}
