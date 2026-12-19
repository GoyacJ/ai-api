package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMarketplaceTokensRealizedGross covers the tokens-mode cumulative target
// G = floor(P × U / T). The property that matters for the ledger is that booking
// the difference between successive targets reproduces G exactly, so the table
// asserts both the direct value and that no drift accumulates.
func TestMarketplaceTokensRealizedGross(t *testing.T) {
	for _, tc := range []struct {
		name        string
		paid        int64
		totalTokens int64
		usedTokens  int64
		want        int64
	}{
		{name: "nothing used", paid: 1000, totalTokens: 1000, usedTokens: 0, want: 0},
		{name: "fully used", paid: 1000, totalTokens: 1000, usedTokens: 1000, want: 1000},
		{name: "half used", paid: 1000, totalTokens: 1000, usedTokens: 500, want: 500},
		{name: "floor truncates", paid: 100, totalTokens: 3, usedTokens: 1, want: 33},
		{name: "tiny progress floors to zero", paid: 100, totalTokens: 100000, usedTokens: 999, want: 0},
		{name: "zero price", paid: 0, totalTokens: 100, usedTokens: 50, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarketplaceTokensRealizedGross(tc.paid, tc.totalTokens, tc.usedTokens)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestMarketplaceTokensRealizedGrossIsConserved walks a full order in uneven
// increments and checks that the sum of the per-step differences equals the
// cumulative target at every point. This is the "no rounding drift" requirement:
// per-request rounding must not be used instead of the cumulative formula.
func TestMarketplaceTokensRealizedGrossIsConserved(t *testing.T) {
	const (
		paid        = 997
		totalTokens = 3000
	)
	var (
		booked int64
		used   int64
	)
	// Deliberately ragged increments so many steps floor away a fraction.
	for _, step := range []int64{7, 13, 1, 401, 999, 1, 3, 1500, 75} {
		used += step
		if used > totalTokens {
			used = totalTokens
		}
		target, err := MarketplaceTokensRealizedGross(paid, totalTokens, used)
		require.NoError(t, err)
		plan, err := PlanMarketplaceSettlement(
			constant.MarketplacePackageModeTokens, paid, totalTokens, used, booked, 0)
		require.NoError(t, err)
		assert.Equal(t, target, plan.Gross, "the plan target must match the direct formula")
		assert.GreaterOrEqual(t, plan.Release+plan.Fee, int64(0))
		booked += plan.Release + plan.Fee
		assert.Equal(t, target, booked,
			"cumulative booked revenue must equal the direct target after step used=%d", used)
	}
	// Fully consumed: the whole price is confirmed and nothing stays refundable.
	final, err := PlanMarketplaceSettlement(
		constant.MarketplacePackageModeTokens, paid, totalTokens, totalTokens, booked, 0)
	require.NoError(t, err)
	assert.EqualValues(t, paid, final.Gross)
	assert.Zero(t, final.Refundable, "an exhausted order has nothing left to refund")
}

// TestMarketplaceTokensRealizedGrossRejectsCorruptInput covers the "reject new
// transactions and alert" rule: a negative or over-total snapshot must fail
// rather than be silently clamped into a charge.
func TestMarketplaceTokensRealizedGrossRejectsCorruptInput(t *testing.T) {
	for _, tc := range []struct {
		name        string
		paid        int64
		totalTokens int64
		usedTokens  int64
	}{
		{name: "negative paid", paid: -1, totalTokens: 100, usedTokens: 10},
		{name: "negative total", paid: 100, totalTokens: -1, usedTokens: 10},
		{name: "negative used", paid: 100, totalTokens: 100, usedTokens: -10},
		{name: "used exceeds total", paid: 100, totalTokens: 100, usedTokens: 101},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := MarketplaceTokensRealizedGross(tc.paid, tc.totalTokens, tc.usedTokens)
			require.ErrorIs(t, err, ErrMarketplaceSettlementInput)
		})
	}
}

// TestMarketplaceTimeRealizedGross covers the time-mode target
// G = floor(P × min(S, D) / D), including the cap at the package duration.
func TestMarketplaceTimeRealizedGross(t *testing.T) {
	for _, tc := range []struct {
		name     string
		paid     int64
		duration int64
		served   int64
		want     int64
	}{
		{name: "nothing served", paid: 600, duration: 600, served: 0, want: 0},
		{name: "fully served", paid: 600, duration: 600, served: 600, want: 600},
		{name: "one third", paid: 600, duration: 600, served: 200, want: 200},
		{name: "over-served is capped at the duration", paid: 600, duration: 600, served: 601, want: 600},
		{name: "floor truncates", paid: 100, duration: 3, served: 1, want: 33},
		{name: "zero duration", paid: 100, duration: 0, served: 10, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MarketplaceTimeRealizedGross(tc.paid, tc.duration, tc.served)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestMarketplaceTimeRealizedGrossRejectsCorruptInput mirrors the tokens-mode
// rejection rules.
func TestMarketplaceTimeRealizedGrossRejectsCorruptInput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		paid     int64
		duration int64
		served   int64
	}{
		{name: "negative paid", paid: -1, duration: 100, served: 10},
		{name: "negative duration", paid: 100, duration: -1, served: 10},
		{name: "negative served", paid: 100, duration: 100, served: -10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := MarketplaceTimeRealizedGross(tc.paid, tc.duration, tc.served)
			require.ErrorIs(t, err, ErrMarketplaceSettlementInput)
		})
	}
}

// TestPlanMarketplaceSettlementSplitsByFeeRate covers the seller/platform split:
// the cumulative fee target is floor(G × rate), the release is the remainder, and
// the two always sum to the booked gross increment.
func TestPlanMarketplaceSettlementSplitsByFeeRate(t *testing.T) {
	for _, tc := range []struct {
		name        string
		paid        int64
		total       int64
		consumed    int64
		alreadyReal int64
		feeRate     float64
		wantGross   int64
		wantFee     int64
	}{
		{name: "no fee", paid: 1000, total: 1000, consumed: 1000, feeRate: 0, wantGross: 1000, wantFee: 0},
		{name: "ten percent", paid: 1000, total: 1000, consumed: 1000, feeRate: 0.1, wantGross: 1000, wantFee: 100},
		{name: "all fee", paid: 1000, total: 1000, consumed: 1000, feeRate: 1, wantGross: 1000, wantFee: 1000},
		{name: "rate above one is clamped", paid: 1000, total: 1000, consumed: 1000, feeRate: 2, wantGross: 1000, wantFee: 1000},
		{name: "negative rate is clamped to zero", paid: 1000, total: 1000, consumed: 1000, feeRate: -1, wantGross: 1000, wantFee: 0},
		{name: "incremental booking", paid: 1000, total: 1000, consumed: 500, alreadyReal: 400, feeRate: 0.1, wantGross: 500, wantFee: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := PlanMarketplaceSettlement(
				constant.MarketplacePackageModeTokens, tc.paid, tc.total, tc.consumed, tc.alreadyReal, tc.feeRate)
			require.NoError(t, err)
			assert.Equal(t, tc.wantGross, plan.Gross)
			assert.Equal(t, tc.wantFee, plan.Fee)
			assert.Equal(t, tc.wantGross-tc.alreadyReal-tc.wantFee, plan.Release)
			assert.GreaterOrEqual(t, plan.Release, int64(0))
			assert.Equal(t, plan.Gross-plan.Release-plan.Fee, tc.alreadyReal,
				"release+fee must account for exactly the booked increment")
		})
	}
}

