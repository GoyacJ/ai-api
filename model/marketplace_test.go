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
	return []any{&MarketplaceListing{}, &MarketplaceOrder{}, &MarketplaceTokenReservation{}, &MarketplaceLedger{}, &MarketplaceSellerBalance{}, &MarketplaceDispute{}}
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

// ---------------------------------------------------------------------------
// 三模式套餐：模式解析与校验
// ---------------------------------------------------------------------------

// TestMarketplacePackageModeResolution covers the legacy read path: a stored
// package without a mode field must be interpreted as quota, and the read-back
// helper must hand every package an explicit mode.
func TestMarketplacePackageModeResolution(t *testing.T) {
	legacy, err := ParseListingPackages(`[{"id":"p1","quota":500,"duration_seconds":3600,"price":400}]`)
	require.NoError(t, err)
	require.Len(t, legacy, 1)
	assert.Empty(t, legacy[0].Mode, "the stored JSON has no mode field")
	assert.Equal(t, constant.MarketplacePackageModeQuota, ResolvePackageMode(legacy[0]),
		"a package without a mode is legacy quota")

	for _, tc := range []struct {
		name string
		pkg  MarketplacePackage
		want string
	}{
		{"empty", MarketplacePackage{Id: "p"}, constant.MarketplacePackageModeQuota},
		{"whitespace", MarketplacePackage{Id: "p", Mode: "  "}, constant.MarketplacePackageModeQuota},
		{"explicit quota", MarketplacePackage{Id: "p", Mode: "quota"}, constant.MarketplacePackageModeQuota},
		{"tokens", MarketplacePackage{Id: "p", Mode: "tokens"}, constant.MarketplacePackageModeTokens},
		{"time", MarketplacePackage{Id: "p", Mode: "time"}, constant.MarketplacePackageModeTime},
		{"unknown is preserved for the validator to reject", MarketplacePackage{Id: "p", Mode: "bytes"}, "bytes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ResolvePackageMode(tc.pkg))
		})
	}
	assert.False(t, constant.IsMarketplacePackageMode("bytes"), "unknown modes are not valid")
	assert.False(t, constant.IsMarketplacePackageMode(""))
	for _, mode := range []string{"quota", "tokens", "time"} {
		assert.True(t, constant.IsMarketplacePackageMode(mode))
	}

	resolved := ResolveListingPackageModes(legacy)
	require.Len(t, resolved, 1)
	assert.Equal(t, constant.MarketplacePackageModeQuota, resolved[0].Mode,
		"the read-back helper writes an explicit mode")
	assert.Empty(t, legacy[0].Mode, "the input slice is not mutated in place")
}

// TestMarketplacePackageModeValidation covers accept/reject per mode, the
// mutual-exclusion rejects, the zero-price time reject and the new limits.
func TestMarketplacePackageModeValidation(t *testing.T) {
	limits := ListingPackageLimits{
		MaxQuota: 1000, MaxDurationSeconds: 86400,
		MaxTokens: 1_000_000, MaxRequestsPerMinute: 600, MaxConcurrency: 10,
	}

	t.Run("accepted", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			pkg  MarketplacePackage
		}{
			{"quota", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1000, DurationSeconds: 86400, Price: 900}},
			{"legacy quota without mode", MarketplacePackage{Id: "p", Quota: 10, DurationSeconds: 60, Price: 5}},
			{"free quota package follows platform config", MarketplacePackage{Id: "p", Mode: "quota", Quota: 10, DurationSeconds: 60, Price: 0}},
			{"tokens", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 1_000_000, Price: 900}},
			{"tokens at the limit", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 1_000_000, Price: 1}},
			{"time with limits", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 3600, Price: 1, MaxRequestsPerMinute: 600, MaxConcurrency: 10}},
			{"time without per-order limits", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 3600, Price: 1}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				normalized, err := NormalizeListingPackages([]MarketplacePackage{tc.pkg}, limits)
				require.NoError(t, err)
				require.Len(t, normalized, 1)
				assert.Equal(t, ResolvePackageMode(tc.pkg), normalized[0].Mode,
					"every normalized package carries an explicit mode")
			})
		}
	})

	t.Run("rejected", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			pkg  MarketplacePackage
		}{
			{"empty id", MarketplacePackage{Mode: "quota", Quota: 1, DurationSeconds: 1}},
			{"duplicate ids are rejected by the caller loop", MarketplacePackage{Id: "", Mode: "tokens", TotalTokens: 1}},
			{"unknown mode", MarketplacePackage{Id: "p", Mode: "bytes", TotalTokens: 1, Price: 1}},
			{"negative price", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 1, Price: -1}},

			// quota
			{"quota/zero quota", MarketplacePackage{Id: "p", Mode: "quota", Quota: 0, DurationSeconds: 1}},
			{"quota/negative quota", MarketplacePackage{Id: "p", Mode: "quota", Quota: -1, DurationSeconds: 1}},
			{"quota/over limit", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1001, DurationSeconds: 1}},
			{"quota/zero duration", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1}},
			{"quota/duration over limit", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1, DurationSeconds: 86401}},
			{"quota/with tokens", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1, DurationSeconds: 1, TotalTokens: 5}},
			{"quota/with rate limit", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1, DurationSeconds: 1, MaxRequestsPerMinute: 1}},
			{"quota/with concurrency", MarketplacePackage{Id: "p", Mode: "quota", Quota: 1, DurationSeconds: 1, MaxConcurrency: 1}},

			// tokens
			{"tokens/zero total", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 0}},
			{"tokens/negative total", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: -1}},
			{"tokens/over limit", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 1_000_001, Price: 1}},
			{"tokens/with quota", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 10, Quota: 100}},
			{"tokens/with duration", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 10, DurationSeconds: 60}},
			{"tokens/with rate limit", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 10, MaxRequestsPerMinute: 1}},
			{"tokens/with concurrency", MarketplacePackage{Id: "p", Mode: "tokens", TotalTokens: 10, MaxConcurrency: 1}},

			// time
			{"time/zero duration", MarketplacePackage{Id: "p", Mode: "time", Price: 1}},
			{"time/zero price", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 60}},
			{"time/duration over limit", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 86401, Price: 1}},
			{"time/with quota", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 60, Price: 1, Quota: 5}},
			{"time/with tokens", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 60, Price: 1, TotalTokens: 5}},
			{"time/rate over limit", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 60, Price: 1, MaxRequestsPerMinute: 601}},
			{"time/concurrency over limit", MarketplacePackage{Id: "p", Mode: "time", DurationSeconds: 60, Price: 1, MaxConcurrency: 11}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := NormalizeListingPackages([]MarketplacePackage{tc.pkg}, limits)
				require.Error(t, err)
			})
		}
	})

	t.Run("duplicate ids", func(t *testing.T) {
		_, err := NormalizeListingPackages([]MarketplacePackage{
			{Id: "p", Mode: "quota", Quota: 1, DurationSeconds: 1},
			{Id: "p", Mode: "tokens", TotalTokens: 1},
		}, limits)
		require.Error(t, err)
	})

	t.Run("mixed modes in one listing are allowed", func(t *testing.T) {
		normalized, err := NormalizeListingPackages([]MarketplacePackage{
			{Id: "legacy", Mode: "quota", Quota: 100, DurationSeconds: 60, Price: 10},
			{Id: "tokens", Mode: "tokens", TotalTokens: 500, Price: 20},
			{Id: "time", Mode: "time", DurationSeconds: 3600, Price: 30, MaxConcurrency: 2},
		}, limits)
		require.NoError(t, err)
		require.Len(t, normalized, 3)
		assert.Equal(t, []string{"quota", "tokens", "time"},
			[]string{normalized[0].Mode, normalized[1].Mode, normalized[2].Mode})
	})
}

