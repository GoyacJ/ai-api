package service

import (
	"bytes"
	"github.com/gin-gonic/gin"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedTokensOrder creates an active tokens-mode order with the given balance.
func seedTokensOrder(t *testing.T, id int, total int64) *model.MarketplaceOrder {
	t.Helper()
	order := &model.MarketplaceOrder{
		Id: id, ListingId: 1, BuyerId: 2, SellerId: 3, TokenId: id + 600000,
		Mode:            constant.MarketplacePackageModeTokens,
		PackageSnapshot: `{"id":"p1","mode":"tokens","total_tokens":1000,"price":90}`,
		TotalTokens:     total, RemainingTokens: total,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(order).Error)
	return order
}

func setupTokensFundingTest(t *testing.T) {
	t.Helper()
	setupOwnedRoutingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{}))
}

func reloadOrder(t *testing.T, id int) *model.MarketplaceOrder {
	t.Helper()
	order, err := model.GetMarketplaceOrderById(id)
	require.NoError(t, err)
	return order
}

// TestTokensFundingReserveSettleRefund covers the full lifecycle of a tokens-mode
// request: reserve an upper bound, settle the actual usage, and return the
// difference to the order.
func TestTokensFundingReserveSettleRefund(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920001, 1000)

	funding := &TokensFunding{orderId: order.Id, relayInfo: &relaycommon.RelayInfo{MarketplaceActualTokens: 120}}
	require.NoError(t, funding.PreConsume(300))
	reserved := reloadOrder(t, order.Id)
	assert.EqualValues(t, 700, reserved.RemainingTokens)
	assert.EqualValues(t, 300, reserved.ReservedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(reserved))

	// Actual usage below the reservation: the unused part returns to the order.
	require.NoError(t, funding.Settle(0))
	settled := reloadOrder(t, order.Id)
	assert.EqualValues(t, 880, settled.RemainingTokens, "the unused 180 tokens must return")
	assert.EqualValues(t, 120, settled.UsedTokens)
	assert.Zero(t, settled.ReservedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(settled))
	assert.Zero(t, funding.Shortfall())
}

// TestTokensFundingRefundReturnsReservation covers a failed request: a reservation
// that was never settled must be fully returned, leaving no hung reservation.
func TestTokensFundingRefundReturnsReservation(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920002, 1000)

	funding := &TokensFunding{orderId: order.Id}
	require.NoError(t, funding.PreConsume(250))
	require.NoError(t, funding.Refund())

	after := reloadOrder(t, order.Id)
	assert.EqualValues(t, 1000, after.RemainingTokens)
	assert.Zero(t, after.ReservedTokens)
	assert.Zero(t, after.UsedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(after))
}

// TestTokensFundingRejectsInsufficientBalance covers the pre-consume gate: a
// request that cannot be covered must fail without changing the order, so the
// caller returns insufficient-quota rather than calling upstream.
func TestTokensFundingRejectsInsufficientBalance(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920003, 100)

	funding := &TokensFunding{orderId: order.Id}
	err := funding.PreConsume(101)
	require.ErrorIs(t, err, ErrInsufficientMarketplaceOrderTokens)

	after := reloadOrder(t, order.Id)
	assert.EqualValues(t, 100, after.RemainingTokens, "a refused reservation must not move any tokens")
	assert.Zero(t, after.ReservedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(after))
}

// TestTokensFundingSettlesUsageAboveReservation covers the audited overrun: usage
// reported above the reservation draws from what remains, and only the part that
// cannot be covered at all becomes a shortfall. The order never goes negative.
func TestTokensFundingSettlesUsageAboveReservation(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920004, 500)

	funding := &TokensFunding{orderId: order.Id, relayInfo: &relaycommon.RelayInfo{MarketplaceActualTokens: 200}}
	require.NoError(t, funding.PreConsume(100))
	// Upstream reports 200 while only 100 was reserved; the extra 100 comes from
	// what remains, so nothing is lost.
	require.NoError(t, funding.Settle(0))

	after := reloadOrder(t, order.Id)
	assert.Zero(t, after.ReservedTokens)
	assert.EqualValues(t, 200, after.UsedTokens)
	assert.EqualValues(t, 300, after.RemainingTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(after))
	assert.Zero(t, funding.Shortfall(), "the overrun was fully covered by the remaining balance")
}

// TestTokensFundingReportsUncoverableOverrun covers the genuine shortfall: the
// order had almost nothing left, so part of the overrun cannot be collected. The
// counters stay non-negative and the shortfall is reported for auditing.
func TestTokensFundingReportsUncoverableOverrun(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920005, 50)

	funding := &TokensFunding{orderId: order.Id, relayInfo: &relaycommon.RelayInfo{MarketplaceActualTokens: 200}}
	require.NoError(t, funding.PreConsume(50))
	// Upstream reports 200: 150 more than reserved with nothing remaining.
	require.NoError(t, funding.Settle(0))

	after := reloadOrder(t, order.Id)
	assert.GreaterOrEqual(t, after.RemainingTokens, int64(0), "the order must never go negative")
	assert.GreaterOrEqual(t, after.UsedTokens, int64(0))
	assert.Zero(t, after.ReservedTokens)
	assert.Greater(t, funding.Shortfall(), 0, "the uncovered part must be reported for auditing")
	assert.True(t, model.MarketplaceTokenOrderBalanced(after),
		"conservation must hold even when the overrun cannot be fully collected")
}