// TestPlanMarketplaceSettlementIsIdempotentAndMonotonic covers the replay rule:
// re-running a settlement at the same progress books nothing, and a stale
// alreadyRealized that is ahead of the target never produces a negative booking
// (a reversal must go through the refund path instead).
func TestPlanMarketplaceSettlementIsIdempotentAndMonotonic(t *testing.T) {
	plan, err := PlanMarketplaceSettlement(
		constant.MarketplacePackageModeTokens, 1000, 1000, 500, 500, 0.1)
	require.NoError(t, err)
	assert.Zero(t, plan.Release+plan.Fee, "replaying the same progress must book nothing")
	assert.Equal(t, int64(500), plan.Gross)

	ahead, err := PlanMarketplaceSettlement(
		constant.MarketplacePackageModeTokens, 1000, 1000, 400, 500, 0.1)
	require.NoError(t, err)
	assert.Zero(t, ahead.Release, "an already-booked target must not be reversed here")
	assert.Zero(t, ahead.Fee)
	assert.Equal(t, int64(400), ahead.Gross)
	assert.Equal(t, int64(600), ahead.Refundable,
		"the refundable ceiling follows the actual progress, not the booked amount")
}

// TestPlanMarketplaceSettlementRefundableCeiling covers the refund bound: the
// unconfirmed remainder P − G is the most a buyer can be refunded, and a
// fully served order leaves nothing.
func TestPlanMarketplaceSettlementRefundableCeiling(t *testing.T) {
	for _, tc := range []struct {
		name       string
		paid       int64
		total      int64
		consumed   int64
		refundable int64
	}{
		{name: "untouched", paid: 900, total: 900, consumed: 0, refundable: 900},
		{name: "partial", paid: 900, total: 900, consumed: 300, refundable: 600},
		{name: "complete", paid: 900, total: 900, consumed: 900, refundable: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := PlanMarketplaceSettlement(
				constant.MarketplacePackageModeTokens, tc.paid, tc.total, tc.consumed, 0, 0)
			require.NoError(t, err)
			assert.Equal(t, tc.refundable, plan.Refundable)
			assert.EqualValues(t, tc.paid, plan.Gross+plan.Refundable,
				"confirmed plus refundable must reconstruct the price paid")
		})
	}
}

