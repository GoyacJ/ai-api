package service

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// Package purchases use the new plan and personal-pricing schema, not legacy
// listing fixtures. Each dialect has isolated tables and real transactions.
func setupPackageMarketplaceDB(t *testing.T, dialect string) {
	t.Helper()
	var dialector gorm.Dialector
	prefix := fmt.Sprintf("pkgpurchase_%d_", os.Getpid())
	switch dialect {
	case "sqlite":
		dialector = sqlite.Open(filepath.Join(t.TempDir(), "purchase.db") + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate")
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
	}
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	versionQuery := "SELECT VERSION()"
	if dialect == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	var serverVersion string
	require.NoError(t, db.Raw(versionQuery).Scan(&serverVersion).Error)
	t.Logf("database version: %s", serverVersion)
	if dialect == "sqlite" {
		sqlDB.SetMaxOpenConns(1)
	} else {
		// Do not serialize the FOR UPDATE matrix on a one-connection pool.
		sqlDB.SetMaxOpenConns(8)
	}
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain := common.MainDatabaseType()
	previousRedis, previousBatch := common.RedisEnabled, common.BatchUpdateEnabled
	previousUnit, previousSecret := common.QuotaPerUnit, common.CryptoSecret
	settings := marketplace_setting.GetMarketplaceSetting()
	previousSettings := *settings
	*settings = marketplace_setting.MarketplaceSetting{
		Enabled: true, PurchasesEnabled: true, FeeRate: 0.1,
		MaxPackageQuota: 1_000_000_000, MaxPackageTokens: 1_000_000,
		MaxPackageDurationSeconds: 86400, MaxPackageRequestsPerMinute: 600, MaxPackageMaxConcurrency: 10,
	}
	model.DB, model.LOG_DB = db, db
	common.SetMainDatabaseType(databaseTypeOf(dialect))
	model.ConfigureCommonColumns()
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	common.QuotaPerUnit, common.CryptoSecret = 500_000, "package-marketplace-test-secret"
	tables := []any{&model.SubscriptionPlan{}, &model.UserModelPricing{}, &model.User{}, &model.Channel{}, &model.MarketplaceOrder{}, &model.Token{}, &model.MarketplaceLedger{}, &model.MarketplaceSellerBalance{}, &model.MarketplaceTokenReservation{}}
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetMainDatabaseType(previousMain)
		model.ConfigureCommonColumns()
		common.RedisEnabled, common.BatchUpdateEnabled = previousRedis, previousBatch
		common.QuotaPerUnit, common.CryptoSecret = previousUnit, previousSecret
		*settings = previousSettings
		for _, table := range tables {
			require.NoError(t, db.Migrator().DropTable(table))
		}
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(tables...))
}

type packageMarketplaceFixture struct {
	seller  *model.User
	buyer   *model.User
	channel *model.Channel
	plan    *model.SubscriptionPlan
}

func seedPackageMarketplace(t *testing.T, mode string, withPricing bool) packageMarketplaceFixture {
	t.Helper()
	var n int64
	require.NoError(t, model.DB.Model(&model.User{}).Count(&n).Error)
	seller := &model.User{Username: fmt.Sprintf("package-seller-%d", n), Password: "x", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", AffCode: fmt.Sprintf("ps%d", n)}
	buyer := &model.User{Username: fmt.Sprintf("package-buyer-%d", n), Password: "x", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", AffCode: fmt.Sprintf("pb%d", n), Quota: 2_000_000}
	require.NoError(t, model.DB.Create(seller).Error)
	require.NoError(t, model.DB.Create(buyer).Error)
	channel := seedOwnedChannel(t, seller.Id, "default", common.ChannelStatusEnabled)
	plan := &model.SubscriptionPlan{
		OwnerUserId: seller.Id, ServiceScope: model.SubscriptionServiceChannel, ChannelId: channel.Id,
		PublicationStatus: model.PlanPublicationPublished, FulfillmentStatus: model.PlanFulfillmentActive,
		Version: 1, Title: "Purchased contract", PriceAmount: 1.25, Currency: "USD",
		Models: `["gpt-4o"]`, Endpoints: `["chat_completions"]`, Mode: mode, BillingMultiplier: 1.5,
	}
	switch mode {
	case "quota":
		plan.TotalAmount, plan.CustomSeconds = 100_000, 3600
	case "tokens":
		plan.TotalTokens, plan.BillingMultiplier = 10_000, 1
	case "time":
		plan.CustomSeconds, plan.BillingMultiplier = 3600, 1
		plan.MaxRequestsPerMinute, plan.MaxConcurrency = 60, 2
	}
	require.NoError(t, model.DB.Create(plan).Error)
	if withPricing {
		require.NoError(t, model.UpdateUserModelPricing(seller.Id, []model.UserModelPricingChange{{ModelName: "gpt-4o", ExpectedVersion: "0", Pricing: model.PricingValues{"ModelPrice": 0.02}}}))
	}
	return packageMarketplaceFixture{seller: seller, buyer: buyer, channel: channel, plan: plan}
}

func packagePurchaseRequest(t *testing.T, f packageMarketplaceFixture, key string) PackagePurchaseRequest {
	t.Helper()
	quote, err := QuoteChannelPlan(f.buyer.Id, f.plan.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 625_000, quote.PaidQuota, "$1.25 * 500,000 wallet units/USD")
	assert.Equal(t, quote.QuoteVersion, quote.Offer.QuoteVersion)
	assert.Equal(t, f.plan.Id, quote.Offer.PlanId)
	assert.Equal(t, f.plan.Version, quote.Offer.PlanVersion)
	assert.Equal(t, f.plan.Title, quote.Offer.Title)
	assert.Equal(t, quote.PriceAmount, quote.Offer.PriceAmount)
	assert.Equal(t, quote.PaidQuota, quote.Offer.PaidQuota)
	assert.Equal(t, f.plan.BillingMultiplier, quote.Offer.BillingMultiplier)
	var models []string
	require.NoError(t, common.UnmarshalJsonStr(f.plan.Models, &models))
	assert.Equal(t, models, quote.Offer.Models)
	encoded, err := common.Marshal(quote)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "upstream_model_name")
	assert.NotContains(t, string(encoded), f.channel.Key)
	return PackagePurchaseRequest{PlanId: f.plan.Id, QuoteVersion: quote.QuoteVersion, IdempotencyKey: key}
}

func assertPackagePurchaseRows(t *testing.T, f packageMarketplaceFixture, count int64, wallet int) {
	t.Helper()
	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, f.buyer.Id).Error)
	assert.Equal(t, wallet, buyer.Quota)
	for _, table := range []any{&model.MarketplaceOrder{}, &model.Token{}, &model.MarketplaceLedger{}} {
		column, id := "buyer_id", f.buyer.Id
		switch table.(type) {
		case *model.Token:
			column = "user_id"
		case *model.MarketplaceLedger:
			column, id = "user_id", f.seller.Id
		}
		var actual int64
		require.NoError(t, model.DB.Model(table).Where(column+" = ?", id).Count(&actual).Error)
		assert.Equal(t, count, actual, "%T must commit or roll back with the wallet", table)
	}
}