// TestTokensFundingRejectsNegativeUsage covers the input guard: a negative usage
// is a programming error and must not be turned into a credit.
func TestTokensFundingRejectsNegativeUsage(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920006, 500)

	funding := &TokensFunding{orderId: order.Id, relayInfo: &relaycommon.RelayInfo{MarketplaceActualTokens: -1}}
	require.NoError(t, funding.PreConsume(100))
	require.Error(t, funding.Settle(0), "a negative token count must be refused")
}

// TestOrderFundingSourceForSelectsByMode covers the funding selector, including
// the legacy default for orders without a mode.
func TestOrderFundingSourceForSelectsByMode(t *testing.T) {
	setupTokensFundingTest(t)

	cases := []struct {
		name     string
		order    *model.MarketplaceOrder
		expected string
	}{
		{name: "tokens", order: &model.MarketplaceOrder{Id: 1, Mode: constant.MarketplacePackageModeTokens}, expected: "tokens"},
		{name: "time", order: &model.MarketplaceOrder{Id: 2, Mode: constant.MarketplacePackageModeTime}, expected: "time"},
		{name: "quota", order: &model.MarketplaceOrder{Id: 3, Mode: constant.MarketplacePackageModeQuota}, expected: "quota"},
		{name: "legacy empty mode", order: &model.MarketplaceOrder{Id: 4}, expected: "quota"},
		{name: "unknown mode falls back to quota", order: &model.MarketplaceOrder{Id: 5, Mode: "future"}, expected: "quota"},
		{name: "nil order", order: nil, expected: "quota"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source := OrderFundingSourceFor(tc.order, nil)
			require.Equal(t, BillingSourceMarketplace, source.Source())
			switch tc.expected {
			case "tokens":
				_, ok := source.(*TokensFunding)
				assert.True(t, ok, "a tokens order must fund from its token balance")
			case "time":
				_, ok := source.(*TimeFunding)
				assert.True(t, ok, "a time order reserves no quantity")
			default:
				_, ok := source.(*OrderFunding)
				assert.True(t, ok, "a quota order must fund from its amount balance")
			}
		})
	}
}

// TestTimeFundingIsANoOp covers the time-mode funding contract: it changes nothing,
// because the order's validity period — not a per-request quantity — is the bound.
func TestTimeFundingIsANoOp(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920007, 1000)
	funding := &TimeFunding{orderId: order.Id}

	require.NoError(t, funding.PreConsume(9999))
	require.NoError(t, funding.Settle(9999))
	require.NoError(t, funding.Refund())

	after := reloadOrder(t, order.Id)
	assert.EqualValues(t, 1000, after.RemainingTokens)
	assert.Zero(t, after.UsedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(after))
}

// TestTokensFundingShortfallIsAuditable covers the finance requirement that an
// under-collection must be auditable. A token order can run out mid-request: the
// usage is already served, but the order cannot pay for all of it. That difference
// used to be computed and dropped, which is a silent loss. Every funding source
// must now answer for it so the caller can record it.
func TestTokensFundingShortfallIsAuditable(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920101, 100)

	funding := &TokensFunding{orderId: order.Id, relayInfo: nil}
	require.NoError(t, funding.PreConsume(100))
	// The upstream reports more usage than the order can cover.
	funding.relayInfo = &relaycommon.RelayInfo{MarketplaceActualTokens: 250}
	require.NoError(t, funding.Settle(0))

	assert.Equal(t, 150, funding.Shortfall(),
		"the uncollected part must be reported so the caller can audit it")

	after := reloadOrder(t, order.Id)
	assert.Zero(t, after.RemainingTokens, "the order is drained, not driven negative")
	assert.EqualValues(t, 100, after.UsedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(after))
}

// TestNonMarketplaceFundingHasNoShortfall pins the contract for the sources that
// cannot under-collect, so the audit branch never fires for them.
func TestNonMarketplaceFundingHasNoShortfall(t *testing.T) {
	assert.Zero(t, (&WalletFunding{}).Shortfall(),
		"a wallet debit either succeeds or fails the request; it cannot under-collect")
	assert.Zero(t, (&SubscriptionFunding{}).Shortfall(),
		"the wallet absorbs subscription overrun, so the subscription has no shortfall")
	assert.Zero(t, (&TimeFunding{}).Shortfall(),
		"a time package bills by elapsed validity, not per-request quantity")
}