// TestMarketplaceOrderModeResolution covers the order read path: a historical
// order without a mode is interpreted as quota, and nil is tolerated.
func TestMarketplaceOrderModeResolution(t *testing.T) {
	assert.Equal(t, constant.MarketplacePackageModeQuota, MarketplaceOrderMode(nil),
		"nil must not panic and reads as legacy quota")
	assert.Equal(t, constant.MarketplacePackageModeQuota, MarketplaceOrderMode(&MarketplaceOrder{}))
	assert.Equal(t, constant.MarketplacePackageModeQuota, ResolveMarketplaceOrderMode(&MarketplaceOrder{Mode: " "}))
	assert.Equal(t, constant.MarketplacePackageModeTokens, MarketplaceOrderMode(&MarketplaceOrder{Mode: "tokens"}))
	assert.Equal(t, constant.MarketplacePackageModeTime, ResolveMarketplaceOrderMode(&MarketplaceOrder{Mode: "time"}))
}

// seedMarketplaceTokenOrder inserts a tokens-mode order with the given total.
func seedMarketplaceTokenOrder(t *testing.T, total int64) int {
	t.Helper()
	listing := MarketplaceListing{
		SellerId: 1001, ChannelId: 3001, Title: "tok", UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Status: constant.MarketplaceListingStatusActive, FeeRate: 0.1,
	}
	require.NoError(t, DB.Create(&listing).Error)
	order := MarketplaceOrder{
		ListingId: listing.Id, BuyerId: 2001, SellerId: 1001, TokenId: listing.Id + 9000,
		Mode: constant.MarketplacePackageModeTokens,
		// PackageSnapshot is what MarketplaceOrderDurationSeconds reads; a tokens
		// package has no duration, and the order must not gain one implicitly.
		PackageSnapshot: `{"id":"p1","mode":"tokens","total_tokens":100,"price":100}`,
		ModelsSnapshot:  `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		TotalTokens:     total, RemainingTokens: total,
		PaidQuota: 100, SellerPending: 100, FeeRate: 0.1,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, DB.Create(&order).Error)
	return order.Id
}

// seedMarketplaceTimeOrder inserts a time-mode order with the given duration.
func seedMarketplaceTimeOrder(t *testing.T, durationSeconds int64) int {
	t.Helper()
	listing := MarketplaceListing{
		SellerId: 1001, ChannelId: 4001, Title: "tm", UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Status: constant.MarketplaceListingStatusActive, FeeRate: 0.1,
	}
	require.NoError(t, DB.Create(&listing).Error)
	order := MarketplaceOrder{
		ListingId: listing.Id, BuyerId: 2001, SellerId: 1001, TokenId: listing.Id + 9000,
		Mode:            constant.MarketplacePackageModeTime,
		PackageSnapshot: `{"id":"p1","mode":"time","duration_seconds":3600,"price":100,"max_requests_per_minute":60,"max_concurrency":2}`,
		ModelsSnapshot:  `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		PaidQuota:       100, SellerPending: 100, FeeRate: 0.1, ExpiredTime: common.GetTimestamp() + durationSeconds,
		MaxRequestsPerMinute: 60, MaxConcurrency: 2,
		Status: constant.MarketplaceOrderStatusActive,
	}
	require.NoError(t, DB.Create(&order).Error)
	return order.Id
}