func TestPackageMarketplaceDatabaseMatrix(t *testing.T) {
	for _, dialect := range marketplaceSettleDialects() {
		t.Run(dialect, func(t *testing.T) {
			setupPackageMarketplaceDB(t, dialect)
			t.Run("purchase freezes complete contract and replay survives unpublication", testPackagePurchaseContract)
			t.Run("quote seals buyer and every billing revision", testPackageQuoteRevisions)
			t.Run("migrated seller price stays exact and freezes legacy rates", testPackageMigratedLegacyPricing)
			t.Run("corrupt inner personal pricing fails before sale", testPackageCorruptPricing)
			t.Run("valid personal expression can be quoted", testPackageExpressionQuote)
			t.Run("failed token or ledger insert rolls back all accounting", testPackagePurchaseRollback)
			t.Run("self purchase is refused", testPackageSelfPurchase)
			t.Run("purchased order settles and refunds exact wallet units", testPackagePurchaseRefund)
			t.Run("three funding modes are mutually exclusive", testPackagePurchaseModes)
			t.Run("custom seller trust gates the sale, not the draft", testPackageCustomSellerTrust)
			t.Run("provider schemas and aliases are frozen per executing provider", testPackageProviderSnapshots)
			t.Run("same key concurrent purchases charge exactly once", func(t *testing.T) { testPackageConcurrentPurchase(t, true) })
			t.Run("distinct keys cannot overdraw one wallet", func(t *testing.T) { testPackageConcurrentPurchase(t, false) })
		})
	}
}

func testPackageMigratedLegacyPricing(t *testing.T) {
	f := seedPackageMarketplace(t, "quota", true)
	legacyPaidQuota := int64(612345)
	f.plan.LegacyPricing = `[{"model":"gpt-4o","input_price":2,"output_price":10}]`
	f.plan.LegacyPriceQuota = &legacyPaidQuota
	require.NoError(t, model.DB.Model(f.plan).Updates(map[string]any{
		"legacy_pricing":     f.plan.LegacyPricing,
		"legacy_price_quota": legacyPaidQuota,
	}).Error)

	quote, err := QuoteChannelPlan(f.buyer.Id, f.plan.Id)
	require.NoError(t, err, "migrated pricing must not require a personal-price row")
	assert.EqualValues(t, legacyPaidQuota, quote.PaidQuota)
	assert.Equal(t, 2, quote.SnapshotVersion)
	assert.InDelta(t, float64(legacyPaidQuota)/common.QuotaPerUnit, quote.PriceAmount, 1e-12)
	require.Equal(t, "legacy_model_rates", quote.Offer.PricingSource)
	assert.Equal(t, "legacy_wallet_quota", quote.Offer.SalePriceSource)
	assert.Equal(t, legacyPaidQuota, quote.Offer.PaidQuota)
	require.Len(t, quote.Offer.PricingModels, 1)
	assert.Equal(t, "gpt-4o", quote.Offer.PricingModels[0].Model)
	assert.Equal(t, 2.0, *quote.Offer.PricingModels[0].LegacyInputPrice)
	assert.Equal(t, 10.0, *quote.Offer.PricingModels[0].LegacyOutputPrice)

	order, err := PurchaseChannelPlan(f.buyer.Id, PackagePurchaseRequest{
		PlanId: f.plan.Id, QuoteVersion: quote.QuoteVersion, IdempotencyKey: "migrated-exact-price",
	})
	require.NoError(t, err)
	assert.Equal(t, 2, order.SnapshotVersion)
	assert.Equal(t, legacyPaidQuota, order.PaidQuota)
	snapshot, err := DecodePackagePricingSnapshot(order)
	require.NoError(t, err)
	require.Len(t, snapshot.Models, 1)
	assert.Equal(t, 2.0, *snapshot.Models[0].LegacyInputPrice)
	assert.Equal(t, 10.0, *snapshot.Models[0].LegacyOutputPrice)

	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1_000_000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })
	info := &relaycommon.RelayInfo{MarketplaceSnapshotVersion: 2, MarketplaceQuotaPerUnit: snapshot.QuotaPerUnit,
		MarketplacePriceRatio: 1.5, MarketplaceInputPrice: 2, MarketplaceOutputPrice: 10}
	summary := &textQuotaSummary{PromptTokens: 100, CompletionTokens: 100}
	assert.Equal(t, 900, marketplaceTextQuota(info, summary), "the frozen conversion unit and package multiplier apply once")
}

