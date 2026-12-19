package helper

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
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

func marketplacePreConsumeQuotaForPackage(entry model.MarketplaceModelPrice, preConsumedTokens int, quotaPerUnit, priceRatio float64) (int, *common.QuotaClamp) {
	rate := max(entry.InputPrice, entry.OutputPrice)
	quota := decimal.NewFromInt(int64(max(preConsumedTokens, 0))).
		Mul(decimal.NewFromFloat(rate / 1_000_000 * quotaPerUnit)).
		Mul(decimal.NewFromFloat(priceRatio))
	return common.QuotaFromDecimalChecked(quota)
}

// ApplyMarketplaceModeToPriceData aligns the platform billing flags with the
// package mode that actually funds the request.
//
// A tokens order is funded by its token balance, never by the snapshot unit
// prices, so it must not be treated as a free model even when the seller listed
// the model at USD 0. FreeModel makes the pricing pipeline skip pre-consume
// entirely (see PrepareRequestBilling), which would let an order with no tokens
// left keep serving requests, reserving nothing and only reporting the shortfall
// afterwards. quota and time orders keep the existing meaning: a zero-priced
// legacy package is genuinely free, and a time order reserves no quantity anyway.
func ApplyMarketplaceModeToPriceData(priceData *hosttypes.PriceData, mode string) {
	if priceData == nil {
		return
	}
	if mode == constant.MarketplacePackageModeTokens {
		priceData.FreeModel = false
	}
}

// ApplyMarketplaceTokenOutputBound writes a finite output limit into the request
// that will be forwarded upstream. Returning an error for an unknown request type
// keeps token-funded orders closed until that protocol has an enforceable cap.
func ApplyMarketplaceTokenOutputBound(request dto.Request) error {
	defaultLimit := uint(marketplaceDefaultOutputBound)
	switch request := request.(type) {
	case *dto.GeneralOpenAIRequest:
		limit := minPositiveMarketplaceOutputLimit(request.MaxTokens, request.MaxCompletionTokens)
		if limit == 0 {
			if request.MaxTokens != nil || request.MaxCompletionTokens != nil {
				return fmt.Errorf("token marketplace output limit must be positive")
			}
			request.MaxTokens = &defaultLimit
		} else {
			request.MaxTokens = &limit
			request.MaxCompletionTokens = nil
		}
	case *dto.OpenAIResponsesRequest:
		if request.MaxOutputTokens == nil {
			request.MaxOutputTokens = &defaultLimit
		} else if *request.MaxOutputTokens == 0 {
			return fmt.Errorf("token marketplace output limit must be positive")
		}
	case *dto.ClaudeRequest:
		limit := minPositiveMarketplaceOutputLimit(request.MaxTokens, request.MaxTokensToSample)
		if limit == 0 {
			if request.MaxTokens != nil || request.MaxTokensToSample != nil {
				return fmt.Errorf("token marketplace output limit must be positive")
			}
			request.MaxTokens = &defaultLimit
		} else {
			request.MaxTokens = &limit
			request.MaxTokensToSample = nil
		}
	case *dto.GeminiChatRequest:
		if request.GenerationConfig.MaxOutputTokens == nil {
			request.GenerationConfig.MaxOutputTokens = &defaultLimit
		} else if *request.GenerationConfig.MaxOutputTokens == 0 {
			return fmt.Errorf("token marketplace output limit must be positive")
		}
	default:
		return fmt.Errorf("token marketplace cannot enforce an output limit for request type %T", request)
	}
	return nil
}

func minPositiveMarketplaceOutputLimit(limits ...*uint) uint {
	var result uint
	for _, limit := range limits {
		if limit == nil {
			continue
		}
		if *limit == 0 {
			return 0
		}
		if result == 0 || *limit < result {
			result = *limit
		}
	}
	return result
}