// TestSettleAuditsUncollectedMarketplaceUsage drives the audit through
// BillingSession.Settle, which is the production entry point, and captures the
// emitted log line. Asserting only that Shortfall() returns a number would not
// prove the anomaly is actually recorded, and an unrecorded loss is exactly what
// the finance rule forbids.
func TestSettleAuditsUncollectedMarketplaceUsage(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 920102, 100)

	// Settle also adjusts the token's display quota, so the table must exist.
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))

	// Capture the error stream the audit writes to.
	previousWriter := gin.DefaultErrorWriter
	var captured bytes.Buffer
	gin.DefaultErrorWriter = &captured
	t.Cleanup(func() { gin.DefaultErrorWriter = previousWriter })

	relayInfo := &relaycommon.RelayInfo{
		MarketplaceOrderId:      order.Id,
		MarketplaceActualTokens: 250,
		UserId:                  77,
		TokenId:                 88,
		RequestId:               "req-audit-1",
	}
	relayInfo.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 99}
	funding := &TokensFunding{orderId: order.Id, relayInfo: relayInfo}
	require.NoError(t, funding.PreConsume(100))
	// Mirrors the production constructor: a tokens order funds by token count, so the
	// reserved upper bound is what makes the session settle rather than early-return.
	session := &BillingSession{funding: funding, relayInfo: relayInfo, fundingAmount: 100}
	require.NoError(t, session.Settle(0))

	logged := captured.String()
	assert.Contains(t, logged, "could not collect 150",
		"the uncollected amount must be recorded, not silently dropped")
	// Correlation identifiers are required; secrets are not.
	for _, want := range []string{"req-audit-1", "tokenId=88", "channelId=99"} {
		assert.Contains(t, logged, want, "the audit must carry enough context to investigate: %s", want)
	}
	// The dedicated key is never part of the record.
	assert.NotContains(t, logged, "sk-",
		"an audit line must not disclose a credential")
}

// TestTokensReservationIsIdempotentPerUsageId is the D5 guard: reservations are
// keyed by a persistent usage id, so replaying one request's settle cannot consume
// a concurrent request's reservation.
//
// The original aggregate-only counters allowed exactly that: with A and B each
// holding 100 reserved, replaying A's Release(100, 50) subtracted A's 100 again and
// added 50 more usage. The conservation identity still held, so the corruption was
// invisible until B tried to settle and found its reservation gone.
func TestTokensReservationIsIdempotentPerUsageId(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 940001, 1000)
	relayInfo := &relaycommon.RelayInfo{RequestId: "usage-a", MarketplaceActualTokens: 50}

	first := &TokensFunding{orderId: order.Id, relayInfo: relayInfo, usageId: "usage-a"}
	require.NoError(t, first.PreConsume(100))
	second := &TokensFunding{orderId: order.Id, relayInfo: &relaycommon.RelayInfo{RequestId: "usage-b", MarketplaceActualTokens: 80}, usageId: "usage-b"}
	require.NoError(t, second.PreConsume(100))

	afterBoth := reloadOrder(t, order.Id)
	require.EqualValues(t, 200, afterBoth.ReservedTokens, "both requests hold their own reservation")
	require.EqualValues(t, 800, afterBoth.RemainingTokens)

	require.NoError(t, first.Settle(0))

	// Replaying the same request's settle must be a no-op, not a second deduction.
	require.NoError(t, first.Settle(0))
	require.NoError(t, first.Refund())

	settledA := reloadOrder(t, order.Id)
	assert.EqualValues(t, 50, settledA.UsedTokens, "A's usage is booked exactly once")
	assert.EqualValues(t, 100, settledA.ReservedTokens,
		"B's reservation must survive A's replay; only A's 100 was released")
	assert.EqualValues(t, 850, settledA.RemainingTokens)

	// B can still settle against its own reservation.
	require.NoError(t, second.Settle(0))
	final := reloadOrder(t, order.Id)
	assert.EqualValues(t, 130, final.UsedTokens, "both requests' usage is booked")
	assert.Zero(t, final.ReservedTokens)
	assert.EqualValues(t, 870, final.RemainingTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(final),
		"total = remaining + reserved + used must hold throughout")
}

// TestTokensReservationRejectsInsufficientBalanceBeforeUpstream is the D5
// companion: an order that cannot cover the request's upper bound must refuse the
// reservation, so the request never reaches the upstream without a funding source.
func TestTokensReservationRejectsInsufficientBalanceBeforeUpstream(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 940002, 100)

	funding := &TokensFunding{
		orderId: order.Id,
		relayInfo: &relaycommon.RelayInfo{
			RequestId: "usage-poor", MarketplaceActualTokens: 0,
		},
		usageId: "usage-poor",
	}
	err := funding.PreConsume(500)
	require.ErrorIs(t, err, ErrInsufficientMarketplaceOrderTokens,
		"a request above the remaining token balance must be refused")

	after := reloadOrder(t, order.Id)
	assert.EqualValues(t, 100, after.RemainingTokens, "a refused reservation moves nothing")
	assert.Zero(t, after.ReservedTokens)
	assert.False(t, funding.HasOutstandingReservation(),
		"a refused reservation must not report an outstanding hold")
}