func testPackagePurchaseContract(t *testing.T) {
	f := seedPackageMarketplace(t, "quota", true)
	req := packagePurchaseRequest(t, f, "contract")
	order, err := PurchaseChannelPlan(f.buyer.Id, req)
	require.NoError(t, err)
	require.NotNil(t, order)
	assertPackagePurchaseRows(t, f, 1, 1_375_000)
	assert.Equal(t, f.plan.Id, order.SubscriptionPlanId)
	assert.Equal(t, f.channel.Id, order.ChannelId)
	assert.Zero(t, order.ListingId, "new purchases must not depend on a legacy listing")
	assert.EqualValues(t, 625_000, order.PaidQuota)
	assert.EqualValues(t, 625_000, order.SellerPending)
	assert.EqualValues(t, 100_000, order.RemainQuota)
	assert.Equal(t, 1.5, order.PriceRatioSnapshot)
	assert.Equal(t, 0.1, order.FeeRate)
	snapshot, err := DecodePackagePricingSnapshot(order)
	require.NoError(t, err)
	assert.Equal(t, 500_000.0, snapshot.QuotaPerUnit)
	require.Len(t, snapshot.Models, 1)
	assert.Equal(t, "1", snapshot.Models[0].Version)
	assert.Equal(t, "gpt-4o", snapshot.Models[0].ModelName)
	require.NotNil(t, snapshot.Models[0].Pricing)
	assert.Equal(t, 0.02, snapshot.Models[0].Pricing.Effective["ModelPrice"])
	var token model.Token
	require.NoError(t, model.DB.First(&token, order.TokenId).Error)
	assert.Equal(t, order.Id, token.MarketplaceOrderId)
	assert.Equal(t, f.buyer.Id, token.UserId)
	assert.True(t, token.UnlimitedQuota, "the order is the sole funding balance")
	assert.Equal(t, "gpt-4o", token.ModelLimits)
	assert.Equal(t, order.CreatedTime+3600, token.ExpiredTime)
	balance, err := model.GetMarketplaceSellerBalance(f.seller.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 625_000, balance.Pending)
	assert.Zero(t, balance.Available)
	assertMarketplaceSellerLedgerConsistency(t, f.seller.Id)

	frozen := order.PricingSnapshot
	require.NoError(t, model.UpdateUserModelPricing(f.seller.Id, []model.UserModelPricingChange{{ModelName: "gpt-4o", ExpectedVersion: "1", Pricing: model.PricingValues{"ModelPrice": 0.04}}}))
	require.NoError(t, model.DB.Model(f.plan).Updates(map[string]any{"price_amount": 2, "version": 2, "billing_multiplier": 3, "publication_status": model.PlanPublicationUnpublished}).Error)
	previousUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 1_000_000
	t.Cleanup(func() { common.QuotaPerUnit = previousUnit })
	info := &relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: "gpt-4o"}
	pricing, err := ResolvePackagePricing(info, "")
	require.NoError(t, err)
	assert.Equal(t, 0.02, pricing.Effective["ModelPrice"])
	assert.Equal(t, 500_000.0, info.MarketplaceQuotaPerUnit)
	assert.Equal(t, 1.5, info.MarketplacePriceRatio)
	assert.Equal(t, frozen, reloadOrder(t, order.Id).PricingSnapshot)

	settings := marketplace_setting.GetMarketplaceSetting()
	previousPurchases := settings.PurchasesEnabled
	settings.PurchasesEnabled = false
	t.Cleanup(func() { settings.PurchasesEnabled = previousPurchases })
	req.QuoteVersion = "expired-and-unavailable"
	replayed, err := PurchaseChannelPlan(f.buyer.Id, req)
	require.NoError(t, err, "replay is resolved before quote or availability checks")
	assert.Equal(t, order.Id, replayed.Id)
	assertPackagePurchaseRows(t, f, 1, 1_375_000)
	req.PlanId++
	_, err = PurchaseChannelPlan(f.buyer.Id, req)
	require.Error(t, err, "the same buyer/key must never replay a different plan")
	assertPackagePurchaseRows(t, f, 1, 1_375_000)
}

