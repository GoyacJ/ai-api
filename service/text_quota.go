package service

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/tokenkit"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

// marketplaceLocalTokenCount counts a custom-channel marketplace request from
// the request and the reply text instead of the upstream usage (D12).
//
// The input side reuses CountRequestToken, which counts the same prompt the
// platform path estimates. The output side counts the reply text the handler
// published through SetMarketplaceResponseText; a handler that published
// nothing (non-text endpoints are rejected earlier) yields zero completion
// tokens rather than trusting upstream. Local counting must never be reduced to
// an estimate that a seller can inflate, so upstream usage is deliberately
// ignored here and only compared for the deviation warning.
func marketplaceLocalTokenCount(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) (int, int) {
	promptTokens := relayInfo.GetEstimatePromptTokens()
	if relayInfo.Request != nil {
		counted, err := CountRequestToken(ctx, relayInfo.Request.GetTokenCountMeta(), relayInfo)
		if err != nil {
			// Counting can fail on an unreadable remote media file. Fall back to
			// the pre-consume estimate instead of charging nothing for the prompt.
			logger.LogWarn(ctx, fmt.Sprintf("marketplace local prompt count failed: order_id=%d err=%v", relayInfo.MarketplaceOrderId, err))
		} else {
			promptTokens = counted
		}
	}
	completionTokens := tokenkit.Count(relayInfo.GetBillingModelName(), relayInfo.MarketplaceResponseText())
	return max(promptTokens, 0), max(completionTokens, 0)
}

// logMarketplaceUsageDeviation warns when a custom upstream reports usage far
// from the locally counted tokens. It only produces a log line: the charge is
// always the local count, so a dishonest upstream cannot change it.
func logMarketplaceUsageDeviation(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, upstream *dto.Usage, localPrompt, localCompletion int) {
	threshold := marketplace_setting.GetMarketplaceSetting().CustomChannelUsageDeviationThreshold
	if upstream == nil || threshold <= 0 {
		return
	}
	upstreamTotal := upstream.PromptTokens + upstream.CompletionTokens
	localTotal := localPrompt + localCompletion
	larger := max(upstreamTotal, localTotal)
	if larger <= 0 {
		return
	}
	deviation := math.Abs(float64(upstreamTotal-localTotal)) / float64(larger)
	if deviation <= threshold {
		return
	}
	logger.LogWarn(ctx, fmt.Sprintf(
		"marketplace custom channel usage deviation: order_id=%d channel_id=%d model=%s upstream_prompt=%d upstream_completion=%d local_prompt=%d local_completion=%d deviation=%.4f threshold=%.4f",
		relayInfo.MarketplaceOrderId, relayInfo.ChannelId, relayInfo.GetBillingModelName(),
		upstream.PromptTokens, upstream.CompletionTokens, localPrompt, localCompletion, deviation, threshold))
}

// ToolSurchargeItem is one billable tool-call line for consume logs.
type ToolSurchargeItem struct {
	Name  string  `json:"name"`
	Count int     `json:"count"`
	Price float64 `json:"price"`
}

func appendToolSurchargeLogInfo(other *model.LogOther, items []ToolSurchargeItem) {
	if len(items) == 0 {
		return
	}
	other.SetPublic("tool_surcharges", items)
}

type textQuotaSummary struct {
	PromptTokens           int
	CompletionTokens       int
	TotalTokens            int
	CacheTokens            int
	CacheCreationTokens    int
	CacheCreationTokens5m  int
	CacheCreationTokens1h  int
	ImageTokens            int
	AudioTokens            int
	ModelName              string
	TokenName              string
	UseTimeSeconds         int64
	CompletionRatio        float64
	CacheRatio             float64
	ImageRatio             float64
	ModelRatio             float64
	GroupRatio             float64
	ModelPrice             float64
	CacheCreationRatio     float64
	CacheCreationRatio5m   float64
	CacheCreationRatio1h   float64
	Quota                  int
	IsClaudeUsageSemantic  bool
	UsageSemantic          string
	AudioInputPrice        float64
	ToolSurchargeItems     []ToolSurchargeItem
	ToolCallSurchargeQuota decimal.Decimal
	FixedPriceBilling      bool
}

// hasBillableUsage reports whether this request should incur any charge.
// A request can carry zero tokens yet still be billable via a tool-call
// surcharge (e.g. /v1/alpha/search returns no usage but bills one web_search
// call), so token count alone is not sufficient to decide.
func (s *textQuotaSummary) hasBillableUsage() bool {
	return s.FixedPriceBilling || s.TotalTokens > 0 || !s.ToolCallSurchargeQuota.IsZero()
}