// TestPlanMarketplaceSettlementRejectsQuotaAndUnknownModes covers the contract
// boundary: the cumulative-target path must not be used for the legacy quota
// mode, and an unknown mode must fail rather than silently settle.
func TestPlanMarketplaceSettlementRejectsQuotaAndUnknownModes(t *testing.T) {
	_, err := PlanMarketplaceSettlement(constant.MarketplacePackageModeQuota, 100, 100, 10, 0, 0)
	require.ErrorIs(t, err, ErrMarketplaceSettlementInput)

	_, err = PlanMarketplaceSettlement("", 100, 100, 10, 0, 0)
	require.ErrorIs(t, err, ErrMarketplaceSettlementInput)

	_, err = PlanMarketplaceSettlement("bogus", 100, 100, 10, 0, 0)
	require.ErrorIs(t, err, ErrMarketplaceSettlementInput)
}

// TestMarketplaceTokenOrderBalanced covers the tokens-mode conservation
// invariant used as a defensive assertion after every counter update.
func TestMarketplaceTokenOrderBalanced(t *testing.T) {
	base := func() *MarketplaceOrder {
		return &MarketplaceOrder{
			Mode:        constant.MarketplacePackageModeTokens,
			TotalTokens: 1000, RemainingTokens: 400, UsedTokens: 500, ReservedTokens: 100,
		}
	}
	assert.True(t, MarketplaceTokenOrderBalanced(base()), "400+100+500 must equal 1000")

	broken := base()
	broken.RemainingTokens = 401
	assert.False(t, MarketplaceTokenOrderBalanced(broken),
		"a lost token must be detected rather than served")

	negative := base()
	negative.ReservedTokens = -1
	assert.False(t, MarketplaceTokenOrderBalanced(negative))

	// A quota order has no token counters to conserve.
	assert.True(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{Mode: constant.MarketplacePackageModeQuota}))
	// A legacy order without a mode is a quota order.
	assert.True(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{TotalQuota: 100, RemainQuota: 100}))
	// Nil is never balanced.
	assert.False(t, MarketplaceTokenOrderBalanced(nil))
}

// TestMarketplaceWalletQuotaFromInt64RejectsNegative covers the last check before
// a settlement amount reaches a balance: a negative quota would credit a wallet.
func TestMarketplaceWalletQuotaFromInt64RejectsNegative(t *testing.T) {
	_, err := MarketplaceWalletQuotaFromInt64(-1)
	require.ErrorIs(t, err, ErrMarketplaceSettlementInput)

	got, err := MarketplaceWalletQuotaFromInt64(0)
	require.NoError(t, err)
	assert.Zero(t, got)

	got, err = MarketplaceWalletQuotaFromInt64(1234)
	require.NoError(t, err)
	assert.Equal(t, 1234, got)
}
