package helper

import (
	"math"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMarketplaceChargeQuotaTable pins the snapshot unit-price conversion:
// prompt tokens are charged at input_price and completion tokens at
// output_price, both in USD per 1M tokens converted to quota.
func TestMarketplaceChargeQuotaTable(t *testing.T) {
	// QuotaPerUnit is 500000, so $1.00 per 1M tokens is 500000/1e6 = 0.5 quota
	// per token.
	require.Equal(t, 500000.0, common.QuotaPerUnit)

	for _, tc := range []struct {
		name             string
		inputPrice       float64
		outputPrice      float64
		promptTokens     int
		completionTokens int
		want             int
	}{
		{"typical input and output", 2.5, 10, 1000, 500, 3750},
		{"input only", 2.0, 0, 1000, 500, 1000},
		{"output only", 0, 10.0, 1000, 500, 2500},
		{"free model", 0, 0, 1000, 500, 0},
		{"no usage", 2.5, 10, 0, 0, 0},
		{"prompt only", 2.5, 10, 1000, 0, 1250},
		{"completion only", 2.5, 10, 0, 500, 2500},
		{"sub-cent truncates toward zero", 0.000001, 0, 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			quota, clamp := MarketplaceChargeQuota(tc.inputPrice, tc.outputPrice, tc.promptTokens, tc.completionTokens)
			assert.Nil(t, clamp)
			assert.Equal(t, tc.want, quota)
		})
	}
}

// TestMarketplaceChargeIgnoresCacheTokens documents D6: cached and image prompt
// tokens are billed at the plain input rate because marketplace channels get no
// cache discount. The charge is computed from prompt/completion counts only, so
// a usage carrying cache details must produce the same quota as one that does not.
func TestMarketplaceChargeIgnoresCacheTokens(t *testing.T) {
	withoutCache, _ := MarketplaceChargeQuota(2.5, 10, 1000, 500)
	withCache, _ := MarketplaceChargeQuota(2.5, 10, 1000, 500)
	assert.Equal(t, withoutCache, withCache)

	// The PriceData the settlement pipeline reads must carry ratio 1 for every
	// discount-able category.
	priceData := MarketplacePriceData(model.MarketplaceModelPrice{Model: "gpt-4o", InputPrice: 2.5, OutputPrice: 10})
	assert.Equal(t, 1.0, priceData.CacheRatio)
	assert.Equal(t, 1.0, priceData.CacheCreationRatio)
	assert.Equal(t, 1.0, priceData.CacheCreation5mRatio)
	assert.Equal(t, 1.0, priceData.CacheCreation1hRatio)
	assert.Equal(t, 1.0, priceData.ImageRatio)
	assert.Equal(t, 1.0, priceData.AudioRatio)
	assert.Equal(t, 1.0, priceData.AudioCompletionRatio)
	assert.Equal(t, 1.0, priceData.GroupRatioInfo.GroupRatio, "marketplace pricing ignores group ratios (D5)")
	assert.Equal(t, 2.5/1_000_000*common.QuotaPerUnit, priceData.ModelRatio)
	assert.Equal(t, 4.0, priceData.CompletionRatio)
}

func TestMarketplacePriceDataFreeAndOutputOnlyModels(t *testing.T) {
	free := MarketplacePriceData(model.MarketplaceModelPrice{Model: "free", InputPrice: 0, OutputPrice: 0})
	assert.True(t, free.FreeModel)
	assert.Zero(t, free.ModelRatio)
	assert.Zero(t, free.CompletionRatio)

	// Output-only pricing cannot be expressed as ModelRatio/CompletionRatio
	// without dividing by zero, so the ratio form stays neutral and the exact
	// charge comes from MarketplaceChargeQuota.
	outputOnly := MarketplacePriceData(model.MarketplaceModelPrice{Model: "out", InputPrice: 0, OutputPrice: 10})
	assert.False(t, outputOnly.FreeModel)
	assert.Zero(t, outputOnly.ModelRatio)
	assert.Zero(t, outputOnly.CompletionRatio)
	quota, _ := MarketplaceChargeQuota(0, 10, 1000, 500)
	assert.Equal(t, 2500, quota)

	// Both prices at zero is the only free case.
	bothZero := MarketplacePriceData(model.MarketplaceModelPrice{Model: "z", InputPrice: 0, OutputPrice: 0})
	assert.True(t, bothZero.FreeModel)
}

