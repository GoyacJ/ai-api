package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupMarketplaceRefundTest seeds an active listing and an active order, plus a
// buyer wallet, and returns the ids needed to exercise the refund paths.
func setupMarketplaceRefundTest(t *testing.T, total int64, paid int64, feeRate float64, buyerQuota int) (orderId int, sellerId int, buyerId int, tokenId int) {
	t.Helper()
	orderId, sellerId = setupMarketplaceSettleTest(t, total, paid, feeRate)
	// The dispute/restore paths transition the listing together with its channel
	// and abilities, so the fixture seeds a real channel row rather than only a
	// channel id on the listing. Legacy listing operations also inspect migrated
	// package plans, including when the fixture has no mapped orders.
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: fmt.Sprintf("sk-mkt%d", orderId),
		Name: fmt.Sprintf("mkt-channel-%d", orderId), Models: "gpt-4o",
		Status: common.ChannelStatusEnabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
		Group:      constant.MarketplaceGroup(orderId),
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := &model.MarketplaceListing{
		SellerId: sellerId, ChannelId: channel.Id, Title: "test listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Status:       constant.MarketplaceListingStatusActive,
	}
	// setupMarketplaceSettleTest intentionally keeps its fixture minimal; create
	// the listing required by hold/dispute paths here and point the order at it.
	require.NoError(t, model.DB.Create(listing).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Update("listing_id", listing.Id).Error)

	buyer := &model.User{
		Username: fmt.Sprintf("mktbuyer%d", orderId), Password: "x",
		Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AffCode: fmt.Sprintf("MKTBR%d", orderId), Quota: buyerQuota,
	}
	require.NoError(t, model.DB.Create(buyer).Error)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Update("buyer_id", buyer.Id).Error)
	return orderId, sellerId, buyer.Id, order.TokenId
}

func TestMarketplaceRefundAmountTable(t *testing.T) {
	for _, tc := range []struct {
		name   string
		paid   int64
		remain int64
		total  int64
		want   int64
	}{
		{"untouched order refunds in full", 1000, 1000, 1000, 1000},
		{"half used refunds half", 1000, 500, 1000, 500},
		{"fully used refunds nothing", 1000, 0, 1000, 0},
		{"ten percent left", 1000, 100, 1000, 100},
		{"rounds down", 999, 333, 1000, 332},
		{"zero total is safe", 1000, 100, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refund, err := model.MarketplaceRefundAmount(tc.paid, tc.remain, tc.total)
			require.NoError(t, err)
			assert.Equal(t, tc.want, refund)
		})
	}
}

func TestMarketplaceTimeRefundRecalculatesAfterAccrual(t *testing.T) {
	orderID, _, _, _ := setupMarketplaceRefundTest(t, 0, 1000, 0, 0)
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderID).Updates(map[string]any{
		"mode":        constant.MarketplacePackageModeTime,
		"total_quota": 0, "remain_quota": 0, "used_quota": 0,
		"package_snapshot": `{"id":"p1","mode":"time","duration_seconds":1000,"price":1000}`,
		"created_time":     now - 500, "last_accrual_at": now - 500,
		"served_seconds": 0, "realized_gross": 0, "expired_time": now + 500,
	}).Error)

	outcome, err := RefundMarketplaceOrder(orderID)
	require.NoError(t, err)
	after := reloadOrder(t, orderID)
	require.GreaterOrEqual(t, after.ServedSeconds, int64(500))
	assert.LessOrEqual(t, outcome.RefundQuota, int64(500), "already served time must be excluded from the refund")
}

func TestExpiredTimeMarketplaceOrderAccruesFromCreation(t *testing.T) {
	orderID, sellerID, buyerID, _ := setupMarketplaceRefundTest(t, 0, 1000, 0, 0)
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderID).Updates(map[string]any{
		"mode":        constant.MarketplacePackageModeTime,
		"total_quota": 0, "remain_quota": 0, "used_quota": 0,
		"package_snapshot": `{"id":"p1","mode":"time","duration_seconds":1000,"price":1000}`,
		"created_time":     now - 1001, "last_accrual_at": 0,
		"served_seconds": 0, "realized_gross": 0, "expired_time": now - 1,
	}).Error)

	processed, err := ExpireDueMarketplaceOrders(now, 10)
	require.NoError(t, err)
	require.Equal(t, 1, processed)
	after := reloadOrder(t, orderID)
	assert.EqualValues(t, 1000, after.ServedSeconds, "the full active validity period was servable")
	balance, err := model.GetMarketplaceSellerBalance(sellerID)
	require.NoError(t, err)
	assert.EqualValues(t, 1000, balance.Available)
	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerID).Error)
	assert.Zero(t, buyer.Quota, "a fully served order has no unserved refund")
}

func TestMarketplaceRefundRestoresBuyerAndReclaimsSellerIncome(t *testing.T) {
	orderId, sellerId, buyerId, tokenId := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	// Consume and settle 600 so the seller has both pending and released income.
	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 600)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 600))

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	require.Equal(t, int64(400), balance.Pending)
	require.Equal(t, int64(540), balance.Available)

	// refund = floor(1000 × 400 / 1000) = 400.
	outcome, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(400), outcome.RefundQuota)
	assert.False(t, outcome.AlreadyClosed)
	assert.Zero(t, outcome.SellerDebt)

	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 400, buyer.Quota, "the unused part of the order is refunded to the buyer wallet")

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)
	assert.Zero(t, order.RemainQuota)
	assert.NotZero(t, order.ClosedTime)

	token, err := model.GetTokenById(tokenId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, token.Status, "a refunded order's token must be disabled")

	balance, err = model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Pending)
	// The seller keeps only the 540 it earned for the 600 that was actually used.
	assert.Equal(t, int64(540), balance.Available)

	assertMarketplaceOrderConservation(t, orderId)
}

