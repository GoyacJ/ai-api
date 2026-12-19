package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

var marketplaceSettleTestSeq int

// setupMarketplaceSettleTest opens a throwaway database and returns the ids of a
// seller listing and an active order with the given quota/price/fee.
func setupMarketplaceSettleTest(t *testing.T, total int64, paid int64, feeRate float64) (orderId int, sellerId int) {
	t.Helper()
	previousDB := model.DB
	previousRedis := common.RedisEnabled
	previousMain := common.MainDatabaseType()
	// Option writes touch the in-memory option map, which production
	// initializes at startup but a bare test process does not.
	previousOptionMap := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptionMap })

	path := filepath.Join(t.TempDir(), "settle.db") +
		"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	model.DB = db
	common.RedisEnabled = false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	model.ConfigureCommonColumns()
	t.Cleanup(func() {
		model.DB = previousDB
		common.RedisEnabled = previousRedis
		common.SetMainDatabaseType(previousMain)
		model.ConfigureCommonColumns()
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{},
		&model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{},
		&model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{}, &model.MarketplaceDispute{}, &model.SubscriptionPlan{},
		&model.Option{},
	))

	marketplaceSettleTestSeq++
	seller := &model.User{
		Username: fmt.Sprintf("seller%d", marketplaceSettleTestSeq),
		Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
		Group: "default", AffCode: fmt.Sprintf("MKTS%d", marketplaceSettleTestSeq),
	}
	require.NoError(t, db.Create(seller).Error)
	token := &model.Token{
		UserId: seller.Id, Key: fmt.Sprintf("mktkey%d", marketplaceSettleTestSeq),
		Status: common.TokenStatusEnabled, Name: "mkt", ExpiredTime: -1,
		RemainQuota: int(total), MarketplaceOrderId: 1,
		Group: constant.MarketplaceGroup(1),
	}
	require.NoError(t, db.Create(token).Error)
	order := &model.MarketplaceOrder{
		ListingId: 1, BuyerId: 2, SellerId: seller.Id, TokenId: token.Id,
		TotalQuota: total, RemainQuota: total, UsedQuota: 0, PaidQuota: paid,
		FeeRate: feeRate, SellerPending: paid, Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, db.Create(order).Error)
	require.NoError(t, model.AppendMarketplaceLedger(db, model.MarketplaceLedgerEntry{
		UserId: seller.Id, OrderId: order.Id,
		Type: constant.MarketplaceLedgerTypePending, Amount: paid,
	}))
	return order.Id, seller.Id
}

// assertMarketplaceOrderConservation checks the 7.5 order-level invariant:
// paid = pending + released + Σfee + Σrefund, and total = remain + used.
func assertMarketplaceOrderConservation(t *testing.T, orderId int) {
	t.Helper()
	var order model.MarketplaceOrder
	require.NoError(t, model.DB.First(&order, orderId).Error)

	var feeSum, refundSum int64
	var rows []model.MarketplaceLedger
	require.NoError(t, model.DB.Where("order_id = ?", orderId).Find(&rows).Error)
	for _, row := range rows {
		switch row.Type {
		case constant.MarketplaceLedgerTypeFee:
			feeSum += -row.Amount
		case constant.MarketplaceLedgerTypeRefund, constant.MarketplaceLedgerTypeWithdraw:
			// Withdraw rows with a non-zero order_id are seller-side clawbacks
			// created by the refund path; actual wallet withdrawals use order_id=0.
			refundSum += -row.Amount
		}
	}
	assert.Equal(t, order.PaidQuota, order.SellerPending+order.SellerReleased+feeSum+refundSum,
		"paid quota must equal the sum of pending, released, fees and refunds")
	assert.Equal(t, order.TotalQuota, order.RemainQuota+order.UsedQuota,
		"total quota must equal remaining plus used")
	assert.GreaterOrEqual(t, order.RemainQuota, int64(0), "order balance must never go negative")
	assert.GreaterOrEqual(t, order.SellerPending, int64(0), "pending must never go negative")
}

func TestMarketplaceSellerSettlementReleasesIncome(t *testing.T) {
	// paid 1000 for total 1000 quota => 1:1, so gross == used.
	orderId, sellerId := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	// Consume 600 through the order, then settle the seller income.
	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 600)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 600))

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(400), order.RemainQuota)
	assert.Equal(t, int64(600), order.UsedQuota)
	assert.Equal(t, int64(400), order.SellerPending, "pending drops by gross 600")
	assert.Equal(t, int64(540), order.SellerReleased, "release = gross × (1 − 0.1)")

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(400), balance.Pending)
	assert.Equal(t, int64(540), balance.Available)

	assertMarketplaceOrderConservation(t, orderId)
}

func TestMarketplaceSellerSettlementReleasesRemainderOnExhaustion(t *testing.T) {
	orderId, sellerId := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	// Consume the entire balance so the order becomes exhausted.
	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 1000)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 1000))

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusExhausted, order.Status)
	assert.Zero(t, order.SellerPending, "an exhausted order has no pending left")
	assert.Equal(t, int64(900), order.SellerReleased)
	assert.NotZero(t, order.ClosedTime)

	// The marketplace token must be disabled so it cannot keep being used.
	token, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Pending)
	assert.Equal(t, int64(900), balance.Available)

	assertMarketplaceOrderConservation(t, orderId)
}