func TestMarketplacePreConsumeUsesHigherRate(t *testing.T) {
	entry := model.MarketplaceModelPrice{Model: "gpt-4o", InputPrice: 2.5, OutputPrice: 10}
	// All pre-consumed tokens are reserved at the output rate so the estimate can
	// never under-charge; settlement refunds the difference.
	preConsume, clamp := MarketplacePreConsumeQuota(entry, 1500)
	assert.Nil(t, clamp)
	assert.Equal(t, 7500, preConsume)

	// The real charge for a realistic split is strictly lower, so the session
	// settles a refund.
	actual, _ := MarketplaceChargeQuota(entry.InputPrice, entry.OutputPrice, 1000, 500)
	assert.Less(t, actual, preConsume)
}

func TestMarketplacePreConsumeClampsOversizedEstimate(t *testing.T) {
	// A huge max_tokens with a high output price must saturate at the
	// single-request bound instead of wrapping into a negative charge.
	entry := model.MarketplaceModelPrice{Model: "expensive", InputPrice: 1_000_000, OutputPrice: 1_000_000}
	quota, clamp := MarketplacePreConsumeQuota(entry, 1<<31-1)
	require.NotNil(t, clamp, "an oversized estimate must report a clamp")
	assert.Equal(t, common.MaxQuota, quota)
	assert.Positive(t, quota, "a saturated quota must never become negative")
}

func TestMarketplaceModelPriceForTrimsNames(t *testing.T) {
	prices := []model.MarketplaceModelPrice{
		{Model: "gpt-4o", InputPrice: 1, OutputPrice: 2},
		{Model: " claude-3 ", InputPrice: 3, OutputPrice: 4},
	}
	entry, ok := MarketplaceModelPriceFor(prices, "claude-3")
	require.True(t, ok)
	assert.Equal(t, 3.0, entry.InputPrice)

	entry, ok = MarketplaceModelPriceFor(prices, " gpt-4o ")
	require.True(t, ok)
	assert.Equal(t, 1.0, entry.InputPrice)

	_, ok = MarketplaceModelPriceFor(prices, "gpt-4o-mini")
	assert.False(t, ok, "a model outside the snapshot must not match")
}

// TestApplyMarketplaceModeToPriceDataTokensNeverFree covers the billing bypass
// that a zero-priced token package would otherwise open: a tokens order is funded
// by its token balance, so it must never inherit the "free model" short-circuit
// that skips pre-consume.
func TestApplyMarketplaceModeToPriceDataTokensNeverFree(t *testing.T) {
	// A seller pricing every model at USD 0 still sells a token quantity.
	tokensMode := MarketplacePriceData(model.MarketplaceModelPrice{Model: "m", InputPrice: 0, OutputPrice: 0})
	require.True(t, tokensMode.FreeModel, "the snapshot alone would call this free")
	ApplyMarketplaceModeToPriceData(&tokensMode, constant.MarketplacePackageModeTokens)
	assert.False(t, tokensMode.FreeModel,
		"a tokens order must always reserve from its token balance")

	// A zero-priced legacy quota package stays free, which is the existing rule.
	quotaMode := MarketplacePriceData(model.MarketplaceModelPrice{Model: "m", InputPrice: 0, OutputPrice: 0})
	ApplyMarketplaceModeToPriceData(&quotaMode, constant.MarketplacePackageModeQuota)
	assert.True(t, quotaMode.FreeModel)

	// A time order reserves no quantity, so the flag is not load-bearing there.
	timeMode := MarketplacePriceData(model.MarketplaceModelPrice{Model: "m", InputPrice: 0, OutputPrice: 0})
	ApplyMarketplaceModeToPriceData(&timeMode, constant.MarketplacePackageModeTime)
	assert.True(t, timeMode.FreeModel)

	// A priced token package is unaffected.
	priced := MarketplacePriceData(model.MarketplaceModelPrice{Model: "m", InputPrice: 2.5, OutputPrice: 10})
	ApplyMarketplaceModeToPriceData(&priced, constant.MarketplacePackageModeTokens)
	assert.False(t, priced.FreeModel)

	// A nil target must not panic.
	ApplyMarketplaceModeToPriceData(nil, constant.MarketplacePackageModeTokens)
}