// TestMarketplaceOrderIdempotencyKeyIndex covers the schema contract behind
// "a client retry must not double-charge": the (buyer_id, idempotency_key)
// unique index must reject a replay while still allowing many orders without a
// key. NULL semantics differ subtly between the three engines, so this runs on
// the full matrix, and AutoMigrate is run a second time to prove idempotency.
func TestMarketplaceOrderIdempotencyKeyIndex(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			// A second AutoMigrate must not fail or drop the index.
			require.NoError(t, db.AutoMigrate(marketplaceTestTables()...))

			require.True(t, db.Migrator().HasIndex(&MarketplaceOrder{}, "idx_mkt_order_buyer_idem"),
				"the idempotency unique index must exist after AutoMigrate")

			// TokenId is unique, so each fixture order needs its own token id.
			tokenId := 0
			newOrder := func(key *string) *MarketplaceOrder {
				tokenId++
				return &MarketplaceOrder{
					ListingId: 1, BuyerId: 4242, SellerId: 999, TokenId: tokenId,
					IdempotencyKey:  key,
					Mode:            constant.MarketplacePackageModeTokens,
					PackageSnapshot: `{"id":"p","mode":"tokens","total_tokens":10,"price":1}`,
					ModelsSnapshot:  `[{"model":"m","input_price":1,"output_price":1}]`,
					TotalTokens:     10, RemainingTokens: 10,
					Status: constant.MarketplaceOrderStatusActive,
				}
			}

			// Many keyless orders per buyer must stay legal: the unique index has to
			// tolerate repeated NULLs on every engine.
			for range 2 {
				require.NoError(t, DB.Create(newOrder(nil)).Error,
					"buyers must be able to buy repeatedly without supplying a key")
			}

			key := "retry-key-1"
			require.NoError(t, DB.Create(newOrder(&key)).Error)

			// The same (buyer, key) pair must be rejected: this is what stops a
			// client retry from creating a second order.
			require.Error(t, DB.Create(newOrder(&key)).Error,
				"a replayed idempotency key must violate the unique index")

			// The same key from another buyer is a different order and stays legal.
			other := newOrder(&key)
			other.BuyerId = 4243
			require.NoError(t, DB.Create(other).Error)

			var count int64
			require.NoError(t, DB.Model(&MarketplaceOrder{}).Where("buyer_id = ?", 4242).Count(&count).Error)
			assert.Equal(t, int64(3), count, "the rejected replay must not have been inserted")
		})
	}
}

func TestMarketplaceTokenOrderBalanceInvariant(t *testing.T) {
	assert.False(t, MarketplaceTokenOrderBalanced(nil), "nil is not balanced")
	// Non-tokens orders are out of scope and must not be reported as broken.
	assert.True(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{Mode: constant.MarketplacePackageModeQuota}))
	assert.True(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{Mode: constant.MarketplacePackageModeTime}))
	assert.True(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{
		Mode: constant.MarketplacePackageModeTokens, TotalTokens: 10, RemainingTokens: 4, ReservedTokens: 3, UsedTokens: 3,
	}))
	assert.False(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{
		Mode: constant.MarketplacePackageModeTokens, TotalTokens: 10, RemainingTokens: 5, ReservedTokens: 3, UsedTokens: 3,
	}), "a broken identity must be detected")
	assert.False(t, MarketplaceTokenOrderBalanced(&MarketplaceOrder{
		Mode: constant.MarketplacePackageModeTokens, TotalTokens: 10, RemainingTokens: -1, ReservedTokens: 8, UsedTokens: 3,
	}), "negative counters are never balanced")
}

