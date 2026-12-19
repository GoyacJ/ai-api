package controller

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// setupMarketplaceBuyerTest wires a throwaway database with an active listing
// owned by another seller, returning the buyer and the listing.
func setupMarketplaceBuyerTest(t *testing.T, buyerQuota int) (*model.User, *model.MarketplaceListing) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB := model.DB
	previousLogDB := model.LOG_DB
	previousRedis := common.RedisEnabled
	// Reserved-column quoting (`key`, `group`) is derived from the database type,
	// so pin it to SQLite explicitly: another test in this package may have left
	// the process on PostgreSQL quoting, which would break token lookups.
	previousMainType := common.MainDatabaseType()
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	model.ConfigureCommonColumns()
	path := t.TempDir() + "/marketplace-buyer.db?_pragma=busy_timeout(30000)&_pragma=txlock=immediate"
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		model.LOG_DB = previousLogDB
		common.RedisEnabled = previousRedis
		common.SetMainDatabaseType(previousMainType)
		model.ConfigureCommonColumns()
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{},
		&model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{},
	))

	seller := &model.User{
		Username: "seller", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "MKTBUYSELLER",
	}
	require.NoError(t, db.Create(seller).Error)
	buyer := &model.User{
		Username: "buyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "MKTBUYBUYER",
		Quota: buyerQuota,
	}
	require.NoError(t, db.Create(buyer).Error)

	listing := &model.MarketplaceListing{
		SellerId: seller.Id, ChannelId: 777, Title: "cheap tokens",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":2.5,"output_price":10}]`,
		Packages:     `[{"id":"p1","quota":500,"duration_seconds":3600,"price":400}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	// The purchase path derives the order's endpoint snapshot from the listing's
	// real channel, so the fixture must seed one rather than only an id reference.
	channel := &model.Channel{
		Id:   listing.ChannelId,
		Type: constant.ChannelTypeOpenAI, Key: "sk-buyer-fixture",
		Name: "buyer fixture channel", Models: "gpt-4o", Group: "default",
		Status: common.ChannelStatusEnabled, OwnerUserId: seller.Id,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Create(listing).Error)
	sellerId := seller.Id
	_ = sellerId
	return buyer, listing
}

func TestPurchaseMarketplaceOrderCreatesOrderTokenAndLedger(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var response struct {
		Data struct {
			Id             int      `json:"id"`
			TokenId        int      `json:"token_id"`
			Status         string   `json:"status"`
			TotalQuota     int64    `json:"total_quota"`
			RemainQuota    int64    `json:"remain_quota"`
			PaidQuota      int64    `json:"paid_quota"`
			ExpiredTime    int64    `json:"expired_time"`
			TokenKeyMasked string   `json:"token_key_masked"`
			Models         []string `json:"models"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, constant.MarketplaceOrderStatusActive, response.Data.Status)
	assert.Equal(t, int64(500), response.Data.TotalQuota)
	assert.Equal(t, int64(500), response.Data.RemainQuota)
	assert.Equal(t, int64(400), response.Data.PaidQuota)
	assert.Equal(t, []string{"gpt-4o"}, response.Data.Models)
	assert.NotEmpty(t, response.Data.TokenKeyMasked)
	assert.NotContains(t, recorder.Body.String(), `"key":"sk-`, "the raw token key must never be returned")

	// The buyer paid exactly once, from the wallet.
	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 600, reloadedBuyer.Quota, "the package price is deducted once")

	order, err := model.GetMarketplaceOrderById(response.Data.Id)
	require.NoError(t, err)
	assert.Equal(t, buyer.Id, order.BuyerId)
	assert.Equal(t, listing.SellerId, order.SellerId)
	assert.Equal(t, response.Data.TokenId, order.TokenId)
	assert.Equal(t, order.PaidQuota, order.SellerPending, "the full purchase enters pending")
	assert.NotEmpty(t, order.ModelsSnapshot, "the listing models are snapshotted")

	// The marketplace token is system-owned: pinned group, explicit expiry,
	// model limits enabled and linked back to the order.
	token, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceGroup(listing.Id), token.Group)
	assert.Equal(t, order.ExpiredTime, token.ExpiredTime)
	assert.True(t, token.ModelLimitsEnabled)
	assert.Equal(t, "gpt-4o", token.ModelLimits)
	assert.False(t, token.UnlimitedQuota)
	assert.Equal(t, order.Id, token.MarketplaceOrderId)
	assert.Equal(t, buyer.Id, token.UserId)

	// The ledger records the pending income and materializes the balance.
	balance, err := model.GetMarketplaceSellerBalance(listing.SellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(400), balance.Pending)
	assert.Zero(t, balance.Available)

	var ledgerCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceLedger{}).
		Where("order_id = ? AND type = ?", order.Id, constant.MarketplaceLedgerTypePending).Count(&ledgerCount).Error)
	assert.Equal(t, int64(1), ledgerCount)
}

func TestPurchaseMarketplaceOrderInsufficientQuotaLeavesNoTrace(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a buyer who cannot afford the package must be rejected")

	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 100, reloadedBuyer.Quota, "a failed purchase must not move any quota")

	var orderCount, tokenCount, ledgerCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("buyer_id = ?", buyer.Id).Count(&orderCount).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("user_id = ?", buyer.Id).Count(&tokenCount).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceLedger{}).Count(&ledgerCount).Error)
	assert.Zero(t, orderCount, "no order may be left behind")
	assert.Zero(t, tokenCount, "no token may be left behind")
	assert.Zero(t, ledgerCount, "no ledger entry may be left behind")

	var balanceCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceSellerBalance{}).Count(&balanceCount).Error)
	assert.Zero(t, balanceCount)
}

func TestPurchaseMarketplaceOrderRejectsOwnListingAndInactiveListing(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)

	// Buying your own listing is rejected.
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), listing.SellerId)
	PurchaseMarketplaceOrder(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a seller must not be able to buy their own listing")

	// An inactive listing is not purchasable.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("status", constant.MarketplaceListingStatusPaused).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a paused listing must not be purchasable")

	// Unknown package ids are rejected.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("status", constant.MarketplaceListingStatusActive).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"nope"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "an unknown package id must be rejected")

	var orderCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	assert.Zero(t, orderCount)

	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 1000, reloadedBuyer.Quota)
}