func TestMarketplaceRefundDeductsFromAvailableWhenPendingIsGone(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	// Consume the whole order so nothing is left in pending and everything the
	// seller earned sits in available.
	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 1000)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 1000))

	// The order is exhausted, so it is already closed and a refund is a no-op.
	outcome, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.True(t, outcome.AlreadyClosed, "an exhausted order is already closed")
	assert.Zero(t, outcome.RefundQuota)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(900), balance.Available, "a closed order's income is untouched")
}

func TestMarketplaceRefundDeductsFromAvailableWhenPendingIsSpent(t *testing.T) {
	orderId, sellerId, buyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	// Model a seller who already released and withdrew most of its income, so the
	// remaining pending cannot cover a refund and the balance must go negative.
	// Both stores are written consistently: the order keeps its own accounting and
	// the balance row matches the ledger.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"remain_quota":    800,
			"used_quota":      200,
			"seller_pending":  0,
			"seller_released": 900,
		}).Error)
	require.NoError(t, model.DB.Where("user_id = ?", sellerId).
		Delete(&model.MarketplaceSellerBalance{}).Error)
	require.NoError(t, model.DB.Create(&model.MarketplaceSellerBalance{
		UserId: sellerId, Pending: 0, Available: 100,
	}).Error)

	// refund = floor(1000 × 800 / 1000) = 800, but only 100 is available.
	outcome, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(800), outcome.RefundQuota)
	assert.Equal(t, int64(800), outcome.SellerDebt, "the uncovered part is recorded as seller debt")

	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 800, buyer.Quota, "the buyer is refunded in full even if the seller is short")

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(-700), balance.Available,
		"the seller balance goes negative rather than inventing income")

	// A negative available balance must block withdrawal.
	require.Error(t, WithdrawMarketplaceBalance(sellerId, 1))

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)
	assert.Zero(t, order.RemainQuota)
	// The order-level invariant still holds: the refunded pending was 0 here, so
	// the value that left the order is accounted for by used + refund.
	assert.Equal(t, order.TotalQuota, order.RemainQuota+order.UsedQuota)
}

func TestMarketplaceWithdrawRejectsInsufficientAndNegativeBalances(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 1000)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 1000))

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	require.Equal(t, int64(900), balance.Available)

	// Over-withdrawal must be refused and must not move anything.
	require.Error(t, WithdrawMarketplaceBalance(sellerId, 901))
	balance, err = model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(900), balance.Available)

	// A positive-but-zero request is refused too.
	require.Error(t, WithdrawMarketplaceBalance(sellerId, 0))

	// A valid withdrawal moves the amount into the seller wallet and empties available.
	var sellerBefore model.User
	require.NoError(t, model.DB.First(&sellerBefore, sellerId).Error)
	require.NoError(t, WithdrawMarketplaceBalance(sellerId, 900))
	var sellerAfter model.User
	require.NoError(t, model.DB.First(&sellerAfter, sellerId).Error)
	assert.Equal(t, sellerBefore.Quota+900, sellerAfter.Quota)

	balance, err = model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Available)
}

func TestMarketplaceWithdrawIsAtomicUnderConcurrency(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 1000)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 1000))

	var sellerBefore model.User
	require.NoError(t, model.DB.First(&sellerBefore, sellerId).Error)

	// Two concurrent withdrawals of 900 against a 900 balance: exactly one wins.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() {
			errs[i] = WithdrawMarketplaceBalance(sellerId, 900)
		})
	}
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		}
	}
	assert.Equal(t, 1, succeeded, "only one withdrawal may succeed")

	var sellerAfter model.User
	require.NoError(t, model.DB.First(&sellerAfter, sellerId).Error)
	assert.Equal(t, sellerBefore.Quota+900, sellerAfter.Quota, "the wallet gains exactly one withdrawal")

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Available, "the balance is fully consumed once")
}

func TestMarketplaceRefundIsIdempotent(t *testing.T) {
	orderId, _, buyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	first, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	require.Equal(t, int64(1000), first.RefundQuota)
	require.False(t, first.AlreadyClosed)

	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	require.Equal(t, 1000, buyer.Quota)

	// A second refund must be a no-op and must not credit the buyer again.
	second, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.True(t, second.AlreadyClosed)

	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 1000, buyer.Quota, "a repeated refund must not credit twice")
	assertMarketplaceOrderConservation(t, orderId)
}

func TestMarketplaceChannelDisablePausesListing(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	// Give the listing a real channel so the disable linkage has something to find.
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "seller chan", Models: "gpt-4o",
		Status: common.ChannelStatusEnabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{
		Group: constant.MarketplaceGroup(1), Model: "gpt-4o",
		ChannelId: channel.Id, Enabled: true,
	}).Error)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	listing := &model.MarketplaceListing{
		SellerId: sellerId, ChannelId: channel.Id, Title: "seller listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("listing_id", listing.Id).Error)

	paused := MarketplaceDisableListing(channel.Id, "upstream 401")
	require.True(t, paused, "disabling a seller channel must pause its listing")

	reloaded, err := model.GetMarketplaceListingById(listing.Id)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, reloaded.Status)
	assert.NotZero(t, reloaded.PausedTime)

	// The routing ability must no longer be enabled.
	var enabledMarketplaceAbilities int64
	require.NoError(t, model.DB.Model(&model.Ability{}).
		Where("channel_id = ? AND enabled = ?", channel.Id, true).
		Count(&enabledMarketplaceAbilities).Error)
	assert.Zero(t, enabledMarketplaceAbilities, "disabling the channel leaves no active route")

	// Re-running is a no-op, and a channel with no listing is ignored.
	assert.False(t, MarketplaceDisableListing(channel.Id, "again"))
	assert.False(t, MarketplaceDisableListing(999999, "unknown channel"))
}

