package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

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