func cacheWriteTokensTotal(summary textQuotaSummary) int {
	if summary.CacheCreationTokens5m > 0 || summary.CacheCreationTokens1h > 0 {
		splitCacheWriteTokens := summary.CacheCreationTokens5m + summary.CacheCreationTokens1h
		if summary.CacheCreationTokens > splitCacheWriteTokens {
			return summary.CacheCreationTokens
		}
		return splitCacheWriteTokens
	}
	return summary.CacheCreationTokens
}

func isLegacyClaudeDerivedOpenAIUsage(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) bool {
	if relayInfo == nil || usage == nil {
		return false
	}
	if relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		return false
	}
	if usage.UsageSource != "" || usage.UsageSemantic != "" {
		return false
	}
	return usage.ClaudeCacheCreation5mTokens > 0 || usage.ClaudeCacheCreation1hTokens > 0
}

func collectToolSurchargeItem(items []ToolSurchargeItem, name string, count int, modelName string) []ToolSurchargeItem {
	if count <= 0 {
		return items
	}
	price := operation_setting.GetToolPriceForModel(name, modelName)
	if price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return items
	}
	return append(items, ToolSurchargeItem{
		Name:  name,
		Count: count,
		Price: price,
	})
}

func mergeToolSurchargeItems(items []ToolSurchargeItem) []ToolSurchargeItem {
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].Price < items[j].Price
		}
		return items[i].Name < items[j].Name
	})

	merged := items[:0]
	for _, item := range items {
		lastIndex := len(merged) - 1
		if lastIndex >= 0 &&
			merged[lastIndex].Name == item.Name &&
			merged[lastIndex].Price == item.Price {
			if item.Count > math.MaxInt-merged[lastIndex].Count {
				common.SysError(common.LogText("tool surcharge call count overflow for %s", item.Name))
				merged[lastIndex].Count = math.MaxInt
			} else {
				merged[lastIndex].Count += item.Count
			}
			continue
		}
		merged = append(merged, item)
	}
	return merged
}

func calculateTextToolCallSurcharge(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, summary *textQuotaSummary) decimal.Decimal {
	if relayInfo.MarketplaceSnapshotVersion > 0 {
		// Personal snapshots contain no platform tool-price contract.
		return decimal.Zero
	}
	dGroupRatio := decimal.NewFromFloat(summary.GroupRatio)
	dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)

	var items []ToolSurchargeItem

	if relayInfo.ResponsesUsageInfo != nil {
		for name, tool := range relayInfo.ResponsesUsageInfo.BuiltInTools {
			if tool == nil {
				continue
			}
			count := tool.CallCount
			if count > relaycommon.MaxBillableToolCallCount {
				logger.LogWarn(ctx, common.LogText("tool surcharge call count clamped: tool=%s count=%d", name, count))
				count = relaycommon.MaxBillableToolCallCount
			}
			items = collectToolSurchargeItem(items, name, count, summary.ModelName)
		}
	}
	if relayInfo.RelayMode != relayconstant.RelayModeResponses &&
		strings.HasSuffix(summary.ModelName, "search-preview") {
		items = collectToolSurchargeItem(items, dto.BuildInToolWebSearchPreview, 1, summary.ModelName)
	}

	summary.ToolSurchargeItems = mergeToolSurchargeItems(items)
	var surcharge decimal.Decimal
	for _, item := range summary.ToolSurchargeItems {
		surcharge = surcharge.Add(decimal.NewFromFloat(item.Price).
			Mul(decimal.NewFromInt(int64(item.Count))).
			Div(decimal.NewFromInt(1000)).
			Mul(dGroupRatio).
			Mul(dQuotaPerUnit))
	}

	return surcharge
}

// noteQuotaClamp records the first quota saturation event onto relayInfo so it
// can later be attached to the consume/task log for admin auditing. First
// non-nil clamp wins (a single request may hit multiple conversions).
func noteQuotaClamp(relayInfo *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || relayInfo == nil {
		return
	}
	if relayInfo.QuotaClamp == nil {
		relayInfo.QuotaClamp = clamp
	}
}

func composeTieredTextQuota(relayInfo *relaycommon.RelayInfo, summary textQuotaSummary, tieredQuota int, tieredResult *billingexpr.TieredResult) int {
	if summary.ToolCallSurchargeQuota.IsZero() {
		return tieredQuota
	}

	if tieredResult != nil {
		if snap := relayInfo.TieredBillingSnapshot; snap != nil {
			quota, clamp := common.QuotaFromDecimalChecked(decimal.NewFromFloat(tieredResult.ActualQuotaBeforeGroup).
				Mul(decimal.NewFromFloat(snap.GroupRatio)).
				Add(summary.ToolCallSurchargeQuota))
			noteQuotaClamp(relayInfo, clamp)
			return quota
		}
	}

	// Saturate the final sum, not just the surcharge: tieredQuota can be near
	// MaxQuota and adding the surcharge could push the total past the
	// single-request quota policy bound.
	total, clamp := common.QuotaFromDecimalChecked(
		decimal.NewFromInt(int64(tieredQuota)).Add(summary.ToolCallSurchargeQuota),
	)
	noteQuotaClamp(relayInfo, clamp)
	return total
}