func testPackageQuoteRevisions(t *testing.T) {
	for _, revision := range []string{"buyer", "plan version", "personal price version", "amount", "wallet unit", "multiplier", "fee", "upstream URL", "model mapping", "expired", "invalid digest"} {
		t.Run(revision, func(t *testing.T) {
			f := seedPackageMarketplace(t, "quota", true)
			req := packagePurchaseRequest(t, f, "revision")
			buyerID := f.buyer.Id
			switch revision {
			case "expired":
				req.QuoteVersion = strconv.FormatInt(common.GetTimestamp()-1, 10) + ".expired"
			case "invalid digest":
				req.QuoteVersion += "tampered"
			case "buyer":
				// A different non-seller buyer must not inherit this buyer's quote.
				other := seedPackageMarketplace(t, "quota", false)
				buyerID = other.buyer.Id
			case "plan version":
				require.NoError(t, model.DB.Model(f.plan).Update("version", 2).Error)
			case "personal price version":
				// Even equal prices with a newer personal-price version invalidate a quote.
				require.NoError(t, model.UpdateUserModelPricing(f.seller.Id, []model.UserModelPricingChange{{ModelName: "gpt-4o", ExpectedVersion: "1", Pricing: model.PricingValues{"ModelPrice": 0.02}}}))
			case "amount":
				require.NoError(t, model.DB.Model(f.plan).Update("price_amount", 1.5).Error)
			case "wallet unit":
				previous := common.QuotaPerUnit
				common.QuotaPerUnit = 1_000_000
				t.Cleanup(func() { common.QuotaPerUnit = previous })
			case "multiplier":
				require.NoError(t, model.DB.Model(f.plan).Update("billing_multiplier", 2).Error)
			case "upstream URL":
				require.NoError(t, model.DB.Model(f.channel).Update("base_url", "https://different.example.invalid").Error)
			case "model mapping":
				require.NoError(t, model.DB.Model(f.channel).Update("model_mapping", `{"gpt-4o":"different-upstream"}`).Error)
			case "fee":
				settings := marketplace_setting.GetMarketplaceSetting()
				previous := settings.FeeRate
				settings.FeeRate = 0.2
				t.Cleanup(func() { settings.FeeRate = previous })
			}
			_, err := PurchaseChannelPlan(buyerID, req)
			require.ErrorIs(t, err, ErrPackageQuoteChanged)
			assertPackagePurchaseRows(t, f, 0, 2_000_000)
		})
	}
}