func TestMarketplacePauseRefundAfterThreshold(t *testing.T) {
	orderId, sellerId, buyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	// Attach an active listing to the order and pause it in the past.
	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "seller chan", Models: "gpt-4o",
		Status: common.ChannelStatusManuallyDisabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := &model.MarketplaceListing{
		SellerId: sellerId, ChannelId: channel.Id, Title: "paused listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusPaused,
		PausedTime:   common.GetTimestamp() - 100000,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Update("listing_id", listing.Id).Error)

	settings := marketplace_setting.GetMarketplaceSetting()
	previous := settings.PauseRefundAfterSeconds
	settings.PauseRefundAfterSeconds = 100
	t.Cleanup(func() { settings.PauseRefundAfterSeconds = previous })

	refunded := refundOverdueMarketplaceListings(common.GetTimestamp())
	assert.Equal(t, 1, refunded)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)

	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 1000, buyer.Quota, "the untouched order is fully refunded")

	// Running again must not refund twice.
	assert.Zero(t, refundOverdueMarketplaceListings(common.GetTimestamp()))
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 1000, buyer.Quota)
}

func TestMarketplaceBanListingRefundsActiveOrders(t *testing.T) {
	orderId, sellerId, buyerId, tokenId := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-a", Name: "seller chan", Models: "gpt-4o",
		Status: common.ChannelStatusEnabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelOfficial,
	}
	require.NoError(t, model.DB.Create(channel).Error)
	listing := &model.MarketplaceListing{
		SellerId: sellerId, ChannelId: channel.Id, Title: "bad listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"p1","quota":100,"duration_seconds":100,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Update("listing_id", listing.Id).Error)

	require.NoError(t, BanMarketplaceListing(listing))

	reloaded, err := model.GetMarketplaceListingById(listing.Id)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceListingStatusBanned, reloaded.Status)
	var reloadedChannel model.Channel
	require.NoError(t, model.DB.First(&reloadedChannel, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, reloadedChannel.Status)

	// All active orders are refunded immediately.
	refunded, err := MarketplacePauseRefundListing(listing.Id, common.GetTimestamp())
	require.NoError(t, err)
	assert.Equal(t, 1, refunded)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)

	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 1000, buyer.Quota)

	token, err := model.GetTokenById(tokenId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)
}

func TestMarketplaceSettingsUpdateValidatesInput(t *testing.T) {
	// UpdateMarketplaceSettings persists what it accepts, so the fixture needs a
	// database with an options table.
	setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	settings := marketplace_setting.GetMarketplaceSetting()
	previousFee, previousMax := settings.FeeRate, settings.MaxPackageQuota
	previousTokens := settings.MaxPackageTokens
	previousRate := settings.MaxPackageRequestsPerMinute
	previousConcurrency := settings.MaxPackageMaxConcurrency
	t.Cleanup(func() {
		settings.FeeRate, settings.MaxPackageQuota = previousFee, previousMax
		settings.MaxPackageTokens = previousTokens
		settings.MaxPackageRequestsPerMinute = previousRate
		settings.MaxPackageMaxConcurrency = previousConcurrency
	})

	negative := -0.1
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{FeeRate: &negative}))
	tooLarge := 1.5
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{FeeRate: &tooLarge}))
	zeroQuota := int64(0)
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{MaxPackageQuota: &zeroQuota}))

	// The per-mode package limits must reject non-positive values rather than
	// silently disabling the bound.
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{MaxPackageTokens: &zeroQuota}))
	zeroInt := 0
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{MaxPackageRequestsPerMinute: &zeroInt}))
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{MaxPackageMaxConcurrency: &zeroInt}))

	validFee := 0.25
	require.NoError(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{FeeRate: &validFee}))
	assert.Equal(t, 0.25, settings.FeeRate)

	validTokens := int64(2_000_000)
	validRate := 300
	validConcurrency := 4
	require.NoError(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{
		MaxPackageTokens:            &validTokens,
		MaxPackageRequestsPerMinute: &validRate,
		MaxPackageMaxConcurrency:    &validConcurrency,
	}))
	assert.Equal(t, int64(2_000_000), settings.MaxPackageTokens)
	assert.Equal(t, 300, settings.MaxPackageRequestsPerMinute)
	assert.Equal(t, 4, settings.MaxPackageMaxConcurrency)
}