func TestPurchaseMarketplaceCustomListingRequiresConsent(t *testing.T) {
	settings := marketplace_setting.GetMarketplaceSetting()
	previousCustom := settings.CustomEnabled
	settings.CustomEnabled = true
	t.Cleanup(func() { settings.CustomEnabled = previousCustom })

	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("upstream_mode", constant.MarketplaceUpstreamModeCustom).Error)

	// Without consent the purchase is refused and the wallet is untouched.
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	require.False(t, success, "a custom listing must require explicit consent")

	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 1000, reloadedBuyer.Quota, "a refused purchase must not reserve wallet quota")

	// A stale consent timestamp is rejected before any reservation as well.
	now := common.GetTimestamp()
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1","consent":true,"consent_time":%d}`,
			listing.Id, now-3600), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	require.False(t, success, "an expired consent timestamp must be rejected")

	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 1000, reloadedBuyer.Quota)

	// With a fresh consent the purchase succeeds and records consent_time.
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1","consent":true,"consent_time":%d}`,
			listing.Id, now), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.Where("buyer_id = ?", buyer.Id).First(&order).Error)
	assert.NotZero(t, order.ConsentTime, "the custom purchase must record the consent time")

	// official listings do not require consent.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("upstream_mode", constant.MarketplaceUpstreamModeOfficial).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	assert.True(t, success, message)
}

// TestMarketplaceTokenIsImmutableFromTokenApi guards the token API surface.
func TestMarketplaceTokenIsImmutableFromTokenApi(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.Where("buyer_id = ?", buyer.Id).First(&order).Error)
	original, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)

	// The buyer tries to rewrite every system-managed field through the token API.
	body := fmt.Sprintf(`{"id":%d,"name":"renamed","remain_quota":999999,"group":"default",
		"expired_time":-1,"unlimited_quota":true,"model_limits_enabled":false,"model_limits":""}`,
		order.TokenId)
	ctx, recorder = marketplaceRequestContext(http.MethodPut, "/api/token/", body, buyer.Id)
	UpdateToken(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	updated, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, "renamed", updated.Name, "the buyer may rename a marketplace token")
	assert.Equal(t, original.RemainQuota, updated.RemainQuota, "quota is system-managed")
	assert.Equal(t, original.Group, updated.Group, "group is system-managed")
	assert.Equal(t, original.ExpiredTime, updated.ExpiredTime, "expiry is system-managed")
	assert.Equal(t, original.UnlimitedQuota, updated.UnlimitedQuota, "unlimited quota is system-managed")
	assert.Equal(t, original.ModelLimitsEnabled, updated.ModelLimitsEnabled, "model limits are system-managed")
	assert.Equal(t, original.ModelLimits, updated.ModelLimits, "model limits are system-managed")
	assert.Equal(t, constant.MarketplaceGroup(listing.Id), updated.Group)
}

