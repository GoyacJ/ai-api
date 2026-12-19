package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedSettlementOrder(t *testing.T, id int, mode string, total int64, price int64, snapshot string) *model.MarketplaceOrder {
	t.Helper()
	order := &model.MarketplaceOrder{
		Id: id, ListingId: 1, BuyerId: 2, SellerId: 3, TokenId: id + 700000,
		Mode: mode, PackageSnapshot: snapshot,
		TotalTokens: total, RemainingTokens: total,
		PaidQuota: price, FeeRate: 0, SellerPending: price,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(order).Error)
	return order
}

// TestSettleMarketplaceOrderUsageTokensMode books revenue from the order's own
// cumulative token counter, so the caller cannot pass a wrong unit.
func TestSettleMarketplaceOrderUsageTokensMode(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}))
	order := seedSettlementOrder(t, 930001, constant.MarketplacePackageModeTokens, 1000, 1000,
		`{"id":"p1","mode":"tokens","total_tokens":1000,"price":1000}`)

	// Consume 250 tokens through the real counter path, then settle.
	_, err := model.ReleaseMarketplaceOrderTokens(order.Id, 0, 250)
	require.NoError(t, err)
	require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
	after := reloadOrder(t, order.Id)
	assert.EqualValues(t, 250, after.RealizedGross)
	assert.EqualValues(t, 750, after.SellerPending)

	// Another 250 tokens: cumulative target 500, so 250 more is booked.
	_, err = model.ReleaseMarketplaceOrderTokens(order.Id, 0, 250)
	require.NoError(t, err)
	require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
	after = reloadOrder(t, order.Id)
	assert.EqualValues(t, 500, after.RealizedGross, "the cumulative target must reach 500")
	assert.EqualValues(t, 500, after.SellerPending)

	// Replaying the settlement with no new usage books nothing.
	require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
	after = reloadOrder(t, order.Id)
	assert.EqualValues(t, 500, after.RealizedGross, "a replay must not double-book")
}

// TestSettleMarketplaceOrderUsageTimeMode books revenue from served seconds.
func TestSettleMarketplaceOrderUsageTimeMode(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}))
	order := seedSettlementOrder(t, 930003, constant.MarketplacePackageModeTime, 0, 600,
		`{"id":"p1","mode":"time","duration_seconds":600,"price":600}`)
	at := int64(1_700_000_000)

	for _, step := range []struct {
		advance int64
		want    int64
	}{
		{advance: 200, want: 200},
		{advance: 200, want: 400},
		{advance: 200, want: 600},
	} {
		// Each accrual must advance the observation point, mirroring how the relay
		// planner feeds a monotonically increasing timestamp.
		at += 200
		require.NoError(t, model.AccrueMarketplaceServedSeconds(order.Id, int64(step.advance), at))
		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
		after := reloadOrder(t, order.Id)
		assert.EqualValues(t, step.want, after.RealizedGross)
		assert.EqualValues(t, 600-step.want, after.SellerPending,
			"confirmed plus pending must reconstruct the price paid")
	}

	// Fully served: nothing is left pending, so nothing more can be booked.
	assert.Zero(t, reloadOrder(t, order.Id).SellerPending)
}

// TestSettleMarketplaceOrderUsageRejectsCorruptInput refuses to guess.
func TestSettleMarketplaceOrderUsageRejectsCorruptInput(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}))
	order := seedSettlementOrder(t, 930002, constant.MarketplacePackageModeTokens, 100, 100,
		`{"id":"p1","mode":"tokens","total_tokens":100,"price":100}`)
	// Force an impossible ledger state: more used than the package total.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("used_tokens", 101).Error)

	err := SettleMarketplaceOrderUsage(order.Id, 0)
	require.Error(t, err, "a corrupted ledger must fail rather than be clamped")
	assert.Zero(t, reloadOrder(t, order.Id).RealizedGross, "a rejected settlement must book nothing")
}