func TestMarketplaceTokenReserveRelease(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceTokenOrder(t, 100)

			// Reserve moves remaining -> reserved and keeps the invariant.
			reserved, err := TryReserveMarketplaceOrderTokens(orderId, 30)
			require.NoError(t, err)
			require.True(t, reserved)
			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(70), order.RemainingTokens)
			assert.Equal(t, int64(30), order.ReservedTokens)
			assert.Zero(t, order.UsedTokens)
			assert.True(t, MarketplaceTokenOrderBalanced(order))

			// over-reserve is refused without touching any counter.
			reserved, err = TryReserveMarketplaceOrderTokens(orderId, 71)
			require.NoError(t, err)
			assert.False(t, reserved, "a reservation above the remaining balance must be refused")
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(70), order.RemainingTokens)
			assert.Equal(t, int64(30), order.ReservedTokens)

			// Settle 30 reserved with 20 used: 20 used, 10 back to remaining.
			shortfall, err := ReleaseMarketplaceOrderTokens(orderId, 30, 20)
			require.NoError(t, err)
			assert.Zero(t, shortfall)
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(80), order.RemainingTokens)
			assert.Zero(t, order.ReservedTokens)
			assert.Equal(t, int64(20), order.UsedTokens)
			assert.True(t, MarketplaceTokenOrderBalanced(order))

			// Negative inputs are rejected, never clamped.
			_, err = ReleaseMarketplaceOrderTokens(orderId, -1, 0)
			require.Error(t, err)
			_, err = ReleaseMarketplaceOrderTokens(orderId, 1, -1)
			require.Error(t, err)
			_, err = TryReserveMarketplaceOrderTokens(orderId, -1)
			require.Error(t, err)
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(80), order.RemainingTokens, "a rejected call must not move counters")
			assert.Equal(t, int64(20), order.UsedTokens)

			// Settling more than is reserved is rejected (it must go through the
			// documented over-usage path, which reports a shortfall instead).
			_, err = ReleaseMarketplaceOrderTokens(orderId, 10, 11)
			require.Error(t, err)
			// Settling a reservation the order never held is rejected.
			_, err = ReleaseMarketplaceOrderTokens(orderId, 5, 1)
			require.Error(t, err)
		})
	}
}

// TestMarketplaceTokenReleaseOverUsageShortfall covers the one documented
// soft-landing: upstream usage above the reservation consumes the remaining
// balance and reports what could not be collected.
func TestMarketplaceTokenReleaseOverUsageShortfall(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceTokenOrder(t, 100)

			reserved, err := TryReserveMarketplaceOrderTokens(orderId, 10)
			require.NoError(t, err)
			require.True(t, reserved)

			// Upstream reports 50 tokens but only 10 were reserved: the extra 40 is
			// taken from the remaining 90, no shortfall and no negative counter.
			shortfall, err := ReleaseMarketplaceOrderTokens(orderId, 10, 50)
			require.NoError(t, err)
			assert.Zero(t, shortfall)
			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(50), order.RemainingTokens)
			assert.Equal(t, int64(50), order.UsedTokens)
			assert.Zero(t, order.ReservedTokens)
			assert.True(t, MarketplaceTokenOrderBalanced(order))

			// Now the order has 45 remaining + 5 freshly reserved = 50 collectable
			// tokens, and upstream reports 200. The uncollected 150 is reported and
			// the balance lands exactly on zero.
			reserved, err = TryReserveMarketplaceOrderTokens(orderId, 5)
			require.NoError(t, err)
			require.True(t, reserved)
			shortfall, err = ReleaseMarketplaceOrderTokens(orderId, 5, 200)
			require.NoError(t, err)
			assert.Equal(t, 150, shortfall, "the uncollected excess must be reported for audit")
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Zero(t, order.RemainingTokens, "the balance must never go negative")
			assert.Zero(t, order.ReservedTokens)
			assert.Equal(t, int64(100), order.UsedTokens,
				"used tokens count what was actually collected, not the raw upstream claim")
			assert.True(t, MarketplaceTokenOrderBalanced(order))
		})
	}
}

// TestMarketplaceTokenReserveIsConcurrencySafe proves two concurrent
// reservations cannot both pass the affordability check.
func TestMarketplaceTokenReserveIsConcurrencySafe(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceTokenOrder(t, 100)

			var wg sync.WaitGroup
			results := make([]bool, 2)
			errs := make([]error, 2)
			for i := range results {
				wg.Go(func() {
					results[i], errs[i] = TryReserveMarketplaceOrderTokens(orderId, 60)
				})
			}
			wg.Wait()
			for _, err := range errs {
				require.NoError(t, err)
			}
			assert.Equal(t, 1, countTrue(results), "exactly one concurrent reservation may succeed")

			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(40), order.RemainingTokens)
			assert.Equal(t, int64(60), order.ReservedTokens)
			assert.True(t, MarketplaceTokenOrderBalanced(order))
		})
	}
}

// TestMarketplaceTokenFunctionsRejectNonTokensOrders proves the token helpers
// refuse to touch quota/time orders instead of silently corrupting them.
func TestMarketplaceTokenFunctionsRejectNonTokensOrders(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			quotaOrderId := seedMarketplaceOrder(t, 100, 100, 0.1)

			reserved, err := TryReserveMarketplaceOrderTokens(quotaOrderId, 10)
			require.NoError(t, err)
			assert.False(t, reserved, "a quota order must not accept a token reservation")

			_, err = ReleaseMarketplaceOrderTokens(quotaOrderId, 0, 0)
			require.Error(t, err, "settling tokens on a quota order is a caller error")
			require.ErrorIs(t, err, errMarketplaceOrderNotTokens)

			timeOrderId := seedMarketplaceTimeOrder(t, 3600)
			reserved, err = TryReserveMarketplaceOrderTokens(timeOrderId, 10)
			require.NoError(t, err)
			assert.False(t, reserved, "a time order has no token balance to reserve")
			_, err = ReleaseMarketplaceOrderTokens(timeOrderId, 0, 0)
			require.Error(t, err)

			// The quota helpers must likewise refuse the tokens order.
			consumed, err := TryConsumeMarketplaceOrderQuota(seedMarketplaceTokenOrder(t, 100), 10)
			require.NoError(t, err)
			assert.False(t, consumed, "a tokens order must not be charged quota")
		})
	}
}