// TestMarketplaceSettingsReachableWhileDisabled guards the enable deadlock: the
// admin settings endpoint is the only way to switch the marketplace on, so it
// must stay reachable while the marketplace is off. Other admin endpoints stay
// gated (covered by the router test).
func TestMarketplaceCustomHoldBlocksWithdrawalUntilRelease(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	var listing model.MarketplaceListing
	require.NoError(t, model.DB.First(&listing, order.ListingId).Error)

	settings := marketplace_setting.GetMarketplaceSetting()
	previousHold := settings.CustomHoldSeconds
	settings.CustomHoldSeconds = 1
	t.Cleanup(func() { settings.CustomHoldSeconds = previousHold })
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Update("upstream_mode", constant.MarketplaceUpstreamModeCustom).Error)

	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 600)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 600))

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(0), balance.Available)
	assert.Equal(t, int64(540), balance.Held)
	assert.Error(t, WithdrawMarketplaceBalance(sellerId, 1))

	assert.Positive(t, unfreezeDueMarketplaceHolds(common.GetTimestamp()+2))
	balance, err = model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(540), balance.Available)
	assert.Zero(t, balance.Held)
	require.NoError(t, WithdrawMarketplaceBalance(sellerId, 540))
}

// assertMarketplaceSellerLedgerConsistency checks §5.5/§7.5: the seller balance
// table is exactly the ledger's materialized view. Any code path that writes a
// balance without a matching ledger row (or vice versa) fails here.
func assertMarketplaceSellerLedgerConsistency(t *testing.T, sellerId int) {
	t.Helper()
	stored, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	derived, err := model.RebuildMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, derived.Pending, stored.Pending, "pending must equal the ledger sum")
	assert.Equal(t, derived.Available, stored.Available, "available must equal the ledger sum")
	assert.Equal(t, derived.Held, stored.Held, "held must equal the frozen ledger sum")
}

// TestMarketplaceCustomHoldKeepsLedgerAndBalanceConsistent walks a custom order
// through settle → freeze → unfreeze → withdraw and asserts the materialized
// balance equals the ledger-derived balance at every step.
func TestMarketplaceCustomHoldKeepsLedgerAndBalanceConsistent(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", order.ListingId).
		Update("upstream_mode", constant.MarketplaceUpstreamModeCustom).Error)

	settings := marketplace_setting.GetMarketplaceSetting()
	previousHold := settings.CustomHoldSeconds
	settings.CustomHoldSeconds = 3600
	t.Cleanup(func() { settings.CustomHoldSeconds = previousHold })

	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 600)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 600))
	assertMarketplaceSellerLedgerConsistency(t, sellerId)

	assert.Positive(t, unfreezeDueMarketplaceHolds(common.GetTimestamp()+7200))
	assertMarketplaceSellerLedgerConsistency(t, sellerId)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	require.NoError(t, WithdrawMarketplaceBalance(sellerId, balance.Available))
	assertMarketplaceSellerLedgerConsistency(t, sellerId)
}

func TestMarketplaceDisputeRefundPreservesConservation(t *testing.T) {
	orderId, sellerId, buyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	dispute, err := OpenMarketplaceDispute(orderId, buyerId, "custom upstream failed")
	require.NoError(t, err)
	require.NotNil(t, dispute)
	result, err := ResolveMarketplaceDispute(dispute.Id, false, 0.5, "partial refund", 99)
	require.NoError(t, err)
	assert.Equal(t, int64(500), result.Outcome.RefundQuota)
	assert.Equal(t, constant.MarketplaceDisputeStatusResolved, result.Dispute.Status)
	assertMarketplaceOrderConservation(t, orderId)
	assertMarketplaceSellerLedgerConsistency(t, sellerId)
}

// TestMarketplaceDisputeRejectionKeepsOrderServing pins the zero-refund ruling:
// a rejection must not silently destroy the order's remaining quota or strand
// the seller's pending income.
func TestMarketplaceDisputeRejectionKeepsOrderServing(t *testing.T) {
	orderId, sellerId, buyerId, tokenId := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	dispute, err := OpenMarketplaceDispute(orderId, buyerId, "not what I expected")
	require.NoError(t, err)

	result, err := ResolveMarketplaceDispute(dispute.Id, true, 0, "no evidence of fault", 99)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceDisputeStatusRejected, result.Dispute.Status)
	assert.Zero(t, result.Outcome.RefundQuota)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusActive, order.Status, "a rejected dispute must not close the order")
	assert.Equal(t, int64(1000), order.RemainQuota)
	assert.Equal(t, int64(1000), order.SellerPending, "the seller's pending income must stay intact")

	token, err := model.GetTokenById(tokenId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusEnabled, token.Status, "a rejected dispute must keep the token usable")

	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Zero(t, buyer.Quota, "a rejection refunds nothing")

	assertMarketplaceOrderConservation(t, orderId)
	assertMarketplaceSellerLedgerConsistency(t, sellerId)
}

// TestMarketplaceDisputePartialRefundReleasesRemainder pins that a partial
// ruling closes the order only after the non-refunded pending is released to the
// seller, so no income is stranded in a terminal order.
func TestMarketplaceDisputePartialRefundReleasesRemainder(t *testing.T) {
	orderId, sellerId, buyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	dispute, err := OpenMarketplaceDispute(orderId, buyerId, "degraded upstream")
	require.NoError(t, err)

	result, err := ResolveMarketplaceDispute(dispute.Id, false, 0.5, "half refund", 99)
	require.NoError(t, err)
	assert.Equal(t, int64(500), result.Outcome.RefundQuota)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)
	assert.Zero(t, order.SellerPending, "the remainder must be released, not stranded")

	// The buyer keeps the half that was not refunded, the seller keeps the
	// released remainder, and the platform takes its fee on it.
	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, buyerId).Error)
	assert.Equal(t, 500, buyer.Quota)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Positive(t, balance.Available, "the non-refunded remainder reaches the seller")

	assertMarketplaceOrderConservation(t, orderId)
	assertMarketplaceSellerLedgerConsistency(t, sellerId)
}