// TestBuyerCannotReadAnotherBuyersOrder covers the isolation rule that a buyer sees
// only their own orders. This is not just privacy of an amount: the order response
// carries the dedicated key's masked form and the token id, and the reveal endpoint is
// the only thing between a curious buyer and somebody else's spendable credential. The
// lookup must be scoped to the authenticated buyer and must not distinguish "not
// yours" from "does not exist".
func TestBuyerCannotReadAnotherBuyersOrder(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)

	// The caller needs an order of their own too: an empty list would satisfy a
	// scoping assertion for the wrong reason.
	ownCtx0, ownRecorder0 := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ownCtx0)
	ownSuccess0, ownMessage0 := decodeMarketplaceResponse(t, ownRecorder0)
	require.True(t, ownSuccess0, ownMessage0)

	other := &model.User{
		Username: "other-buyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AffCode: "OTHERBUYER1", Quota: 100000000,
	}
	require.NoError(t, model.DB.Create(other).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), other.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.Order("id desc").First(&order).Error)
	require.Equal(t, other.Id, order.BuyerId)
	require.NotEqual(t, buyer.Id, order.BuyerId, "the fixture must have created a foreign order")

	// The first buyer asks for the other buyer's order.
	foreignCtx, foreignRecorder := marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/user/marketplace/orders/%d", order.Id), "", buyer.Id)
	foreignCtx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(order.Id)}}
	GetMarketplaceBuyerOrder(foreignCtx)

	foreignSuccess, _ := decodeMarketplaceResponse(t, foreignRecorder)
	assert.False(t, foreignSuccess, "a buyer must not read another buyer's order")
	var token model.Token
	require.NoError(t, model.DB.First(&token, order.TokenId).Error)
	assert.NotContains(t, foreignRecorder.Body.String(), token.GetMaskedKey(),
		"a refusal must not leak the other buyer's key material")

	// The list is the broader exposure: an unscoped list would hand a buyer every
	// order in the marketplace, each with its key material. Ask for a page large
	// enough to contain every order, so the assertion is about scoping rather than
	// about what happens to fit on page one.
	listCtx, listRecorder := marketplaceRequestContext(http.MethodGet,
		"/api/user/marketplace/orders?p=1&page_size=100", "", buyer.Id)
	GetMarketplaceBuyerOrders(listCtx)
	var listBody struct {
		Success bool `json:"success"`
		Data    struct {
			Total int64 `json:"total"`
			Items []struct {
				BuyerId int `json:"buyer_id"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(listRecorder.Body.Bytes(), &listBody))
	require.True(t, listBody.Success)
	require.Greater(t, listBody.Data.Total, int64(0),
		"the caller must have an order of their own for this assertion to mean anything")
	for _, item := range listBody.Data.Items {
		assert.Equal(t, buyer.Id, item.BuyerId,
			"the order list must contain only the caller's own orders")
	}
	assert.NotContains(t, listRecorder.Body.String(), token.GetMaskedKey(),
		"the order list must not expose another buyer's key material")

	// Their own order still works, so the refusal is scoping rather than a broken route.
	ownCtx, ownRecorder := marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/user/marketplace/orders/%d", order.Id), "", other.Id)
	ownCtx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(order.Id)}}
	GetMarketplaceBuyerOrder(ownCtx)
	ownSuccess, ownMessage := decodeMarketplaceResponse(t, ownRecorder)
	assert.True(t, ownSuccess, ownMessage)
}

func TestMarketplaceTokenCannotBeDeletedByBuyer(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.Where("buyer_id = ?", buyer.Id).First(&order).Error)

	ctx, recorder = marketplaceRequestContext(http.MethodDelete,
		fmt.Sprintf("/api/token/%d", order.TokenId), "", buyer.Id)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(order.TokenId)}}
	DeleteToken(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a marketplace token must not be deletable by the buyer")

	var remaining int64
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", order.TokenId).Count(&remaining).Error)
	assert.Equal(t, int64(1), remaining)

	// The batch endpoint must skip marketplace tokens as well.
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/token/batch",
		fmt.Sprintf(`{"ids":[%d]}`, order.TokenId), buyer.Id)
	DeleteTokenBatch(ctx)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", order.TokenId).Count(&remaining).Error)
	assert.Equal(t, int64(1), remaining, "the batch delete must skip marketplace tokens")
}

func TestMarketplacePublicEndpointsHideNonActiveListings(t *testing.T) {
	_, listing := setupMarketplaceBuyerTest(t, 1000)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("status", constant.MarketplaceListingStatusPaused).Error)

	// The public detail endpoint must not expose a paused listing.
	ctx, recorder := marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/marketplace/listings/%d", listing.Id), "", 0)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	GetPublicMarketplaceListing(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "only active listings are publicly visible")

	var listed struct {
		Success bool `json:"success"`
		Data    struct {
			Items []struct {
				Id int `json:"id"`
			} `json:"items"`
		} `json:"data"`
	}
	listCtx, listRecorder := marketplaceRequestContext(http.MethodGet, "/api/marketplace/listings", "", 0)
	GetPublicMarketplaceListings(listCtx)
	require.NoError(t, common.Unmarshal(listRecorder.Body.Bytes(), &listed))
	assert.Empty(t, listed.Data.Items)

	// The public payload must not leak channel details.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("status", constant.MarketplaceListingStatusActive).Error)
	ctx, recorder = marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/marketplace/listings/%d", listing.Id), "", 0)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	GetPublicMarketplaceListing(ctx)
	body := recorder.Body.String()
	assert.Contains(t, body, "cheap tokens")
	for _, leaked := range []string{"channel_id", "seller_id", "base_url", "key"} {
		assert.NotContains(t, body, leaked, "the public listing must not expose %q", leaked)
	}
}

// TestMarketplaceTokenRenameKeepsStatus guards a regression found by the
// end-to-end harness: a marketplace-token update that omits `status` must not
// write the zero value, which would disable the buyer's own token.
func TestMarketplaceTokenRenameKeepsStatus(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.Where("buyer_id = ?", buyer.Id).First(&order).Error)

	// A rename-only request omits status entirely.
	ctx, recorder = marketplaceRequestContext(http.MethodPut, "/api/token/",
		fmt.Sprintf(`{"id":%d,"name":"renamed only"}`, order.TokenId), buyer.Id)
	UpdateToken(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	updated, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, "renamed only", updated.Name)
	assert.Equal(t, common.TokenStatusEnabled, updated.Status,
		"a rename-only update must not clear the token status")

	// An explicit disable is still honoured.
	ctx, recorder = marketplaceRequestContext(http.MethodPut, "/api/token/",
		fmt.Sprintf(`{"id":%d,"name":"renamed only","status":%d}`, order.TokenId, common.TokenStatusDisabled), buyer.Id)
	UpdateToken(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	updated, err = model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, updated.Status, "an explicit status change is allowed")
}

// ---------------------------------------------------------------------------
// 三模式套餐的购买
// ---------------------------------------------------------------------------

// setMarketplaceBuyerTestPackages swaps the fixture listing's package table.
func setMarketplaceBuyerTestPackages(t *testing.T, listing *model.MarketplaceListing, packages string) {
	t.Helper()
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", packages).Error)
	listing.Packages = packages
}

// purchaseMarketplaceTestPackage buys the given package and returns the decoded
// order response, failing the test if the purchase was rejected.
func purchaseMarketplaceTestPackage(t *testing.T, buyer *model.User, listing *model.MarketplaceListing, packageId string) marketplaceTestOrderResponse {
	t.Helper()
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":%q}`, listing.Id, packageId), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	var response struct {
		Data marketplaceTestOrderResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response.Data
}

// marketplaceTestOrderResponse mirrors the order response fields the mode tests
// assert on, including the legacy quota trio.
type marketplaceTestOrderResponse struct {
	Id                   int      `json:"id"`
	TokenId              int      `json:"token_id"`
	Mode                 string   `json:"mode"`
	TotalQuota           int64    `json:"total_quota"`
	RemainQuota          int64    `json:"remain_quota"`
	UsedQuota            int64    `json:"used_quota"`
	TotalTokens          int64    `json:"total_tokens"`
	RemainingTokens      int64    `json:"remaining_tokens"`
	UsedTokens           int64    `json:"used_tokens"`
	ReservedTokens       int64    `json:"reserved_tokens"`
	DurationSeconds      int64    `json:"duration_seconds"`
	ServedSeconds        int64    `json:"served_seconds"`
	RemainingSeconds     int64    `json:"remaining_seconds"`
	MaxRequestsPerMinute int      `json:"max_requests_per_minute"`
	MaxConcurrency       int      `json:"max_concurrency"`
	PaidQuota            int64    `json:"paid_quota"`
	ExpiredTime          int64    `json:"expired_time"`
	Status               string   `json:"status"`
	TokenKeyMasked       string   `json:"token_key_masked"`
	Models               []string `json:"models"`
}

// TestPurchaseMarketplaceTokensPackage covers the tokens mode: the order carries
// token counters and no time expiry, and the dedicated token must not be
// rejected by the token-level quota-exhaustion check.
func TestPurchaseMarketplaceTokensPackage(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"tok","mode":"tokens","total_tokens":5000,"price":400}]`)

	response := purchaseMarketplaceTestPackage(t, buyer, listing, "tok")
	assert.Equal(t, constant.MarketplacePackageModeTokens, response.Mode)
	assert.Equal(t, int64(5000), response.TotalTokens)
	assert.Equal(t, int64(5000), response.RemainingTokens)
	assert.Zero(t, response.UsedTokens)
	assert.Zero(t, response.ReservedTokens)
	assert.Zero(t, response.ExpiredTime, "a tokens order has no time expiry")
	assert.Zero(t, response.DurationSeconds)
	// The legacy quota fields stay present but must not carry the token count.
	assert.Zero(t, response.TotalQuota, "the token count must not be stored as quota")
	assert.Zero(t, response.RemainQuota)
	assert.Equal(t, int64(400), response.PaidQuota)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.First(&order, response.Id).Error)
	assert.Equal(t, constant.MarketplacePackageModeTokens, order.Mode)
	assert.Equal(t, int64(5000), order.TotalTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(&order))
	assert.Zero(t, order.ExpiredTime)
	// The package snapshot records the mode so settlement reads the right formula.
	var snapshot model.MarketplacePackage
	require.NoError(t, common.UnmarshalJsonStr(order.PackageSnapshot, &snapshot))
	assert.Equal(t, constant.MarketplacePackageModeTokens, snapshot.Mode)
	assert.Equal(t, int64(5000), snapshot.TotalTokens)

	// The wallet was charged exactly once.
	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 600, reloadedBuyer.Quota)

	// The dedicated token must survive ValidateUserToken: its own quota fields
	// must never act as the order's funding source, so the token-level
	// "quota exhausted" check must not fire while the order is active.
	token, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, int64(-1), token.ExpiredTime, "a tokens package has no token expiry")
	validated, err := model.ValidateUserToken(token.Key)
	require.NoError(t, err, "a valid tokens-mode key must pass token validation")
	require.NotNil(t, validated)
	assert.Equal(t, token.Id, validated.Id)
}

// TestPurchaseMarketplaceTimePackage covers the time mode: expiry from the
// package duration, snapshotted rate/concurrency limits and no token counters.
func TestPurchaseMarketplaceTimePackage(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"tm","mode":"time","duration_seconds":7200,"price":300,"max_requests_per_minute":120,"max_concurrency":7}]`)

	before := common.GetTimestamp()
	response := purchaseMarketplaceTestPackage(t, buyer, listing, "tm")
	assert.Equal(t, constant.MarketplacePackageModeTime, response.Mode)
	assert.Equal(t, int64(7200), response.DurationSeconds)
	assert.Zero(t, response.ServedSeconds)
	assert.Equal(t, 120, response.MaxRequestsPerMinute)
	assert.Equal(t, 7, response.MaxConcurrency)
	assert.Greater(t, response.ExpiredTime, before, "a time order expires at now + duration")
	assert.LessOrEqual(t, response.ExpiredTime, before+7200+5)
	assert.Greater(t, response.RemainingSeconds, int64(0))
	// No token counters and no quota for a time package.
	assert.Zero(t, response.TotalTokens)
	assert.Zero(t, response.RemainingTokens)
	assert.Zero(t, response.TotalQuota)
	assert.Zero(t, response.RemainQuota)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.First(&order, response.Id).Error)
	assert.Equal(t, constant.MarketplacePackageModeTime, order.Mode)
	assert.Equal(t, 120, order.MaxRequestsPerMinute, "the limits are snapshotted onto the order")
	assert.Equal(t, 7, order.MaxConcurrency)
	assert.Zero(t, order.TotalTokens)
	assert.Equal(t, int64(7200), model.MarketplaceOrderDurationSeconds(&order))

	// Editing the listing afterwards must not change the existing order.
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"tm","mode":"time","duration_seconds":60,"price":999,"max_requests_per_minute":1,"max_concurrency":1}]`)
	var unchanged model.MarketplaceOrder
	require.NoError(t, model.DB.First(&unchanged, response.Id).Error)
	assert.Equal(t, 120, unchanged.MaxRequestsPerMinute, "listing edits must not retarget existing orders")
	assert.Equal(t, int64(7200), model.MarketplaceOrderDurationSeconds(&unchanged))

	token, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, response.ExpiredTime, token.ExpiredTime, "the token expiry matches the order snapshot")
	_, err = model.ValidateUserToken(token.Key)
	require.NoError(t, err, "a valid time-mode key must pass token validation")
}

// TestPurchaseMarketplaceQuotaPackageUnchanged guards the legacy quota mode.
func TestPurchaseMarketplaceQuotaPackageUnchanged(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"q","mode":"quota","quota":500,"duration_seconds":3600,"price":400}]`)

	before := common.GetTimestamp()
	response := purchaseMarketplaceTestPackage(t, buyer, listing, "q")
	assert.Equal(t, constant.MarketplacePackageModeQuota, response.Mode)
	assert.Equal(t, int64(500), response.TotalQuota)
	assert.Equal(t, int64(500), response.RemainQuota)
	assert.Zero(t, response.UsedQuota)
	assert.Greater(t, response.ExpiredTime, before)
	// The new mode fields stay zero for a legacy order.
	assert.Zero(t, response.TotalTokens)
	assert.Zero(t, response.DurationSeconds)
	assert.Zero(t, response.MaxConcurrency)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.First(&order, response.Id).Error)
	assert.Equal(t, int64(500), order.TotalQuota)
	assert.Zero(t, order.TotalTokens)
	assert.Equal(t, response.ExpiredTime, order.ExpiredTime)

	token, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, 500, token.RemainQuota, "a quota order keeps funding the token with quota")
	assert.False(t, token.UnlimitedQuota)
	assert.Equal(t, response.ExpiredTime, token.ExpiredTime)
}

