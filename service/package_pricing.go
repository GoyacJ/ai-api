package service

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
)

// PackagePricingSnapshot freezes complete personal pricing, including resolved
// legacy defaults. Nil Pricing is allowed only for quantity/time-funded orders.
type PackagePricingSnapshot struct {
	SchemaVersion int                   `json:"schema_version"`
	PricingKind   string                `json:"pricing_kind,omitempty"`
	QuotaPerUnit  float64               `json:"quota_per_unit"`
	Models        []PackageModelPricing `json:"models"`
}

type PackageModelPricing struct {
	ModelName         string                               `json:"model_name"`
	ProviderKey       string                               `json:"provider_key"`
	UpstreamModelName string                               `json:"upstream_model_name"`
	Version           string                               `json:"version"`
	Pricing           *model.UserModelPricingConfig        `json:"pricing,omitempty"`
	LegacyInputPrice  *float64                             `json:"legacy_input_price,omitempty"`
	LegacyOutputPrice *float64                             `json:"legacy_output_price,omitempty"`
	UsageSchema       map[string]jsplugin.UsageFieldSchema `json:"usage_schema,omitempty"`
}

func DecodePackagePricingSnapshot(order *model.MarketplaceOrder) (*PackagePricingSnapshot, error) {
	if order == nil || order.SnapshotVersion != 1 && order.SnapshotVersion != 2 && order.SnapshotVersion != 3 {
		return nil, fmt.Errorf("unsupported package pricing snapshot version")
	}
	var snapshot PackagePricingSnapshot
	if err := common.UnmarshalJsonStr(order.PricingSnapshot, &snapshot); err != nil {
		return nil, err
	}
	expectedSchemaVersion := order.SnapshotVersion
	if snapshot.SchemaVersion != expectedSchemaVersion || snapshot.QuotaPerUnit <= 0 || math.IsNaN(snapshot.QuotaPerUnit) || math.IsInf(snapshot.QuotaPerUnit, 0) || len(snapshot.Models) == 0 {
		return nil, fmt.Errorf("invalid package pricing snapshot")
	}
	if order.SnapshotVersion == 2 && snapshot.PricingKind != "legacy_token_rates" {
		return nil, fmt.Errorf("unsupported package pricing kind")
	}
	if order.SnapshotVersion == 3 && snapshot.PricingKind != "plan_model_prices" {
		return nil, fmt.Errorf("unsupported package pricing kind")
	}
	if order.SnapshotVersion == 2 && model.MarketplaceOrderMode(order) != constant.MarketplacePackageModeQuota {
		return nil, fmt.Errorf("legacy token-rate pricing requires a quota package")
	}
	if order.SnapshotVersion == 1 && snapshot.PricingKind != "" && snapshot.PricingKind != "personal_model_pricing" {
		return nil, fmt.Errorf("unsupported package pricing kind")
	}
	seen := map[string]bool{}
	for _, entry := range snapshot.Models {
		key := entry.ModelName + "\x00" + entry.ProviderKey
		if strings.TrimSpace(entry.ModelName) == "" || strings.TrimSpace(entry.UpstreamModelName) == "" || seen[key] {
			return nil, fmt.Errorf("invalid or duplicate package pricing identity")
		}
		seen[key] = true
		if order.SnapshotVersion >= 2 {
			for _, price := range []*float64{entry.LegacyInputPrice, entry.LegacyOutputPrice} {
				if price == nil || *price < 0 || math.IsNaN(*price) || math.IsInf(*price, 0) {
					return nil, fmt.Errorf("invalid frozen legacy model price")
				}
			}
			if entry.Pricing != nil || entry.UsageSchema != nil {
				return nil, fmt.Errorf("legacy pricing snapshot contains personal pricing data")
			}
			continue
		}
		if entry.Pricing == nil {
			if model.MarketplaceOrderMode(order) == constant.MarketplacePackageModeQuota {
				return nil, fmt.Errorf("quota package pricing is missing")
			}
			continue
		}
		config := entry.Pricing
		if config.SchemaVersion != 1 || config.Configured == nil || config.Effective == nil {
			return nil, fmt.Errorf("invalid personal pricing snapshot")
		}
		for key, value := range config.Effective {
			if key == "billing_setting.billing_mode" || key == "billing_setting.billing_expr" {
				continue
			}
			number, ok := value.(float64)
			if !ok || number < 0 || math.IsNaN(number) || math.IsInf(number, 0) {
				return nil, fmt.Errorf("invalid frozen pricing field %s", key)
			}
		}
		if config.Effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
			expression, ok := config.Effective["billing_setting.billing_expr"].(string)
			if !ok || strings.TrimSpace(expression) == "" {
				return nil, fmt.Errorf("package billing expression is missing")
			}
			if _, err := billingexpr.CompileFromCache(expression); err != nil {
				return nil, err
			}
		} else {
			if mode, ok := config.Effective["billing_setting.billing_mode"].(string); ok && mode != billing_setting.BillingModeRatio {
				return nil, fmt.Errorf("unsupported package billing mode")
			}
			if _, fixed := config.Effective["ModelPrice"]; !fixed {
				for _, key := range []string{"ModelRatio", "CompletionRatio", "CacheRatio", "CreateCacheRatio", "ImageRatio"} {
					if _, ok := config.Effective[key].(float64); !ok {
						return nil, fmt.Errorf("frozen pricing field %s is missing", key)
					}
				}
			}
		}
		for _, rule := range config.BillingDetails.RequestRules {
			if rule.Multiplier < 0 || math.IsNaN(rule.Multiplier) || math.IsInf(rule.Multiplier, 0) {
				return nil, fmt.Errorf("invalid frozen request multiplier")
			}
			if _, err := billingexpr.CompileFromCache(fmt.Sprintf("(%s) ? %.17g : 1", rule.Condition, rule.Multiplier)); err != nil {
				return nil, err
			}
		}
		for _, price := range []*float64{config.BillingDetails.AudioInputPrice, config.BillingDetails.AudioOutputPrice} {
			if price != nil && (*price < 0 || math.IsNaN(*price) || math.IsInf(*price, 0)) {
				return nil, fmt.Errorf("invalid frozen audio price")
			}
		}
	}
	return &snapshot, nil
}