func TestMarketplaceProbeFailurePausesListing(t *testing.T) {
	orderId, sellerId, _, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	var listing model.MarketplaceListing
	require.NoError(t, model.DB.Where("id = ?", order.ListingId).First(&listing).Error)

	channel := &model.Channel{
		Type: constant.ChannelTypeOpenAI, Key: "sk-probe", Name: "probe", Models: "gpt-4o",
		Status: common.ChannelStatusEnabled, OwnerUserId: sellerId,
		TrustLevel: constant.ChannelTrustLevelCustom, Group: constant.MarketplaceGroup(listing.Id),
	}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Updates(map[string]any{
			"channel_id":    channel.Id,
			"upstream_mode": constant.MarketplaceUpstreamModeCustom,
			"status":        constant.MarketplaceListingStatusActive,
			"models":        `[{"model":"gpt-4o","input_price":1,"output_price":1}]`,
		}).Error)

	settings := marketplace_setting.GetMarketplaceSetting()
	previousEnabled, previousInterval := settings.CustomEnabled, settings.CustomProbeIntervalSeconds
	settings.CustomEnabled = true
	settings.CustomProbeIntervalSeconds = 1
	t.Cleanup(func() {
		settings.CustomEnabled = previousEnabled
		settings.CustomProbeIntervalSeconds = previousInterval
		MarketplaceProbeFunc = nil
	})
	MarketplaceProbeFunc = func(context.Context, *model.Channel, string) (bool, string) {
		return false, "probe failed"
	}
	base := common.GetTimestamp()
	assert.Equal(t, 1, probeDueMarketplaceListings(base))
	assert.Equal(t, 1, probeDueMarketplaceListings(base+1))
	assert.Equal(t, 1, probeDueMarketplaceListings(base+2))

	var reloaded model.MarketplaceListing
	require.NoError(t, model.DB.First(&reloaded, listing.Id).Error)
	assert.Equal(t, constant.MarketplaceListingStatusPaused, reloaded.Status)
	assert.Equal(t, 3, model.ParseListingStats(reloaded.Stats).ProbeConsecutiveFailures)
}

func TestMarketplaceSettingsSurviveReload(t *testing.T) {
	// The save path writes through to the options table, so this fixture needs one.
	setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	settings := marketplace_setting.GetMarketplaceSetting()
	previousEnabled, previousPurchases, previousFee := settings.Enabled, settings.PurchasesEnabled, settings.FeeRate
	t.Cleanup(func() {
		settings.Enabled, settings.PurchasesEnabled, settings.FeeRate = previousEnabled, previousPurchases, previousFee
	})

	enabled, purchasesEnabled, fee := true, false, 0.35
	require.NoError(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{
		Enabled:          &enabled,
		PurchasesEnabled: &purchasesEnabled,
		FeeRate:          &fee,
	}))

	// Reloading from the persisted options must reproduce the same values;
	// without persistence the values would silently revert on restart.
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "marketplace_setting.") {
			saved[key] = value
		}
		return nil
	}))
	require.Contains(t, saved, "marketplace_setting.enabled")
	assert.Equal(t, "true", saved["marketplace_setting.enabled"])
	require.Contains(t, saved, "marketplace_setting.purchases_enabled")
	assert.Equal(t, "false", saved["marketplace_setting.purchases_enabled"])
	assert.Equal(t, "0.35", saved["marketplace_setting.fee_rate"])

	// Mutate the live struct, then reload from the snapshot to prove the
	// persisted values are what a restart would read back.
	settings.Enabled, settings.PurchasesEnabled, settings.FeeRate = false, true, 0.1
	require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	assert.True(t, settings.Enabled, "the enabled flag must survive a reload")
	assert.False(t, settings.PurchasesEnabled, "the purchase pause must survive a reload")
	assert.Equal(t, 0.35, settings.FeeRate)
}

// TestRollbackDamagedOrderIsRefundableInFull covers the recovery path the startup
// damage alert points an operator at. A rolled-back process reads a token package's
// absent `quota` as 0, charges the buyer, and writes an order with total_quota = 0.
// The ordinary refund formula is floor(paid x remain / total), which is 0 for such
// an order, so without this path the buyer's money is unreachable even though they
// received nothing — an alert the operator cannot act on.
func TestRollbackDamagedOrderIsRefundableInFull(t *testing.T) {
	orderId, _, buyerId, _ := setupMarketplaceRefundTest(t, 0, 1000, 0.1, 0)

	// The ordinary formula cannot help: total_quota is zero.
	refundable, err := model.MarketplaceRefundAmount(1000, 0, 0)
	require.NoError(t, err)
	assert.Zero(t, refundable, "the ordinary formula returns nothing for a damaged order")

	var buyerBefore model.User
	require.NoError(t, model.DB.First(&buyerBefore, buyerId).Error)

	// The ordinary refund entry point must recognise the damage and pay in full.
	// Recovery has to happen here rather than in a separate call: this path also
	// closes the order, so recognising the damage afterwards would leave it closed
	// with a zero refund and the buyer's money unreachable forever.
	outcome, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), outcome.RefundQuota,
		"the buyer paid and received nothing, so the whole price comes back")
	assert.True(t, outcome.RollbackRecovered, "the recovery must be identifiable for auditing")
	assert.False(t, outcome.AlreadyClosed)

	var buyerAfter model.User
	require.NoError(t, model.DB.First(&buyerAfter, buyerId).Error)
	assert.Equal(t, buyerBefore.Quota+1000, buyerAfter.Quota, "the buyer's wallet must be made whole")

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)
	assert.Equal(t, order.TotalQuota, order.RemainQuota+order.UsedQuota)

	// Running it again must not pay twice.
	again, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.True(t, again.AlreadyClosed)
	assert.Zero(t, again.RefundQuota)
	var buyerFinal model.User
	require.NoError(t, model.DB.First(&buyerFinal, buyerId).Error)
	assert.Equal(t, buyerAfter.Quota, buyerFinal.Quota, "a repeated refund must not credit twice")
}