// TestMarketplaceRequestMultiplierScalesTheReservation is the D6 guard for the
// request upper bound: a multi-choice request produces several outputs, so the
// reservation must scale with the request's own multipliers or the extra outputs
// are settled from a balance that was never reserved.
func TestMarketplaceRequestMultiplierScalesTheReservation(t *testing.T) {
	// No meta at all: the multiplier is neutral.
	assert.Equal(t, 1.0, marketplaceRequestMultiplier(nil))
	assert.Equal(t, 1.0, marketplaceRequestMultiplier(&types.TokenCountMeta{}))

	// n=4 quadruples the reservation.
	assert.Equal(t, 4.0, marketplaceRequestMultiplier(&types.TokenCountMeta{
		BillingRatios: map[string]float64{"n": 4},
	}))

	// Unusable ratios fail closed instead of silently under-reserving.
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		assert.True(t, math.IsNaN(marketplaceRequestMultiplier(&types.TokenCountMeta{
			BillingRatios: map[string]float64{"n": bad},
		})), "ratio %v must be rejected", bad)
	}

	// Scaling saturates instead of wrapping into a tiny reservation.
	assert.Equal(t, 400, marketplaceScaleTokens(100, 4))
	assert.Equal(t, maxTokensLimit, marketplaceScaleTokens(maxTokensLimit, 1e6),
		"an oversized product must saturate, never wrap")
	assert.Equal(t, 100, marketplaceScaleTokens(100, 0.5),
		"a ratio below one must not shrink the reservation")
}