// TestPurchaseMarketplaceListingWithoutLegacyPricesStillWorks proves a listing
// whose packages are only tokens/time is purchasable: the model price table is
// still required to name WHICH models are for sale, but no positive unit price
// is demanded for the new modes.
func TestPurchaseMarketplaceListingWithoutLegacyPricesStillWorks(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	// A zero-price model row is how a new-mode-only listing is represented: the
	// model name is what matters, the legacy unit price is not used for billing.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Updates(map[string]any{
			"models":   `[{"model":"gpt-4o","input_price":0,"output_price":0}]`,
			"packages": `[{"id":"tok","mode":"tokens","total_tokens":1000,"price":200}]`,
		}).Error)

	response := purchaseMarketplaceTestPackage(t, buyer, listing, "tok")
	assert.Equal(t, constant.MarketplacePackageModeTokens, response.Mode)
	assert.Equal(t, []string{"gpt-4o"}, response.Models)
	assert.Equal(t, int64(1000), response.TotalTokens)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.First(&order, response.Id).Error)
	entry, ok := marketplaceTestModelPrice(order.ModelsSnapshot, "gpt-4o")
	require.True(t, ok, "the snapshot must still list which models are for sale")
	assert.Zero(t, entry.InputPrice, "no legacy unit price is required for a tokens package")
}

func marketplaceTestModelPrice(snapshot string, modelName string) (model.MarketplaceModelPrice, bool) {
	var prices []model.MarketplaceModelPrice
	if err := common.UnmarshalJsonStr(snapshot, &prices); err != nil {
		return model.MarketplaceModelPrice{}, false
	}
	for _, entry := range prices {
		if entry.Model == modelName {
			return entry, true
		}
	}
	return model.MarketplaceModelPrice{}, false
}