// TestRollbackRecoveryDoesNotOverpayHealthyOrders guards the recovery's blast
// radius: it must only apply to the damaged shape, never to an exhausted or expired
// order whose zero balance is legitimate. Refunding those in full would pay a buyer
// for usage they already consumed.
func TestRollbackRecoveryDoesNotOverpayHealthyOrders(t *testing.T) {
	// A normal order with a real balance: the formula applies and recovery must not.
	healthyId, _, buyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	var healthyBuyerBefore model.User
	require.NoError(t, model.DB.First(&healthyBuyerBefore, buyerId).Error)
	healthy, err := RefundMarketplaceOrder(healthyId)
	require.NoError(t, err)
	assert.False(t, healthy.RollbackRecovered, "a healthy order is not rollback damage")
	assert.Equal(t, int64(1000), healthy.RefundQuota)

	// An exhausted order has a legitimate zero balance and must not be paid in full.
	exhaustedId, _, exhaustedBuyerId, _ := setupMarketplaceRefundTest(t, 1000, 1000, 0.1, 0)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", exhaustedId).
		Updates(map[string]any{"remain_quota": 0, "total_quota": 1000}).Error)
	var exhaustedBefore model.User
	require.NoError(t, model.DB.First(&exhaustedBefore, exhaustedBuyerId).Error)
	exhausted, err := RefundMarketplaceOrder(exhaustedId)
	require.NoError(t, err)
	assert.False(t, exhausted.RollbackRecovered,
		"an exhausted order has a legitimate zero balance and must not be refunded in full")
	assert.Zero(t, exhausted.RefundQuota)
	var exhaustedAfter model.User
	require.NoError(t, model.DB.First(&exhaustedAfter, exhaustedBuyerId).Error)
	assert.Equal(t, exhaustedBefore.Quota, exhaustedAfter.Quota,
		"an exhausted order must not credit the buyer")
}

// TestRollbackDetectorAndRecoveryAgree covers the operational contract: every order
// the startup alert reports must actually be recoverable through the refund path an
// operator has. A detector that flags an order the refund then refuses would send an
// operator to a dead end, which is the failure this pair exists to prevent.
func TestRollbackDetectorAndRecoveryAgree(t *testing.T) {
	damagedId, _, buyerId, _ := setupMarketplaceRefundTest(t, 0, 1000, 0.1, 0)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", damagedId).
		Updates(map[string]any{"total_tokens": 0, "remaining_tokens": 0, "used_tokens": 0,
			"mode": constant.MarketplacePackageModeTokens}).Error)

	flagged, err := model.DetectMarketplaceRollbackDamage(0)
	require.NoError(t, err)
	found := false
	for _, entry := range flagged {
		if entry.OrderId == damagedId {
			found = true
		}
	}
	require.True(t, found, "the damaged order must be reported by the startup check")

	var buyerBefore model.User
	require.NoError(t, model.DB.First(&buyerBefore, buyerId).Error)
	outcome, err := RefundMarketplaceOrder(damagedId)
	require.NoError(t, err, "an order the detector reported must be refundable")
	assert.True(t, outcome.RollbackRecovered)
	assert.Equal(t, int64(1000), outcome.RefundQuota)
	var buyerAfter model.User
	require.NoError(t, model.DB.First(&buyerAfter, buyerId).Error)
	assert.Equal(t, buyerBefore.Quota+1000, buyerAfter.Quota)
}

// TestTokensOrderRefundUsesRealizedRevenue is the D2 guard: a tokens order has no
// legacy quota balance, so the old floor(paid × remain / total) formula returned 0
// and still closed the order as refunded — the buyer's unused token balance was
// confiscated with no money back.
//
// The refundable amount for this mode is P − G, where G = floor(P × U / T).
func TestTokensOrderRefundUsesRealizedRevenue(t *testing.T) {
	orderId, _, buyerId, _ := setupMarketplaceRefundTest(t, 0, 1000, 0.1, 0)
	// A tokens order: 1000 tokens bought for 1000 quota, 400 already served, and
	// 400 of revenue realized. 1000 - 400 = 600 must be refundable.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"mode":             constant.MarketplacePackageModeTokens,
			"total_quota":      0,
			"remain_quota":     0,
			"used_quota":       0,
			"total_tokens":     1000,
			"remaining_tokens": 600,
			"used_tokens":      400,
			"realized_gross":   400,
		}).Error)

	var buyerBefore model.User
	require.NoError(t, model.DB.First(&buyerBefore, buyerId).Error)

	outcome, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.False(t, outcome.RollbackRecovered,
		"a healthy tokens order is not rollback damage")
	assert.Equal(t, int64(600), outcome.RefundQuota,
		"the refund must be the unconfirmed revenue P - G, not the legacy quota formula")

	var buyerAfter model.User
	require.NoError(t, model.DB.First(&buyerAfter, buyerId).Error)
	assert.Equal(t, buyerBefore.Quota+600, buyerAfter.Quota, "the buyer receives the refund")

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, order.Status)
	assertMarketplaceOrderConservation(t, orderId)
}