func TestMarketplaceSellerReversedIncomeClawsBackReleased(t *testing.T) {
	orderId, sellerId := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 500)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, 500))

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(450), balance.Available)

	// A task failure (or a downward delta) passes a negative usage and claws the
	// released income back out of available. The seller-income axis returns to its
	// pre-settlement state, because those 500 quota were never really earned; the
	// order-balance axis is restored separately by the task refund path.
	require.NoError(t, SettleMarketplaceSeller(orderId, -500))

	balance, err = model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Available, "the released income is clawed back")
	assert.Equal(t, int64(1000), balance.Pending, "pending returns to the full purchase")
	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)

	order, err = model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Zero(t, order.SellerReleased)
	assert.Equal(t, int64(1000), order.SellerPending)
	assertMarketplaceOrderConservation(t, orderId)

	// A larger reversal than the order ever released cannot make released negative
	// or credit the seller beyond what was paid.
	require.NoError(t, SettleMarketplaceSeller(orderId, -5000))
	order, err = model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Zero(t, order.SellerReleased)
	assert.Equal(t, int64(1000), order.SellerPending)
	balance, err = model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Available)
	assertMarketplaceOrderConservation(t, orderId)
}

func TestMarketplaceSettlementNeverReleasesMoreThanPaid(t *testing.T) {
	orderId, sellerId := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	// Settle in small increments until the order is fully consumed.
	for range 4 {
		consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 250)
		require.NoError(t, err)
		require.True(t, consumed)
		require.NoError(t, SettleMarketplaceSeller(orderId, 250))
	}
	// The order is now exhausted, so further consumption is refused.
	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 250)
	require.NoError(t, err)
	assert.False(t, consumed, "an exhausted order cannot be consumed again")
	// Further settlement on a closed order is a no-op.
	require.NoError(t, SettleMarketplaceSeller(orderId, 250))

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(900), order.SellerReleased)
	assert.Zero(t, order.SellerPending)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(900), balance.Available)
	assert.LessOrEqual(t, balance.Pending+balance.Available, order.PaidQuota,
		"the seller can never be credited more than the buyer paid")
	assertMarketplaceOrderConservation(t, orderId)
}

func TestOrderFundingPreConsumeSettleRefund(t *testing.T) {
	orderId, _ := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	funding := &OrderFunding{orderId: orderId}
	require.Equal(t, BillingSourceMarketplace, funding.Source())

	require.NoError(t, funding.PreConsume(300))
	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(700), order.RemainQuota)
	assert.Equal(t, 300, funding.consumed)

	// Settle a positive delta (top-up charge).
	require.NoError(t, funding.Settle(100))
	order, err = model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(600), order.RemainQuota)

	// Settle a negative delta (refund of the over-reservation).
	require.NoError(t, funding.Settle(-150))
	order, err = model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(750), order.RemainQuota)
	assert.Zero(t, funding.Shortfall())

	// Refund returns exactly what this session still holds.
	require.NoError(t, funding.Refund())
	order, err = model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), order.RemainQuota, "a full refund restores the original balance")
	assert.Zero(t, order.UsedQuota)
	assert.Zero(t, funding.consumed)
}

func TestOrderFundingRejectsInsufficientBalance(t *testing.T) {
	orderId, _ := setupMarketplaceSettleTest(t, 100, 100, 0.1)

	funding := &OrderFunding{orderId: orderId}
	err := funding.PreConsume(500)
	require.ErrorIs(t, err, ErrInsufficientMarketplaceOrderQuota)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(100), order.RemainQuota, "a failed pre-consume must not change the order")
	assert.Zero(t, order.UsedQuota)
}

func TestOrderFundingSettleClampsOverspendAndReportsShortfall(t *testing.T) {
	orderId, _ := setupMarketplaceSettleTest(t, 100, 100, 0.1)

	funding := &OrderFunding{orderId: orderId}
	require.NoError(t, funding.Settle(250))

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Zero(t, order.RemainQuota, "the balance is clamped to zero, never negative")
	assert.Equal(t, int64(100), order.UsedQuota)
	assert.Equal(t, 150, funding.Shortfall(), "the uncollected part is reported for auditing")
}

func TestMarketplaceOrderQuotaNeverWrapsIntoCredit(t *testing.T) {
	orderId, _ := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	// A saturated single-request estimate must fail the pre-consume instead of
	// wrapping into a credit. common.MaxQuota is the int32 saturation bound the
	// pricing path clamps to, so reserve that value against a far smaller order.
	quota, clamp := common.QuotaFromDecimalChecked(decimal.NewFromFloat(1e18))
	require.NotNil(t, clamp, "an oversized estimate must saturate")
	assert.Equal(t, common.MaxQuota, quota)
	require.Positive(t, quota, "a saturated quota must not become negative")

	funding := &OrderFunding{orderId: orderId}
	err := funding.PreConsume(quota)
	require.ErrorIs(t, err, ErrInsufficientMarketplaceOrderQuota)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(1000), order.RemainQuota)
	assert.Positive(t, order.RemainQuota)
}

func TestMarketplaceOrderExpireClosesOrderAndReleasesIncome(t *testing.T) {
	orderId, sellerId := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	// Expire the order in the past.
	require.NoError(t, model.DB.Model(&model.MarketplaceOrder{}).Where("id = ?", orderId).
		Update("expired_time", common.GetTimestamp()-60).Error)

	processed, err := ExpireDueMarketplaceOrders(common.GetTimestamp(), 10)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, constant.MarketplaceOrderStatusExpired, order.Status)
	assert.Zero(t, order.SellerPending, "expiry releases the remaining pending")
	assert.Equal(t, int64(900), order.SellerReleased)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Zero(t, balance.Pending)
	assert.Equal(t, int64(900), balance.Available)

	token, err := model.GetTokenById(order.TokenId)
	require.NoError(t, err)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)

	assertMarketplaceOrderConservation(t, orderId)

	// Re-running the task must not process it again.
	processed, err = ExpireDueMarketplaceOrders(common.GetTimestamp(), 10)
	require.NoError(t, err)
	assert.Zero(t, processed)
	assertMarketplaceOrderConservation(t, orderId)
}