func TestPackagePlanLegacyChannelGroupDefault(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			if dialect == "postgres" {
				// The released schema supplied this default. Reconcile it before
				// AutoMigrate, without changing historical group values.
				stmt := &gorm.Statement{DB: db}
				require.NoError(t, stmt.Parse(&Channel{}))
				require.NoError(t, db.Exec("ALTER TABLE "+stmt.Quote(stmt.Table)+` ALTER COLUMN "group" SET DEFAULT 'default'`).Error)
			}
			legacy := Channel{Group: "default", OwnerUserId: 0}
			require.NoError(t, db.Create(&legacy).Error)
			for range 2 {
				require.NoError(t, MigrateLegacyChannelGroupDefault(db))
				require.NoError(t, db.AutoMigrate(&Channel{}))
			}
			personal := Channel{OwnerUserId: 7, ResourceScope: "personal", Group: ""}
			require.NoError(t, db.Create(&personal).Error)
			var stored Channel
			require.NoError(t, db.First(&stored, "id = ?", personal.Id).Error)
			assert.Empty(t, stored.Group, "empty personal group must not become a sentinel or legacy default")
			require.NoError(t, db.First(&legacy, "id = ?", legacy.Id).Error)
			assert.Equal(t, "default", legacy.Group)
			if dialect == "postgres" {
				columns, err := db.Migrator().ColumnTypes(&Channel{})
				require.NoError(t, err)
				for _, column := range columns {
					if column.Name() == "group" {
						_, hasDefault := column.DefaultValue()
						assert.False(t, hasDefault)
					}
				}
			}
		})
	}
}

// TestPackagePlanLegacyMigration protects the persisted mapping, historical
// billing version, opaque package ID matching and all three entitlement units.
func TestPackagePlanLegacyMigration(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			if dialect == "sqlite" {
				var version string
				require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
				t.Logf("SQLite actual GORM engine version: %s", version)
			}
			require.NoError(t, db.AutoMigrate(&SubscriptionPlan{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&SubscriptionPlan{})) })
			channel := Channel{OwnerUserId: 1001, Models: "a,b"}
			require.NoError(t, db.Create(&channel).Error)
			listing := MarketplaceListing{SellerId: 1001, ChannelId: channel.Id, Title: "Legacy", Description: "description",
				UpstreamMode: "official", Status: "active", Models: `[{"model":"a","input_price":0,"output_price":3},{"model":"b","input_price":1,"output_price":2}]`,
				Packages: `[{"id":"q","quota":5000000,"duration_seconds":3600,"price":1250000},{"id":"t","mode":"tokens","total_tokens":777,"price":1000000},{"id":"s","mode":"time","duration_seconds":1800,"price":500000,"max_requests_per_minute":20,"max_concurrency":2}]`}
			require.NoError(t, db.Create(&listing).Error)
			order := MarketplaceOrder{ListingId: listing.Id, SellerId: 1001, BuyerId: 2001, TokenId: 123,
				PackageSnapshot: `{"id":"t","mode":"tokens","total_tokens":999,"price":17}`, ModelsSnapshot: `[{"model":"old","input_price":2,"output_price":5}]`,
				Mode: "tokens", TotalTokens: 999, RemainingTokens: 700, ReservedTokens: 19, UsedTokens: 280, ReservedAt: 1234,
				PaidQuota: 17, SellerPending: 10, SellerReleased: 5, FeeRate: 0.1, Status: "active", AccrualStoppedAt: 123}
			require.NoError(t, db.Create(&order).Error)
			before := order
			newOrder := MarketplaceOrder{ListingId: 0, SellerId: 1001, BuyerId: 2001, TokenId: 124, SnapshotVersion: 1, ChannelId: channel.Id}
			require.NoError(t, db.Create(&newOrder).Error)
			report, err := MigrateLegacyPackagePlansWithReport(db)
			require.NoError(t, err)
			assert.Empty(t, report.Issues)
			assert.Equal(t, 3, report.CreatedPlans)
			assert.Equal(t, 1, report.LinkedOrders)
			var plans []SubscriptionPlan
			require.NoError(t, db.Where("legacy_listing_id = ?", listing.Id).Order("id").Find(&plans).Error)
			require.Len(t, plans, 3)
			assert.Equal(t, "q", *plans[0].LegacyPackageId)
			assert.Equal(t, 2.5, plans[0].PriceAmount)
			assert.Equal(t, int64(1250000), *plans[0].LegacyPriceQuota)
			assert.Equal(t, int64(5000000), plans[0].TotalAmount)
			assert.Equal(t, int64(3600), plans[0].CustomSeconds)
			assert.Equal(t, listing.Models, plans[0].LegacyPricing)
			assert.JSONEq(t, `["a","b"]`, plans[0].Models)
			assert.JSONEq(t, `["chat_completions","completions","responses"]`, plans[0].Endpoints)
			assert.Equal(t, int64(777), plans[1].TotalTokens)
			assert.Zero(t, plans[1].CustomSeconds)
			assert.Zero(t, plans[1].TotalAmount)
			assert.Equal(t, 20, plans[2].MaxRequestsPerMinute)
			assert.Equal(t, 2, plans[2].MaxConcurrency)
			for _, plan := range plans {
				assert.Equal(t, 1001, plan.OwnerUserId)
				assert.Equal(t, channel.Id, plan.ChannelId)
				assert.Equal(t, "channel", plan.ServiceScope)
				assert.Equal(t, PlanPublicationPublished, plan.PublicationStatus)
				assert.Equal(t, PlanFulfillmentActive, plan.FulfillmentStatus)
				assert.Equal(t, float64(1), plan.BillingMultiplier)
			}
			require.NoError(t, db.First(&order, "id = ?", order.Id).Error)
			assert.Equal(t, plans[1].Id, order.SubscriptionPlanId, "match snapshot ID, never first package or mutable quantities")
			assert.Equal(t, channel.Id, order.ChannelId)
			before.SubscriptionPlanId, before.ChannelId = order.SubscriptionPlanId, order.ChannelId
			assert.Equal(t, before, order, "no financial, runtime, or snapshot-version rewriting")
			// An operator edit between startups must survive and not reactivate.
			require.NoError(t, db.Model(&plans[0]).Updates(map[string]any{"title": "edited", "fulfillment_status": PlanFulfillmentSuspended}).Error)
			report, err = MigrateLegacyPackagePlansWithReport(db)
			require.NoError(t, err)
			assert.Zero(t, report.CreatedPlans)
			assert.Zero(t, report.LinkedOrders)
			require.NoError(t, db.First(&plans[0], "id = ?", plans[0].Id).Error)
			assert.Equal(t, "edited", plans[0].Title)
			assert.Equal(t, PlanFulfillmentSuspended, plans[0].FulfillmentStatus)
			var unchanged MarketplaceOrder
			require.NoError(t, db.First(&unchanged, "id = ?", newOrder.Id).Error)
			assert.Equal(t, newOrder, unchanged)
			var count int64
			require.NoError(t, db.Model(&MarketplaceListing{}).Count(&count).Error)
			assert.Equal(t, int64(1), count, "listing-zero orders must not create shadow listings")
			// Unique legacy mapping plus nullable references for all native plans.
			duplicate := plans[0]
			duplicate.Id = 0
			require.Error(t, db.Create(&duplicate).Error)
			for range 2 {
				require.NoError(t, db.Create(&SubscriptionPlan{Title: "native"}).Error)
			}
			// Later corruption closes stale migrated sales without changing
			// legacy runtime or reinterpreting an existing order.
			require.NoError(t, db.Model(&listing).Update("endpoints", "{").Error)
			report, err = MigrateLegacyPackagePlansWithReport(db)
			require.NoError(t, err)
			assert.Len(t, report.Issues, 2)
			require.NoError(t, db.Where("legacy_listing_id = ?", listing.Id).Find(&plans).Error)
			for _, plan := range plans {
				assert.Equal(t, PlanPublicationUnpublished, plan.PublicationStatus)
				assert.Equal(t, PlanFulfillmentSuspended, plan.FulfillmentStatus)
				assert.False(t, plan.Enabled)
			}
			require.NoError(t, db.First(&order, "id = ?", order.Id).Error)
			assert.Equal(t, before, order)
			require.NoError(t, db.First(&listing, "id = ?", listing.Id).Error)
			assert.Equal(t, "active", listing.Status)
		})
	}
}