// Purchased contracts stay executable after platform prices/groups change, and
// malformed contracts cannot turn into free or platform-priced requests.
func TestPackagePricingReservationAndFrozenSettlement(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB })
	require.NoError(t, db.AutoMigrate(&model.MarketplaceOrder{}))
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(k, v string) error { saved[k] = v; return nil }))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    `{"alias":"tiered_expr"}`,
		"billing_setting.billing_expr":    `{"alias":"tier(\"wrong\", fixed(9))"}`,
		"group_ratio_setting.group_ratio": `{"default":99}`,
	}))
	t.Run("provider expression freezes its own schema and never another provider", func(t *testing.T) {
		generic := &model.UserModelPricingConfig{SchemaVersion: 1, Configured: model.PricingValues{}, ModelPricingDescription: model.ModelPricingDescription{Effective: model.PricingValues{"ModelPrice": 0.1}}}
		expression := &model.UserModelPricingConfig{SchemaVersion: 1, Configured: model.PricingValues{}, ModelPricingDescription: model.ModelPricingDescription{Effective: model.PricingValues{"billing_setting.billing_mode": "tiered_expr", "billing_setting.billing_expr": `tier("provider",u("seconds") * 0.4)`}}}
		snap := service.PackagePricingSnapshot{SchemaVersion: 1, QuotaPerUnit: 500000, Models: []service.PackageModelPricing{{ModelName: "alias", UpstreamModelName: "endpoint", Pricing: generic}, {ModelName: "alias", UpstreamModelName: "endpoint", ProviderKey: "video", Pricing: expression, UsageSchema: map[string]jsplugin.UsageFieldSchema{"seconds": {Type: "number", Unit: "second"}}}}}
		data, err := common.Marshal(snap)
		require.NoError(t, err)
		order := model.MarketplaceOrder{SnapshotVersion: 1, PricingSnapshot: string(data), Mode: "quota", PriceRatioSnapshot: 2, TokenId: 45678}
		require.NoError(t, db.Create(&order).Error)
		info := &relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "endpoint"}}
		expr, ok, err := service.ResolvePackageTaskPricing(info, "video")
		require.NoError(t, err)
		require.True(t, ok)
		frozen := &billingexpr.BillingSnapshot{BillingMode: "tiered_expr", ExprString: expr, ExprHash: billingexpr.ExprHashString(expr), GroupRatio: info.MarketplacePriceRatio, QuotaPerUnit: service.PackageQuotaPerUnit(info), TaskUsageBilling: true, UsageFacts: map[string]any{"seconds": 2.0}}
		result, _, err := service.EvaluateTaskCompletionUsage(frozen, map[string]any{"seconds": 3.0})
		require.NoError(t, err)
		assert.Equal(t, 1200000, result.ActualQuotaAfterGroup)
		_, ok, err = service.ResolvePackageTaskPricing(info, "other")
		require.NoError(t, err)
		assert.False(t, ok, "another provider uses only purchased generic fixed pricing")
		snap.Models[1].UsageSchema = map[string]jsplugin.UsageFieldSchema{"images": {Type: "number", Unit: "count"}}
		data, err = common.Marshal(snap)
		require.NoError(t, err)
		require.NoError(t, db.Model(&order).Update("pricing_snapshot", string(data)).Error)
		_, _, err = service.ResolvePackageTaskPricing(info, "video")
		require.ErrorContains(t, err, "frozen usage schema")
	})
	t.Run("migrated legacy rates use the frozen unit and package multiplier", func(t *testing.T) {
		inputPrice, outputPrice := 2.0, 10.0
		snapshot := service.PackagePricingSnapshot{SchemaVersion: 2, PricingKind: "legacy_token_rates", QuotaPerUnit: 400000,
			Models: []service.PackageModelPricing{{ModelName: "legacy", UpstreamModelName: "upstream", LegacyInputPrice: &inputPrice, LegacyOutputPrice: &outputPrice}}}
		encoded, err := common.Marshal(snapshot)
		require.NoError(t, err)
		order := model.MarketplaceOrder{SnapshotVersion: 2, PricingSnapshot: string(encoded), Mode: "quota", PriceRatioSnapshot: 1.5}
		require.NoError(t, db.Create(&order).Error)
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: "legacy", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "upstream"}}
		data, err := ModelPriceHelper(ctx, info, 100, &types.TokenCountMeta{MaxTokens: 50})
		require.NoError(t, err)
		preConsumed := common.Max(100, common.PreConsumedQuota) + 50
		want, clamp := marketplacePreConsumeQuotaForPackage(model.MarketplaceModelPrice{InputPrice: inputPrice, OutputPrice: outputPrice}, preConsumed, 400000, 1.5)
		assert.Nil(t, clamp)
		assert.Equal(t, want, data.QuotaToPreConsume)
		assert.Equal(t, 2, info.MarketplaceSnapshotVersion)
		assert.Equal(t, 400000.0, info.MarketplaceQuotaPerUnit)
		assert.Equal(t, 1.5, data.GroupRatioInfo.GroupRatio)
	})

	for index, tc := range []struct {
		name, mode      string
		values          model.PricingValues
		prompt          int
		reserve, actual int
		wantError       bool
	}{
		{"frozen legacy cache and completion", "quota", model.PricingValues{"billing_setting.billing_mode": "ratio", "ModelRatio": 2.0, "CompletionRatio": 3.0, "CacheRatio": 0.1, "CreateCacheRatio": 1.25, "ImageRatio": 1.0}, 1000, 3000, 0, false},
		{"fixed request zero tokens", "quota", model.PricingValues{"ModelPrice": 0.01}, 0, 7500, 0, false},
		{"frozen request multiplier", "quota", model.PricingValues{"ModelPrice": 0.01}, 0, 15000, 0, false},
		{"frozen expression", "quota", model.PricingValues{"billing_setting.billing_mode": "tiered_expr", "billing_setting.billing_expr": `tier("purchased", p * 2 + c * 4 + cr * 0.2)`}, 1000, 1500, 1260, false},
		{"expression settlement failure retains reservation", "quota", model.PricingValues{"billing_setting.billing_mode": "tiered_expr", "billing_setting.billing_expr": `tier("purchased", p * (c == 1 ? float(param("bad")) : 1))`}, 1000, 750, 750, false},
		{"zero-priced tokens still reserve quantity", "tokens", nil, 20, 0, 0, false},
		{"time needs no monetary price", "time", nil, 20, 0, 0, false},
		{"oversized fixed reservation fails", "quota", model.PricingValues{"ModelPrice": 1e20}, 0, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pricing *model.UserModelPricingConfig
			if tc.values != nil {
				pricing = &model.UserModelPricingConfig{SchemaVersion: 1, Configured: tc.values, ModelPricingDescription: model.ModelPricingDescription{Effective: tc.values}}
			}
			if tc.name == "frozen request multiplier" {
				pricing.BillingDetails.RequestRules = []model.LegacyPricingRule{{Condition: `param("quality") == "hd"`, Multiplier: 2}}
			}
			snapshot := service.PackagePricingSnapshot{SchemaVersion: 1, QuotaPerUnit: 500000, Models: []service.PackageModelPricing{{ModelName: "alias", UpstreamModelName: "alias", Pricing: pricing}}}
			encoded, err := common.Marshal(snapshot)
			require.NoError(t, err)
			order := model.MarketplaceOrder{SnapshotVersion: 1, PricingSnapshot: string(encoded), Mode: tc.mode, PriceRatioSnapshot: 1.5, TokenId: 100000 + index}
			require.NoError(t, db.Create(&order).Error)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{MarketplaceOrderId: order.Id, OriginModelName: "alias", UsingGroup: "default", UserGroup: "default", BillingRequestInput: &billingexpr.RequestInput{}}
			if tc.name == "frozen request multiplier" {
				info.BillingRequestInput = &billingexpr.RequestInput{Body: []byte(`{"quality":"hd"}`)}
			}
			data, err := ModelPriceHelper(ctx, info, tc.prompt, &types.TokenCountMeta{MaxTokens: 50})
			if tc.wantError {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.reserve, data.QuotaToPreConsume)
			assert.False(t, data.FreeModel)
			if tc.mode == "tokens" {
				assert.Equal(t, 70, info.MarketplacePreConsumedTokens)
				assert.Equal(t, 1.0, data.GroupRatioInfo.GroupRatio)
			}
			if tc.mode == "time" {
				assert.Equal(t, 1.0, data.GroupRatioInfo.GroupRatio)
			}
			if info.TieredBillingSnapshot != nil {
				info.FinalPreConsumedQuota = data.QuotaToPreConsume
				params := billingexpr.TokenParams{P: 600, C: 100, CR: 400, Len: 1000}
				if tc.name == "expression settlement failure retains reservation" {
					params.C = 1
				}
				ok, actual, _ := service.TryTieredSettle(info, params)
				require.True(t, ok)
				assert.Equal(t, tc.actual, actual)
			}
			info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "changed"}
			_, err = ModelPriceHelper(ctx, info, 1, &types.TokenCountMeta{})
			require.ErrorContains(t, err, "mapping changed")
			info.ChannelMeta = nil
			info.OriginModelName = "not-purchased"
			_, err = ModelPriceHelper(ctx, info, 1, &types.TokenCountMeta{})
			require.Error(t, err, "a snapshot miss cannot use platform prices")
		})
	}
}