func TestMarketplaceSettlementIsIdempotentUnderConcurrency(t *testing.T) {
	orderId, sellerId := setupMarketplaceSettleTest(t, 1000, 1000, 0.1)

	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, 1000)
	require.NoError(t, err)
	require.True(t, consumed)

	// Two concurrent settlements of the same usage: only one may release income.
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_ = SettleMarketplaceSeller(orderId, 1000)
		})
	}
	wg.Wait()

	order, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, int64(900), order.SellerReleased, "income must be released exactly once")
	assert.Zero(t, order.SellerPending)

	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(900), balance.Available)
	assertMarketplaceOrderConservation(t, orderId)
}

// marketplaceSettleDialects is the database matrix the settlement paths are
// exercised on. mysql/postgres subtests skip when their DSN is not configured.
func marketplaceSettleDialects() []string {
	return []string{"sqlite", "mysql", "postgres"}
}

// TestMarketplaceSettlementDatabaseMatrix repeats the core settlement invariant
// on every supported database because it writes to the seller balance tables.
func TestMarketplaceSettlementDatabaseMatrix(t *testing.T) {
	for _, dialect := range marketplaceSettleDialects() {
		t.Run(dialect, func(t *testing.T) {
			var dialector gorm.Dialector
			prefix := ""
			switch dialect {
			case "sqlite":
				path := filepath.Join(t.TempDir(), "matrix.db") +
					"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
				dialector = sqlite.Open(path)
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				dialector = mysql.Open(dsn)
				prefix = fmt.Sprintf("mktsettle_%d_", os.Getpid())
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				dialector = postgres.Open(dsn)
				prefix = fmt.Sprintf("mktsettle_%d_", os.Getpid())
			}
			db, err := gorm.Open(dialector, &gorm.Config{
				Logger:         logger.Default.LogMode(logger.Silent),
				NamingStrategy: schema.NamingStrategy{TablePrefix: prefix},
			})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			if dialect == "sqlite" {
				var version string
				require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
				t.Logf("SQLite version: %s", version)
			}

			previousDB := model.DB
			previousMain := common.MainDatabaseType()
			common.OptionMapRWMutex.Lock()
			previousOptionMap := common.OptionMap
			common.OptionMap = make(map[string]string)
			common.OptionMapRWMutex.Unlock()
			t.Cleanup(func() {
				common.OptionMapRWMutex.Lock()
				common.OptionMap = previousOptionMap
				common.OptionMapRWMutex.Unlock()
			})
			settings := marketplace_setting.GetMarketplaceSetting()
			previousPurchasesEnabled := settings.PurchasesEnabled
			t.Cleanup(func() { settings.PurchasesEnabled = previousPurchasesEnabled })
			model.DB = db
			common.SetMainDatabaseType(databaseTypeOf(dialect))
			model.ConfigureCommonColumns()
			t.Cleanup(func() {
				model.DB = previousDB
				common.SetMainDatabaseType(previousMain)
				model.ConfigureCommonColumns()
				for _, table := range []any{&model.SubscriptionPlan{}, &model.Channel{}, &model.Ability{}, &model.MarketplaceDispute{}, &model.Option{}, &model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{}, &model.MarketplaceListing{}, &model.Token{}, &model.User{}} {
					_ = db.Migrator().DropTable(table)
				}
				require.NoError(t, sqlDB.Close())
			})

			require.NoError(t, db.AutoMigrate(
				&model.SubscriptionPlan{}, &model.Channel{}, &model.Ability{}, &model.MarketplaceDispute{}, &model.Option{}, &model.User{}, &model.Token{}, &model.MarketplaceListing{}, &model.MarketplaceOrder{}, &model.MarketplaceTokenReservation{},
				&model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{},
			))
			purchasesEnabled := false
			require.NoError(t, UpdateMarketplaceSettings(MarketplaceSettingsUpdate{PurchasesEnabled: &purchasesEnabled}))
			var savedPurchaseOption model.Option
			require.NoError(t, db.Where(&model.Option{Key: "marketplace_setting.purchases_enabled"}).Take(&savedPurchaseOption).Error)
			assert.Equal(t, "false", savedPurchaseOption.Value, "the purchase pause must persist on each database dialect")

			seller := &model.User{
				Username: "seller", Password: "x", Role: common.RoleCommonUser,
				Status: common.UserStatusEnabled, Group: "default", AffCode: "MKTMX",
			}
			require.NoError(t, db.Create(seller).Error)
			token := &model.Token{
				UserId: seller.Id, Key: "mktmatrixkey", Status: common.TokenStatusEnabled,
				Name: "mkt", ExpiredTime: -1, RemainQuota: 1000,
				Group: constant.MarketplaceGroup(1), MarketplaceOrderId: 1,
			}
			require.NoError(t, db.Create(token).Error)
			order := &model.MarketplaceOrder{
				ListingId: 1, BuyerId: 2, SellerId: seller.Id, TokenId: token.Id,
				TotalQuota: 1000, RemainQuota: 1000, PaidQuota: 1000,
				FeeRate: 0.1, SellerPending: 1000, Status: constant.MarketplaceOrderStatusActive,
			}
			require.NoError(t, db.Create(order).Error)
			require.NoError(t, model.AppendMarketplaceLedger(db, model.MarketplaceLedgerEntry{
				UserId: seller.Id, OrderId: order.Id,
				Type: constant.MarketplaceLedgerTypePending, Amount: 1000,
			}))

			consumed, err := model.TryConsumeMarketplaceOrderQuota(order.Id, 1000)
			require.NoError(t, err)
			require.True(t, consumed)
			require.NoError(t, SettleMarketplaceSeller(order.Id, 1000))

			var reloaded model.MarketplaceOrder
			require.NoError(t, db.First(&reloaded, order.Id).Error)
			assert.Equal(t, constant.MarketplaceOrderStatusExhausted, reloaded.Status)
			assert.Zero(t, reloaded.SellerPending)
			assert.Equal(t, int64(900), reloaded.SellerReleased)

			balance, err := model.GetMarketplaceSellerBalance(seller.Id)
			require.NoError(t, err)
			assert.Zero(t, balance.Pending)
			assert.Equal(t, int64(900), balance.Available)

			var feeSum int64
			var ledgerRows []model.MarketplaceLedger
			require.NoError(t, db.Where("order_id = ?", order.Id).Find(&ledgerRows).Error)
			for _, row := range ledgerRows {
				if row.Type == constant.MarketplaceLedgerTypeFee {
					feeSum += -row.Amount
				}
			}
			assert.Equal(t, reloaded.PaidQuota, reloaded.SellerPending+reloaded.SellerReleased+feeSum)

			// The refund path also writes the balance tables, so exercise it on the
			// same dialect: seed a second, untouched order and refund it in full.
			buyer := &model.User{
				Username: "refundbuyer", Password: "x", Role: common.RoleCommonUser,
				Status: common.UserStatusEnabled, Group: "default", AffCode: "MKTRF", Quota: 0,
			}
			require.NoError(t, db.Create(buyer).Error)
			token2 := &model.Token{
				UserId: buyer.Id, Key: "mktmatrixrefund", Status: common.TokenStatusEnabled,
				Name: "mkt2", ExpiredTime: -1, RemainQuota: 500,
				Group: constant.MarketplaceGroup(2), MarketplaceOrderId: 2,
			}
			require.NoError(t, db.Create(token2).Error)
			order2 := &model.MarketplaceOrder{
				ListingId: 2, BuyerId: buyer.Id, SellerId: seller.Id, TokenId: token2.Id,
				TotalQuota: 500, RemainQuota: 500, PaidQuota: 500,
				FeeRate: 0.1, SellerPending: 500, Status: constant.MarketplaceOrderStatusActive,
			}
			require.NoError(t, db.Create(order2).Error)
			require.NoError(t, model.AppendMarketplaceLedger(db, model.MarketplaceLedgerEntry{
				UserId: seller.Id, OrderId: order2.Id,
				Type: constant.MarketplaceLedgerTypePending, Amount: 500,
			}))

			outcome, err := RefundMarketplaceOrder(order2.Id)
			require.NoError(t, err)
			assert.Equal(t, int64(500), outcome.RefundQuota)

			var refundedBuyer model.User
			require.NoError(t, db.First(&refundedBuyer, buyer.Id).Error)
			assert.Equal(t, 500, refundedBuyer.Quota, "the refund reaches the buyer wallet")

			var refundedOrder model.MarketplaceOrder
			require.NoError(t, db.First(&refundedOrder, order2.Id).Error)
			assert.Equal(t, constant.MarketplaceOrderStatusRefunded, refundedOrder.Status)
			assert.Zero(t, refundedOrder.RemainQuota)
			assert.Equal(t, refundedOrder.TotalQuota, refundedOrder.RemainQuota+refundedOrder.UsedQuota)
			assert.Zero(t, refundedOrder.SellerPending)

			var refundedToken model.Token
			require.NoError(t, db.First(&refundedToken, token2.Id).Error)
			assert.Equal(t, common.TokenStatusDisabled, refundedToken.Status)

			testPackageOrderMaintenance(t, seller.Id, buyer.Id)
			testLegacyListingPlanTimeBridge(t, seller.Id, buyer.Id)
		})
	}
}