// ResolvePackagePricing binds the exact client model and executing provider to
// its purchased contract. Provider fallback is confined to the snapshot.
func ResolvePackagePricing(info *relaycommon.RelayInfo, provider string) (*model.UserModelPricingConfig, error) {
	order, err := model.GetMarketplaceOrderById(info.MarketplaceOrderId)
	if err != nil {
		return nil, err
	}
	snapshot, err := DecodePackagePricingSnapshot(order)
	if err != nil {
		return nil, err
	}
	if order.SnapshotVersion >= 2 {
		return nil, nil
	}
	var selected *PackageModelPricing
	for i := range snapshot.Models {
		entry := &snapshot.Models[i]
		if entry.ModelName != info.OriginModelName {
			continue
		}
		if entry.ProviderKey == provider {
			selected = entry
			break
		}
		if entry.ProviderKey == "" {
			selected = entry
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("model %s has no purchased pricing for provider %s", info.OriginModelName, provider)
	}
	if upstream := info.GetUpstreamModelName(); upstream != "" && upstream != selected.UpstreamModelName {
		return nil, fmt.Errorf("package model mapping changed after purchase")
	}
	ratio := 1.0
	if model.MarketplaceOrderMode(order) == constant.MarketplacePackageModeQuota {
		ratio = order.PriceRatioSnapshot
		if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			return nil, fmt.Errorf("invalid package price ratio")
		}
	}
	info.MarketplaceSnapshotVersion = order.SnapshotVersion
	info.MarketplacePlanId = order.SubscriptionPlanId
	info.MarketplaceListingId = order.ListingId
	info.MarketplaceSellerId = order.SellerId
	info.MarketplaceMode = model.MarketplaceOrderMode(order)
	info.MarketplaceQuotaPerUnit = snapshot.QuotaPerUnit
	info.MarketplacePriceRatio = ratio
	info.MarketplaceProviderKey = provider
	info.MarketplacePricingValues = nil
	info.MarketplaceConfigured = nil
	info.MarketplaceAudioInputPrice = nil
	info.BillingModelName = info.OriginModelName
	if selected.Pricing != nil {
		info.MarketplacePricingValues = selected.Pricing.Effective
		info.MarketplaceConfigured = selected.Pricing.Configured
		info.MarketplaceAudioInputPrice = selected.Pricing.BillingDetails.AudioInputPrice
	}
	return selected.Pricing, nil
}

func PackageQuotaPerUnit(info *relaycommon.RelayInfo) float64 {
	if info != nil && info.MarketplaceSnapshotVersion > 0 {
		return info.MarketplaceQuotaPerUnit
	}
	return common.QuotaPerUnit
}

// ResolvePackageTaskPricing is the task submission counterpart of HTTP pricing.
// A legacy order has no task-usage expression and keeps its v0 behavior.
func ResolvePackageTaskPricing(info *relaycommon.RelayInfo, provider string) (string, bool, error) {
	if info == nil || model.DB == nil {
		return "", false, fmt.Errorf("package pricing storage is unavailable")
	}
	order, err := model.GetMarketplaceOrderById(info.MarketplaceOrderId)
	if err != nil {
		return "", false, err
	}
	if order.SnapshotVersion == 0 {
		return "", false, nil
	}
	config, err := ResolvePackagePricing(info, provider)
	if err != nil || config == nil {
		return "", false, err
	}
	if config.Effective["billing_setting.billing_mode"] != billing_setting.BillingModeTieredExpr {
		return "", false, nil
	}
	expression, _ := config.Effective["billing_setting.billing_expr"].(string)
	snapshot, err := DecodePackagePricingSnapshot(order)
	if err != nil {
		return "", false, err
	}
	var schema map[string]jsplugin.UsageFieldSchema
	for _, entry := range snapshot.Models {
		if entry.ModelName != info.OriginModelName {
			continue
		}
		if entry.ProviderKey == provider {
			schema = entry.UsageSchema
			break
		}
		if entry.ProviderKey == "" {
			schema = entry.UsageSchema
		}
	}
	if !billing_setting.TaskExprCompatible(expression, schema) {
		return "", false, fmt.Errorf("package task pricing has no compatible frozen usage schema")
	}
	return expression, true, nil
}