func TestPackagePlanLegacyMigrationStatesAndFailClosed(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			if dialect == "sqlite" {
				var version string
				require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
				t.Logf("SQLite actual GORM engine version: %s", version)
			}
			require.NoError(t, db.AutoMigrate(&SubscriptionPlan{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&SubscriptionPlan{})) })
			for _, tc := range []struct{ status, publication, fulfillment string }{
				{"paused", PlanPublicationUnpublished, PlanFulfillmentSuspended},
				{"disputed", PlanPublicationUnpublished, PlanFulfillmentSuspended},
				{"banned", PlanPublicationUnpublished, PlanFulfillmentBanned},
				{"draft", PlanPublicationDraft, PlanFulfillmentSuspended},
			} {
				channel := Channel{OwnerUserId: 1001}
				require.NoError(t, db.Create(&channel).Error)
				listing := MarketplaceListing{SellerId: 1001, ChannelId: channel.Id, Title: tc.status, Status: tc.status, PausedTime: 4321,
					UpstreamMode: "official", Models: `[{"model":"a","input_price":1,"output_price":2}]`,
					Packages: `[{"id":"p","quota":10,"duration_seconds":60,"price":1}]`}
				require.NoError(t, db.Create(&listing).Error)
			}
			report, err := MigrateLegacyPackagePlansWithReport(db)
			require.NoError(t, err)
			assert.Empty(t, report.Issues)
			assert.Equal(t, 4, report.CreatedPlans)
			var plans []SubscriptionPlan
			require.NoError(t, db.Order("id").Find(&plans).Error)
			for i, expected := range []string{PlanFulfillmentSuspended, PlanFulfillmentSuspended, PlanFulfillmentBanned, PlanFulfillmentSuspended} {
				assert.Equal(t, expected, plans[i].FulfillmentStatus)
				assert.Equal(t, "legacy_listing", plans[i].FulfillmentSuspensionReason)
				assert.False(t, plans[i].Enabled)
				assert.Equal(t, int64(4321), plans[i].FulfillmentStoppedAt)
			}
			assert.Equal(t, PlanPublicationUnpublished, plans[0].PublicationStatus)
			assert.Equal(t, PlanPublicationUnpublished, plans[2].PublicationStatus)
			assert.Equal(t, PlanPublicationDraft, plans[3].PublicationStatus)
			// No guessing when a package was removed, JSON is corrupt, an ID
			// only differs in case, or the source listing disappeared.
			for i, snapshot := range []string{`{"id":"removed"}`, `{`, `{"id":"P"}`} {
				require.NoError(t, db.Create(&MarketplaceOrder{ListingId: 1, SellerId: 1001, TokenId: 100 + i, PackageSnapshot: snapshot}).Error)
			}
			require.NoError(t, db.Create(&MarketplaceOrder{ListingId: 999999, SellerId: 1001, TokenId: 200, PackageSnapshot: `{"id":"p"}`}).Error)
			for _, corruption := range []string{"pricing", "endpoints", "duplicate package", "ownership"} {
				channel := Channel{OwnerUserId: 1001}
				require.NoError(t, db.Create(&channel).Error)
				listing := MarketplaceListing{SellerId: 1001, ChannelId: channel.Id, Title: corruption, Status: "active", UpstreamMode: "official",
					Models: `[{"model":"a","input_price":1,"output_price":2}]`, Packages: `[{"id":"p","quota":10,"duration_seconds":60,"price":1}]`}
				switch corruption {
				case "pricing":
					listing.Models = "null"
				case "endpoints":
					listing.Endpoints = "{"
				case "duplicate package":
					listing.Packages = `[{"id":"p","quota":10,"duration_seconds":60,"price":1},{"id":"p","quota":20,"duration_seconds":60,"price":2}]`
				case "ownership":
					listing.SellerId = 1002
				}
				require.NoError(t, db.Create(&listing).Error)
			}
			report, err = MigrateLegacyPackagePlansWithReport(db)
			require.NoError(t, err)
			assert.Len(t, report.Issues, 8)
			assert.Zero(t, report.CreatedPlans)
			assert.Zero(t, report.LinkedOrders)
			var linked int64
			require.NoError(t, db.Model(&MarketplaceOrder{}).Where("subscription_plan_id <> 0 OR channel_id <> 0").Count(&linked).Error)
			assert.Zero(t, linked)
		})
	}
}