func TestStaleReservationRecoveryPreservesFreshUsageReservation(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 987601, 1000)
	now := common.GetTimestamp()
	outcome, err := model.ReserveMarketplaceOrderTokensForUsageUntil(order.Id, "recovery-old", 200, now+600)
	require.NoError(t, err)
	require.Equal(t, model.MarketplaceTokenReserveCreated, outcome)
	require.NoError(t, model.DB.Model(&model.MarketplaceTokenReservation{}).
		Where("usage_id = ?", "recovery-old").Update("expires_at", now-1).Error)
	outcome, err = model.ReserveMarketplaceOrderTokensForUsage(order.Id, "recovery-live", 300)
	require.NoError(t, err)
	require.Equal(t, model.MarketplaceTokenReserveCreated, outcome)

	reclaimed, _ := releaseStaleMarketplaceReservations(context.Background(), now)
	assert.EqualValues(t, 200, reclaimed, "only the crashed usage may be reclaimed")
	after := reloadOrder(t, order.Id)
	assert.EqualValues(t, 300, after.ReservedTokens, "fresh in-flight usage must retain its funding")
	_, err = model.SettleMarketplaceOrderTokensForUsage("recovery-live", 100)
	assert.NoError(t, err, "fresh in-flight usage must remain settleable after crash recovery")
}