func databaseTypeOf(dialect string) common.DatabaseType {
	switch dialect {
	case "mysql":
		return common.DatabaseTypeMySQL
	case "postgres":
		return common.DatabaseTypePostgreSQL
	default:
		return common.DatabaseTypeSQLite
	}
}

// TestMarketplaceTextQuotaUsesSnapshotPrices exercises the settlement-side
// marketplace branch end to end: the charge comes from the snapshot unit prices
// carried on RelayInfo, and the buyer's wallet is never touched.
func TestMarketplaceTextQuotaUsesSnapshotPrices(t *testing.T) {
	orderId, sellerId := setupMarketplaceSettleTest(t, 1_000_000, 1_000_000, 0.1)

	buyer := &model.User{
		Username: "mktbuyer", Password: "x", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default", AffCode: "MKTBUY", Quota: 5000,
	}
	require.NoError(t, model.DB.Create(buyer).Error)

	relayInfo := &relaycommon.RelayInfo{
		UserId:                 buyer.Id,
		MarketplaceOrderId:     orderId,
		MarketplaceListingId:   1,
		MarketplaceSellerId:    sellerId,
		MarketplaceInputPrice:  2.5,
		MarketplaceOutputPrice: 10,
	}
	summary := textQuotaSummary{PromptTokens: 1000, CompletionTokens: 500}

	// 1000 prompt × $2.5/1M + 500 completion × $10/1M, in quota
	// = 1250 + 2500 = 3750.
	quota := marketplaceTextQuota(relayInfo, &summary)
	assert.Equal(t, 3750, quota)

	// Cached/image/audio tokens must not change the charge (D6).
	summaryWithCache := textQuotaSummary{
		PromptTokens: 1000, CompletionTokens: 500,
		CacheTokens: 800, ImageTokens: 200, AudioTokens: 100,
	}
	assert.Equal(t, quota, marketplaceTextQuota(relayInfo, &summaryWithCache),
		"cache, image and audio tokens are billed at the plain input rate")

	// A zero-priced model charges nothing and never produces a credit.
	freeInfo := &relaycommon.RelayInfo{MarketplaceOrderId: orderId}
	assert.Zero(t, marketplaceTextQuota(freeInfo, &summary))

	// Consume and settle the order, then release the seller income.
	orderBefore, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	consumed, err := model.TryConsumeMarketplaceOrderQuota(orderId, quota)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(orderId, quota))

	// The buyer's wallet must be untouched by a marketplace request (D2).
	var reloadedBuyer model.User
	require.NoError(t, model.DB.First(&reloadedBuyer, buyer.Id).Error)
	assert.Equal(t, 5000, reloadedBuyer.Quota, "the buyer wallet must not move after purchase")

	// The order is the only thing that changed.
	orderAfter, err := model.GetMarketplaceOrderById(orderId)
	require.NoError(t, err)
	assert.Equal(t, orderBefore.RemainQuota-int64(quota), orderAfter.RemainQuota)
	assert.Equal(t, int64(quota), orderAfter.UsedQuota)

	// gross = floor(1_000_000 × 3750 / 1_000_000) = 3750; fee = 375, release = 3375.
	// The seller therefore holds the full purchase minus this release and fee.
	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	require.NoError(t, err)
	assert.Equal(t, int64(3375), balance.Available)
	assert.Equal(t, int64(996250), balance.Pending)
	assert.Equal(t, orderAfter.PaidQuota, balance.Pending+balance.Available+375)
	assertMarketplaceOrderConservation(t, orderId)
}