func testPackageExpressionQuote(t *testing.T) {
	previousRegistry := jsplugin.DefaultRegistry
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	t.Cleanup(func() { jsplugin.DefaultRegistry = previousRegistry })
	// Like Sora, a task provider can share ordinary OpenAI channel type 1.
	// Its unrelated model/schema must not be added to a text-model contract.
	_, err := jsplugin.DefaultRegistry.Register(`
export const meta = {
  apiVersion: 1, key: "package-shared-channel", name: "Shared channel provider", version: "1.0.0", author: {name: "Test"},
  channelTypes: [1], models: ["package-video-model"], fetchMode: "per_task", upstreams: ["vendor"],
  usageSchema: {seconds: {type: "number", unit: "second", description: {en: "Video generation unit price", zh: "视频生成单价"}}}
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, jsplugin.Options{Key: "package-shared-channel"})
	require.NoError(t, err)
	f := seedPackageMarketplace(t, "quota", false)
	err = model.UpdateUserModelPricing(f.seller.Id, []model.UserModelPricingChange{{ModelName: "gpt-4o", ExpectedVersion: "0", Pricing: model.PricingValues{"billing_setting.billing_expr": `tier("base", fixed(0.006))`}}})
	require.NoError(t, err)
	_, err = QuoteChannelPlan(f.buyer.Id, f.plan.Id)
	require.NoError(t, err, "a validated personal fixed expression must be sellable")
}

func testPackageCorruptPricing(t *testing.T) {
	for _, corruption := range []string{"negative effective price", "invalid request rule condition", "negative request multiplier"} {
		t.Run(corruption, func(t *testing.T) {
			f := seedPackageMarketplace(t, "quota", true)
			req := packagePurchaseRequest(t, f, "corrupt")
			row, err := model.GetUserModelPricing(model.DB, f.seller.Id, "gpt-4o", "")
			require.NoError(t, err)
			config, err := row.DecodePricing()
			require.NoError(t, err)
			switch corruption {
			case "negative effective price":
				config.Effective["ModelPrice"] = -0.02
			case "invalid request rule condition":
				config.BillingDetails.RequestRules = []model.LegacyPricingRule{{Condition: "p +", Multiplier: 2}}
			case "negative request multiplier":
				config.BillingDetails.RequestRules = []model.LegacyPricingRule{{Condition: "p > 0", Multiplier: -1}}
			}
			encoded, err := common.Marshal(config)
			require.NoError(t, err)
			// Simulate storage corruption without going through save validation.
			// The envelope still decodes, but this contract cannot be fulfilled.
			require.NoError(t, model.DB.Model(&model.UserModelPricing{}).Where("id = ?", row.ID).Update("pricing", string(encoded)).Error)
			_, err = QuoteChannelPlan(f.buyer.Id, f.plan.Id)
			require.Error(t, err, "an unusable frozen contract must not be offered for sale")
			_, err = PurchaseChannelPlan(f.buyer.Id, req)
			require.Error(t, err, "an earlier valid quote cannot buy newly corrupted pricing")
			assertPackagePurchaseRows(t, f, 0, 2_000_000)
		})
	}
}

func testPackagePurchaseRollback(t *testing.T) {
	for _, failingTable := range []string{"tokens", "marketplace_ledgers"} {
		t.Run(failingTable, func(t *testing.T) {
			f := seedPackageMarketplace(t, "quota", true)
			req := packagePurchaseRequest(t, f, "rollback")
			forced := errors.New("forced package purchase insert failure")
			callback := "test:package_purchase_fail_" + failingTable
			require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
				_, tokenInsert := tx.Statement.Dest.(*model.Token)
				_, ledgerInsert := tx.Statement.Dest.(*model.MarketplaceLedger)
				if failingTable == "tokens" && tokenInsert || failingTable == "marketplace_ledgers" && ledgerInsert {
					tx.AddError(forced)
				}
			}))
			t.Cleanup(func() { require.NoError(t, model.DB.Callback().Create().Remove(callback)) })
			_, err := PurchaseChannelPlan(f.buyer.Id, req)
			require.ErrorIs(t, err, forced)
			assertPackagePurchaseRows(t, f, 0, 2_000_000)
			var balances int64
			require.NoError(t, model.DB.Model(&model.MarketplaceSellerBalance{}).Where("user_id = ?", f.seller.Id).Count(&balances).Error)
			assert.Zero(t, balances, "a failed ledger insert also rolls back the materialized seller balance")
			require.NoError(t, model.DB.Callback().Create().Remove(callback))
			_, err = PurchaseChannelPlan(f.buyer.Id, req)
			require.NoError(t, err, "rollback must not consume the idempotency key")
			assertPackagePurchaseRows(t, f, 1, 1_375_000)
		})
	}
}

func testPackageSelfPurchase(t *testing.T) {
	f := seedPackageMarketplace(t, "quota", true)
	_, err := QuoteChannelPlan(f.seller.Id, f.plan.Id)
	require.Error(t, err)
	req := packagePurchaseRequest(t, f, "self")
	_, err = PurchaseChannelPlan(f.seller.Id, req)
	require.Error(t, err)
	assertPackagePurchaseRows(t, f, 0, 2_000_000)
	var seller model.User
	require.NoError(t, model.DB.First(&seller, f.seller.Id).Error)
	assert.Zero(t, seller.Quota)
}

func testPackagePurchaseModes(t *testing.T) {
	for _, mode := range []string{"quota", "time"} {
		t.Run(mode, func(t *testing.T) {
			f := seedPackageMarketplace(t, mode, mode == "quota")
			order, err := PurchaseChannelPlan(f.buyer.Id, packagePurchaseRequest(t, f, "mode"))
			require.NoError(t, err)
			assertPackagePurchaseRows(t, f, 1, 1_375_000)
			snapshot, err := DecodePackagePricingSnapshot(order)
			require.NoError(t, err)
			require.Len(t, snapshot.Models, 1)
			var token model.Token
			require.NoError(t, model.DB.First(&token, order.TokenId).Error)
			switch mode {
			case "quota":
				assert.EqualValues(t, 100_000, order.TotalQuota)
				assert.EqualValues(t, 100_000, order.RemainQuota)
				assert.Zero(t, order.TotalTokens)
				assert.Zero(t, order.RemainingTokens)
				assert.Equal(t, order.CreatedTime+3600, order.ExpiredTime)
			case "time":
				assert.Zero(t, order.TotalQuota)
				assert.Zero(t, order.RemainQuota)
				assert.Zero(t, order.TotalTokens)
				assert.Zero(t, order.RemainingTokens)
				assert.Equal(t, order.CreatedTime+3600, order.ExpiredTime)
				assert.Equal(t, 60, order.MaxRequestsPerMinute)
				assert.Equal(t, 2, order.MaxConcurrency)
				assert.Nil(t, snapshot.Models[0].Pricing)
			}
			// Invalid cross-mode quantities must be refused by the public quote gate.
			changes := map[string]any{"total_tokens": 1}
			require.NoError(t, model.DB.Model(f.plan).Updates(changes).Error)
			_, err = QuoteChannelPlan(f.buyer.Id, f.plan.Id)
			require.Error(t, err)
			assertPackagePurchaseRows(t, f, 1, 1_375_000)
		})
	}
	// The token-quantity mode is retired for personal packages: a plan still
	// carrying it cannot be quoted or purchased.
	t.Run("tokens", func(t *testing.T) {
		f := seedPackageMarketplace(t, "tokens", false)
		_, err := QuoteChannelPlan(f.buyer.Id, f.plan.Id)
		require.Error(t, err)
		assertPackagePurchaseRows(t, f, 0, 2_000_000)
	})
	f := seedPackageMarketplace(t, "quota", false)
	_, err := QuoteChannelPlan(f.buyer.Id, f.plan.Id)
	require.Error(t, err, "only quota funding requires personal monetary pricing")
	assertPackagePurchaseRows(t, f, 0, 2_000_000)
}

func testPackagePurchaseRefund(t *testing.T) {
	f := seedPackageMarketplace(t, "quota", true)
	order, err := PurchaseChannelPlan(f.buyer.Id, packagePurchaseRequest(t, f, "refund"))
	require.NoError(t, err)
	// One quarter of 100,000 package units realizes one quarter of the price:
	// gross=156,250, fee=15,625, seller=140,625, refundable=468,750.
	consumed, err := model.TryConsumeMarketplaceOrderQuota(order.Id, 25_000)
	require.NoError(t, err)
	require.True(t, consumed)
	require.NoError(t, SettleMarketplaceOrderUsage(order.Id, 25_000))
	balance, err := model.GetMarketplaceSellerBalance(f.seller.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 468_750, balance.Pending)
	assert.EqualValues(t, 140_625, balance.Available)
	outcome, err := RefundMarketplaceOrder(order.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 468_750, outcome.RefundQuota)
	assert.False(t, outcome.AlreadyClosed)
	assert.Zero(t, outcome.SellerDebt)
	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, f.buyer.Id).Error)
	assert.Equal(t, 1_843_750, buyer.Quota, "2,000,000 - 625,000 + 468,750 wallet units")
	closed := reloadOrder(t, order.Id)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, closed.Status)
	assert.Zero(t, closed.SellerPending)
	var token model.Token
	require.NoError(t, model.DB.First(&token, order.TokenId).Error)
	assert.Equal(t, common.TokenStatusDisabled, token.Status)
	balance, err = model.GetMarketplaceSellerBalance(f.seller.Id)
	require.NoError(t, err)
	assert.Zero(t, balance.Pending)
	assert.EqualValues(t, 140_625, balance.Available)
	assertMarketplaceSellerLedgerConsistency(t, f.seller.Id)
	assertMarketplaceOrderConservation(t, order.Id)
	var before, after int64
	require.NoError(t, model.DB.Model(&model.MarketplaceLedger{}).Where("order_id = ?", order.Id).Count(&before).Error)
	again, err := RefundMarketplaceOrder(order.Id)
	require.NoError(t, err)
	assert.True(t, again.AlreadyClosed)
	assert.Zero(t, again.RefundQuota)
	require.NoError(t, model.DB.Model(&model.MarketplaceLedger{}).Where("order_id = ?", order.Id).Count(&after).Error)
	assert.Equal(t, before, after, "refund replay writes no ledger entry")
	require.NoError(t, model.DB.First(&buyer, f.buyer.Id).Error)
	assert.Equal(t, 1_843_750, buyer.Quota)
}

// The two providers intentionally expose disjoint model-profile facts. Freezing
// the default schema, another provider's schema or the alias instead of its tail
// would make an already-paid task unusable or bill the wrong quantity.
func testPackageProviderSnapshots(t *testing.T) {
	previousRegistry := jsplugin.DefaultRegistry
	jsplugin.DefaultRegistry = jsplugin.NewRegistry()
	t.Cleanup(func() { jsplugin.DefaultRegistry = previousRegistry })
	const modelName = "package-shared-model"
	for _, provider := range []struct{ key, fact, unit string }{
		{"package-provider-a", "seconds", "second"},
		{"package-provider-b", "images", "count"},
	} {
		source := fmt.Sprintf(`
export const meta = {
  apiVersion: 1, key: %q, name: "Package provider", version: "1.0.0", author: {name: "Test"},
  models: [%q], fetchMode: "per_task", upstreams: ["new_api"],
  usageSchema: {fallback: {type: "number", unit: "count", description: {en: "Generation unit price", zh: "生成单价"}}},
  usageProfiles: [{models: [%q], schema: {%s: {type: "number", unit: %q, description: {en: "Generation unit price", zh: "生成单价"}}}}]
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {}; }
`, provider.key, modelName, modelName, provider.fact, provider.unit)
		_, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	for _, alias := range []bool{false, true} {
		caseName := "declared shared model"
		if alias {
			caseName = "recursive alias shared by both providers"
		}
		t.Run(caseName, func(t *testing.T) {
			f := seedPackageMarketplace(t, "quota", false)
			name := modelName
			mapping := ""
			if alias {
				name = "package-alias"
				mapping = `{"package-alias":"package-intermediate","package-intermediate":"package-shared-model"}`
			}
			f.channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"package-provider-b", "package-provider-a"}})
			require.NoError(t, model.DB.Model(f.channel).Updates(map[string]any{"type": constant.ChannelTypeNewAPI, "models": name, "setting": f.channel.Setting, "model_mapping": mapping}).Error)
			names, err := common.Marshal([]string{name})
			require.NoError(t, err)
			require.NoError(t, model.DB.Model(f.plan).Update("models", string(names)).Error)
			f.plan.Models = string(names)
			expressions := map[string]string{
				"package-provider-a": `tier("base", u("seconds") * 0.1)`,
				"package-provider-b": `tier("base", u("images") * 0.2)`,
			}
			require.NoError(t, model.UpdateUserModelPricing(f.seller.Id, []model.UserModelPricingChange{
				{ModelName: name, ProviderKey: "package-provider-a", ExpectedVersion: "0", Pricing: model.PricingValues{"billing_setting.billing_expr": expressions["package-provider-a"]}},
				{ModelName: name, ProviderKey: "package-provider-b", ExpectedVersion: "0", Pricing: model.PricingValues{"billing_setting.billing_expr": expressions["package-provider-b"]}},
			}))
			order, err := PurchaseChannelPlan(f.buyer.Id, packagePurchaseRequest(t, f, "provider"))
			require.NoError(t, err)
			snapshot, err := DecodePackagePricingSnapshot(order)
			require.NoError(t, err)
			require.Len(t, snapshot.Models, 2, "provider-only prices do not invent a generic fallback")
			for _, entry := range snapshot.Models {
				assert.Equal(t, name, entry.ModelName)
				assert.Equal(t, modelName, entry.UpstreamModelName)
				assert.Equal(t, "1", entry.Version)
				assert.NotContains(t, entry.UsageSchema, "fallback")
				fact := "seconds"
				if entry.ProviderKey == "package-provider-b" {
					fact = "images"
				}
				assert.Contains(t, entry.UsageSchema, fact)
				info := &relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: name, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: modelName}}
				expression, configured, err := ResolvePackageTaskPricing(info, entry.ProviderKey)
				require.NoError(t, err)
				assert.True(t, configured)
				assert.Equal(t, expressions[entry.ProviderKey], expression)
			}
			frozenSnapshot := order.PricingSnapshot
			require.NoError(t, model.DB.Model(f.channel).Update("model_mapping", `{"`+name+`":"changed-after-purchase"}`).Error)
			_, err = ResolvePackagePricing(&relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: name, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "changed-after-purchase"}}, "package-provider-a")
			require.Error(t, err, "live channel remapping cannot change a purchased upstream model")
			assert.Equal(t, frozenSnapshot, reloadOrder(t, order.Id).PricingSnapshot)
			_, _, err = ResolvePackageTaskPricing(&relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: name}, "unbound-provider")
			require.Error(t, err, "a provider absent from the purchased contract cannot borrow a platform price")
		})
	}
}

func testPackageConcurrentPurchase(t *testing.T, sameKey bool) {
	f := seedPackageMarketplace(t, "quota", true)
	// Exactly one purchase is affordable; a second debit would become negative.
	require.NoError(t, model.DB.Model(f.buyer).Update("quota", 625_000).Error)
	req := packagePurchaseRequest(t, f, "concurrent")
	var wg sync.WaitGroup
	start := make(chan struct{})
	orders := make([]*model.MarketplaceOrder, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Go(func() {
			<-start
			request := req
			if !sameKey {
				request.IdempotencyKey += strconv.Itoa(i)
			}
			orders[i], errs[i] = PurchaseChannelPlan(f.buyer.Id, request)
		})
	}
	close(start)
	wg.Wait()
	if sameKey {
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		require.NotNil(t, orders[0])
		require.NotNil(t, orders[1])
		assert.Equal(t, orders[0].Id, orders[1].Id)
	} else {
		successes := 0
		for _, err := range errs {
			if err == nil {
				successes++
			}
		}
		assert.Equal(t, 1, successes)
	}
	assertPackagePurchaseRows(t, f, 1, 0)
	balance, err := model.GetMarketplaceSellerBalance(f.seller.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 625_000, balance.Pending)
	assertMarketplaceSellerLedgerConsistency(t, f.seller.Id)
}

// TestNormalizePackagePlanCoverImage protects the uploaded cover contract: only
// raster images whose bytes match the declared type are stored, and an empty
// value removes the cover.
func TestNormalizePackagePlanCoverImage(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 32))
	dataURI := func(media string, body []byte) string {
		return "data:" + media + ";base64," + base64.StdEncoding.EncodeToString(body)
	}
	t.Run("valid png is kept verbatim", func(t *testing.T) {
		value := dataURI("image/png", png)
		normalized, err := NormalizePackagePlanCoverImage(value)
		require.NoError(t, err)
		assert.Equal(t, value, normalized)
	})
	t.Run("blank value removes the cover", func(t *testing.T) {
		normalized, err := NormalizePackagePlanCoverImage("  ")
		require.NoError(t, err)
		assert.Empty(t, normalized)
	})
	t.Run("svg, type mismatch, URL and oversized payload are rejected", func(t *testing.T) {
		oversized := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, maxPackagePlanCoverBytes+1)...)
		for _, value := range []string{
			dataURI("image/svg+xml", []byte("<svg/>")),
			dataURI("image/png", []byte("not a png")),
			"https://example.com/a.png",
			dataURI("image/png", oversized),
		} {
			_, err := NormalizePackagePlanCoverImage(value)
			require.Error(t, err)
		}
	})
}

// TestRetirePersonalTokenPackages is the one-way migration for the retired
// token-quantity mode: published personal token plans stop selling, their active
// orders are refunded and closed, and running the step again changes nothing.
func TestRetirePersonalTokenPackages(t *testing.T) {
	setupPackageMarketplaceDB(t, "sqlite")
	f := seedPackageMarketplace(t, "tokens", false)
	// Purchase of a retired mode is refused, so seed the already-sold order the
	// way the pre-retirement code wrote it: 60% of the tokens were consumed.
	now := common.GetTimestamp()
	order := &model.MarketplaceOrder{
		SubscriptionPlanId: f.plan.Id, ChannelId: f.channel.Id, BuyerId: f.buyer.Id, SellerId: f.seller.Id,
		TokenId: 9001, SnapshotVersion: 2,
		PricingSnapshot: `{"schema_version":2,"pricing_kind":"legacy_token_rates","quota_per_unit":500000,"models":[{"model_name":"gpt-4o","provider_key":"","upstream_model_name":"gpt-4o","version":"","legacy_input_price":1,"legacy_output_price":2}]}`,
		Mode:            constant.MarketplacePackageModeTokens, TotalTokens: 10_000, RemainingTokens: 4_000, UsedTokens: 6_000,
		PaidQuota: 625_000, SellerPending: 250_000, SellerReleased: 375_000, FeeRate: 0.1,
		Status: constant.MarketplaceOrderStatusActive, CreatedTime: now,
	}
	require.NoError(t, model.DB.Create(order).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: order.TokenId, UserId: f.buyer.Id, Key: "retire-token", Name: "retired", MarketplaceOrderId: order.Id}).Error)
	// The original purchase charged the buyer wallet, so seed the same debit.
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", f.buyer.Id).Update("quota", 2_000_000-625_000).Error)
	require.NoError(t, RetirePersonalTokenPackages())

	var plan model.SubscriptionPlan
	require.NoError(t, model.DB.First(&plan, f.plan.Id).Error)
	assert.Equal(t, model.PlanPublicationUnpublished, plan.PublicationStatus)
	assert.False(t, plan.Enabled)
	var refunded model.MarketplaceOrder
	require.NoError(t, model.DB.First(&refunded, order.Id).Error)
	assert.Equal(t, constant.MarketplaceOrderStatusRefunded, refunded.Status)
	var buyer model.User
	require.NoError(t, model.DB.First(&buyer, f.buyer.Id).Error)
	// 4000 of 10000 tokens were unused, so 40% of the price returns.
	assert.Equal(t, 2_000_000-625_000+250_000, buyer.Quota)

	require.NoError(t, RetirePersonalTokenPackages(), "the retirement is idempotent")
	require.NoError(t, model.DB.First(&buyer, f.buyer.Id).Error)
	assert.Equal(t, 2_000_000-625_000+250_000, buyer.Quota)
}

// testPackageCustomSellerTrust pins where the custom-upstream seller gates
// belong. Binding an email and waiting out the account-age requirement are
// conditions for selling, so they must block publication and sale while leaving
// the draft editable — otherwise a seller who saves a package before binding an
// email loses the work and sees only "requirements are not met".
func testPackageCustomSellerTrust(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	settings := marketplace_setting.GetMarketplaceSetting()
	settings.CustomEnabled = true
	settings.CustomRequireReview = false
	settings.CustomSellerRequireEmail = true
	settings.CustomSellerMinAccountAge = 7 * 86400

	f := seedPackageMarketplace(t, "quota", true)
	baseURL := "https://93.184.216.34/v1"
	require.NoError(t, model.DB.Model(f.channel).Updates(map[string]any{"trust_level": constant.ChannelTrustLevelCustom, "base_url": baseURL}).Error)
	require.NoError(t, model.DB.Model(f.seller).Update("created_at", common.GetTimestamp()-86400).Error)
	require.NoError(t, model.DB.Model(f.seller).Update("email", "").Error)
	model.InvalidateSubscriptionPlanCache(f.plan.Id)

	saved := *f.plan
	saved.PriceAmount = 1.5
	require.NoError(t, ValidateChannelPlan(&saved, false), "a draft must survive an unmet seller requirement")

	err := ValidateChannelPlan(&saved, true)
	require.Error(t, err)
	assert.Equal(t, "Bind an email before selling custom upstream packages", err.Error())

	// The requirement is an operator choice: switching it off lets an unbound
	// seller publish while the account-age rule still applies.
	settings.CustomSellerRequireEmail = false
	err = ValidateChannelPlan(&saved, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "days old to sell custom upstream packages")
	settings.CustomSellerRequireEmail = true

	require.NoError(t, model.DB.Model(f.seller).Update("email", "seller@example.com").Error)
	err = ValidateChannelPlan(&saved, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "days old to sell custom upstream packages", "the age requirement names its own condition")

	// An old enough, email-bound seller passes and the package sells.
	require.NoError(t, model.DB.Model(f.seller).Update("created_at", common.GetTimestamp()-8*86400).Error)
	require.NoError(t, ValidateChannelPlan(&saved, true))
	require.NoError(t, model.DB.Model(f.plan).Updates(map[string]any{"price_amount": 1.5, "total_amount": 100_000}).Error)
	model.InvalidateSubscriptionPlanCache(f.plan.Id)
	quote, err := QuoteChannelPlan(f.buyer.Id, f.plan.Id)
	require.NoError(t, err)
	assert.Equal(t, "custom_upstream_risk", quote.Offer.RiskLabel)
}
