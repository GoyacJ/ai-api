package model

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// marketplaceTestDialects is the database matrix every marketplace fixture is
// exercised on. mysql/postgres subtests skip when their DSN is not configured.
func marketplaceTestDialects() []string {
	return []string{"sqlite", "mysql", "postgres"}
}

// marketplaceTestTables are the tables every marketplace test fixture creates.
func marketplaceTestTables() []any {
	return []any{&MarketplaceListing{}, &MarketplaceOrder{}, &MarketplaceLedger{}, &MarketplaceSellerBalance{}, &MarketplaceDispute{}}
}

// setupMarketplaceTestDB opens a throwaway database on the requested dialect,
// installs the marketplace schema, and swaps the global DB handle for the test.
//
// SQLite gets the production DSN pragmas (busy_timeout + BEGIN IMMEDIATE)
// because the concurrency tests rely on writers serializing instead of failing
// with SQLITE_BUSY_SNAPSHOT.
func setupMarketplaceTestDB(t *testing.T, dialect string) *gorm.DB {
	t.Helper()

	var dialector gorm.Dialector
	switch dialect {
	case "sqlite":
		path := filepath.Join(t.TempDir(), "marketplace.db") +
			"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"
		dialector = sqlite.Open(path)
	case "mysql":
		dsn := os.Getenv("TEST_MYSQL_DSN")
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		dialector = mysql.Open(dsn)
	case "postgres":
		dsn := os.Getenv("TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		dialector = postgres.Open(dsn)
	default:
		t.Fatalf("unsupported dialect %q", dialect)
	}

	// MySQL/PostgreSQL share one server across parallel tests, so isolate this
	// fixture with a table prefix.
	prefix := ""
	if dialect != "sqlite" {
		prefix = fmt.Sprintf("mkt_%d_", os.Getpid())
		prefix = fmt.Sprintf("%s%d_", prefix, testCounter())
	}
	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         logger.Default.LogMode(logger.Silent),
		NamingStrategy: schema.NamingStrategy{TablePrefix: prefix},
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(8)

	previousDB := DB
	previousMainType := currentMainDatabaseType()
	DB = db
	common.SetDatabaseTypes(databaseTypeForDialect(dialect), databaseTypeForDialect(dialect))
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMainType, previousMainType)
		for _, table := range marketplaceTestTables() {
			_ = db.Migrator().DropTable(table)
		}
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, db.AutoMigrate(marketplaceTestTables()...))
	require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}))
	return db
}

func databaseTypeForDialect(dialect string) common.DatabaseType {
	switch dialect {
	case "mysql":
		return common.DatabaseTypeMySQL
	case "postgres":
		return common.DatabaseTypePostgreSQL
	default:
		return common.DatabaseTypeSQLite
	}
}

func currentMainDatabaseType() common.DatabaseType {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return common.DatabaseTypeMySQL
	}
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return common.DatabaseTypePostgreSQL
	}
	return common.DatabaseTypeSQLite
}

var (
	testCounterMu sync.Mutex
	testCounterN  int
)

func testCounter() int {
	testCounterMu.Lock()
	defer testCounterMu.Unlock()
	testCounterN++
	return testCounterN
}

// seedMarketplaceOrder inserts a listing and an active order with the given
// total quota and paid amount, returning the order id.
func seedMarketplaceOrder(t *testing.T, total int64, paid int64, feeRate float64) int {
	t.Helper()
	listing := MarketplaceListing{
		SellerId: 1001, ChannelId: 2001, Title: "t", UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Status: constant.MarketplaceListingStatusActive, FeeRate: feeRate,
	}
	require.NoError(t, DB.Create(&listing).Error)
	order := MarketplaceOrder{
		ListingId: listing.Id, BuyerId: 2001, SellerId: 1001, TokenId: listing.Id + 5000,
		TotalQuota: total, RemainQuota: total, PaidQuota: paid, SellerPending: paid,
		FeeRate: feeRate, Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, DB.Create(&order).Error)
	return order.Id
}