// TestPurchaseMarketplaceOrderIdempotencyKey covers the client-retry contract:
// the same key must replay the first order instead of charging twice.
func TestPurchaseMarketplaceOrderIdempotencyKey(t *testing.T) {
	// Four keyless/keyed purchases at 400 each must all be affordable so the
	// assertions below measure idempotency rather than the wallet balance.
	buyer, listing := setupMarketplaceBuyerTest(t, 3000)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"tok","mode":"tokens","total_tokens":5000,"price":400}]`)

	body := fmt.Sprintf(`{"listing_id":%d,"package_id":"tok","idempotency_key":"retry-1"}`, listing.Id)
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders", body, buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	var first struct {
		Data marketplaceTestOrderResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &first))

	settings := marketplace_setting.GetMarketplaceSetting()
	previousPurchasesEnabled := settings.PurchasesEnabled
	settings.PurchasesEnabled = false
	t.Cleanup(func() { settings.PurchasesEnabled = previousPurchasesEnabled })

	// Pausing new purchases still allows a retry to recover the committed order.
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders", body, buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	var replay struct {
		Data marketplaceTestOrderResponse `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &replay))
	assert.Equal(t, first.Data.Id, replay.Data.Id, "a retry must replay the first order")
	assert.Equal(t, first.Data.TokenId, replay.Data.TokenId)

	// A new key is refused before it can create or charge another order.
	newPurchaseBody := fmt.Sprintf(`{"listing_id":%d,"package_id":"tok","idempotency_key":"retry-2"}`, listing.Id)
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders", newPurchaseBody, buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success)

	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 2600, reloadedBuyer.Quota, "pausing purchases must not charge the buyer")
	var orderCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	assert.Equal(t, int64(1), orderCount)
	settings.PurchasesEnabled = true

	// Reusing the key for another package or listing is a client error, not a
	// replay of the first order.
	for _, requestBody := range []string{
		fmt.Sprintf(`{"listing_id":%d,"package_id":"other","idempotency_key":"retry-1"}`, listing.Id),
		`{"listing_id":999,"package_id":"tok","idempotency_key":"retry-1"}`,
	} {
		ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders", requestBody, buyer.Id)
		PurchaseMarketplaceOrder(ctx)
		assert.Equal(t, http.StatusConflict, recorder.Code)
	}

	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 2600, reloadedBuyer.Quota, "the retry must not charge a second time")

	var tokenCount, ledgerCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Count(&tokenCount).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceLedger{}).Count(&ledgerCount).Error)
	assert.Equal(t, int64(1), orderCount)
	assert.Equal(t, int64(1), tokenCount)
	assert.Equal(t, int64(1), ledgerCount, "the seller must be credited exactly once")

	// A different key is a genuine second purchase.
	secondBody := fmt.Sprintf(`{"listing_id":%d,"package_id":"tok","idempotency_key":"retry-2"}`, listing.Id)
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders", secondBody, buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	assert.Equal(t, int64(2), orderCount)

	// Without a key the endpoint keeps its documented behaviour: each request is
	// a separate purchase (no client-supplied idempotency, no dedupe).
	noKeyBody := fmt.Sprintf(`{"listing_id":%d,"package_id":"tok"}`, listing.Id)
	for range 2 {
		ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders", noKeyBody, buyer.Id)
		PurchaseMarketplaceOrder(ctx)
		success, message = decodeMarketplaceResponse(t, recorder)
		require.True(t, success, message)
	}
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	assert.Equal(t, int64(4), orderCount, "keyless purchases stay independent")
}

// TestPurchaseMarketplaceOrderRejectsInvalidMode guards purchase-time mode
// validation against a stored listing that carries an unknown mode.
func TestPurchaseMarketplaceOrderRejectsInvalidMode(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"weird","mode":"bytes","quota":10,"duration_seconds":60,"price":10}]`)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"weird"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "an unknown package mode must not be purchasable")

	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 1000, reloadedBuyer.Quota, "a rejected purchase must not move quota")
	var orderCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	assert.Zero(t, orderCount)
}

// TestMarketplacePublicListingExposesPackageModes covers the read-back contract
// for the public listing: legacy packages gain an explicit mode and each mode
// exposes its own unit fields and limits.
func TestMarketplacePublicListingExposesPackageModes(t *testing.T) {
	_, listing := setupMarketplaceBuyerTest(t, 1000)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", `[{"id":"legacy","quota":500,"duration_seconds":3600,"price":400},
			{"id":"tok","mode":"tokens","total_tokens":5000,"price":400},
			{"id":"tm","mode":"time","duration_seconds":7200,"price":300,"max_requests_per_minute":120,"max_concurrency":7}]`).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/marketplace/listings/%d", listing.Id), "", 0)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(listing.Id)}}
	GetPublicMarketplaceListing(ctx)

	var response struct {
		Success bool `json:"success"`
		Data    struct {
			Packages  []model.MarketplacePackage               `json:"packages"`
			Endpoints []service.MarketplaceEndpointEligibility `json:"endpoints"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Len(t, response.Data.Packages, 3)

	legacy := response.Data.Packages[0]
	assert.Equal(t, constant.MarketplacePackageModeQuota, legacy.Mode,
		"a stored package without a mode is exposed as quota")
	assert.Equal(t, int64(500), legacy.Quota)
	assert.Equal(t, int64(3600), legacy.DurationSeconds)
	assert.Equal(t, int64(400), legacy.Price)

	tokens := response.Data.Packages[1]
	assert.Equal(t, constant.MarketplacePackageModeTokens, tokens.Mode)
	assert.Equal(t, int64(5000), tokens.TotalTokens)
	assert.Zero(t, tokens.Quota)
	assert.Zero(t, tokens.DurationSeconds)
	assert.Equal(t, int64(400), tokens.Price)

	timePkg := response.Data.Packages[2]
	assert.Equal(t, constant.MarketplacePackageModeTime, timePkg.Mode)
	assert.Equal(t, int64(7200), timePkg.DurationSeconds)
	assert.Equal(t, 120, timePkg.MaxRequestsPerMinute)
	assert.Equal(t, 7, timePkg.MaxConcurrency)
	assert.Equal(t, int64(300), timePkg.Price)
	assert.Zero(t, timePkg.Quota)
	assert.Zero(t, timePkg.TotalTokens)

	// The buyer must be able to see which endpoints the listing can serve before
	// paying: a model name alone does not tell them whether the endpoint they need
	// is sold in the package mode they are buying.
	require.NotEmpty(t, response.Data.Endpoints,
		"the public listing must publish the endpoints the listing can serve")
	byEndpoint := make(map[string][]string, len(response.Data.Endpoints))
	for _, entry := range response.Data.Endpoints {
		byEndpoint[entry.Endpoint] = entry.Modes
	}
	// Endpoint keys are stable identifiers, which is what purchase, the order
	// snapshot and the relay gate all compare against.
	chatModes, ok := byEndpoint[service.MarketplaceEndpointChatCompletions]
	require.True(t, ok, "the token-metered text endpoint must be advertised")
	assert.Contains(t, chatModes, constant.MarketplacePackageModeTokens,
		"a token package can serve chat completions")
	imageModes, ok := byEndpoint[service.MarketplaceEndpointImages]
	require.True(t, ok, "an endpoint with no token meter must still be listed")
	assert.NotContains(t, imageModes, constant.MarketplacePackageModeTokens,
		"images has no reliable token meter, so it must not be sold in a token package")
	assert.Contains(t, imageModes, constant.MarketplacePackageModeTime,
		"images remains sellable as a time package")
}

