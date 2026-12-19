package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPlanMarketplaceTimeAccrualPauseAndResume is the core of the time-mode
// accounting: a listing that is paused must stop accruing billable seconds at the
// pause instant, and resume from the resume instant, so the buyer is never
// charged for time the seller could not serve.
func TestPlanMarketplaceTimeAccrualPauseAndResume(t *testing.T) {
	const duration = 3600

	// First observation only establishes the time base: nothing has been observed
	// as served yet, so nothing is billable.
	first, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 1000, ListingActive: true, DurationSeconds: duration,
	})
	require.NoError(t, err)
	assert.Zero(t, first.DeltaSeconds)
	assert.Equal(t, int64(1000), first.LastAccrualAt)

	// 100 seconds of active service accrue normally.
	served, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 1100, LastAccrualAt: 1000, ServedSeconds: 0,
		ListingActive: true, DurationSeconds: duration,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(100), served.DeltaSeconds)
	assert.Equal(t, int64(100), served.ServedSeconds)

	// The listing is paused: the clock advances but no time is billed.
	paused, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 2000, LastAccrualAt: 1100, ServedSeconds: 100,
		ListingActive: false, DurationSeconds: duration,
	})
	require.NoError(t, err)
	assert.Zero(t, paused.DeltaSeconds, "a paused listing must not accrue billable seconds")
	assert.Equal(t, int64(100), paused.ServedSeconds)
	assert.Equal(t, int64(2000), paused.LastAccrualAt,
		"the observation point must still advance so the pause interval is not billed later")

	// Resumed: billing continues from the resume instant only, so the 900 seconds
	// of the pause are not charged.
	resumed, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 2100, LastAccrualAt: 2000, ServedSeconds: 100,
		ListingActive: true, DurationSeconds: duration,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(100), resumed.DeltaSeconds,
		"only the 100 seconds since the resume may be billed")
	assert.Equal(t, int64(200), resumed.ServedSeconds)
}

// TestPlanMarketplaceTimeAccrualNeverExceedsDuration covers the cap: the package
// duration is the most that can ever be billed, so the seller cannot confirm more
// than the price they sold.
func TestPlanMarketplaceTimeAccrualNeverExceedsDuration(t *testing.T) {
	const duration = 100
	result, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 100000, LastAccrualAt: 1, ServedSeconds: 0,
		ListingActive: true, DurationSeconds: duration,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(duration), result.DeltaSeconds, "the delta is capped at the duration")
	assert.Equal(t, int64(duration), result.ServedSeconds)

	// Once exhausted, further accrual adds nothing.
	exhausted, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 200000, LastAccrualAt: 100000, ServedSeconds: duration,
		ListingActive: true, DurationSeconds: duration,
	})
	require.NoError(t, err)
	assert.Zero(t, exhausted.DeltaSeconds)
	assert.Equal(t, int64(duration), exhausted.ServedSeconds)
}

func TestPlanMarketplaceTimeAccrualDoesNotContinueWhileAlreadyPaused(t *testing.T) {
	first, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 200, ListingActive: false, CreatedTime: 100, StoppedAt: 150,
		DurationSeconds: 1000, ExpiredTime: 1100,
	})
	require.NoError(t, err)
	require.EqualValues(t, 50, first.ServedSeconds)

	second, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 250, ListingActive: false, CreatedTime: 100, StoppedAt: 150,
		LastAccrualAt: first.LastAccrualAt, ServedSeconds: first.ServedSeconds,
		DurationSeconds: 1000, ExpiredTime: 1100,
	})
	require.NoError(t, err)
	assert.Zero(t, second.DeltaSeconds, "a continuously paused order must accrue no additional service")
	assert.EqualValues(t, 50, second.ServedSeconds)
}