func TestSubscriptionPlanModelIndexIsExactAndIdempotent(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			require.NoError(t, db.AutoMigrate(&SubscriptionPlan{}, &SubscriptionPlanModel{}))
			plan := SubscriptionPlan{
				ServiceScope: SubscriptionServiceChannel, OwnerUserId: 42,
				PublicationStatus: PlanPublicationPublished, Models: `["Foo","foo","a\"b","wild_%","模型"]`,
			}
			require.NoError(t, db.Create(&plan).Error)

			first, err := MigrateSubscriptionPlanModelIndex(db)
			require.NoError(t, err)
			assert.Equal(t, 1, first.IndexedPlans)
			assert.Empty(t, first.Issues)
			second, err := MigrateSubscriptionPlanModelIndex(db)
			require.NoError(t, err)
			assert.Equal(t, 1, second.IndexedPlans)
			assert.Empty(t, second.Issues)

			for _, name := range []string{"Foo", "foo", `a"b`, "wild_%", "模型"} {
				var found int64
				require.NoError(t, db.Model(&SubscriptionPlanModel{}).
					Where("plan_id = ? AND model_key = ?", plan.Id, SubscriptionPlanModelKey(name)).Count(&found).Error)
				assert.EqualValues(t, 1, found, "exact model %q is indexed", name)
			}

			var collision int64
			require.NoError(t, db.Model(&SubscriptionPlanModel{}).
				Where("plan_id = ? AND model_key IN ?", plan.Id, []string{SubscriptionPlanModelKey("Foo"), SubscriptionPlanModelKey("foo")}).
				Count(&collision).Error)
			assert.EqualValues(t, 2, collision, "model-key hashing preserves case-sensitive identity across SQL collations")

			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return ReplaceSubscriptionPlanModels(tx, plan.Id, []string{"replacement", "模型"})
			}))
			var rows []SubscriptionPlanModel
			require.NoError(t, db.Where("plan_id = ?", plan.Id).Order("model_name").Find(&rows).Error)
			require.Len(t, rows, 2)
			assert.Equal(t, []string{"replacement", "模型"}, []string{rows[0].ModelName, rows[1].ModelName})
		})
	}
}