// TestMarketplaceSettlementIgnoresTieredSnapshot proves D5: even if a tiered
// billing snapshot somehow reached settlement, a marketplace order is still
// priced only from its snapshot unit prices.
func TestMarketplaceSettlementIgnoresTieredSnapshot(t *testing.T) {
	orderId, _ := setupMarketplaceSettleTest(t, 1_000_000, 1_000_000, 0.1)

	relayInfo := &relaycommon.RelayInfo{
		UserId:                 7,
		MarketplaceOrderId:     orderId,
		MarketplaceInputPrice:  2.5,
		MarketplaceOutputPrice: 10,
		// A platform tiered expression that would charge far more if consulted.
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:  "tiered_expr",
			ExprString:   `tier("base", p * 1000)`,
			ExprHash:     billingexpr.ExprHashString(`tier("base", p * 1000)`),
			GroupRatio:   1,
			QuotaPerUnit: common.QuotaPerUnit,
			ExprVersion:  1,
		},
	}
	summary := textQuotaSummary{PromptTokens: 1000, CompletionTokens: 500}

	// The marketplace charge must be exactly the snapshot-priced amount.
	assert.Equal(t, 3750, marketplaceTextQuota(relayInfo, &summary),
		"a marketplace order must never be re-priced by a platform expression")
}

// TestMarketplaceLogInfoIsPublicAndTopLevel pins the log contract: the
// marketplace block is a top-level public key (not admin_info), so both the
// buyer and the seller can see which listing, order and unit prices were billed.
func TestMarketplaceLogInfoIsPublicAndTopLevel(t *testing.T) {
	relayInfo := &relaycommon.RelayInfo{
		MarketplaceOrderId:     42,
		MarketplaceListingId:   7,
		MarketplaceSellerId:    9,
		MarketplaceInputPrice:  2.5,
		MarketplaceOutputPrice: 10,
	}
	other := model.NewLogOther()
	AppendMarketplaceLogInfo(relayInfo, other)

	fields := other.Snapshot()
	raw, ok := fields["marketplace"]
	require.True(t, ok, "marketplace must be a top-level public log key")
	block, ok := raw.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 42, block["order_id"])
	assert.Equal(t, 7, block["listing_id"])
	assert.Equal(t, 9, block["seller_id"])
	assert.Equal(t, 2.5, block["unit_input_price"])
	assert.Equal(t, 10.0, block["unit_output_price"])

	// A non-marketplace request must not add the key at all.
	plain := model.NewLogOther()
	AppendMarketplaceLogInfo(&relaycommon.RelayInfo{}, plain)
	_, ok = plain.Snapshot()["marketplace"]
	assert.False(t, ok)
}