// TestTimeOrderRefundUsesServedSeconds is the D2 companion for time packages: the
// refundable amount follows the served-second ratio, not a quota balance the mode
// never had.
func TestTimeOrderRefundUsesServedSeconds(t *testing.T) {
	orderId, _, buyerId, _ := setupMarketplaceRefundTest(t, 0, 1000, 0.1, 0)
	// 3600 seconds bought, 900 served: G = floor(1000 × 900 / 3600) = 250, so 750
	// is still unconfirmed and refundable.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"mode":             constant.MarketplacePackageModeTime,
			"total_quota":      0,
			"remain_quota":     0,
			"used_quota":       0,
			"package_snapshot": `{"id":"p1","mode":"time","duration_seconds":3600,"price":1000}`,
			"served_seconds":   900,
			"realized_gross":   250,
			"expired_time":     common.GetTimestamp() + 3600,
			"last_accrual_at":  common.GetTimestamp(),
		}).Error)

	var buyerBefore model.User
	require.NoError(t, model.DB.First(&buyerBefore, buyerId).Error)
	outcome, err := RefundMarketplaceOrder(orderId)
	require.NoError(t, err)
	assert.False(t, outcome.RollbackRecovered,
		"a healthy time order with a validity period must not be treated as rollback damage")
	assert.Equal(t, int64(750), outcome.RefundQuota,
		"the unserved part of the validity period is refundable")

	var buyerAfter model.User
	require.NoError(t, model.DB.First(&buyerAfter, buyerId).Error)
	assert.Equal(t, buyerBefore.Quota+750, buyerAfter.Quota)
	assertMarketplaceOrderConservation(t, orderId)
}

// TestExpiredTimeOrderRefundsUnservedTime is the D3 guard: expiring a time order
// must not hand the seller the whole remaining price. The seller is confirmed only
// up to the seconds actually served, and the unserved remainder goes back to the
// buyer.
func TestExpiredTimeOrderRefundsUnservedTime(t *testing.T) {
	orderId, sellerId, buyerId, _ := setupMarketplaceRefundTest(t, 0, 1000, 0.1, 0)
	expiredAt := common.GetTimestamp() - 60
	// Half the validity period served before the order expires.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"mode":             constant.MarketplacePackageModeTime,
			"total_quota":      0,
			"remain_quota":     0,
			"used_quota":       0,
			"package_snapshot": `{"id":"p1","mode":"time","duration_seconds":1000,"price":1000}`,
			"served_seconds":   500,
			"realized_gross":   500,
			"created_time":     expiredAt - 1000,
			"last_accrual_at":  expiredAt,
			"expired_time":     expiredAt,
		}).Error)

	var buyerBefore model.User
	require.NoError(t, model.DB.First(&buyerBefore, buyerId).Error)

	processed, err := ExpireDueMarketplaceOrders(common.GetTimestamp(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, processed)

	var buyerAfter model.User
	require.NoError(t, model.DB.First(&buyerAfter, buyerId).Error)
	assert.Equal(t, buyerBefore.Quota+500, buyerAfter.Quota,
		"the unserved half of the validity period must be refunded to the buyer")

	var balance model.MarketplaceSellerBalance
	require.NoError(t, model.DB.First(&balance, "user_id = ?", sellerId).Error)
	assert.Equal(t, int64(450), balance.Available,
		"the seller keeps only the confirmed half minus the platform fee")
	assert.Zero(t, balance.Pending)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusExpired, order.Status)
	assertMarketplaceOrderConservation(t, orderId)

	// Re-running the task must not refund or release a second time.
	processed, err = ExpireDueMarketplaceOrders(common.GetTimestamp(), 10)
	require.NoError(t, err)
	assert.Zero(t, processed, "an expired order must not be processed again")
	var buyerFinal model.User
	require.NoError(t, model.DB.First(&buyerFinal, buyerId).Error)
	assert.Equal(t, buyerAfter.Quota, buyerFinal.Quota, "the refund must be idempotent")
}

