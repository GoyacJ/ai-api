package helper

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// MarketplaceTokenRate converts a listing USD price per 1M tokens into the quota
// charged per single token.
func MarketplaceTokenRate(pricePerMillion float64, quotaPerUnit float64) float64 {
	return pricePerMillion / 1_000_000 * quotaPerUnit
}

// MarketplacePriceData builds the PriceData shape the platform billing pipeline
// expects from a listing snapshot entry.
//
// The snapshot stores USD per 1M tokens, so:
//
//	ModelRatio      = input_price / 1_000_000 * QuotaPerUnit
//	CompletionRatio = output_price / input_price     (input_price > 0)
//
// Every cache/audio/image ratio is pinned to 1 because marketplace channels get
// no cache discount (D6), so cached and image prompt tokens are charged at the
// plain input rate.
//
// The ratio form cannot express "input free, output paid" (both prompt and
// completion tokens scale by ModelRatio), so the pre-consumed estimate and the
// settled charge are always recomputed from the snapshot unit prices by
// MarketplaceChargeQuota instead of relying on this PriceData.
func MarketplacePriceData(entry model.MarketplaceModelPrice) hosttypes.PriceData {
	priceData := hosttypes.PriceData{
		FreeModel:            entry.InputPrice == 0 && entry.OutputPrice == 0,
		GroupRatioInfo:       hosttypes.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1},
		CacheRatio:           1,
		CacheCreationRatio:   1,
		CacheCreation5mRatio: 1,
		CacheCreation1hRatio: 1,
		ImageRatio:           1,
		AudioRatio:           1,
		AudioCompletionRatio: 1,
	}
	if entry.InputPrice > 0 {
		priceData.ModelRatio = MarketplaceTokenRate(entry.InputPrice, common.QuotaPerUnit)
		priceData.CompletionRatio = entry.OutputPrice / entry.InputPrice
	}
	return priceData
}

// MarketplaceModelPriceFor resolves a model name against the listing snapshot.
// Names are compared after trimming so a stray space in the snapshot cannot turn
// into a silent free request.
func MarketplaceModelPriceFor(prices []model.MarketplaceModelPrice, modelName string) (model.MarketplaceModelPrice, bool) {
	target := strings.TrimSpace(modelName)
	for _, entry := range prices {
		if strings.TrimSpace(entry.Model) == target {
			return entry, true
		}
	}
	return model.MarketplaceModelPrice{}, false
}

// MarketplaceChargeQuota computes the exact quota for one request from the
// snapshot unit prices: prompt tokens at the input rate, completion tokens at
// the output rate, with no cache, image, audio, or group multiplier.
//
// It is used both for the pre-consumed estimate (with the completion side
// estimated at the higher of the two rates, so the estimate never under-charges)
// and for the settled charge (with the actual completion token count).
func MarketplaceChargeQuota(inputPrice float64, outputPrice float64, promptTokens int, completionTokens int) (int, *common.QuotaClamp) {
	prompt := decimal.NewFromInt(int64(max(promptTokens, 0))).
		Mul(decimal.NewFromFloat(MarketplaceTokenRate(inputPrice, common.QuotaPerUnit)))
	completion := decimal.NewFromInt(int64(max(completionTokens, 0))).
		Mul(decimal.NewFromFloat(MarketplaceTokenRate(outputPrice, common.QuotaPerUnit)))
	return common.QuotaFromDecimalChecked(prompt.Add(completion))
}

// MarketplacePreConsumeQuota estimates the quota to reserve before the upstream
// call. The completion side is unknown at that point, so the estimate uses the
// higher of the two rates for every pre-consumed token: the reservation is then
// always at least the real charge, and settlement corrects any over-reservation.
func MarketplacePreConsumeQuota(entry model.MarketplaceModelPrice, preConsumedTokens int) (int, *common.QuotaClamp) {
	rate := entry.InputPrice
	if entry.OutputPrice > rate {
		rate = entry.OutputPrice
	}
	quota := decimal.NewFromInt(int64(max(preConsumedTokens, 0))).
		Mul(decimal.NewFromFloat(MarketplaceTokenRate(rate, common.QuotaPerUnit)))
	return common.QuotaFromDecimalChecked(quota)
}

// modelPriceHelperMarketplace prices a marketplace request from its order
// snapshot. A model absent from the snapshot is rejected rather than falling
// back to platform pricing (D5).
func modelPriceHelperMarketplace(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (hosttypes.PriceData, error) {
	order, err := model.GetMarketplaceOrderById(info.MarketplaceOrderId)
	if err != nil {
		return hosttypes.PriceData{}, fmt.Errorf("市场订单不存在: %w", err)
	}
	prices, err := model.ParseListingModels(order.ModelsSnapshot)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	billingModelName := info.GetBillingModelName()
	entry, ok := MarketplaceModelPriceFor(prices, billingModelName)
	if !ok {
		return hosttypes.PriceData{}, fmt.Errorf("模型 %s 不在该市场订单的定价快照内，拒绝请求", billingModelName)
	}

	priceData := MarketplacePriceData(entry)

	preConsumedTokens := common.Max(promptTokens, common.PreConsumedQuota)
	if meta.MaxTokens != 0 {
		preConsumedTokens += meta.MaxTokens
	}
	quota, clamp := MarketplacePreConsumeQuota(entry, preConsumedTokens)
	if clamp != nil {
		info.QuotaClamp = clamp
	}
	priceData.QuotaToPreConsume = quota

	info.MarketplaceListingId = order.ListingId
	info.MarketplaceSellerId = order.SellerId
	info.MarketplaceInputPrice = entry.InputPrice
	info.MarketplaceOutputPrice = entry.OutputPrice
	info.PriceData = priceData

	if common.DebugEnabled {
		logger.LogDebug(c, "model_price_helper_marketplace result: model=%s inputPrice=%f outputPrice=%f preConsume=%d",
			billingModelName, entry.InputPrice, entry.OutputPrice, quota)
	}
	return priceData, nil
}