func TestMarketplaceAccrueServedSeconds(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupMarketplaceTestDB(t, dialect)
			orderId := seedMarketplaceTimeOrder(t, 3600)
			base := common.GetTimestamp()

			// First accrual advances both counters.
			require.NoError(t, AccrueMarketplaceServedSeconds(orderId, 60, base))
			order, err := GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(60), order.ServedSeconds)
			assert.Equal(t, base, order.LastAccrualAt)

			// Replaying the same timestamp is a no-op: repeated tasks cannot
			// double-count the same interval.
			require.NoError(t, AccrueMarketplaceServedSeconds(orderId, 60, base))
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(60), order.ServedSeconds, "a repeated accrual must not count twice")

			// An out-of-order (earlier) timestamp is also a no-op.
			require.NoError(t, AccrueMarketplaceServedSeconds(orderId, 60, base-10))
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(60), order.ServedSeconds)
			assert.Equal(t, base, order.LastAccrualAt, "time must only move forward")

			// A zero-delta advance still moves the timestamp: a paused interval is
			// not billed later.
			require.NoError(t, AccrueMarketplaceServedSeconds(orderId, 0, base+30))
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(60), order.ServedSeconds)
			assert.Equal(t, base+30, order.LastAccrualAt)

			// ServedSeconds is capped by the package duration (3600).
			require.NoError(t, AccrueMarketplaceServedSeconds(orderId, 99_999, base+60))
			order, err = GetMarketplaceOrderById(orderId)
			require.NoError(t, err)
			assert.Equal(t, int64(3600), order.ServedSeconds, "the package duration is a hard cap")
			assert.True(t, MarketplaceTokenOrderBalanced(order), "time orders are out of the token invariant")

			// Negative deltas and invalid timestamps are rejected.
			require.ErrorIs(t, AccrueMarketplaceServedSeconds(orderId, -1, base+120), ErrMarketplaceSettlementInput)
			require.ErrorIs(t, AccrueMarketplaceServedSeconds(orderId, 1, 0), ErrMarketplaceSettlementInput)

			// Time accrual refuses a tokens order.
			require.Error(t, AccrueMarketplaceServedSeconds(seedMarketplaceTokenOrder(t, 100), 10, base+1))
		})
	}
}

// newPlanColumns are the SubscriptionPlan fields added with the package editor
// rework; the migration test removes them to reproduce a pre-rework database.
var newPlanColumns = []string{"ModelPrices", "ServiceStartTime", "ServiceEndTime", "Quantity", "CoverImage"}

// openUnprefixedMarketplaceDB mirrors setupMarketplaceTestDB but keeps the real
// table and index names, because MigratePackagePlanColumns creates indexes by
// their production names and a test table prefix would rename them.
func openUnprefixedMarketplaceDB(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var dialector gorm.Dialector
	switch dialect {
	case "sqlite":
		dialector = sqlite.Open(filepath.Join(t.TempDir(), "plan-migration.db"))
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
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previousDB, previousMainType := DB, currentMainDatabaseType()
	DB = db
	common.SetDatabaseTypes(databaseTypeForDialect(dialect), databaseTypeForDialect(dialect))
	t.Cleanup(func() {
		DB = previousDB
		common.SetDatabaseTypes(previousMainType, previousMainType)
		_ = db.Migrator().DropTable(&SubscriptionPlan{}, &SubscriptionPlanModel{})
		require.NoError(t, sqlDB.Close())
	})
	return db
}

// TestPackagePlanColumnsMigrateOnEveryDialect proves the new plan columns are
// added to a database created before they existed, idempotently, and that the
// old rows keep their data and default to "no window, no cover, no quantity".
func TestPackagePlanColumnsMigrateOnEveryDialect(t *testing.T) {
	for _, dialect := range marketplaceTestDialects() {
		t.Run(dialect, func(t *testing.T) {
			db := openUnprefixedMarketplaceDB(t, dialect)
			legacy := SubscriptionPlan{
				ServiceScope: SubscriptionServiceChannel, OwnerUserId: 7, ChannelId: 3,
				Title: "Legacy plan", Models: `["gpt-4o"]`, Endpoints: `["chat_completions"]`,
				Mode: "quota", TotalAmount: 100, CustomSeconds: 3600, PriceAmount: 1, Currency: "USD",
				PublicationStatus: PlanPublicationPublished,
			}
			// Create the historical shape: the new columns do not exist yet, so the
			// row is written through the migrated table and the columns dropped.
			require.NoError(t, db.AutoMigrate(&SubscriptionPlan{}))
			// MySQL keeps an index when its column is dropped only if other
			// columns still use it, so drop the indexes the migration recreates
			// before the columns; the migration must restore both.
			for _, index := range []string{"idx_subscription_plans_owner_user_id", "idx_subscription_plans_channel_id"} {
				if db.Migrator().HasIndex(&SubscriptionPlan{}, index) {
					require.NoError(t, db.Migrator().DropIndex(&SubscriptionPlan{}, index))
				}
			}
			for _, column := range newPlanColumns {
				require.NoError(t, db.Migrator().DropColumn(&SubscriptionPlan{}, column))
			}
			require.NoError(t, db.Omit(newPlanColumns...).Create(&legacy).Error)

			require.NoError(t, MigratePackagePlanColumns(db))
			require.NoError(t, MigratePackagePlanColumns(db), "migration is idempotent")

			var migrated SubscriptionPlan
			require.NoError(t, db.First(&migrated, legacy.Id).Error)
			assert.Equal(t, "Legacy plan", migrated.Title)
			assert.EqualValues(t, 100, migrated.TotalAmount)
			assert.Zero(t, migrated.ServiceStartTime)
			assert.Zero(t, migrated.ServiceEndTime)
			assert.Zero(t, migrated.Quantity)
			assert.Empty(t, migrated.ModelPrices)
			assert.Empty(t, migrated.CoverImage)
			// Legacy plans without a window stay purchasable.
			assert.True(t, migrated.PlanServiceWindowActive(common.GetTimestamp()))
		})
	}
}