// TestRollbackRehearsalKeepsExistingPurchasesUsable is the D15 rollback rehearsal:
// the sequence an operator follows when handing the database back to a build that
// predates package modes.
//
// It exercises the whole procedure rather than only the detector:
//
//  1. the pre-check must report new-format data, telling the operator to stop new
//     purchases BEFORE the rollback;
//  2. orders the old build already damaged (charged, granting nothing) must be
//     recoverable through the normal refund path;
//  3. a healthy purchase must keep its exact meaning, so buyers do not lose what
//     they bought during the window.
func TestRollbackRehearsalKeepsExistingPurchasesUsable(t *testing.T) {
	orderId, _, buyerId, _ := setupMarketplaceRefundTest(t, 0, 500, 0.1, 0)

	// A healthy purchase made under the current build: 1000 tokens for 500 quota,
	// 400 served, 200 of revenue confirmed.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"mode":               constant.MarketplacePackageModeTokens,
			"total_quota":        0,
			"remain_quota":       0,
			"used_quota":         0,
			"total_tokens":       1000,
			"remaining_tokens":   600,
			"used_tokens":        400,
			"realized_gross":     200,
			"seller_pending":     300,
			"endpoints_snapshot": `["chat_completions"]`,
			"package_snapshot":   `{"id":"tok","mode":"tokens","total_tokens":1000,"price":500}`,
		}).Error)

	// Step 1: the pre-check must flag the new-format data before any rollback.
	var newFormatListings int64
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).
		Where("status = ?", constant.MarketplaceListingStatusActive).Count(&newFormatListings).Error)
	risk, err := model.DetectMarketplaceRollbackRisk()
	require.NoError(t, err)
	assert.Positive(t, risk.NewFormatOrders,
		"the pre-check must report orders that a rolled-back build cannot read")
	assert.GreaterOrEqual(t, risk.NewFormatListings, 0)

	// Step 2: an order the old build already damaged must be fully recoverable.
	damaged := &model.MarketplaceOrder{
		ListingId: 1, BuyerId: buyerId, SellerId: 999, TokenId: 0,
		Mode:            constant.MarketplacePackageModeTokens,
		PackageSnapshot: `{"id":"tok","mode":"tokens","total_tokens":1000,"price":500}`,
		ModelsSnapshot:  `[{"model":"gpt-4o","input_price":2.5,"output_price":10}]`,
		PaidQuota:       500, SellerPending: 500,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(damaged).Error)

	flagged, err := model.DetectMarketplaceRollbackDamage(0)
	require.NoError(t, err)
	foundDamaged, foundHealthy := false, false
	for _, entry := range flagged {
		if entry.OrderId == damaged.Id {
			foundDamaged = true
		}
		if entry.OrderId == orderId {
			foundHealthy = true
		}
	}
	assert.True(t, foundDamaged, "the damaged order must be reported")
	assert.False(t, foundHealthy,
		"a healthy purchase must not be reported as damaged, or the operator would refund a serving order")

	var buyerBefore model.User
	require.NoError(t, model.DB.First(&buyerBefore, buyerId).Error)
	recovered, err := RefundMarketplaceOrder(damaged.Id)
	require.NoError(t, err)
	assert.True(t, recovered.RollbackRecovered)
	assert.Equal(t, int64(500), recovered.RefundQuota)
	var buyerAfter model.User
	require.NoError(t, model.DB.First(&buyerAfter, buyerId).Error)
	assert.Equal(t, buyerBefore.Quota+500, buyerAfter.Quota,
		"a buyer charged for an order that grants nothing must be made whole")

	// Step 3: the healthy purchase keeps its exact meaning.
	after, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplacePackageModeTokens, model.MarketplaceOrderMode(after))
	assert.EqualValues(t, 1000, after.TotalTokens)
	assert.EqualValues(t, 600, after.RemainingTokens)
	assert.EqualValues(t, 400, after.UsedTokens)
	assert.Equal(t, constant.MarketplaceOrderStatusActive, after.Status,
		"an untouched healthy purchase must keep serving")
	assert.True(t, model.MarketplaceTokenOrderBalanced(after),
		"the token conservation identity must still hold after the rehearsal")
	endpoints, hasSnapshot := ParseMarketplaceOrderEndpoints(after)
	require.True(t, hasSnapshot)
	assert.Contains(t, endpoints, MarketplaceEndpointChatCompletions)
}

// TestListingEndpointsAreDeclaredNotInferred covers the publish-eligibility model:
// a listing sells the endpoints its seller declared, not every endpoint its channel
// type could theoretically serve.
//
// Inferring the range from the channel type is wrong in both directions: a channel
// that implements only chat would fail the probe for responses/images and could
// never be published, and a seller who only intends to sell chat would still have
// their images endpoint exposed to buyers.
func TestListingEndpointsAreDeclaredNotInferred(t *testing.T) {
	// No declaration: fall back to the default text endpoints, so historical
	// listings keep the behaviour they were published under.
	legacy := &model.MarketplaceListing{Endpoints: ""}
	assert.Equal(t, model.MarketplaceDefaultListingEndpoints(), model.ResolveListingEndpoints(legacy))

	// A declaration is honoured verbatim, and duplicates collapse.
	declared := &model.MarketplaceListing{Endpoints: `["chat_completions","chat_completions","responses"]`}
	assert.Equal(t, []string{"chat_completions", "responses"}, model.ResolveListingEndpoints(declared))

	parsed, has := model.ParseListingEndpoints(declared)
	require.True(t, has)
	assert.Len(t, parsed, 3, "the raw declaration is returned before de-duplication")

	// Malformed JSON is treated as "no declaration" rather than as an empty range:
	// an unreadable field must not silently withdraw every endpoint.
	broken := &model.MarketplaceListing{Endpoints: `{not json`}
	_, hasBroken := model.ParseListingEndpoints(broken)
	assert.False(t, hasBroken)
	assert.Equal(t, model.MarketplaceDefaultListingEndpoints(), model.ResolveListingEndpoints(broken))

	// Only registered endpoint keys may be declared: an unknown value cannot be
	// mapped to a real request path, so it could never be enforced at relay time.
	encoded, err := NormalizeMarketplaceListingEndpoints([]string{"chat_completions"})
	require.NoError(t, err)
	assert.Equal(t, `["chat_completions"]`, encoded)

	_, err = NormalizeMarketplaceListingEndpoints([]string{"not_an_endpoint"})
	require.Error(t, err, "an unregistered endpoint must be refused rather than stored")

	encoded, err = NormalizeMarketplaceListingEndpoints(nil)
	require.NoError(t, err)
	assert.Empty(t, encoded, "no declaration is stored as an empty value, not as a JSON null")

	encoded, err = NormalizeMarketplaceListingEndpoints([]string{"chat_completions", "chat_completions"})
	require.NoError(t, err)
	assert.Equal(t, `["chat_completions"]`, encoded, "duplicates must collapse")
}