// TestLegacyOrderRendersAsQuotaAfterMigration covers what a buyer sees after the
// upgrade. An order created by the previous implementation has no mode column value
// and a package snapshot with no mode field; the order list and detail must still
// render it, with an explicit `quota` mode and its amount fields, rather than
// showing an unspecified mode or zeros. This is the first screen an existing buyer
// opens, so a misreading here looks like their purchase disappeared.
func TestLegacyOrderRendersAsQuotaAfterMigration(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)

	// The shape the old schema stored: quota counters only, no mode anywhere.
	legacy := &model.MarketplaceOrder{
		ListingId: listing.Id, BuyerId: buyer.Id, SellerId: listing.SellerId, TokenId: 900011,
		PackageSnapshot: `{"id":"q1","quota":1000,"duration_seconds":3600,"price":400}`,
		ModelsSnapshot:  `[{"model":"gpt-4o","input_price":2,"output_price":8}]`,
		TotalQuota:      1000, RemainQuota: 1000, PaidQuota: 400,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(legacy).Error)
	require.Empty(t, legacy.Mode, "the seeded order must carry no mode")

	ctx, recorder := marketplaceRequestContext(http.MethodGet,
		fmt.Sprintf("/api/user/marketplace/orders/%d", legacy.Id), "", buyer.Id)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprint(legacy.Id)}}
	GetMarketplaceBuyerOrder(ctx)

	var body struct {
		Success bool `json:"success"`
		Data    struct {
			Mode        string `json:"mode"`
			TotalQuota  int64  `json:"total_quota"`
			RemainQuota int64  `json:"remain_quota"`
			TotalTokens int64  `json:"total_tokens"`
			PaidQuota   int64  `json:"paid_quota"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
	require.True(t, body.Success)
	assert.Equal(t, constant.MarketplacePackageModeQuota, body.Data.Mode,
		"a legacy order must render with an explicit quota mode")
	assert.EqualValues(t, 1000, body.Data.TotalQuota)
	assert.EqualValues(t, 1000, body.Data.RemainQuota)
	assert.EqualValues(t, 400, body.Data.PaidQuota)
	assert.Zero(t, body.Data.TotalTokens,
		"a legacy order must not expose a token balance it never had")

	// The list endpoint must agree with the detail endpoint.
	listCtx, listRecorder := marketplaceRequestContext(http.MethodGet,
		"/api/user/marketplace/orders", "", buyer.Id)
	GetMarketplaceBuyerOrders(listCtx)
	assert.Contains(t, listRecorder.Body.String(), `"mode":"quota"`,
		"the order list must report the resolved legacy mode")
}

// TestPurchaseTokensPackageGrantsUsableDedicatedKey is the A4 acceptance case for
// a token package: the buyer receives a dedicated key bound to the order, the
// order tracks a token balance with no time expiry, and the response never
// discloses the raw key.
func TestPurchaseTokensPackageGrantsUsableDedicatedKey(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", `[{"id":"t1","mode":"tokens","total_tokens":5000,"price":400}]`).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"t1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var response struct {
		Data struct {
			Id              int    `json:"id"`
			TokenId         int    `json:"token_id"`
			Mode            string `json:"mode"`
			Status          string `json:"status"`
			TotalTokens     int64  `json:"total_tokens"`
			RemainingTokens int64  `json:"remaining_tokens"`
			UsedTokens      int64  `json:"used_tokens"`
			ExpiredTime     int64  `json:"expired_time"`
			TotalQuota      int64  `json:"total_quota"`
			TokenKeyMasked  string `json:"token_key_masked"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, constant.MarketplacePackageModeTokens, response.Data.Mode)
	assert.Equal(t, constant.MarketplaceOrderStatusActive, response.Data.Status)
	assert.EqualValues(t, 5000, response.Data.TotalTokens)
	assert.EqualValues(t, 5000, response.Data.RemainingTokens, "a fresh token order has its full balance")
	assert.Zero(t, response.Data.UsedTokens)
	assert.Zero(t, response.Data.ExpiredTime, "a token package has no time expiry")
	assert.Zero(t, response.Data.TotalQuota, "a token order carries no amount quota")
	assert.NotEmpty(t, response.Data.TokenKeyMasked)

	// The order is funded by its own token balance, and the dedicated key is bound
	// to the order rather than to a platform group.
	var token model.Token
	require.NoError(t, model.DB.First(&token, response.Data.TokenId).Error)
	assert.Equal(t, buyer.Id, token.UserId, "the dedicated key belongs to the buyer")
	assert.Equal(t, response.Data.Id, token.MarketplaceOrderId, "the key is bound to its order")
	assert.Equal(t, constant.MarketplaceGroup(listing.Id), token.Group)
	assert.True(t, token.UnlimitedQuota,
		"the token's own quota field must not act as a second funding source")
	assert.Equal(t, int64(-1), token.ExpiredTime, "a token-package key does not expire by time")

	// The raw key is never returned by the purchase response; it stays behind the
	// protected per-token reveal endpoint.
	assert.NotContains(t, recorder.Body.String(), token.Key,
		"the purchase response must not disclose the raw key")
}