// modelPriceHelperMarketplace prices a marketplace request from its order
// snapshot. A model absent from the snapshot is rejected rather than falling
// back to platform pricing (D5).
func modelPriceHelperMarketplace(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (hosttypes.PriceData, error) {
	order, err := model.GetMarketplaceOrderById(info.MarketplaceOrderId)
	if err != nil {
		return hosttypes.PriceData{}, fmt.Errorf("市场订单不存在: %w", err)
	}
	if meta == nil {
		meta = &types.TokenCountMeta{}
	}
	if order.SnapshotVersion != 0 {
		if order.SnapshotVersion >= 2 {
			return modelPriceHelperLegacyPackage(c, info, order, promptTokens, meta)
		}
		return modelPriceHelperPackage(c, info, order, promptTokens, meta)
	}
	info.MarketplaceSnapshotVersion = 0
	info.MarketplacePricingValues = nil
	info.MarketplaceConfigured = nil
	info.MarketplacePriceRatio = 1
	if matched := resolveBillingModelName(info.GetOriginModelName()); matched != "" && matched != info.OriginModelName {
		info.BillingModelName = matched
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

	mode := model.MarketplaceOrderMode(order)

	// 预留量的口径按模式区分，绝不能混用：
	//
	//	tokens  订单的 token 余额就是资金来源，预留必须是真实用量的可靠上界，
	//	        否则结算时余量不足的部分收不回来（见下方 tokens 分支）。
	//	quota   legacy：沿用原公式，只按「已计数输入与预扣基线的较大者」加上
	//	        请求声明的 max_tokens 预留。给它套上 tokens 的上界会把小额旧订单
	//	        直接预扣到不足而被拒，等于改变旧订单的可用性。
	//	time    不按数量预留（有效期就是边界），沿用原公式仅用于日志金额。
	preConsumedTokens := common.Max(promptTokens, common.PreConsumedQuota)
	if meta.MaxTokens != 0 {
		// max_tokens 家族字段已经在各 relay 格式的校验器里受 maxTokensLimit
		// 约束；这里再按同一上界钳制一次，避免任何绕过校验的入口把预留量
		// 抬到无界。请求上界只影响预留额度，不影响实际结算量。
		preConsumedTokens += min(meta.MaxTokens, maxTokensLimit)
	}
	if mode == constant.MarketplacePackageModeTokens {
		outputLimit := meta.MaxTokens
		if outputLimit <= 0 {
			outputLimit = marketplaceDefaultOutputBound
		}
		multiplier := marketplaceRequestMultiplier(meta)
		if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier < 1 {
			return hosttypes.PriceData{}, fmt.Errorf("token marketplace request multiplier is invalid")
		}
		if float64(outputLimit) > float64(maxTokensLimit)/multiplier {
			return hosttypes.PriceData{}, fmt.Errorf("token marketplace output reservation exceeds the platform limit")
		}
		outputBound := int(math.Ceil(float64(outputLimit) * multiplier))
		inputBound := max(promptTokens, 0)
		if inputBound > maxTokensLimit-outputBound {
			return hosttypes.PriceData{}, fmt.Errorf("token marketplace request reservation exceeds the platform limit")
		}
		// Input is sent once; each requested choice can produce one bounded output.
		// This bound matches the finite output limit written to the upstream request.
		preConsumedTokens = inputBound + outputBound
	}
	ApplyMarketplaceModeToPriceData(&priceData, mode)
	info.MarketplaceMode = mode
	info.MarketplaceListingId = order.ListingId
	info.MarketplaceSellerId = order.SellerId
	info.MarketplaceInputPrice = entry.InputPrice
	info.MarketplaceOutputPrice = entry.OutputPrice
	info.PriceData = priceData

	// tokens 套餐按「归一化 token 数量」出资，而不是金额额度：订单的 token
	// 余量就是资金来源，因此这里把请求上界作为预留量交给订单的 token 余额，
	// QuotaToPreConsume 只用于让平台日志金额接近真实值，不参与扣减。
	if mode == constant.MarketplacePackageModeTokens {
		info.MarketplacePreConsumedTokens = preConsumedTokens
		priceData.QuotaToPreConsume = 0
		info.PriceData = priceData
		if common.DebugEnabled {
			logger.LogDebug(c, "model_price_helper_marketplace tokens mode: model=%s reservedTokens=%d",
				billingModelName, preConsumedTokens)
		}
		return priceData, nil
	}

	quota, clamp := MarketplacePreConsumeQuota(entry, preConsumedTokens)
	if clamp != nil {
		info.QuotaClamp = clamp
	}
	priceData.QuotaToPreConsume = quota
	info.PriceData = priceData

	if common.DebugEnabled {
		logger.LogDebug(c, "model_price_helper_marketplace result: model=%s inputPrice=%f outputPrice=%f preConsume=%d",
			billingModelName, entry.InputPrice, entry.OutputPrice, quota)
	}
	return priceData, nil
}

// marketplaceDefaultOutputBound 是请求未声明输出上限时使用的预留上界。
//
// 预留必须是上界，而「没有声明 max_tokens」并不意味着输出为零：上游会用它自己的
// 默认值，通常远大于 0。按 0 预留会让订单在没有资金来源的情况下服务请求，结算时
// 才发现余量不足。取一个与平台预扣基线同量级的保守上界，既覆盖常见响应，又不会
// 让一次小请求占用整张订单。
const marketplaceDefaultOutputBound = 4096

// marketplaceRequestMultiplier 返回本次请求的产出倍率（主要是 n）。
//
// 多 choice 请求一次产出多份输出，输入只算一份，输出要按份数计。倍率来自各 DTO
// 校验器写入的 BillingRatios，因此这里读到的是已经过边界检查的值；非法值一律
// 按 1 处理，绝不放大预留。
func marketplaceRequestMultiplier(meta *types.TokenCountMeta) float64 {
	if meta == nil || len(meta.BillingRatios) == 0 {
		return 1
	}
	multiplier := 1.0
	for _, ratio := range meta.BillingRatios {
		if ratio < 1 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			return math.NaN()
		}
		multiplier *= ratio
	}
	if multiplier <= 1 {
		return 1
	}
	return multiplier
}

// marketplaceScaleTokens 按倍率放大预留量，并在越界时饱和。
//
// 预留只用于占用订单余额，因此宁可多预留（结算会把未用部分归还），也不能因为
// 溢出而回绕成一个很小的数：那会让一次大请求几乎不占额度。
func marketplaceScaleTokens(tokens int, multiplier float64) int {
	if tokens <= 0 || multiplier <= 1 {
		return tokens
	}
	scaled := float64(tokens) * multiplier
	if scaled >= float64(maxTokensLimit) {
		return maxTokensLimit
	}
	return int(scaled)
}

// modelPriceHelperPackage executes only the frozen personal pricing contract.
func modelPriceHelperPackage(c *gin.Context, info *relaycommon.RelayInfo, order *model.MarketplaceOrder, promptTokens int, meta *types.TokenCountMeta) (hosttypes.PriceData, error) {
	provider := info.MarketplaceProviderKey
	if provider == "" {
		provider = c.GetString("task_plugin_key")
	}
	config, err := service.ResolvePackagePricing(info, provider)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	group := HandleGroupRatio(c, info)
	data := hosttypes.PriceData{GroupRatioInfo: group}
	info.TieredBillingSnapshot = nil
	if config != nil && config.Effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
		expression, _ := config.Effective["billing_setting.billing_expr"].(string)
		// Reservation policy is frozen at purchase-contract semantics, not Options.
		data, err = modelPriceHelperTieredExpression(c, info, info.OriginModelName, promptTokens, group, expression, service.PackageQuotaPerUnit(info), 1)
		if err != nil {
			return data, err
		}
	} else if config != nil {
		values := config.Effective
		number := func(key string, fallback float64) float64 {
			if value, ok := values[key].(float64); ok {
				return value
			}
			return fallback
		}
		data.ModelPrice, data.UsePrice = values["ModelPrice"].(float64)
		data.ModelRatio = number("ModelRatio", 0)
		data.CompletionRatio = number("CompletionRatio", 1)
		data.CacheRatio = number("CacheRatio", 1)
		data.CacheCreationRatio = number("CreateCacheRatio", 1.25)
		data.CacheCreation5mRatio = data.CacheCreationRatio
		data.CacheCreation1hRatio = data.CacheCreationRatio * claudeCacheCreation1hMultiplier
		data.ImageRatio = number("ImageRatio", 1)
		data.AudioRatio = number("AudioRatio", 1)
		data.AudioCompletionRatio = number("AudioCompletionRatio", 1)
		quota := float64(max(promptTokens, 0)) * data.ModelRatio
		if data.UsePrice {
			// Legacy request multipliers are frozen in BillingDetails too. Do not
			// consult model-name heuristics that may change after purchase.
			if len(config.BillingDetails.RequestRules) > 0 {
				request, requestErr := ResolveIncomingBillingExprRequestInput(c, info)
				if requestErr != nil {
					return data, requestErr
				}
				for _, rule := range config.BillingDetails.RequestRules {
					expression := fmt.Sprintf("(%s) ? %.17g : 1", rule.Condition, rule.Multiplier)
					multiplier, _, runErr := billingexpr.RunExprWithRequest(expression, billingexpr.TokenParams{}, request)
					if runErr != nil {
						return data, runErr
					}
					data.ModelPrice *= multiplier
				}
			}
			quota = data.ModelPrice * service.PackageQuotaPerUnit(info)
			for name, ratio := range meta.BillingRatios {
				data.AddOtherRatio(name, ratio)
			}
			if request, image := info.Request.(*dto.ImageRequest); image {
				count, countErr := request.ImageCount(false)
				if countErr != nil {
					return data, countErr
				}
				data.AddOtherRatio("n", float64(count))
			}
		}
		info.ImageQuotaBeforeGroup = quota
		data.QuotaToPreConsume, err = common.QuotaFromFloatStrict(data.ApplyOtherRatiosToFloat(quota * group.GroupRatio))
		if err != nil {
			return data, err
		}
	}
	if info.MarketplaceMode == constant.MarketplacePackageModeTokens {
		outputLimit := meta.MaxTokens
		if outputLimit <= 0 {
			outputLimit = marketplaceDefaultOutputBound
		}
		multiplier := marketplaceRequestMultiplier(meta)
		if math.IsNaN(multiplier) || math.IsInf(multiplier, 0) || multiplier < 1 || float64(outputLimit) > float64(maxTokensLimit)/multiplier {
			return data, fmt.Errorf("token marketplace output reservation exceeds the platform limit")
		}
		outputBound := int(math.Ceil(float64(outputLimit) * multiplier))
		inputBound := max(promptTokens, 0)
		if inputBound > maxTokensLimit-outputBound {
			return data, fmt.Errorf("token marketplace request reservation exceeds the platform limit")
		}
		info.MarketplacePreConsumedTokens = inputBound + outputBound
	}
	// All package modes enter their funding session, including zero-priced token
	// orders and time orders whose validity is the funding boundary.
	data.FreeModel = false
	info.PriceData = data
	return data, nil
}