// seedTimeOrder creates an active time-mode order for the accrual task.
func seedTimeOrder(t *testing.T, id int, listingId int, duration int64, price int64, listingStatus string) {
	t.Helper()
	listing := &model.MarketplaceListing{
		Id: listingId, SellerId: 3, ChannelId: 800 + listingId, Title: "t",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[]`, Status: listingStatus,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	order := &model.MarketplaceOrder{
		Id: id, ListingId: listingId, BuyerId: 2, SellerId: 3, TokenId: id + 800000,
		Mode:            constant.MarketplacePackageModeTime,
		PackageSnapshot: `{"id":"p1","mode":"time","duration_seconds":` + itoa(duration) + `,"price":` + itoa(price) + `}`,
		PaidQuota:       price, FeeRate: 0, SellerPending: price,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(order).Error)
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	negative := v < 0
	if negative {
		v = -v
	}
	var buf []byte
	for v > 0 {
		buf = append([]byte{byte('0' + v%10)}, buf...)
		v /= 10
	}
	if negative {
		return "-" + string(buf)
	}
	return string(buf)
}

// TestAccrueDueMarketplaceTimeOrdersBooksRevenueByServedTime covers the
// production wiring of time-mode revenue: the periodic task advances served
// seconds and confirms the matching share of the price.
func TestAccrueDueMarketplaceTimeOrdersBooksRevenueByServedTime(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))
	seedTimeOrder(t, 940001, 940101, 1000, 1000, constant.MarketplaceListingStatusActive)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", 940001).
		Update("created_time", int64(1_700_000_000)).Error)

	// First pass only establishes the observation base: no time has been observed
	// as served yet, so nothing is billed.
	assert.Zero(t, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_000_000, 10))
	after := reloadOrder(t, 940001)
	assert.Zero(t, after.ServedSeconds)
	assert.Equal(t, int64(1_700_000_000), after.LastAccrualAt)
	assert.Zero(t, after.RealizedGross)

	// 250 of 1000 seconds served: a quarter of the price is confirmed.
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_000_250, 10))
	after = reloadOrder(t, 940001)
	assert.EqualValues(t, 250, after.ServedSeconds)
	assert.EqualValues(t, 250, after.RealizedGross)

	// Another 250 seconds: the cumulative target reaches 500.
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_000_500, 10))
	after = reloadOrder(t, 940001)
	assert.EqualValues(t, 500, after.ServedSeconds)
	assert.EqualValues(t, 500, after.RealizedGross)
	assert.EqualValues(t, 500, after.SellerPending, "confirmed plus pending must reconstruct the price")

	// Replaying the same observation books nothing.
	assert.Zero(t, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_000_500, 10))
	after = reloadOrder(t, 940001)
	assert.EqualValues(t, 500, after.RealizedGross, "a replay must not double-book")
}

// TestAccrueDueMarketplaceTimeOrdersSkipsPausedListings covers the pause rule:
// while the listing cannot serve, the clock advances but no time is billed, so
// the buyer is not charged for an interval the seller could not serve.
func TestAccrueDueMarketplaceTimeOrdersSkipsPausedListings(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))
	seedTimeOrder(t, 940002, 940102, 1000, 1000, constant.MarketplaceListingStatusActive)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", 940002).
		Update("created_time", int64(1_700_100_000)).Error)

	// Establish the base while active.
	assert.Zero(t, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_100_000, 10))
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_100_100, 10))
	after := reloadOrder(t, 940002)
	assert.EqualValues(t, 100, after.ServedSeconds)

	// The listing is paused: 500 seconds pass with no revenue and no served time.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).
		Where("id = ?", 940102).Update("status", constant.MarketplaceListingStatusPaused).Error)
	assert.Zero(t, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_100_600, 10))
	after = reloadOrder(t, 940002)
	assert.EqualValues(t, 100, after.ServedSeconds, "a paused listing must not accrue served time")
	assert.EqualValues(t, 100, after.RealizedGross)
	assert.Equal(t, int64(1_700_100_600), after.LastAccrualAt,
		"the observation base must advance so the paused interval is never billed later")

	// Resumed: only the time after the resume is billed.
	require.NoError(t, model.DB.Model(&model.MarketplaceListing{}).
		Where("id = ?", 940102).Update("status", constant.MarketplaceListingStatusActive).Error)
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_100_700, 10))
	after = reloadOrder(t, 940002)
	assert.EqualValues(t, 200, after.ServedSeconds, "only the 100 seconds since resume are billable")
	assert.EqualValues(t, 200, after.RealizedGross)
}

// TestAccrueDueMarketplaceTimeOrdersLeavesOtherModesAlone covers the mode scope:
// quota and tokens orders must not be touched by the time accrual task.
func TestAccrueDueMarketplaceTimeOrdersLeavesOtherModesAlone(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))
	seedSettlementOrder(t, 940003, constant.MarketplacePackageModeTokens, 1000, 1000,
		`{"id":"p1","mode":"tokens","total_tokens":1000,"price":1000}`)

	assert.Zero(t, accrueDueMarketplaceTimeOrders(context.Background(), 1_700_200_000, 10))
	after := reloadOrder(t, 940003)
	assert.Zero(t, after.ServedSeconds)
	assert.Zero(t, after.LastAccrualAt)
	assert.Zero(t, after.RealizedGross)
}

// TestSettleMarketplaceOrderUsageDispatchesByMode covers the mode dispatch that
// the task settlement path now relies on: each package mode must settle through
// its own quantity, and a mode-specific call must never silently no-op.
// TestTimeOrderServingIsBoundedByValidityNotUsage covers the defining rule of a time
// package: the buyer confirmed that within the validity period there is no total-token
// limit, so usage is recorded for display and auditing only and must never become a
// stop condition. An order that has served far longer than the duration it purchased
// must keep serving until its deadline; a heavy consumer is not an error case.
func TestTimeOrderServingIsBoundedByValidityNotUsage(t *testing.T) {
	setupTokensFundingTest(t)
	now := common.GetTimestamp()

	// Served time far beyond the purchased duration, deadline still in the future.
	heavy := &model.MarketplaceOrder{
		Id: 960001, ListingId: 1, BuyerId: 2, SellerId: 3, TokenId: 960101,
		Mode:            constant.MarketplacePackageModeTime,
		PackageSnapshot: `{"id":"d1","mode":"time","duration_seconds":3600,"price":1000}`,
		ServedSeconds:   999_999,
		ExpiredTime:     now + 600,
		Status:          constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, model.DB.Create(heavy).Error)
	assert.True(t, MarketplaceOrderUsable(&MarketplaceOrderState{
		Status: heavy.Status, Mode: heavy.Mode, ExpiredTime: heavy.ExpiredTime,
	}, now), "a time order must keep serving no matter how much it has served")

	// The deadline is the stop condition.
	assert.False(t, MarketplaceOrderUsable(&MarketplaceOrderState{
		Status: constant.MarketplaceOrderStatusActive, ExpiredTime: now - 1,
	}, now), "a time order must stop once its validity period ends")

	// A non-active order stops regardless of its remaining validity.
	assert.False(t, MarketplaceOrderUsable(&MarketplaceOrderState{
		Status: constant.MarketplaceOrderStatusExhausted, ExpiredTime: now + 600,
	}, now), "a closed order must not serve")

	// A token order has no deadline, so zero means "never expires", not "expired".
	assert.True(t, MarketplaceOrderUsable(&MarketplaceOrderState{
		Status: constant.MarketplaceOrderStatusActive, ExpiredTime: 0,
	}, now), "zero expiry means no deadline, not an expired order")
}

func TestSettleMarketplaceOrderUsageDispatchesByMode(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))

	t.Run("quota mode settles by amount delta", func(t *testing.T) {
		order := seedSettlementOrder(t, 950001, constant.MarketplacePackageModeQuota, 0, 1000,
			`{"id":"q1","mode":"quota","quota":1000,"duration_seconds":3600,"price":1000}`)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{"total_quota": 1000, "remain_quota": 1000}).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 400))
		after := reloadOrder(t, order.Id)
		assert.Greater(t, after.SellerPending, int64(0))
		assert.Less(t, after.SellerPending, int64(1000),
			"a quota order must release revenue for the consumed amount")
	})

	t.Run("tokens mode settles by token progress", func(t *testing.T) {
		order := seedSettlementOrder(t, 950002, constant.MarketplacePackageModeTokens, 1000, 1000,
			`{"id":"t1","mode":"tokens","total_tokens":1000,"price":1000}`)
		// A quota delta must be ignored for a token order: its progress is the
		// token counter, not the amount.
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{"used_tokens": 250, "remaining_tokens": 750}).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 999999))
		after := reloadOrder(t, order.Id)
		assert.EqualValues(t, 250, after.RealizedGross,
			"the token progress decides the revenue, not the amount argument")
		assert.EqualValues(t, 750, after.SellerPending)
	})

	t.Run("time mode settles by served seconds", func(t *testing.T) {
		order := seedSettlementOrder(t, 950003, constant.MarketplacePackageModeTime, 0, 1000,
			`{"id":"d1","mode":"time","duration_seconds":1000,"price":1000}`)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Update("served_seconds", 500).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 999999))
		after := reloadOrder(t, order.Id)
		assert.EqualValues(t, 500, after.RealizedGross,
			"half the validity period served confirms half the price")
	})

	t.Run("a closed order is not settled again", func(t *testing.T) {
		order := seedSettlementOrder(t, 950004, constant.MarketplacePackageModeTokens, 1000, 1000,
			`{"id":"t2","mode":"tokens","total_tokens":1000,"price":1000}`)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{"status": constant.MarketplaceOrderStatusRefunded, "used_tokens": 500}).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
		after := reloadOrder(t, order.Id)
		assert.Zero(t, after.RealizedGross, "a terminal order must not accrue more revenue")
	})
}

// TestSettleMarketplaceOrderUsageClosesExhaustedOrders covers the terminal
// transition the end-to-end suite caught: consuming an order's last unit must close
// it and disable its dedicated key. Without this the order stays active, so the
// buyer keeps a working key backed by an empty balance.
func TestSettleMarketplaceOrderUsageClosesExhaustedOrders(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.Token{}))

	t.Run("a quota order closes when its balance is spent", func(t *testing.T) {
		order := seedSettlementOrder(t, 960001, constant.MarketplacePackageModeQuota, 0, 1000,
			`{"id":"q1","mode":"quota","quota":1000,"duration_seconds":3600,"price":1000}`)
		token := &model.Token{
			UserId: 2, Key: "exhaustquota", Status: common.TokenStatusEnabled,
			Name: "t", ExpiredTime: -1, UnlimitedQuota: true,
			MarketplaceOrderId: order.Id,
		}
		require.NoError(t, model.DB.Create(token).Error)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{
				"total_quota": 1000, "remain_quota": 0, "token_id": token.Id,
			}).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 1000))
		after := reloadOrder(t, order.Id)
		assert.Equal(t, constant.MarketplaceOrderStatusExhausted, after.Status,
			"a quota order with no balance left must be closed")
		var reloadedToken model.Token
		require.NoError(t, model.DB.First(&reloadedToken, token.Id).Error)
		assert.Equal(t, common.TokenStatusDisabled, reloadedToken.Status,
			"the dedicated key must stop working once the order is exhausted")
		assert.Zero(t, after.SellerPending, "closing settles the remaining pending")
	})

	t.Run("a token order closes when its tokens are spent", func(t *testing.T) {
		order := seedSettlementOrder(t, 960002, constant.MarketplacePackageModeTokens, 1000, 1000,
			`{"id":"t1","mode":"tokens","total_tokens":1000,"price":1000}`)
		token := &model.Token{
			UserId: 2, Key: "exhausttokens", Status: common.TokenStatusEnabled,
			Name: "t", ExpiredTime: -1, UnlimitedQuota: true,
			MarketplaceOrderId: order.Id,
		}
		require.NoError(t, model.DB.Create(token).Error)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{
				"used_tokens": 1000, "remaining_tokens": 0, "token_id": token.Id,
			}).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
		after := reloadOrder(t, order.Id)
		assert.Equal(t, constant.MarketplaceOrderStatusExhausted, after.Status)
		assert.EqualValues(t, 1000, after.RealizedGross, "a fully used order confirms the whole price")
		var reloadedToken model.Token
		require.NoError(t, model.DB.First(&reloadedToken, token.Id).Error)
		assert.Equal(t, common.TokenStatusDisabled, reloadedToken.Status)
	})

	t.Run("a partially used token order stays open", func(t *testing.T) {
		order := seedSettlementOrder(t, 960003, constant.MarketplacePackageModeTokens, 1000, 1000,
			`{"id":"t2","mode":"tokens","total_tokens":1000,"price":1000}`)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Updates(map[string]any{"used_tokens": 400, "remaining_tokens": 600}).Error)

		require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 0))
		after := reloadOrder(t, order.Id)
		assert.Equal(t, constant.MarketplaceOrderStatusActive, after.Status,
			"an order with balance left must keep serving")
		assert.EqualValues(t, 400, after.RealizedGross)
	})
}

// TestReleaseStaleMarketplaceReservations covers the hung-reservation hazard the
// deployment gate asks an operator to watch for: a process that exits between
// reserving tokens and settling them leaves the amount stuck in reserved_tokens.
// The order's conservation identity still holds, so nothing detects it, and the
// buyer can never spend that part of the balance again.
func TestReleaseStaleMarketplaceReservations(t *testing.T) {
	setupTokensFundingTest(t)
	now := common.GetTimestamp()

	seed := func(id int, reserved int64, reservedAt int64, status string) *model.MarketplaceOrder {
		order := &model.MarketplaceOrder{
			Id: id, ListingId: 1, BuyerId: 2, SellerId: 3, TokenId: id + 900000,
			Mode:            constant.MarketplacePackageModeTokens,
			PackageSnapshot: `{"id":"t1","mode":"tokens","total_tokens":1000,"price":1000}`,
			TotalTokens:     1000, RemainingTokens: 1000 - reserved, ReservedTokens: reserved,
			ReservedAt: reservedAt, Status: status,
		}
		require.NoError(t, model.DB.Create(order).Error)
		return order
	}

	// A request that expired before reaching upstream is safe to return.
	hung := seed(980001, 0, now-7200, constant.MarketplaceOrderStatusActive)
	_, err := model.ReserveMarketplaceOrderTokensForUsageUntil(hung.Id, "recovery-proven-unused", 300, now+600)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.MarketplaceTokenReservation{}).
		Where("usage_id = ?", "recovery-proven-unused").Update("expires_at", now-1).Error)

	// An expired request with a persisted upstream-start marker has unknown usage.
	started := seed(980005, 0, now-7200, constant.MarketplaceOrderStatusActive)
	_, err = model.ReserveMarketplaceOrderTokensForUsageUntil(started.Id, "recovery-upstream-started", 150, now+600)
	require.NoError(t, err)
	require.NoError(t, model.MarkMarketplaceTokenReservationUpstreamStarted("recovery-upstream-started", now-7200))
	require.NoError(t, model.DB.Model(&model.MarketplaceTokenReservation{}).
		Where("usage_id = ?", "recovery-upstream-started").Update("expires_at", now-1).Error)

	// In flight: reserved moments ago and must be left alone.
	inflight := seed(980002, 0, now-5, constant.MarketplaceOrderStatusActive)
	_, err = model.ReserveMarketplaceOrderTokensForUsageUntil(inflight.Id, "recovery-live", 250, now+600)
	require.NoError(t, err)
	// Pre-upgrade: reserved but with no start time, so it cannot be judged safely.
	unknown := seed(980003, 100, 0, constant.MarketplaceOrderStatusActive)
	// Closed orders are not candidates.
	seed(980004, 200, now-7200, constant.MarketplaceOrderStatusExhausted)

	reclaimed, orders, err := model.ReleaseStaleMarketplaceOrderTokens(now, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 300, reclaimed, "only the hung reservation is reclaimable")
	assert.Equal(t, 1, orders)

	after, err := model.GetMarketplaceOrderById(hung.Id)
	require.NoError(t, err)
	assert.Zero(t, after.ReservedTokens, "the hung reservation must be returned")
	assert.EqualValues(t, 1000, after.RemainingTokens, "the tokens go back to the buyer")
	assert.Zero(t, after.ReservedAt, "a cleared reservation has no start time")
	assert.True(t, model.MarketplaceTokenOrderBalanced(after),
		"reclaiming must preserve total = remaining + reserved + used")

	// An in-flight request must keep its reservation, or two requests would spend
	// the same balance.
	live, err := model.GetMarketplaceOrderById(inflight.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 250, live.ReservedTokens, "a live reservation must not be reclaimed")
	assert.EqualValues(t, 750, live.RemainingTokens)

	// An un-timestamped legacy reservation is left for a human.
	legacy, err := model.GetMarketplaceOrderById(unknown.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 100, legacy.ReservedTokens,
		"a reservation with no start time cannot be judged and must not be reclaimed")
	var unknownReceipt model.MarketplaceTokenReservation
	require.NoError(t, model.DB.Where("usage_id = ?", "recovery-upstream-started").First(&unknownReceipt).Error)
	assert.Equal(t, model.MarketplaceTokenReservationUnknown, unknownReceipt.Status,
		"a request that reached upstream must be quarantined until usage is known")
	startedAfter, err := model.GetMarketplaceOrderById(started.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 150, startedAfter.ReservedTokens)

	// Reclaiming again is a no-op: the work is idempotent.
	second, secondOrders, err := model.ReleaseStaleMarketplaceOrderTokens(now, 10)
	require.NoError(t, err)
	assert.Zero(t, second)
	assert.Zero(t, secondOrders)
}

// TestReservationRecordsAndClearsItsStartTime covers the bookkeeping the reaper
// depends on: a reservation must be timestamped, and settling it must clear the
// timestamp so a completed request is never mistaken for a hung one.
func TestReservationRecordsAndClearsItsStartTime(t *testing.T) {
	setupTokensFundingTest(t)
	order := seedTokensOrder(t, 980010, 1000)

	reserved, err := model.TryReserveMarketplaceOrderTokens(order.Id, 200)
	require.NoError(t, err)
	require.True(t, reserved)
	after, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	assert.NotZero(t, after.ReservedAt, "a reservation must record when it started")

	_, err = model.ReleaseMarketplaceOrderTokens(order.Id, 200, 120)
	require.NoError(t, err)
	settled, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	assert.Zero(t, settled.ReservedAt, "settling must clear the reservation start time")

	// A second reservation starts its own clock rather than inheriting the old one.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
		Update("reserved_at", common.GetTimestamp()-9999).Error)
	reserved, err = model.TryReserveMarketplaceOrderTokens(order.Id, 100)
	require.NoError(t, err)
	require.True(t, reserved)
	again, err := model.GetMarketplaceOrderById(order.Id)
	require.NoError(t, err)
	assert.Greater(t, again.ReservedAt, common.GetTimestamp()-9999,
		"a fresh reservation must not inherit a stale start time")
}

// TestCrashedReservationIsReclaimedByMaintenance simulates the exact failure the
// deployment gate asks operators to watch: a process reserves tokens for an
// in-flight request and dies before settling. The maintenance pass must return the
// tokens to the buyer, and must leave a genuinely in-flight reservation alone.
func TestCrashedReservationIsReclaimedByMaintenance(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceListing{}, &model.SystemInstance{}))

	// A crashed request: reserved 200 tokens, never settled.
	crashed := seedTokensOrder(t, 985001, 1000)

	// Give the request an expired per-usage deadline and prove it never reached
	// upstream. The aggregate order timestamp cannot establish that fact.
	_, err := model.ReserveMarketplaceOrderTokensForUsageUntil(crashed.Id, "crashed-before-upstream", 200, common.GetTimestamp()+600)
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(&model.MarketplaceTokenReservation{}).
		Where("usage_id = ?", "crashed-before-upstream").Update("expires_at", common.GetTimestamp()-1).Error)

	// A live request on another order must be untouched.
	live := seedTokensOrder(t, 985002, 1000)
	_, err = model.ReserveMarketplaceOrderTokensForUsageUntil(live.Id, "live-during-recovery", 300, common.GetTimestamp()+600)
	require.NoError(t, err)

	reclaimed, orders := releaseStaleMarketplaceReservations(context.Background(), common.GetTimestamp())
	assert.EqualValues(t, 200, reclaimed, "only the crashed reservation is reclaimed")
	assert.Equal(t, 1, orders)

	afterCrash, err := model.GetMarketplaceOrderById(crashed.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1000, afterCrash.RemainingTokens,
		"the buyer gets the stuck tokens back")
	assert.Zero(t, afterCrash.ReservedTokens)
	assert.True(t, model.MarketplaceTokenOrderBalanced(afterCrash))

	afterLive, err := model.GetMarketplaceOrderById(live.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 300, afterLive.ReservedTokens,
		"an in-flight reservation must survive the maintenance pass")
	assert.Equal(t, constant.MarketplaceOrderStatusActive, afterLive.Status)
}

// TestAccrueDueMarketplaceTimeOrdersBillsFromOrderCreation is the D4 guard for the
// first accrual pass. Establishing the observation base without billing discarded
// "purchase → first maintenance run" entirely: the longer the task interval, the more
// real served time the seller lost, while the buyer had already been served.
func TestAccrueDueMarketplaceTimeOrdersBillsFromOrderCreation(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))
	seedTimeOrder(t, 940010, 940110, 1000, 1000, constant.MarketplaceListingStatusActive)

	created := int64(1_700_200_000)
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", 940010).
		Update("created_time", created).Error)

	// The very first observation happens 250 seconds after purchase: all of it was
	// servable, so it must be billed rather than treated as an unobserved base.
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), created+250, 10))
	after := reloadOrder(t, 940010)
	assert.EqualValues(t, 250, after.ServedSeconds,
		"time served before the first maintenance run must be billed")
	assert.EqualValues(t, 250, after.RealizedGross)
}

// TestAccrueDueMarketplaceTimeOrdersSplitsAnIntervalAroundAPause is the other half
// of D4: a maintenance interval can contain both served and paused time. The paused
// segment must be excluded by the stop timestamp, not guessed from the listing's
// current status.
func TestAccrueDueMarketplaceTimeOrdersSplitsAnIntervalAroundAPause(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))
	seedTimeOrder(t, 940011, 940111, 1000, 1000, constant.MarketplaceListingStatusActive)

	base := int64(1_700_300_000)
	// Establish the base at t=0 with no elapsed interval.
	assert.Zero(t, accrueDueMarketplaceTimeOrders(context.Background(), base, 10))

	// The listing is paused at t+100 and resumed at t+200, then the maintenance task
	// only runs at t+300 — so the whole [base, base+300] interval is observed at once.
	// Both markers are written by the listing state transitions: paused at t+100,
	// active again at t+200.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", 940011).
		Updates(map[string]any{
			"accrual_stopped_at": base + 100,
			"accrual_resumed_at": base + 200,
			"last_accrual_at":    base,
		}).Error)

	// 100 served before the pause plus 100 served after the resume: the 100 seconds
	// during the pause are not billable.
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), base+300, 10))
	after := reloadOrder(t, 940011)
	assert.EqualValues(t, 200, after.ServedSeconds,
		"the paused segment must be excluded from an interval that spans it")
	assert.EqualValues(t, 200, after.RealizedGross)
	assert.Zero(t, after.AccrualStoppedAt,
		"the stop marker must be cleared once its interval has been settled")
	assert.Zero(t, after.AccrualResumedAt,
		"the resume marker must be cleared together with the stop marker")
}

func TestMarketplaceTimeTransitionsSettleEachPauseBoundary(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.SubscriptionPlan{}, &model.MarketplaceDispute{}))
	base := int64(1_700_350_000)
	channel := seedOwnedChannel(t, 3, "seller", common.ChannelStatusEnabled)
	plan := &model.SubscriptionPlan{
		OwnerUserId: 3, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id,
		Title: "migrated plan", PublicationStatus: model.PlanPublicationPublished, FulfillmentStatus: model.PlanFulfillmentActive,
		LegacyListingId: common.GetPointer(940112), LegacyPackageId: common.GetPointer("time"), Mode: constant.MarketplacePackageModeTime,
		CustomSeconds: 1000, Version: 1, Models: `["gpt-4o"]`, Endpoints: `["chat_completions"]`,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	listing := &model.MarketplaceListing{
		Id: 940112, SellerId: 3, ChannelId: channel.Id, Title: "time listing",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[]`, Status: constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, model.DB.Create(listing).Error)
	order := &model.MarketplaceOrder{
		Id: 940012, ListingId: listing.Id, SubscriptionPlanId: plan.Id, ChannelId: channel.Id, SnapshotVersion: 0,
		BuyerId: 2, SellerId: 3, TokenId: 894012,
		Mode:            constant.MarketplacePackageModeTime,
		PackageSnapshot: `{"id":"p1","mode":"time","duration_seconds":1000,"price":1000}`,
		PaidQuota:       1000, FeeRate: 0, SellerPending: 1000,
		Status: constant.MarketplaceOrderStatusActive, CreatedTime: base, LastAccrualAt: base,
	}
	require.NoError(t, model.DB.Create(order).Error)

	transition := func(at int64, status string) {
		t.Helper()
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			lockedListing, err := model.LockMarketplaceListing(tx, listing.Id)
			if err != nil {
				return err
			}
			var lockedChannel model.Channel
			if err := tx.Where("id = ?", channel.Id).First(&lockedChannel).Error; err != nil {
				return err
			}
			if status == constant.MarketplaceListingStatusActive {
				return activateMarketplaceListingAtInTx(tx, lockedListing, &lockedChannel,
					[]string{constant.MarketplaceListingStatusPaused}, at)
			}
			return DeactivateMarketplaceListingAtInTx(tx, lockedListing, &lockedChannel, status, at)
		})
		require.NoError(t, err)
		listing.Status = status
	}

	transition(base+100, constant.MarketplaceListingStatusPaused)
	assert.Equal(t, 0, accrueMarketplaceTimeOrderBatch(context.Background(), base+200, []model.MarketplaceOrder{*order}),
		"settlement during a legacy listing pause must not accrue service")
	pausedOrder := reloadOrder(t, order.Id)
	assert.EqualValues(t, 100, pausedOrder.ServedSeconds)
	assert.EqualValues(t, 100, pausedOrder.RealizedGross)
	assert.EqualValues(t, 900, pausedOrder.SellerPending)
	transition(base+300, constant.MarketplaceListingStatusActive)
	transition(base+400, constant.MarketplaceListingStatusPaused)
	transition(base+500, constant.MarketplaceListingStatusActive)
	assert.Equal(t, 1, accrueDueMarketplaceTimeOrders(context.Background(), base+600, 10))

	settled := reloadOrder(t, order.Id)
	assert.EqualValues(t, 300, settled.ServedSeconds,
		"each activation interval is billed and both 100 second pause intervals are excluded")
	assert.EqualValues(t, 300, settled.RealizedGross)
	assert.EqualValues(t, 700, settled.SellerPending)
	assert.Zero(t, settled.AccrualStoppedAt)
	assert.Zero(t, settled.AccrualResumedAt)
	var finalPlan model.SubscriptionPlan
	require.NoError(t, model.DB.First(&finalPlan, plan.Id).Error)
	assert.Equal(t, model.PlanFulfillmentActive, finalPlan.FulfillmentStatus)
	assert.Empty(t, finalPlan.FulfillmentSuspensionReason)
}