// calculateTextQuotaSummary expects a usage already remapped by
// effectiveBillingUsage; PostTextConsumeQuota performs that remap once and shares
// the result with tiered billing, affinity observation and logging.
func calculateTextQuotaSummary(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage) textQuotaSummary {
	summary := textQuotaSummary{
		ModelName:            relayInfo.GetBillingModelName(),
		TokenName:            ctx.GetString("token_name"),
		UseTimeSeconds:       time.Now().Unix() - relayInfo.StartTime.Unix(),
		CompletionRatio:      relayInfo.PriceData.CompletionRatio,
		CacheRatio:           relayInfo.PriceData.CacheRatio,
		ImageRatio:           relayInfo.PriceData.ImageRatio,
		ModelRatio:           relayInfo.PriceData.ModelRatio,
		GroupRatio:           relayInfo.PriceData.GroupRatioInfo.GroupRatio,
		ModelPrice:           relayInfo.PriceData.ModelPrice,
		CacheCreationRatio:   relayInfo.PriceData.CacheCreationRatio,
		CacheCreationRatio5m: relayInfo.PriceData.CacheCreation5mRatio,
		CacheCreationRatio1h: relayInfo.PriceData.CacheCreation1hRatio,
		UsageSemantic:        usageSemanticFromUsage(relayInfo, usage),
	}
	summary.IsClaudeUsageSemantic = summary.UsageSemantic == "anthropic"

	if usage == nil {
		usage = &dto.Usage{
			PromptTokens:     relayInfo.GetEstimatePromptTokens(),
			CompletionTokens: 0,
			TotalTokens:      relayInfo.GetEstimatePromptTokens(),
		}
	}

	summary.PromptTokens = usage.PromptTokens
	summary.CompletionTokens = usage.CompletionTokens
	summary.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	summary.CacheTokens = usage.PromptTokensDetails.CachedTokens
	summary.CacheCreationTokens = usage.PromptTokensDetails.CacheCreationTokensTotal()
	summary.CacheCreationTokens5m = usage.ClaudeCacheCreation5mTokens
	summary.CacheCreationTokens1h = usage.ClaudeCacheCreation1hTokens
	summary.ImageTokens = usage.PromptTokensDetails.ImageTokens
	summary.AudioTokens = usage.PromptTokensDetails.AudioTokens

	// 市场订单按订单快照定价，不使用平台倍率，也不给缓存/音频/图片折扣（D5/D6）。
	// 这里必须早于任何平台倍率分支返回，避免快照价格被平台逻辑覆盖。
	if relayInfo.MarketplaceOrderId != 0 {
		// custom 上游不可信：上游 usage 可能虚报或缺失，一律按本地计数结算
		// （D12）。上游 usage 只作为对照写入日志，不参与扣费。
		if relayInfo.ChannelMeta != nil && relayInfo.ChannelTrustLevel == constant.ChannelTrustLevelCustom {
			localPrompt, localCompletion := marketplaceLocalTokenCount(ctx, relayInfo)
			logMarketplaceUsageDeviation(ctx, relayInfo, usage, localPrompt, localCompletion)
			summary.PromptTokens = localPrompt
			summary.CompletionTokens = localCompletion
			summary.TotalTokens = localPrompt + localCompletion
			// 缓存/音频/图片/推理都不再作为折扣项，只保留输入/输出两档单价。
			summary.CacheTokens = 0
			summary.CacheCreationTokens = 0
			summary.CacheCreationTokens5m = 0
			summary.CacheCreationTokens1h = 0
			summary.ImageTokens = 0
			summary.AudioTokens = 0
			// 工具调用附加费是平台定价项，不适用于按快照单价计费的市场订单。
			summary.ToolSurchargeItems = nil
			summary.ToolCallSurchargeQuota = decimal.Zero
		} else if relayInfo.MarketplaceMode == constant.MarketplacePackageModeTokens && relayInfo.MarketplaceSnapshotVersion == 0 {
			// tokens 套餐按「归一化输入 + 输出 token 总数」出货，因此输入必须
			// 覆盖全部真实输入，而不只是未缓存的那一段。
			//
			// Anthropic 的 canonical usage 里 PromptTokens 只有 InputTokens
			// （未缓存输入），缓存读取与缓存写入分别记在 CachedTokens 与
			// CachedCreationTokens 上，完整输入在 InputTokens 字段。若这里直接
			// 用 PromptTokens，一次缓存命中的请求会被少扣掉整个缓存段，买家以
			// 极低的成本使用卖家的上游额度。
			//
			// 取值顺序是「完整输入字段优先，缺失时用未缓存输入加缓存两项补全」：
			// 两个分支互斥，因此缓存 token 不会被重复计数。
			inputTokens := marketplaceNormalizedInputTokens(usage, &summary)
			summary.PromptTokens = inputTokens
			summary.TotalTokens = inputTokens + summary.CompletionTokens
		}
		if relayInfo.MarketplaceSnapshotVersion == 0 || relayInfo.MarketplaceSnapshotVersion >= 2 {
			summary.Quota = marketplaceTextQuota(relayInfo, &summary)
			return summary
		}
		if relayInfo.MarketplacePricingValues == nil {
			return summary // Optional monetary pricing on token/time packages.
		}
		// The common legacy engine below consumes only request-scoped PriceData.
		// Expressions settle separately from their frozen BillingSnapshot.
		summary.FixedPriceBilling = relayInfo.PriceData.UsePrice
	}

	legacyClaudeDerived := isLegacyClaudeDerivedOpenAIUsage(relayInfo, usage)
	isOpenRouterClaudeBilling := relayInfo.ChannelMeta != nil &&
		relayInfo.ChannelType == constant.ChannelTypeOpenRouter &&
		summary.IsClaudeUsageSemantic && relayInfo.MarketplaceSnapshotVersion == 0

	if isOpenRouterClaudeBilling {
		summary.PromptTokens -= summary.CacheTokens
		isUsingCustomSettings := relayInfo.PriceData.UsePrice || hasCustomModelRatio(summary.ModelName, relayInfo.PriceData.ModelRatio)
		if summary.CacheCreationTokens == 0 && relayInfo.PriceData.CacheCreationRatio != 1 && usage.Cost != 0 && !isUsingCustomSettings {
			maybeCacheCreationTokens := CalcOpenRouterCacheCreateTokens(*usage, relayInfo.PriceData)
			if maybeCacheCreationTokens >= 0 && summary.PromptTokens >= maybeCacheCreationTokens {
				summary.CacheCreationTokens = maybeCacheCreationTokens
			}
		}
		summary.PromptTokens -= summary.CacheCreationTokens
	}

	dPromptTokens := decimal.NewFromInt(int64(summary.PromptTokens))
	dCacheTokens := decimal.NewFromInt(int64(summary.CacheTokens))
	dImageTokens := decimal.NewFromInt(int64(summary.ImageTokens))
	dAudioTokens := decimal.NewFromInt(int64(summary.AudioTokens))
	dCompletionTokens := decimal.NewFromInt(int64(summary.CompletionTokens))
	dCachedCreationTokens := decimal.NewFromInt(int64(summary.CacheCreationTokens))
	dCompletionRatio := decimal.NewFromFloat(summary.CompletionRatio)
	dCacheRatio := decimal.NewFromFloat(summary.CacheRatio)
	dImageRatio := decimal.NewFromFloat(summary.ImageRatio)
	dModelRatio := decimal.NewFromFloat(summary.ModelRatio)
	dGroupRatio := decimal.NewFromFloat(summary.GroupRatio)
	dModelPrice := decimal.NewFromFloat(summary.ModelPrice)
	dCacheCreationRatio := decimal.NewFromFloat(summary.CacheCreationRatio)
	dCacheCreationRatio5m := decimal.NewFromFloat(summary.CacheCreationRatio5m)
	dCacheCreationRatio1h := decimal.NewFromFloat(summary.CacheCreationRatio1h)
	dQuotaPerUnit := decimal.NewFromFloat(PackageQuotaPerUnit(relayInfo))

	ratio := dModelRatio.Mul(dGroupRatio)
	summary.ToolCallSurchargeQuota = calculateTextToolCallSurcharge(ctx, relayInfo, &summary)

	var audioInputQuota decimal.Decimal
	if !relayInfo.PriceData.UsePrice {
		baseTokens := dPromptTokens

		var cachedTokensWithRatio decimal.Decimal
		if !dCacheTokens.IsZero() {
			if !summary.IsClaudeUsageSemantic && !legacyClaudeDerived {
				baseTokens = baseTokens.Sub(dCacheTokens)
			}
			cachedTokensWithRatio = dCacheTokens.Mul(dCacheRatio)
		}

		var cachedCreationTokensWithRatio decimal.Decimal
		hasSplitCacheCreationTokens := summary.CacheCreationTokens5m > 0 || summary.CacheCreationTokens1h > 0
		if !dCachedCreationTokens.IsZero() || hasSplitCacheCreationTokens {
			if !summary.IsClaudeUsageSemantic && !legacyClaudeDerived {
				baseTokens = baseTokens.Sub(dCachedCreationTokens)
				cachedCreationTokensWithRatio = dCachedCreationTokens.Mul(dCacheCreationRatio)
			} else {
				remaining := max(summary.CacheCreationTokens-summary.CacheCreationTokens5m-summary.CacheCreationTokens1h, 0)
				cachedCreationTokensWithRatio = decimal.NewFromInt(int64(remaining)).Mul(dCacheCreationRatio)
				cachedCreationTokensWithRatio = cachedCreationTokensWithRatio.Add(decimal.NewFromInt(int64(summary.CacheCreationTokens5m)).Mul(dCacheCreationRatio5m))
				cachedCreationTokensWithRatio = cachedCreationTokensWithRatio.Add(decimal.NewFromInt(int64(summary.CacheCreationTokens1h)).Mul(dCacheCreationRatio1h))
			}
		}

		var imageTokensWithRatio decimal.Decimal
		if !dImageTokens.IsZero() {
			baseTokens = baseTokens.Sub(dImageTokens)
			imageTokensWithRatio = dImageTokens.Mul(dImageRatio)
		}

		if !dAudioTokens.IsZero() {
			if relayInfo.MarketplaceSnapshotVersion > 0 {
				if relayInfo.MarketplaceAudioInputPrice != nil {
					summary.AudioInputPrice = *relayInfo.MarketplaceAudioInputPrice
				}
			} else {
				summary.AudioInputPrice = operation_setting.GetGeminiInputAudioPricePerMillionTokens(summary.ModelName)
			}
			if summary.AudioInputPrice > 0 {
				baseTokens = baseTokens.Sub(dAudioTokens)
				audioInputQuota = decimal.NewFromFloat(summary.AudioInputPrice).
					Div(decimal.NewFromInt(1000000)).Mul(dAudioTokens).Mul(dGroupRatio).Mul(dQuotaPerUnit)
			}
		}

		// OpenAI cache-write usage reports unadjusted prefix counts, so
		// cached_tokens + cache_write_tokens can exceed prompt_tokens and the
		// remainder can go negative. Clamp at zero so overlap never turns into
		// a negative base charge.
		if baseTokens.IsNegative() {
			baseTokens = decimal.Zero
		}

		promptQuota := baseTokens.Add(cachedTokensWithRatio).Add(imageTokensWithRatio).Add(cachedCreationTokensWithRatio)
		completionQuota := dCompletionTokens.Mul(dCompletionRatio)
		quotaCalculateDecimal := promptQuota.Add(completionQuota).Mul(ratio)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(audioInputQuota)
		quotaCalculateDecimal = relayInfo.PriceData.ApplyOtherRatiosToDecimal(quotaCalculateDecimal)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(summary.ToolCallSurchargeQuota)

		if relayInfo.MarketplaceSnapshotVersion == 0 && !ratio.IsZero() && quotaCalculateDecimal.LessThanOrEqual(decimal.Zero) {
			quotaCalculateDecimal = decimal.NewFromInt(1)
		}
		quota, clamp := common.QuotaFromDecimalChecked(quotaCalculateDecimal)
		summary.Quota = quota
		noteQuotaClamp(relayInfo, clamp)
	} else {
		quotaCalculateDecimal := dModelPrice.Mul(dQuotaPerUnit).Mul(dGroupRatio)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(audioInputQuota)
		quotaCalculateDecimal = relayInfo.PriceData.ApplyOtherRatiosToDecimal(quotaCalculateDecimal)
		quotaCalculateDecimal = quotaCalculateDecimal.Add(summary.ToolCallSurchargeQuota)
		quota, clamp := common.QuotaFromDecimalChecked(quotaCalculateDecimal)
		summary.Quota = quota
		noteQuotaClamp(relayInfo, clamp)
	}

	if !summary.hasBillableUsage() {
		summary.Quota = 0
	} else if relayInfo.MarketplaceSnapshotVersion == 0 && !ratio.IsZero() && summary.Quota == 0 {
		summary.Quota = 1
	}

	return summary
}