// TestPurchaseTimePackageSnapshotsLimitsAndExpiry is the A4 acceptance case for a
// time package: the validity period and the per-order limits are snapshotted at
// purchase, so a later listing edit cannot change what the buyer already owns.
func TestPurchaseTimePackageSnapshotsLimitsAndExpiry(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", `[{"id":"d1","mode":"time","duration_seconds":3600,"price":400,"max_requests_per_minute":30,"max_concurrency":2}]`).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"d1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var response struct {
		Data struct {
			Id                   int    `json:"id"`
			Mode                 string `json:"mode"`
			ExpiredTime          int64  `json:"expired_time"`
			DurationSeconds      int64  `json:"duration_seconds"`
			ServedSeconds        int64  `json:"served_seconds"`
			MaxRequestsPerMinute int    `json:"max_requests_per_minute"`
			MaxConcurrency       int    `json:"max_concurrency"`
			TotalTokens          int64  `json:"total_tokens"`
			TotalQuota           int64  `json:"total_quota"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, constant.MarketplacePackageModeTime, response.Data.Mode)
	assert.EqualValues(t, 3600, response.Data.DurationSeconds)
	assert.NotZero(t, response.Data.ExpiredTime, "a time package starts its validity at purchase")
	assert.Zero(t, response.Data.ServedSeconds)
	assert.Zero(t, response.Data.TotalQuota, "a time order carries no amount quota")
	assert.Zero(t, response.Data.TotalTokens, "a time package has no total token limit")
	assert.Equal(t, 30, response.Data.MaxRequestsPerMinute, "the rate limit is snapshotted")
	assert.Equal(t, 2, response.Data.MaxConcurrency, "the concurrency limit is snapshotted")

	// Editing the listing afterwards must not retroactively change this order.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", `[{"id":"d1","mode":"time","duration_seconds":60,"price":1,"max_requests_per_minute":1,"max_concurrency":1}]`).Error)
	var order model.MarketplaceOrder
	require.NoError(t, model.DB.First(&order, response.Data.Id).Error)
	assert.Equal(t, 30, order.MaxRequestsPerMinute, "an existing order keeps its purchased limits")
	assert.Equal(t, 2, order.MaxConcurrency)
	assert.EqualValues(t, 3600, model.MarketplaceOrderDurationSeconds(&order),
		"an existing order keeps its purchased validity")
}

// TestPurchaseRejectsSelfPurchaseAndKeepLegacyQuotaMode covers two purchase rules:
// a seller cannot buy their own listing, and a legacy package with no explicit
// mode is still purchased as a quota package.
func TestPurchaseRejectsSelfPurchaseAndKeepLegacyQuotaMode(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 1000)

	// The seller cannot buy from themselves.
	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), listing.SellerId)
	PurchaseMarketplaceOrder(ctx)
	success, _ := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a seller must not purchase their own listing")

	// A legacy package without a mode is still a quota purchase.
	ctx, recorder = marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)
	var response struct {
		Data struct {
			Mode       string `json:"mode"`
			TotalQuota int64  `json:"total_quota"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, constant.MarketplacePackageModeQuota, response.Data.Mode,
		"a package without an explicit mode must be purchased as a legacy quota package")
	assert.EqualValues(t, 500, response.Data.TotalQuota)
}

// TestMarketplaceReadPathsNeverDiscloseSecrets extends the masking guarantee the
// purchase case asserts: the buyer's dedicated key and the seller's upstream
// credential must not surface through any marketplace read endpoint, nor be
// persisted into a log or audit row. The security gate requires this of logs and
// CI output explicitly, and a masked field in one response does not prove the
// others are safe.
func TestMarketplaceReadPathsNeverDiscloseSecrets(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)
	require.NoError(t, model.DB.AutoMigrate(&model.Log{}, &model.AuditLog{}))

	var seller model.User
	require.NoError(t, model.DB.First(&seller, listing.SellerId).Error)
	// The shared fixture stores a one-character password, which would match almost
	// any payload and make the assertion meaningless. Store a realistic secret so a
	// real leak is actually detectable.
	const sellerSecret = "SUPER-SECRET-SELLER-PASSWORD-HASH"
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", seller.Id).
		Update("password", sellerSecret).Error)

	// A real upstream credential lives on the listing's channel.
	upstreamChannel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-super-secret-upstream", Name: "leak-probe",
		Models: "gpt-4o", Group: "default", Status: common.ChannelStatusEnabled,
		OwnerUserId: seller.Id, TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(upstreamChannel).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("channel_id", upstreamChannel.Id).Error)
	// A token package exercises the token-mode response branch, so the guarantee is
	// checked on the newest mode rather than only the legacy one.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", `[{"id":"p1","mode":"tokens","total_tokens":100000,"price":400}]`).Error)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var order model.MarketplaceOrder
	require.NoError(t, model.DB.Order("id desc").First(&order).Error)
	var buyerToken model.Token
	require.NoError(t, model.DB.First(&buyerToken, order.TokenId).Error)

	secrets := map[string]string{
		"the buyer's dedicated key":  buyerToken.Key,
		"the upstream credential":    upstreamChannel.Key,
		"the seller's password hash": sellerSecret,
	}

	// Every marketplace read endpoint either party can reach.
	for _, target := range []struct {
		name   string
		path   string
		userId int
		param  string
		handle func(*gin.Context)
	}{
		{"buyer order list", "/api/user/marketplace/orders", buyer.Id, "", GetMarketplaceBuyerOrders},
		{"buyer order detail", "/api/user/marketplace/orders/" + strconv.Itoa(order.Id), buyer.Id, strconv.Itoa(order.Id), GetMarketplaceBuyerOrder},
		{"public listing list", "/api/marketplace/listings", buyer.Id, "", GetPublicMarketplaceListings},
		{"public listing detail", "/api/marketplace/listings/" + strconv.Itoa(listing.Id), buyer.Id, strconv.Itoa(listing.Id), GetPublicMarketplaceListing},
		{"seller ledger", "/api/user/marketplace/ledger", seller.Id, "", GetMarketplaceSellerLedger},
		{"seller channels", "/api/user/marketplace/channels", seller.Id, "", GetMarketplaceSellerChannels},
	} {
		reqCtx, reqRecorder := marketplaceRequestContext(http.MethodGet, target.path, "", target.userId)
		if target.param != "" {
			reqCtx.Params = gin.Params{{Key: "id", Value: target.param}}
		}
		target.handle(reqCtx)
		payload := reqRecorder.Body.String()
		for label, secret := range secrets {
			assert.NotContains(t, payload, secret,
				"the %s endpoint must not disclose %s", target.name, label)
		}
	}

	// Logs and audit rows must be free of the same values.
	var logs []model.Log
	require.NoError(t, model.DB.Find(&logs).Error)
	for _, row := range logs {
		for label, secret := range secrets {
			assert.NotContains(t, row.Content, secret, "a log row must not contain %s", label)
			assert.NotContains(t, row.Other, secret, "a log row must not contain %s", label)
		}
	}
	var audits []model.AuditLog
	require.NoError(t, model.DB.Find(&audits).Error)
	for _, row := range audits {
		for label, secret := range secrets {
			assert.NotContains(t, row.Content, secret, "an audit row must not contain %s", label)
		}
	}
}