func modelPriceHelperLegacyPackage(c *gin.Context, info *relaycommon.RelayInfo, order *model.MarketplaceOrder, promptTokens int, meta *types.TokenCountMeta) (hosttypes.PriceData, error) {
	if order.Mode != constant.MarketplacePackageModeQuota || order.PriceRatioSnapshot <= 0 || math.IsNaN(order.PriceRatioSnapshot) || math.IsInf(order.PriceRatioSnapshot, 0) {
		return hosttypes.PriceData{}, fmt.Errorf("invalid legacy package pricing snapshot")
	}
	snapshot, err := service.DecodePackagePricingSnapshot(order)
	if err != nil {
		return hosttypes.PriceData{}, err
	}
	var entry *service.PackageModelPricing
	for i := range snapshot.Models {
		if snapshot.Models[i].ModelName == info.OriginModelName {
			entry = &snapshot.Models[i]
			break
		}
	}
	if entry == nil || entry.LegacyInputPrice == nil || entry.LegacyOutputPrice == nil {
		return hosttypes.PriceData{}, fmt.Errorf("model %s has no purchased legacy price", info.OriginModelName)
	}
	if upstream := info.GetUpstreamModelName(); upstream != "" && upstream != entry.UpstreamModelName {
		return hosttypes.PriceData{}, fmt.Errorf("package model mapping changed after purchase")
	}
	legacyPrice := model.MarketplaceModelPrice{Model: entry.ModelName, InputPrice: *entry.LegacyInputPrice, OutputPrice: *entry.LegacyOutputPrice}
	data := MarketplacePriceData(legacyPrice)
	info.MarketplaceSnapshotVersion = order.SnapshotVersion
	info.MarketplacePlanId = order.SubscriptionPlanId
	info.MarketplaceListingId = order.ListingId
	info.MarketplaceSellerId = order.SellerId
	info.MarketplaceMode = model.MarketplaceOrderMode(order)
	info.MarketplaceQuotaPerUnit = snapshot.QuotaPerUnit
	info.MarketplacePriceRatio = order.PriceRatioSnapshot
	info.MarketplaceInputPrice = legacyPrice.InputPrice
	info.MarketplaceOutputPrice = legacyPrice.OutputPrice
	info.MarketplacePricingValues = nil
	info.MarketplaceConfigured = nil
	info.MarketplaceAudioInputPrice = nil
	info.BillingModelName = info.OriginModelName
	data.GroupRatioInfo = HandleGroupRatio(c, info)
	preConsumedTokens := common.Max(promptTokens, common.PreConsumedQuota)
	if meta != nil && meta.MaxTokens > 0 {
		preConsumedTokens += min(meta.MaxTokens, maxTokensLimit)
	}
	quota, clamp := marketplacePreConsumeQuotaForPackage(legacyPrice, preConsumedTokens, snapshot.QuotaPerUnit, order.PriceRatioSnapshot)
	if clamp != nil {
		info.QuotaClamp = clamp
	}
	data.QuotaToPreConsume = quota
	info.PriceData = data
	return data, nil
}