// testPackageOrderMaintenance exercises the listing-free financial lifecycle on
// each real database selected by TestMarketplaceSettlementDatabaseMatrix.
func testPackageOrderMaintenance(t *testing.T, sellerID, buyerID int) {
	t.Helper()
	db := model.DB
	channel := &model.Channel{OwnerUserId: sellerID, ResourceScope: model.ChannelResourceScopePersonal,
		Status: common.ChannelStatusEnabled, Key: "package-channel", Name: "package channel"}
	require.NoError(t, db.Create(channel).Error)
	plan := &model.SubscriptionPlan{OwnerUserId: sellerID, ServiceScope: model.SubscriptionServiceChannel,
		ChannelId: channel.Id, Title: "package", FulfillmentStatus: model.PlanFulfillmentActive,
		PublicationStatus: model.PlanPublicationUnpublished}
	require.NoError(t, db.Create(plan).Error)
	base := int64(1_700_000_000)
	legacyListing := &model.MarketplaceListing{SellerId: sellerID, ChannelId: channel.Id,
		Title: "migrated package source", Status: constant.MarketplaceListingStatusPaused,
		Models: `[]`, Packages: `[]`}
	require.NoError(t, db.Create(legacyListing).Error)
	var tokenCount int64
	require.NoError(t, db.Model(&model.Token{}).Count(&tokenCount).Error)
	legacyToken := &model.Token{UserId: buyerID, Key: fmt.Sprintf("mapped-legacy-%d", tokenCount), Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(legacyToken).Error)
	mappedLegacyTimeOrder := &model.MarketplaceOrder{
		ListingId: legacyListing.Id, SubscriptionPlanId: plan.Id, ChannelId: channel.Id,
		SnapshotVersion: 0, SellerId: sellerID, BuyerId: buyerID, TokenId: legacyToken.Id,
		Mode: constant.MarketplacePackageModeTime, PackageSnapshot: `{"duration_seconds":1000}`,
		PaidQuota: 1000, SellerPending: 1000, Status: constant.MarketplaceOrderStatusActive,
		CreatedTime: base, LastAccrualAt: base, ExpiredTime: common.GetTimestamp() + 10000,
	}
	require.NoError(t, db.Create(mappedLegacyTimeOrder).Error)
	require.NoError(t, model.AppendMarketplaceLedger(db, model.MarketplaceLedgerEntry{
		UserId: sellerID, OrderId: mappedLegacyTimeOrder.Id,
		Type: constant.MarketplaceLedgerTypePending, Amount: mappedLegacyTimeOrder.PaidQuota,
	}))
	mappedState, err := GetMarketplaceOrderState(mappedLegacyTimeOrder.Id)
	require.NoError(t, err)
	assert.True(t, PackageOrderCurrentlyServing(mappedState), "a mapped v0 entitlement follows its plan while the legacy listing is paused")
	assert.Equal(t, 1, accrueMarketplaceTimeOrderBatch(context.Background(), base+100, []model.MarketplaceOrder{*mappedLegacyTimeOrder}))
	transition := func(status, reason string, at int64) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			locked, err := model.LockSubscriptionPlan(tx, plan.Id)
			if err != nil {
				return err
			}
			return TransitionPackagePlanFulfillmentInTx(tx, locked, status, reason, at)
		}))
	}
	transition(model.PlanFulfillmentSuspended, "manual", base+200)
	assert.EqualValues(t, 200, reloadOrder(t, mappedLegacyTimeOrder.Id).ServedSeconds)
	assert.Zero(t, accrueMarketplaceTimeOrderBatch(context.Background(), base+250, []model.MarketplaceOrder{*mappedLegacyTimeOrder}))
	transition(model.PlanFulfillmentActive, "", base+300)
	assert.Equal(t, 1, accrueMarketplaceTimeOrderBatch(context.Background(), base+400, []model.MarketplaceOrder{*mappedLegacyTimeOrder}))
	assert.EqualValues(t, 300, reloadOrder(t, mappedLegacyTimeOrder.Id).ServedSeconds,
		"a mapped v0 time order excludes the suspended interval and resumes from the plan")

	seed := func(mode string) *model.MarketplaceOrder {
		t.Helper()
		var count int64
		require.NoError(t, db.Model(&model.Token{}).Count(&count).Error)
		token := &model.Token{UserId: buyerID, Key: fmt.Sprintf("package-%d", count), Status: common.TokenStatusEnabled, ExpiredTime: -1}
		require.NoError(t, db.Create(token).Error)
		order := &model.MarketplaceOrder{SubscriptionPlanId: plan.Id, ChannelId: channel.Id, SnapshotVersion: 1,
			UpstreamModeSnapshot: constant.MarketplaceUpstreamModeCustom, SellerId: sellerID, BuyerId: buyerID, TokenId: token.Id,
			Mode: mode, PackageSnapshot: `{"duration_seconds":1000}`, PaidQuota: 1000, SellerPending: 1000,
			Status: constant.MarketplaceOrderStatusActive, CreatedTime: base, LastAccrualAt: base}
		if mode == constant.MarketplacePackageModeTime {
			order.ExpiredTime = base + 1000
		}
		if mode == constant.MarketplacePackageModeQuota {
			order.TotalQuota = 1000
			order.RemainQuota = 1000
		}
		if mode == constant.MarketplacePackageModeTokens {
			order.TotalTokens = 1000
			order.RemainingTokens = 1000
		}
		require.NoError(t, db.Create(order).Error)
		require.NoError(t, model.AppendMarketplaceLedger(db, model.MarketplaceLedgerEntry{UserId: sellerID, OrderId: order.Id, Type: constant.MarketplaceLedgerTypePending, Amount: 1000}))
		return order
	}
	settings := marketplace_setting.GetMarketplaceSetting()
	oldHold := settings.CustomHoldSeconds
	settings.CustomHoldSeconds = 600
	t.Cleanup(func() { settings.CustomHoldSeconds = oldHold })

	timed := seed(constant.MarketplacePackageModeTime)
	_, err = RefundMarketplaceOrderForBuyer(timed.Id, buyerID+99999)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = RefundMarketplaceOrderForBuyer(timed.Id, buyerID)
	require.Error(t, err, "unpublished but fulfilling packages are not refundable for service failure")
	for i, publication := range []string{model.PlanPublicationPublished, model.PlanPublicationUnpublished, model.PlanPublicationArchived} {
		require.NoError(t, db.Model(plan).Update("publication_status", publication).Error)
		assert.Equal(t, 1, accrueMarketplaceTimeOrderBatch(context.Background(), base+int64(i+1)*100, []model.MarketplaceOrder{*timed}))
	}
	assert.EqualValues(t, 300, reloadOrder(t, timed.Id).ServedSeconds, "sales publication never stops sold service")
	transition(model.PlanFulfillmentSuspended, "manual", base+400)
	assert.Zero(t, accrueMarketplaceTimeOrderBatch(context.Background(), base+600, []model.MarketplaceOrder{*timed}))
	transition(model.PlanFulfillmentActive, "", base+700)
	assert.Equal(t, 1, accrueMarketplaceTimeOrderBatch(context.Background(), base+800, []model.MarketplaceOrder{*timed}))
	assert.EqualValues(t, 500, reloadOrder(t, timed.Id).ServedSeconds, "resume must not bill the 300-second stop")
	transition(model.PlanFulfillmentSuspended, "manual", base+800)
	processed, err := ExpireDueMarketplaceOrders(base+1000, 20)
	require.NoError(t, err)
	assert.Equal(t, 1, processed)
	after := reloadOrder(t, timed.Id)
	assert.Equal(t, constant.MarketplaceOrderStatusExpired, after.Status)
	assert.EqualValues(t, 500, after.RealizedGross)
	assertMarketplaceOrderConservation(t, timed.Id)
	var held model.MarketplaceLedger
	require.NoError(t, db.Where("order_id = ? AND type = ? AND hold_until > 0", timed.Id, constant.MarketplaceLedgerTypeRelease).First(&held).Error)
	assert.Positive(t, held.HoldUntil, "custom income uses the frozen order mode without a listing")

	tokens := seed(constant.MarketplacePackageModeTokens)
	_, err = model.ReserveMarketplaceOrderTokensForUsage(tokens.Id, "package-refund-pending", 400)
	require.NoError(t, err)
	outcome, err := RefundMarketplaceOrder(tokens.Id)
	require.ErrorIs(t, err, ErrMarketplaceOrderSettlementPending)
	assert.True(t, outcome.PendingSettlement)
	assert.EqualValues(t, 400, reloadOrder(t, tokens.Id).ReservedTokens)
	_, err = model.SettleMarketplaceOrderTokensForUsage("package-refund-pending", 250)
	require.NoError(t, err)
	require.NoError(t, SettleMarketplaceOrderUsage(tokens.Id, 0))
	assert.Equal(t, 1, finalizeSettlingMarketplaceOrders(base+2000, 20))
	assert.Zero(t, finalizeSettlingMarketplaceOrders(base+2000, 20), "closure replay cannot refund twice")
	assert.True(t, model.MarketplaceTokenOrderBalanced(reloadOrder(t, tokens.Id)))
	assertMarketplaceOrderConservation(t, tokens.Id)

	transition(model.PlanFulfillmentActive, "", base+2000)
	first, second := seed(constant.MarketplacePackageModeTokens), seed(constant.MarketplacePackageModeTokens)
	one, err := OpenMarketplaceDispute(first.Id, buyerID, "first")
	require.NoError(t, err)
	assert.Equal(t, plan.Id, one.SubscriptionPlanId)
	two, err := OpenMarketplaceDispute(second.Id, buyerID, "second")
	require.NoError(t, err)
	require.Error(t, db.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockSubscriptionPlan(tx, plan.Id)
		if err != nil {
			return err
		}
		return TransitionPackagePlanFulfillmentInTx(tx, locked, model.PlanFulfillmentActive, "", common.GetTimestamp())
	}), "seller resume cannot bypass open governance complaints")
	_, err = ResolveMarketplaceDispute(one.Id, true, 0, "rejected", 1)
	require.NoError(t, err)
	var stopped model.SubscriptionPlan
	require.NoError(t, db.First(&stopped, plan.Id).Error)
	assert.Equal(t, model.PlanFulfillmentSuspended, stopped.FulfillmentStatus, "another open complaint keeps service suspended")
	_, err = ResolveMarketplaceDispute(two.Id, true, 0, "rejected", 1)
	require.NoError(t, err)
	require.NoError(t, db.First(&stopped, plan.Id).Error)
	assert.Equal(t, model.PlanFulfillmentActive, stopped.FulfillmentStatus)
	three, err := OpenMarketplaceDispute(first.Id, buyerID, "again")
	require.NoError(t, err)
	transition(model.PlanFulfillmentSuspended, "manual", base+3000)
	_, err = ResolveMarketplaceDispute(three.Id, true, 0, "rejected", 1)
	require.NoError(t, err)
	require.NoError(t, db.First(&stopped, plan.Id).Error)
	assert.Equal(t, "manual", stopped.FulfillmentSuspensionReason, "adjudication never revives an independent stop")
	assert.Equal(t, model.PlanFulfillmentSuspended, stopped.FulfillmentStatus)

	transition(model.PlanFulfillmentActive, "", base+4000)
	require.NoError(t, db.Model(channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
	changed, err := SuspendPackagePlansForChannel(channel.Id)
	require.NoError(t, err)
	assert.True(t, changed)
	require.NoError(t, db.First(&stopped, plan.Id).Error)
	assert.Equal(t, model.PlanPublicationArchived, stopped.PublicationStatus, "channel failure does not change sales publication")
	assert.Equal(t, model.PlanFulfillmentSuspended, stopped.FulfillmentStatus)
	assert.Positive(t, stopped.FulfillmentStoppedAt)
	outcome, err = RefundMarketplaceOrderForBuyer(first.Id, buyerID)
	require.NoError(t, err, "channel failure does not block financial management")
	assert.EqualValues(t, 1000, outcome.RefundQuota)
	assertMarketplaceOrderConservation(t, first.Id)

	quota := seed(constant.MarketplacePackageModeQuota)
	consumed, err := model.TryConsumeMarketplaceOrderQuota(quota.Id, 250)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceSeller(quota.Id, 250))
	outcome, err = RefundMarketplaceOrder(quota.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 750, outcome.RefundQuota)
	assertMarketplaceOrderConservation(t, quota.Id)

	oldThreshold := settings.PauseRefundAfterSeconds
	settings.PauseRefundAfterSeconds = 10
	t.Cleanup(func() { settings.PauseRefundAfterSeconds = oldThreshold })
	assert.Equal(t, 2, refundOverduePackagePlans(common.GetTimestamp()+11), "overdue suspension refunds all mapped versions, including v0")
	assert.Zero(t, refundOverduePackagePlans(common.GetTimestamp()+11), "automatic refunds are idempotent")
	assertMarketplaceOrderConservation(t, second.Id)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, reloadOrder(t, mappedLegacyTimeOrder.Id).Status,
		"a mapped v0 time order participates in automatic suspension refund")

	corrupt := seed(constant.MarketplacePackageModeQuota)
	require.NoError(t, db.Model(corrupt).Update("snapshot_version", 99).Error)
	_, err = RefundMarketplaceOrder(corrupt.Id)
	require.Error(t, err, "unknown snapshot versions require review rather than guessed financial effects")
	assert.Equal(t, constant.MarketplaceOrderStatusActive, reloadOrder(t, corrupt.Id).Status)
	assertMarketplaceOrderConservation(t, corrupt.Id)
}