func usageSemanticFromUsage(relayInfo *relaycommon.RelayInfo, usage *dto.Usage) string {
	if usage != nil && usage.UsageSemantic != "" {
		return usage.UsageSemantic
	}
	if relayInfo != nil && relayInfo.GetFinalRequestRelayFormat() == types.RelayFormatClaude {
		return "anthropic"
	}
	return "openai"
}

func PostTextConsumeQuota(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, usage *dto.Usage, extraContent []*common.Message) {
	originUsage := usage
	billingUsage := effectiveBillingUsage(usage)
	if usage == nil {
		extraContent = append(extraContent, common.NewMessage("Upstream returned no usage"))
	}
	if originUsage != nil {
		ObserveChannelAffinityUsageCacheByRelayFormat(ctx, billingUsage, relayInfo.GetFinalRequestRelayFormat())
	}

	adminRejectReason := common.GetContextKeyString(ctx, constant.ContextKeyAdminRejectReason)
	summary := calculateTextQuotaSummary(ctx, relayInfo, billingUsage)

	var tieredResult *billingexpr.TieredResult
	var tieredTokens billingexpr.TokenParams
	tieredBillingApplied := false
	snap := relayInfo.TieredBillingSnapshot
	// Providers normally estimate missing usage before settlement. Preserve the
	// same prompt estimate when a fixed-price expression reaches us without it;
	// its conditions must still run and may select a token-priced fallback.
	if billingUsage == nil && snap != nil && billingexpr.UsesFixedPricingByHash(snap.ExprString, snap.ExprHash) {
		billingUsage = &dto.Usage{PromptTokens: summary.PromptTokens, CompletionTokens: summary.CompletionTokens, TotalTokens: summary.TotalTokens}
	}
	if billingUsage != nil {
		if relayInfo.MarketplaceSnapshotVersion > 0 && relayInfo.ChannelMeta != nil && relayInfo.ChannelTrustLevel == constant.ChannelTrustLevelCustom {
			billingUsage = &dto.Usage{PromptTokens: summary.PromptTokens, CompletionTokens: summary.CompletionTokens, TotalTokens: summary.TotalTokens}
		}
		var tieredUsedVars map[string]bool
		if snap := relayInfo.TieredBillingSnapshot; snap != nil {
			tieredUsedVars = billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
		}
		tieredTokens = BuildTieredTokenParams(billingUsage, summary.IsClaudeUsageSemantic, tieredUsedVars)
		// 市场订单永远按快照单价结算，即使该模型在平台上配置了分层表达式也
		// 不生效（D5）。ModelPriceHelper 不再为市场订单建立 tiered 快照，这里
		// 再做一次显式短路，避免以后有人误把快照带进来。
		tieredOk, tieredQuota, tieredRes := false, 0, (*billingexpr.TieredResult)(nil)
		if relayInfo.MarketplaceOrderId == 0 || relayInfo.MarketplaceSnapshotVersion > 0 {
			tieredOk, tieredQuota, tieredRes = TryTieredSettle(relayInfo, tieredTokens)
		}
		if tieredOk {
			tieredBillingApplied = true
			tieredResult = tieredRes
			summary.Quota = composeTieredTextQuota(relayInfo, summary, tieredQuota, tieredRes)
			summary.FixedPriceBilling = isFixedPriceSettlement(relayInfo, tieredRes)
			if summary.FixedPriceBilling {
				summary.AudioInputPrice = 0
			}
		}
	}

	for _, item := range summary.ToolSurchargeItems {
		q := decimal.NewFromFloat(item.Price).
			Mul(decimal.NewFromInt(int64(item.Count))).
			Div(decimal.NewFromInt(1000)).
			Mul(decimal.NewFromFloat(summary.GroupRatio)).
			Mul(decimal.NewFromFloat(common.QuotaPerUnit))
		extraContent = append(extraContent, common.NewMessage("{{name}} called {{count}} times, cost {{quota}}", map[string]any{
			"name":  item.Name,
			"count": item.Count,
			"quota": logger.FormatQuota(common.QuotaFromDecimal(q)),
		}))
	}
	if summary.AudioInputPrice > 0 && summary.AudioTokens > 0 {
		q := decimal.NewFromFloat(summary.AudioInputPrice).Div(decimal.NewFromInt(1000000)).Mul(decimal.NewFromInt(int64(summary.AudioTokens))).Mul(decimal.NewFromFloat(summary.GroupRatio)).Mul(decimal.NewFromFloat(common.QuotaPerUnit))
		extraContent = append(extraContent, common.NewMessage("Audio input cost {{quota}}", map[string]any{"quota": logger.FormatQuota(common.QuotaFromDecimal(q))}))
	}

	if !summary.hasBillableUsage() {
		extraContent = append(extraContent, common.NewMessage("Upstream returned no usage, so nothing was charged (possibly an upstream timeout)"))
		logger.LogError(ctx, common.LogText("total tokens is 0, cannot consume quota, userId %d, channelId %d, tokenId %d, model %s， pre-consumed quota %d", relayInfo.UserId, relayInfo.ChannelId, relayInfo.TokenId, summary.ModelName, relayInfo.FinalPreConsumedQuota))
	} else {
		model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, summary.Quota)
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, summary.Quota)
	}

	// token 套餐的出货量必须在结算之前写回 relayInfo：SettleBilling 会调用
	// TokensFunding 按 token 数量结算订单余额，晚于它赋值会让本次用量按 0 结算，
	// 订单的 token 余额永远扣不掉。summary 已是归一化后的输入 + 输出 token
	// （custom 上游按本地计数），与账单口径一致。
	if relayInfo.MarketplaceOrderId != 0 &&
		relayInfo.MarketplaceMode == constant.MarketplacePackageModeTokens {
		inputTokens := summary.PromptTokens
		if relayInfo.MarketplaceSnapshotVersion > 0 && !(relayInfo.ChannelMeta != nil && relayInfo.ChannelTrustLevel == constant.ChannelTrustLevelCustom) {
			if billingUsage != nil && billingUsage.InputTokens > 0 {
				inputTokens = billingUsage.InputTokens
			} else if summary.IsClaudeUsageSemantic {
				inputTokens, _ = common.QuotaFromDecimalChecked(decimal.NewFromInt(int64(max(summary.PromptTokens, 0))).Add(decimal.NewFromInt(int64(max(summary.CacheTokens, 0)))).Add(decimal.NewFromInt(int64(max(cacheWriteTokensTotal(summary), 0)))))
			}
		}
		relayInfo.MarketplaceActualTokens, _ = common.QuotaFromDecimalChecked(decimal.NewFromInt(int64(max(inputTokens, 0))).Add(decimal.NewFromInt(int64(max(summary.CompletionTokens, 0)))))
	}

	if err := SettleBilling(ctx, relayInfo, summary.Quota); err != nil {
		logger.LogError(ctx, common.LogText("error settling billing: %s", err.Error()))
	}

	// 市场订单结算完成后释放卖家收入。收入按订单自身的累计计数器与套餐模式
	// 确认；token 计数器已由上面的 TokensFunding 结算写入，这里不再重复扣减。
	if relayInfo.MarketplaceOrderId != 0 {
		if err := SettleMarketplaceOrderUsage(relayInfo.MarketplaceOrderId, summary.Quota); err != nil {
			logger.LogError(ctx, "error settling marketplace seller income: "+err.Error())
		}
	}

	logModel := summary.ModelName
	if strings.HasPrefix(logModel, "gpt-4-gizmo") {
		logModel = "gpt-4-gizmo-*"
		extraContent = append(extraContent, common.NewMessage("Model {{model}}", map[string]any{"model": summary.ModelName}))
	}
	if strings.HasPrefix(logModel, "gpt-4o-gizmo") {
		logModel = "gpt-4o-gizmo-*"
		extraContent = append(extraContent, common.NewMessage("Model {{model}}", map[string]any{"model": summary.ModelName}))
	}

	var other *model.LogOther
	if summary.IsClaudeUsageSemantic {
		other = GenerateClaudeOtherInfo(ctx, relayInfo,
			summary.ModelRatio, summary.GroupRatio, summary.CompletionRatio,
			summary.CacheTokens, summary.CacheRatio,
			summary.CacheCreationTokens, summary.CacheCreationRatio,
			summary.CacheCreationTokens5m, summary.CacheCreationRatio5m,
			summary.CacheCreationTokens1h, summary.CacheCreationRatio1h,
			summary.ModelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
		other.SetPublic("usage_semantic", "anthropic")
	} else {
		other = GenerateTextOtherInfo(ctx, relayInfo, summary.ModelRatio, summary.GroupRatio, summary.CompletionRatio, summary.CacheTokens, summary.CacheRatio, summary.ModelPrice, relayInfo.PriceData.GroupRatioInfo.GroupSpecialRatio)
	}
	appendUsageBillingPathForLog(other, common.GetContextKeyBool(ctx, constant.ContextKeyLocalCountTokens), originUsage)
	if relayInfo.MarketplaceOrderId != 0 && relayInfo.ChannelMeta != nil && relayInfo.ChannelTrustLevel == constant.ChannelTrustLevelCustom {
		// custom 渠道的扣费来自本地计数而不是上游 usage；日志必须写明真实来源，
		// 并把上游自报的 usage 原样留档，便于对账与偏差排查（C2）。
		other.SetAdmin("usage_billing_path", usageBillingPathMarketplaceLocal)
		if originUsage != nil {
			other.SetAdmin("upstream_usage", map[string]any{
				"prompt_tokens":     originUsage.PromptTokens,
				"completion_tokens": originUsage.CompletionTokens,
				"total_tokens":      originUsage.TotalTokens,
			})
		}
	}
	if adminRejectReason != "" {
		other.SetAdmin("reject_reason", adminRejectReason)
	}
	if summary.ImageTokens != 0 {
		other.SetPublic("image", true)
		other.SetPublic("image_ratio", summary.ImageRatio)
		other.SetPublic("image_output", summary.ImageTokens)
	}
	appendToolSurchargeLogInfo(other, summary.ToolSurchargeItems)
	if summary.AudioInputPrice > 0 && summary.AudioTokens > 0 {
		other.SetPublic("audio_input_seperate_price", true)
		other.SetPublic("audio_input_token_count", summary.AudioTokens)
		other.SetPublic("audio_input_price", summary.AudioInputPrice)
	}
	if summary.CacheCreationTokens > 0 {
		other.SetPublic("cache_creation_tokens", summary.CacheCreationTokens)
		other.SetPublic("cache_creation_ratio", summary.CacheCreationRatio)
	}
	if summary.CacheCreationTokens5m > 0 {
		other.SetPublic("cache_creation_tokens_5m", summary.CacheCreationTokens5m)
		other.SetPublic("cache_creation_ratio_5m", summary.CacheCreationRatio5m)
	}
	if summary.CacheCreationTokens1h > 0 {
		other.SetPublic("cache_creation_tokens_1h", summary.CacheCreationTokens1h)
		other.SetPublic("cache_creation_ratio_1h", summary.CacheCreationRatio1h)
	}
	cacheWriteTokens := cacheWriteTokensTotal(summary)
	if cacheWriteTokens > 0 {
		// cache_write_tokens: normalized cache creation total for UI display.
		// If split 5m/1h values are present, this is their sum; otherwise it falls back
		// to cache_creation_tokens.
		other.SetPublic("cache_write_tokens", cacheWriteTokens)
	}
	if relayInfo.GetFinalRequestRelayFormat() != types.RelayFormatClaude && billingUsage != nil && billingUsage.UsageSource != "" && billingUsage.InputTokens > 0 {
		// input_tokens_total: explicit normalized total input used by the usage log UI.
		// Only write this field when upstream/current conversion has already provided a
		// reliable total input value and tagged the usage source. Do not infer it from
		// prompt/cache fields here, otherwise old upstream payloads may be double-counted.
		other.SetPublic("input_tokens_total", billingUsage.InputTokens)
	}
	if tieredBillingApplied {
		InjectTieredBillingInfo(other, relayInfo, tieredResult)

	}

	attachQuotaSaturation(ctx, relayInfo, other)

	model.RecordConsumeLog(ctx, relayInfo.UserId, model.RecordConsumeLogParams{
		ChannelId:          relayInfo.ChannelId,
		PromptTokens:       summary.PromptTokens,
		CompletionTokens:   summary.CompletionTokens,
		ModelName:          logModel,
		TokenName:          summary.TokenName,
		Quota:              summary.Quota,
		Content:            extraContent,
		TokenId:            relayInfo.TokenId,
		UseTimeSeconds:     int(summary.UseTimeSeconds),
		IsStream:           relayInfo.IsStream,
		Group:              relayInfo.UsingGroup,
		Other:              other,
		MarketplaceOrderId: relayInfo.MarketplaceOrderId,
	})
	relayInfo.PerformanceOutputTokens = int64(summary.CompletionTokens)
}