func TestMarketplaceListingSnapshotValidation(t *testing.T) {
	limits := ListingPackageLimits{MaxQuota: 1000, MaxDurationSeconds: 86400}

	models, err := NormalizeListingModels([]MarketplaceModelPrice{
		{Model: " gpt-4o ", InputPrice: 2.5, OutputPrice: 10},
		{Model: "claude-3", InputPrice: 0, OutputPrice: 3},
	})
	require.NoError(t, err)
	require.Len(t, models, 2)
	assert.Equal(t, "claude-3", models[0].Model, "models are sorted and trimmed")
	assert.Equal(t, "gpt-4o", models[1].Model)

	for _, tc := range []struct {
		name   string
		models []MarketplaceModelPrice
	}{
		{"empty", nil},
		{"blank name", []MarketplaceModelPrice{{Model: "  ", InputPrice: 1}}},
		{"duplicate", []MarketplaceModelPrice{{Model: "a", InputPrice: 1}, {Model: "a", InputPrice: 2}}},
		{"negative price", []MarketplaceModelPrice{{Model: "a", InputPrice: -1}}},
	} {
		t.Run("models/"+tc.name, func(t *testing.T) {
			_, err := NormalizeListingModels(tc.models)
			require.Error(t, err)
		})
	}

	packages, err := NormalizeListingPackages([]MarketplacePackage{
		{Id: "p1", Quota: 1000, DurationSeconds: 86400, Price: 900},
	}, limits)
	require.NoError(t, err)
	require.Len(t, packages, 1)

	for _, tc := range []struct {
		name string
		pkg  MarketplacePackage
	}{
		{"empty id", MarketplacePackage{Quota: 1, DurationSeconds: 1}},
		{"zero quota", MarketplacePackage{Id: "p", Quota: 0, DurationSeconds: 1}},
		{"quota over limit", MarketplacePackage{Id: "p", Quota: 1001, DurationSeconds: 1}},
		{"zero duration", MarketplacePackage{Id: "p", Quota: 1}},
		{"duration over limit", MarketplacePackage{Id: "p", Quota: 1, DurationSeconds: 86401}},
		{"negative price", MarketplacePackage{Id: "p", Quota: 1, DurationSeconds: 1, Price: -1}},
	} {
		t.Run("packages/"+tc.name, func(t *testing.T) {
			_, err := NormalizeListingPackages([]MarketplacePackage{tc.pkg}, limits)
			require.Error(t, err)
		})
	}
}