func testLegacyListingPlanTimeBridge(t *testing.T, sellerID, buyerID int) {
	t.Helper()
	db := model.DB
	channel := seedOwnedChannel(t, sellerID, "bridge", common.ChannelStatusEnabled)
	base := common.GetTimestamp() + 10
	listing := &model.MarketplaceListing{
		SellerId: sellerID, ChannelId: channel.Id, Title: "mapped legacy time package",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial, Status: constant.MarketplaceListingStatusActive,
		Models: `[ {"model":"gpt-4o","input_price":1,"output_price":2} ]`, Packages: `[]`,
	}
	require.NoError(t, db.Create(listing).Error)
	plan := &model.SubscriptionPlan{
		OwnerUserId: sellerID, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id,
		Title: "legacy time package", PublicationStatus: model.PlanPublicationPublished,
		FulfillmentStatus: model.PlanFulfillmentActive, LegacyListingId: common.GetPointer(listing.Id),
		LegacyPackageId: common.GetPointer("time"), Mode: constant.MarketplacePackageModeTime,
		CustomSeconds: 1000, Version: 1, Models: `["gpt-4o"]`, Endpoints: `["chat_completions"]`,
	}
	require.NoError(t, db.Create(plan).Error)
	order := &model.MarketplaceOrder{
		ListingId: listing.Id, SubscriptionPlanId: plan.Id, ChannelId: channel.Id,
		SnapshotVersion: 0, BuyerId: buyerID, SellerId: sellerID, TokenId: 990001,
		Mode: constant.MarketplacePackageModeTime, PackageSnapshot: `{"duration_seconds":1000}`,
		PaidQuota: 1000, FeeRate: 0, SellerPending: 1000,
		Status: constant.MarketplaceOrderStatusActive, CreatedTime: base, LastAccrualAt: base,
		ExpiredTime: base + 10000,
	}
	require.NoError(t, db.Create(order).Error)
	require.NoError(t, model.AppendMarketplaceLedger(db, model.MarketplaceLedgerEntry{
		UserId: sellerID, OrderId: order.Id, Type: constant.MarketplaceLedgerTypePending, Amount: order.PaidQuota,
	}))
	transition := func(at int64, status string) {
		t.Helper()
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			lockedListing, err := model.LockMarketplaceListing(tx, listing.Id)
			if err != nil {
				return err
			}
			var lockedChannel model.Channel
			if err := tx.Where("id = ?", channel.Id).First(&lockedChannel).Error; err != nil {
				return err
			}
			if status == constant.MarketplaceListingStatusActive {
				return activateMarketplaceListingAtInTx(tx, lockedListing, &lockedChannel, []string{constant.MarketplaceListingStatusPaused}, at)
			}
			return DeactivateMarketplaceListingAtInTx(tx, lockedListing, &lockedChannel, status, at)
		}))
		listing.Status = status
	}

	transition(base+100, constant.MarketplaceListingStatusPaused)
	assert.Zero(t, accrueMarketplaceTimeOrderBatch(context.Background(), base+200, []model.MarketplaceOrder{*order}),
		"a mapped v0 order must not accrue after its legacy listing pauses")
	paused := reloadOrder(t, order.Id)
	assert.EqualValues(t, 100, paused.ServedSeconds)
	assert.EqualValues(t, 100, paused.RealizedGross)
	assert.EqualValues(t, 900, paused.SellerPending)
	transition(base+300, constant.MarketplaceListingStatusActive)
	assert.Equal(t, 1, accrueMarketplaceTimeOrderBatch(context.Background(), base+400, []model.MarketplaceOrder{*order}))
	resumed := reloadOrder(t, order.Id)
	assert.EqualValues(t, 200, resumed.ServedSeconds, "resume bills service after the boundary without charging the pause")
	assert.EqualValues(t, 200, resumed.RealizedGross)
	assert.EqualValues(t, 800, resumed.SellerPending)
	assertMarketplaceOrderConservation(t, order.Id)
}