// TestPurchaseFailureRestoresTheBuyerWallet covers the atomicity requirement for a
// purchase: the wallet is debited BEFORE the order transaction runs, so a failure
// inside that transaction must give the money back. Without the compensation the
// buyer pays and receives no order — the worst outcome for a financial path.
//
// The failure is injected at the LAST step of the transaction (the seller ledger
// entry) by removing the table it writes to. That guarantees the debit has already
// happened and the order and token rows have already been inserted, so this is a
// genuine mid-transaction failure rather than an early validation rejection.
func TestPurchaseFailureRestoresTheBuyerWallet(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)

	before, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)

	// Remove the ledger table so the final write inside the transaction fails.
	require.NoError(t, model.DB.Migrator().DropTable(&model.MarketplaceLedger{}))

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"p1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)

	success, message := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "a purchase whose transaction fails must not report success, got: %s", message)

	after, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)
	assert.Equal(t, before, after,
		"a failed purchase must leave the buyer's wallet exactly as it was")

	// The rolled-back transaction must leave nothing behind: no order, no key.
	var orders int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orders).Error)
	assert.Zero(t, orders, "a failed purchase must not leave an order row")

	var tokens int64
	require.NoError(t, model.DB.Model(&model.Token{}).Where("marketplace_order_id > 0").Count(&tokens).Error)
	assert.Zero(t, tokens, "a failed purchase must not leave an orphan dedicated key")
}

// TestPurchaseConcurrentRequestsCannotOverspendTheWallet is the D1 concurrency
// guard: the wallet debit and the order insert happen in one transaction, so two
// simultaneous purchases of a package the buyer can only afford once cannot both
// succeed. Before the debit moved inside the transaction, both requests read the
// same pre-debit balance and each reserved successfully, leaving a negative
// wallet or a compensated-only-in-process result.
//
// The assertion is deliberately on the money invariant rather than on which
// request wins: exactly one order exists, and the wallet moved by exactly one
// package price.
func TestPurchaseConcurrentRequestsCannotOverspendTheWallet(t *testing.T) {
	// Exactly one package is affordable.
	buyer, listing := setupMarketplaceBuyerTest(t, 400)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"tok","mode":"tokens","total_tokens":5000,"price":400}]`)

	body := fmt.Sprintf(`{"listing_id":%d,"package_id":"tok"}`, listing.Id)
	const attempts = 4
	results := make([]bool, attempts)
	var wg sync.WaitGroup
	for i := range attempts {
		wg.Go(func() {
			ctx, recorder := marketplaceRequestContext(http.MethodPost,
				"/api/user/marketplace/orders", body, buyer.Id)
			PurchaseMarketplaceOrder(ctx)
			success, _ := decodeMarketplaceResponse(t, recorder)
			results[i] = success
		})
	}
	wg.Wait()

	succeeded := 0
	for _, ok := range results {
		if ok {
			succeeded++
		}
	}
	assert.Equal(t, 1, succeeded,
		"only the request the wallet can actually pay for may succeed")

	var orderCount int64
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Count(&orderCount).Error)
	assert.Equal(t, int64(1), orderCount, "concurrent losers must leave no order behind")

	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Zero(t, reloadedBuyer.Quota, "the wallet is debited exactly once and never goes negative")

	// The seller is credited exactly once, so the ledger matches the single order.
	var balance model.MarketplaceSellerBalance
	require.NoError(t, model.DB.First(&balance, "user_id = ?", listing.SellerId).Error)
	assert.Equal(t, int64(400), balance.Pending)
}

// TestPurchaseRejectsQuotaBeyondTheWalletRange covers the checked conversion on a
// quota package: the token's RemainQuota mirrors the package amount, and a bare
// int64->int cast would silently truncate a package larger than the wallet domain
// can represent, writing a Token whose amount is a different number than the one
// the buyer paid for. Rejecting and refunding is the only safe outcome.
func TestPurchaseRejectsQuotaBeyondTheWalletRange(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100000000)

	// A quota package far beyond what the wallet domain holds, while remaining a
	// plausible sale price so the purchase gets past the wallet debit.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("packages", `[{"id":"q1","mode":"quota","quota":9223372036854775807,"duration_seconds":3600,"price":100}]`).Error)

	before, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"q1"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)

	success, message := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "an unrepresentable package amount must be refused, got: %s", message)

	after, err := model.GetUserQuota(buyer.Id, false)
	require.NoError(t, err)
	assert.Equal(t, before, after,
		"a refused purchase must refund the wallet debit in the same request")

	var tokens int64
	require.NoError(t, model.DB.Model(&model.Token{}).Where("marketplace_order_id > 0").Count(&tokens).Error)
	assert.Zero(t, tokens, "a refused purchase must not mint a key")
}

// TestMarketplaceOrderSnapshotsTheSellableEndpoints is the P7 guard: the endpoints a
// buyer may call are frozen at purchase, so a later listing edit cannot retroactively
// withdraw or widen what was sold. The snapshot is also what the relay gate checks
// on every request, which is what makes "purchasable implies callable" true.
func TestMarketplaceOrderSnapshotsTheSellableEndpoints(t *testing.T) {
	buyer, listing := setupMarketplaceBuyerTest(t, 100000)
	setMarketplaceBuyerTestPackages(t, listing,
		`[{"id":"tok","mode":"tokens","total_tokens":100000,"price":1000}]`)

	ctx, recorder := marketplaceRequestContext(http.MethodPost, "/api/user/marketplace/orders",
		fmt.Sprintf(`{"listing_id":%d,"package_id":"tok"}`, listing.Id), buyer.Id)
	PurchaseMarketplaceOrder(ctx)
	success, message := decodeMarketplaceResponse(t, recorder)
	require.True(t, success, message)

	var response struct {
		Data struct {
			Id int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))

	order, err := model.GetMarketplaceOrderById(response.Data.Id)
	require.NoError(t, err)
	endpoints, hasSnapshot := service.ParseMarketplaceOrderEndpoints(order)
	require.True(t, hasSnapshot, "a purchase must freeze its endpoint range")
	assert.Contains(t, endpoints, service.MarketplaceEndpointChatCompletions)
	assert.NotContains(t, endpoints, service.MarketplaceEndpointImages,
		"a tokens package must not include an endpoint it cannot meter")

	// The frozen range is what the relay gate enforces.
	assert.True(t, service.MarketplaceOrderAllowsEndpoint(order, service.MarketplaceEndpointChatCompletions))
	assert.False(t, service.MarketplaceOrderAllowsEndpoint(order, service.MarketplaceEndpointImages))
	assert.False(t, service.MarketplaceOrderAllowsEndpoint(order, ""),
		"an unrecognised endpoint must not bypass the snapshot")

	// A legacy order with no snapshot keeps working: the restriction was not part of
	// what its buyer purchased.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("endpoints_snapshot", "").Error)
	legacy, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	assert.True(t, service.MarketplaceOrderAllowsEndpoint(legacy, service.MarketplaceEndpointImages),
		"an order created before the snapshot existed must not lose endpoints")
}