// TestAccrueDueMarketplaceTimeOrdersReachesOrdersBeyondOneBatch is the D4
// starvation guard: the accrual task must not always process the same lowest-id
// orders. A fixed "first N" query leaves every later order unadvanced for as long
// as the earliest ones stay active, so their served time and seller revenue never
// settle.
func TestAccrueDueMarketplaceTimeOrdersReachesOrdersBeyondOneBatch(t *testing.T) {
	setupTokensFundingTest(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.MarketplaceSellerBalance{}, &model.MarketplaceLedger{}, &model.MarketplaceListing{}))

	base := int64(1_700_400_000)
	// Three orders that are all eligible, with the batch limited to one per page.
	for _, id := range []int{950001, 950002, 950003} {
		seedTimeOrder(t, id, 940200+id%1000, 1000, 1000, constant.MarketplaceListingStatusActive)
		require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", id).
			Update("created_time", base).Error)
	}

	// With batch = 1 the cursor must still walk every order in one task run.
	advanced := accrueDueMarketplaceTimeOrders(context.Background(), base+100, 1)
	assert.Equal(t, 3, advanced,
		"every eligible order must be advanced, not only the first page")

	for _, id := range []int{950001, 950002, 950003} {
		after := reloadOrder(t, id)
		assert.EqualValues(t, 100, after.ServedSeconds,
			"order %d must accrue its served time regardless of how many orders precede it", id)
	}
}