func TestMarketplaceOrderQuotaPreConsumeIsAtomic(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceOrder(t, 100, 100, 0.1)

			// Two concurrent pre-consumes of 60 against a 100 balance: exactly one wins.
			var wg sync.WaitGroup
			results := make([]bool, 2)
			errs := make([]error, 2)
			for i := range results {
				wg.Go(func() {
					results[i], errs[i] = TryConsumeMarketplaceOrderQuota(orderId, 60)
				})
			}
			wg.Wait()

			for _, err := range errs {
				require.NoError(t, err)
			}
			assert.Equal(t, 1, countTrue(results), "exactly one pre-consume may succeed")

			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(40), order.RemainQuota)
			assert.Equal(t, int64(60), order.UsedQuota)
		})
	}
}
func TestMarketplaceOrderSettleAdjustsBalance(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceOrder(t, 100, 100, 0.1)

			applied, shortfall, err := SettleMarketplaceOrderQuota(orderId, 30)
			require.NoError(t, err)
			assert.Equal(t, 30, applied)
			assert.Equal(t, 0, shortfall)

			applied, shortfall, err = SettleMarketplaceOrderQuota(orderId, -10)
			require.NoError(t, err)
			assert.Equal(t, -10, applied)
			assert.Equal(t, 0, shortfall)

			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(80), order.RemainQuota)
			assert.Equal(t, int64(20), order.UsedQuota)
		})
	}
}
func TestMarketplaceOrderSettleClampsOverspendToZero(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceOrder(t, 100, 100, 0.1)

			applied, shortfall, err := SettleMarketplaceOrderQuota(orderId, 150)
			require.NoError(t, err)
			assert.Equal(t, 100, applied, "an overspend may only consume the remaining balance")
			assert.Equal(t, 50, shortfall)

			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Zero(t, order.RemainQuota, "order balance must never go negative")
			assert.Equal(t, int64(100), order.UsedQuota)
		})
	}
}
func TestMarketplaceLedgerConservesOrderValue(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			// paid 1000, total 1000 => quota is 1:1 with paid quota for easy reasoning.
			orderId := seedMarketplaceOrder(t, 1000, 1000, 0.1)
			require.NoError(t, AppendMarketplaceLedger(DB, MarketplaceLedgerEntry{
				UserId: 1001, OrderId: orderId, Type: constant.MarketplaceLedgerTypePending, Amount: 1000,
			}))

			// Settle 600 used: gross 600, fee 60, release 540.
			used := int64(600)
			gross, err := MarketplaceGrossForUsage(1000, 1000, used)
			require.NoError(t, err)
			release, fee, err := MarketplaceSplitGross(gross, 0.1)
			require.NoError(t, err)
			assert.Equal(t, int64(600), gross)
			assert.Equal(t, int64(540), release)
			assert.Equal(t, int64(60), fee)

			applied, _, err := SettleMarketplaceOrderQuota(orderId, int(used))
			require.NoError(t, err)
			require.Equal(t, 600, applied)
			require.NoError(t, AppendMarketplaceLedger(DB, MarketplaceLedgerEntry{
				UserId: 1001, OrderId: orderId, Type: constant.MarketplaceLedgerTypeRelease, Amount: -release,
			}))
			require.NoError(t, AppendMarketplaceLedger(DB, MarketplaceLedgerEntry{
				UserId: 1001, OrderId: orderId, Type: constant.MarketplaceLedgerTypeFee, Amount: -fee,
			}))

			balance, err := GetMarketplaceSellerBalance(1001)
			require.NoError(t, err)
			assert.Equal(t, int64(400), balance.Pending)
			assert.Equal(t, int64(540), balance.Available)

			// refund = floor(paid × remain / total) = floor(1000 × 400 / 1000) = 400
			refund, err := MarketplaceRefundAmount(1000, 400, 1000)
			require.NoError(t, err)
			assert.Equal(t, int64(400), refund)

			// Apply the refund against the remaining pending balance.
			deducted := refund
			if deducted > balance.Pending {
				deducted = balance.Pending
			}
			require.NoError(t, AppendMarketplaceLedger(DB, MarketplaceLedgerEntry{
				UserId: 1001, OrderId: orderId, Type: constant.MarketplaceLedgerTypeRefund, Amount: -deducted,
			}))

			// Rows: pending +1000, release -540, fee -60, refund -400 => pending 0.
			// available = -(release + refund... ) i.e. -(-540) = 540.
			balance, err = GetMarketplaceSellerBalance(1001)
			require.NoError(t, err)
			assert.Zero(t, balance.Pending)
			assert.Equal(t, int64(540), balance.Available)

			// Conservation: paid = pending + released + Σfee + Σrefund
			assert.Equal(t, int64(1000), balance.Pending+balance.Available+60+400)
		})
	}
}
func TestMarketplaceFundReserveLedgerRebuild(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceOrder(t, 500, 500, 0.25)

			entries := []MarketplaceLedgerEntry{
				{UserId: 7, OrderId: orderId, Type: constant.MarketplaceLedgerTypePending, Amount: 500},
				{UserId: 7, OrderId: orderId, Type: constant.MarketplaceLedgerTypeRelease, Amount: -150},
				{UserId: 7, OrderId: orderId, Type: constant.MarketplaceLedgerTypeFee, Amount: -50},
				{UserId: 7, OrderId: orderId, Type: constant.MarketplaceLedgerTypeWithdraw, Amount: -100},
				{UserId: 7, OrderId: orderId, Type: constant.MarketplaceLedgerTypeRefund, Amount: -200},
			}
			for _, entry := range entries {
				require.NoError(t, AppendMarketplaceLedger(DB, entry))
			}

			var rows []MarketplaceLedger
			require.NoError(t, DB.Where("user_id = ?", 7).Order("id ASC").Find(&rows).Error)
			require.Len(t, rows, len(entries))

			// Rebuild both balances from the append-only ledger:
			//   pending   = Σ amount over (pending, release, fee, refund)
			//   available = Σ (-amount) over release  +  Σ amount over withdraw
			var wantPending int64
			var wantAvailable int64
			for _, row := range rows {
				switch row.Type {
				case constant.MarketplaceLedgerTypePending, constant.MarketplaceLedgerTypeFee,
					constant.MarketplaceLedgerTypeRefund:
					wantPending += row.Amount
				case constant.MarketplaceLedgerTypeRelease:
					wantPending += row.Amount
					wantAvailable -= row.Amount
				case constant.MarketplaceLedgerTypeWithdraw:
					wantAvailable += row.Amount
				}
			}

			balance, err := GetMarketplaceSellerBalance(7)
			require.NoError(t, err)
			assert.Equal(t, wantPending, balance.Pending)
			assert.Equal(t, wantAvailable, balance.Available)
			assert.Equal(t, int64(100), balance.Pending)
			assert.Equal(t, int64(50), balance.Available)

			// The final ledger row's snapshot must equal the materialized balance.
			last := rows[len(rows)-1]
			assert.Equal(t, balance.Pending, last.BalancePending)
			assert.Equal(t, balance.Available, last.BalanceAvailable)
		})
	}
}

func countTrue(values []bool) int {
	count := 0
	for _, value := range values {
		if value {
			count++
		}
	}
	return count
}
