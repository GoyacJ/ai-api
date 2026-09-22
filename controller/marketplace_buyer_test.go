package controller

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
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
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{},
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