// TestPlanMarketplaceTimeAccrualStopsAtExpiry covers the order's own deadline:
// accrual is truncated at ExpiredTime and reported as expired, which is what
// drives the final pro-rata refund of unserved time.
func TestPlanMarketplaceTimeAccrualStopsAtExpiry(t *testing.T) {
	const (
		duration = 10000
		expired  = 1500
	)
	result, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 2000, LastAccrualAt: 1000, ServedSeconds: 0,
		ListingActive: true, DurationSeconds: duration, ExpiredTime: expired,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(500), result.DeltaSeconds,
		"accrual stops at the order deadline, not at the observation point")
	assert.True(t, result.Expired)

	// Past the deadline nothing more accrues.
	after, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 3000, LastAccrualAt: 2000, ServedSeconds: 500,
		ListingActive: true, DurationSeconds: duration, ExpiredTime: expired,
	})
	require.NoError(t, err)
	assert.Zero(t, after.DeltaSeconds)
	assert.True(t, after.Expired)
}

// TestPlanMarketplaceTimeAccrualIsMonotonic covers the replay rule: an out-of-order
// or repeated task must not double-book an interval, and the observation point must
// never move backwards.
func TestPlanMarketplaceTimeAccrualIsMonotonic(t *testing.T) {
	// Replaying the exact same observation books nothing extra.
	replay, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 1500, LastAccrualAt: 1500, ServedSeconds: 500,
		ListingActive: true, DurationSeconds: 10000,
	})
	require.NoError(t, err)
	assert.Zero(t, replay.DeltaSeconds)
	assert.Equal(t, int64(1500), replay.LastAccrualAt)

	// A stale observation arriving late must not rewind the base, otherwise the
	// already-billed interval would be billed a second time.
	stale, err := PlanMarketplaceTimeAccrual(MarketplaceTimeAccrual{
		At: 1200, LastAccrualAt: 1500, ServedSeconds: 500,
		ListingActive: true, DurationSeconds: 10000,
	})
	require.NoError(t, err)
	assert.Zero(t, stale.DeltaSeconds)
	assert.Equal(t, int64(1500), stale.LastAccrualAt, "the base must never move backwards")
}

// TestPlanMarketplaceTimeAccrualRejectsCorruptInput covers the reject-and-alert
// rule for a damaged snapshot instead of silently repairing it.
func TestPlanMarketplaceTimeAccrualRejectsCorruptInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   MarketplaceTimeAccrual
	}{
		{name: "negative served", in: MarketplaceTimeAccrual{At: 100, ServedSeconds: -1, DurationSeconds: 10}},
		{name: "negative last accrual", in: MarketplaceTimeAccrual{At: 100, LastAccrualAt: -1, DurationSeconds: 10}},
		{name: "negative duration", in: MarketplaceTimeAccrual{At: 100, DurationSeconds: -1}},
		{name: "negative expiry", in: MarketplaceTimeAccrual{At: 100, DurationSeconds: 10, ExpiredTime: -5}},
		{name: "invalid observation time", in: MarketplaceTimeAccrual{At: 0, DurationSeconds: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PlanMarketplaceTimeAccrual(tc.in)
			require.ErrorIs(t, err, ErrMarketplaceSettlementInput)
		})
	}
}

// TestMarketplaceTimeOrderRemainingSeconds covers the display/expiry helper: the
// remaining time is bounded by both the package duration and the order deadline.
func TestMarketplaceTimeOrderRemainingSeconds(t *testing.T) {
	order := &MarketplaceOrder{
		Mode:            "time",
		ServedSeconds:   100,
		PackageSnapshot: `{"id":"p1","mode":"time","duration_seconds":1000,"price":90}`,
		ExpiredTime:     5000,
	}
	// Package-bound: 1000 - 100 = 900 remaining while the deadline is far away.
	assert.Equal(t, int64(900), MarketplaceTimeOrderRemainingSeconds(order, 1000))

	// Deadline-bound: with the deadline near, the wall clock is the smaller value.
	assert.Equal(t, int64(50), MarketplaceTimeOrderRemainingSeconds(order, 4950))

	// Past the deadline there is nothing left.
	assert.Zero(t, MarketplaceTimeOrderRemainingSeconds(order, 6000))

	// Fully served.
	order.ServedSeconds = 1000
	assert.Zero(t, MarketplaceTimeOrderRemainingSeconds(order, 1000))

	// A quota order has no seconds.
	assert.Zero(t, MarketplaceTimeOrderRemainingSeconds(&MarketplaceOrder{Mode: "quota"}, 1000))
	assert.Zero(t, MarketplaceTimeOrderRemainingSeconds(nil, 1000))
}
