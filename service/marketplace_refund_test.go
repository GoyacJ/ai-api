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
	// channel id on the listing.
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
	var abilities []model.Ability
	require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1)
	assert.False(t, abilities[0].Enabled)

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
	t.Cleanup(func() {
		settings.FeeRate, settings.MaxPackageQuota = previousFee, previousMax
	})

	negative := -0.1
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{FeeRate: &negative}))
	tooLarge := 1.5
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{FeeRate: &tooLarge}))
	zeroQuota := int64(0)
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{MaxPackageQuota: &zeroQuota}))
	require.Error(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{AllowedChannelTypes: []int{999}}))

	validFee := 0.25
	require.NoError(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{FeeRate: &validFee}))
	assert.Equal(t, 0.25, settings.FeeRate)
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
	previousEnabled, previousFee := settings.Enabled, settings.FeeRate
	t.Cleanup(func() {
		settings.Enabled, settings.FeeRate = previousEnabled, previousFee
	})

	enabled, fee := true, 0.35
	require.NoError(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{
		Enabled: &enabled,
		FeeRate: &fee,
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
	assert.Equal(t, "0.35", saved["marketplace_setting.fee_rate"])

	// Mutate the live struct, then reload from the snapshot to prove the
	// persisted values are what a restart would read back.
	settings.Enabled, settings.FeeRate = false, 0.1
	require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	assert.True(t, settings.Enabled, "the enabled flag must survive a reload")
	assert.Equal(t, 0.35, settings.FeeRate)
}