// marketplaceNormalizedInputTokens 返回 tokens 套餐应当计费的全部输入 token。
//
// Anthropic 系的 canonical usage 把「未缓存输入」放在 PromptTokens，把缓存读取与
// 缓存写入放在 PromptTokensDetails 上，完整输入在 InputTokens 字段。两种表示不会
// 同时有值，因此这里的顺序是安全的：优先使用已经包含全部的完整输入字段，缺失时
// 用未缓存输入补上缓存两项，缓存 token 不会被重复计数。
//
// 其他语义（OpenAI / Gemini）的 canonical usage 已经把缓存并入 PromptTokens，
// 此时补加项为 0，结果与原值一致。
func marketplaceNormalizedInputTokens(usage *dto.Usage, summary *textQuotaSummary) int {
	if usage == nil {
		return summary.PromptTokens
	}
	if usage.InputTokens > 0 {
		return usage.InputTokens
	}
	uncached := max(summary.PromptTokens, 0)
	cachedRead := max(summary.CacheTokens, 0)
	cachedWrite := max(summary.CacheCreationTokens, 0)
	if cachedRead == 0 && cachedWrite == 0 {
		return uncached
	}
	// 未缓存输入与缓存项之和才是完整输入。防止上游把缓存项也计入 PromptTokens
	// 时重复相加：只有当 PromptTokens 小于等于缓存读取量时才认定为「已包含」。
	if cachedRead > 0 && uncached <= cachedRead {
		return uncached + cachedWrite
	}
	return uncached + cachedRead + cachedWrite
}
