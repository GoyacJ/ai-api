package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
	"gorm.io/gorm"
)

var ErrPackageQuoteChanged = common.NewMessage("Package quote changed or expired; request a new quote")

type PackagePurchaseRequest struct {
	PlanId         int    `json:"plan_id"`
	QuoteVersion   string `json:"quote_version"`
	IdempotencyKey string `json:"idempotency_key"`
	Consent        bool   `json:"consent"`
}

type PackageQuote struct {
	PlanId          int          `json:"plan_id"`
	SnapshotVersion int          `json:"snapshot_version"`
	QuoteVersion    string       `json:"quote_version"`
	Offer           PackageOffer `json:"offer"`
	PriceAmount     float64      `json:"price_amount"`
	Currency        string       `json:"currency"`
	PaidQuota       int64        `json:"paid_quota"`
	ExpiresAt       int64        `json:"expires_at"`
	Models          []string     `json:"models"`
	Endpoints       []string     `json:"endpoints"`
	RiskLabel       string       `json:"risk_label"`
	// ServiceStartTime / ServiceEndTime / Quantity mirror the published offer so
	// buyers can see the window and remaining copies without a second request.
	ServiceStartTime int64 `json:"service_start_time"`
	ServiceEndTime   int64 `json:"service_end_time"`
	Quantity         int   `json:"quantity"`
}

// PackageOffer is the safe, buyer-visible projection of the exact contract
// covered by a quote signature. It intentionally has no channel routing fields.
type PackageOffer struct {
	SchemaVersion        int                 `json:"schema_version"`
	PlanId               int                 `json:"plan_id"`
	PlanVersion          int64               `json:"plan_version"`
	Title                string              `json:"title"`
	Description          string              `json:"description"`
	SellerId             int                 `json:"seller_id"`
	SellerName           string              `json:"seller_name"`
	PriceAmount          float64             `json:"price_amount"`
	Currency             string              `json:"currency"`
	PaidQuota            int64               `json:"paid_quota"`
	SalePriceSource      string              `json:"sale_price_source"`
	Mode                 string              `json:"mode"`
	TotalAmount          int64               `json:"total_amount"`
	TotalTokens          int64               `json:"total_tokens"`
	DurationSeconds      int64               `json:"duration_seconds"`
	MaxRequestsPerMinute int                 `json:"max_requests_per_minute"`
	MaxConcurrency       int                 `json:"max_concurrency"`
	BillingMultiplier    float64             `json:"billing_multiplier"`
	Models               []string            `json:"models"`
	Endpoints            []string            `json:"endpoints"`
	PricingSource        string              `json:"pricing_source"`
	PricingRuleVersion   int                 `json:"pricing_rule_version"`
	QuotaPerUnit         float64             `json:"quota_per_unit"`
	PricingModels        []PackageOfferModel `json:"pricing_models"`
	RiskLabel            string              `json:"risk_label"`
	ExpiresAt            int64               `json:"expires_at"`
	QuoteVersion         string              `json:"quote_version"`
	ServiceStartTime     int64               `json:"service_start_time"`
	ServiceEndTime       int64               `json:"service_end_time"`
	Quantity             int                 `json:"quantity"`
}

// PackageOfferModel excludes UpstreamModelName, channel settings, and secrets.
type PackageOfferModel struct {
	Model             string                               `json:"model"`
	ProviderKey       string                               `json:"provider_key,omitempty"`
	LegacyInputPrice  *float64                             `json:"legacy_input_price,omitempty"`
	LegacyOutputPrice *float64                             `json:"legacy_output_price,omitempty"`
	Effective         model.PricingValues                  `json:"effective,omitempty"`
	CacheWriteMode    model.CacheWriteMode                 `json:"cache_write_mode,omitempty"`
	BillingDetails    model.LegacyBillingDetails           `json:"billing_details,omitempty"`
	UsageSchema       map[string]jsplugin.UsageFieldSchema `json:"usage_schema,omitempty"`
}

type packageQuoteContract struct {
	Plan               model.SubscriptionPlan `json:"plan"`
	ChannelFingerprint string                 `json:"channel_fingerprint"`
	ChannelType        int                    `json:"channel_type"`
	ChannelModels      string                 `json:"channel_models"`
	ModelMapping       string                 `json:"model_mapping"`
	ChannelSettings    string                 `json:"channel_settings"`
	TrustLevel         int                    `json:"trust_level"`
	Snapshot           string                 `json:"snapshot"`
	FeeRate            float64                `json:"fee_rate"`
	PaidQuota          int64                  `json:"paid_quota"`
	BuyerID            int                    `json:"buyer_id"`
	ExpiresAt          int64                  `json:"expires_at"`
	Offer              PackageOffer           `json:"offer"`
}

// ValidateChannelPlan checks promises, not platform group membership. Network
// probes live at the controller boundary and must precede publication CAS.
func ValidateChannelPlan(plan *model.SubscriptionPlan, requirePricing bool) error {
	return validateChannelPlanInTx(model.DB, plan, requirePricing)
}

func validateChannelPlanInTx(tx *gorm.DB, plan *model.SubscriptionPlan, requirePricing bool) error {
	if err := plan.ValidateChannelPlanFields(); err != nil {
		return err
	}
	settings := marketplace_setting.GetMarketplaceSetting()
	if plan.TotalAmount > settings.MaxPackageQuota || plan.CustomSeconds > settings.MaxPackageDurationSeconds || plan.MaxConcurrency > settings.MaxPackageMaxConcurrency || plan.MaxRequestsPerMinute > settings.MaxPackageRequestsPerMinute {
		return common.NewMessage("Invalid parameters")
	}
	var channel model.Channel
	if err := tx.Where("id = ? AND owner_user_id = ?", plan.ChannelId, plan.OwnerUserId).First(&channel).Error; err != nil {
		return gorm.ErrRecordNotFound
	}
	if !channel.IsPersonal() || channel.Status != common.ChannelStatusEnabled {
		return common.NewMessage("Channel is unavailable")
	}
	var models, endpoints []string
	if common.UnmarshalJsonStr(plan.Models, &models) != nil || common.UnmarshalJsonStr(plan.Endpoints, &endpoints) != nil || len(models) == 0 || len(endpoints) == 0 || len(models) > 100 || len(endpoints) > 32 {
		return common.NewMessage("Invalid parameters")
	}
	seen := map[string]bool{}
	for _, name := range models {
		if name == "" || name != strings.TrimSpace(name) || seen[name] || !slices.Contains(channel.GetModels(), name) {
			return common.NewMessage("Invalid parameters")
		}
		seen[name] = true
	}
	seen = map[string]bool{}
	allowed := MarketplaceEndpointEligibilityForChannel(&channel, plan.Mode)
	for _, endpoint := range endpoints {
		if seen[endpoint] || !slices.Contains(allowed, endpoint) || !IsMarketplaceEndpointProbeable(endpoint) {
			return common.NewMessage("Invalid parameters")
		}
		seen[endpoint] = true
	}
	if channel.TrustLevel == constant.ChannelTrustLevelCustom {
		if !settings.CustomEnabled {
			return common.NewMessage("Custom upstream packages are unavailable")
		}
		if err := ValidateMarketplaceCustomBaseURL(channel.GetBaseURL()); err != nil {
			return err
		}
		// Seller trust is a condition for selling, not for drafting. Both the
		// listing marketplace and this package editor gate it at publication, so a
		// draft stays editable while the seller binds an email or waits out the
		// account-age requirement instead of losing the work on save.
		if requirePricing {
			var seller model.User
			if err := tx.Where("id = ? AND status = ?", plan.OwnerUserId, common.UserStatusEnabled).First(&seller).Error; err != nil {
				return common.NewMessage("Channel is unavailable")
			}
			if settings.CustomSellerRequireEmail && strings.TrimSpace(seller.Email) == "" {
				return common.NewMessage("Bind an email before selling custom upstream packages")
			}
			if settings.CustomSellerMinAccountAge > 0 {
				age := common.GetTimestamp() - seller.CreatedAt
				if age < settings.CustomSellerMinAccountAge {
					// Name the requirement in days: the generic "requirements are not
					// met" leaves the seller unable to tell age from email binding.
					return common.NewMessage("Your account must be at least {{days}} days old to sell custom upstream packages", map[string]any{"days": settings.CustomSellerMinAccountAge / 86400})
				}
			}
			// A new package must not bypass the existing custom-upstream review
			// policy. Review is a separately authorized transition; until provided,
			// fail closed.
			if settings.CustomRequireReview && !PackagePlanReviewApproved(plan, &channel) {
				return common.NewMessage("Custom upstream packages require platform review")
			}
		}
	}
	if !requirePricing {
		return nil
	}
	_, err := freezePackagePricing(tx, plan, &channel)
	return err
}

// planModelPriceSnapshot freezes the seller's per-model prices entered in the
// package editor. It is deliberately independent of the personal-pricing table:
// a package sells the prices the buyer saw, not whatever the seller later edits
// on the personal model pricing page.
func planModelPriceSnapshot(plan *model.SubscriptionPlan, channel *model.Channel) (string, error) {
	var names []string
	if err := common.UnmarshalJsonStr(plan.Models, &names); err != nil {
		return "", err
	}
	prices, err := model.ParsePlanModelPrices(plan.ModelPrices)
	if err != nil {
		return "", common.NewMessage("Invalid parameters")
	}
	priceByModel := make(map[string]model.MarketplaceModelPrice, len(prices))
	for _, price := range prices {
		if price.Model == "" || price.InputPrice < 0 || price.OutputPrice < 0 || math.IsNaN(price.InputPrice) || math.IsNaN(price.OutputPrice) || math.IsInf(price.InputPrice, 0) || math.IsInf(price.OutputPrice, 0) {
			return "", common.NewMessage("Invalid parameters")
		}
		if _, exists := priceByModel[price.Model]; exists {
			return "", common.NewMessage("Invalid parameters")
		}
		priceByModel[price.Model] = price
	}
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return "", common.NewMessage("Quota unit is misconfigured")
	}
	var mapping map[string]string
	if err := common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping); err != nil && channel.GetModelMapping() != "" {
		return "", common.NewMessage("Invalid parameters")
	}
	snapshot := PackagePricingSnapshot{SchemaVersion: 3, PricingKind: "plan_model_prices", QuotaPerUnit: common.QuotaPerUnit, Models: make([]PackageModelPricing, 0, len(names))}
	for _, name := range names {
		price, ok := priceByModel[name]
		if !ok || !slices.Contains(channel.GetModels(), name) {
			return "", common.NewMessage("Set a price for every selected model")
		}
		upstream := name
		seen := map[string]bool{}
		for mapping[upstream] != "" && mapping[upstream] != upstream {
			if seen[upstream] {
				return "", common.NewMessage("Invalid parameters")
			}
			seen[upstream] = true
			upstream = mapping[upstream]
		}
		inputPrice, outputPrice := price.InputPrice, price.OutputPrice
		snapshot.Models = append(snapshot.Models, PackageModelPricing{
			ModelName: name, UpstreamModelName: upstream,
			LegacyInputPrice: &inputPrice, LegacyOutputPrice: &outputPrice,
		})
	}
	data, err := common.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	if _, err := DecodePackagePricingSnapshot(&model.MarketplaceOrder{SnapshotVersion: 3, Mode: plan.Mode, PricingSnapshot: string(data)}); err != nil {
		return "", err
	}
	return string(data), nil
}

// freezePackagePricing includes every executing provider supported by this
// channel. A generic personal price is resolved now, never at request time.
func freezePackagePricing(tx *gorm.DB, plan *model.SubscriptionPlan, channel *model.Channel) (string, error) {
	var names []string
	if err := common.UnmarshalJsonStr(plan.Models, &names); err != nil {
		return "", err
	}
	// A time package sells a service window only: model usage is included, so
	// the per-model price list never enters its pricing contract.
	if plan.Mode == constant.MarketplacePackageModeQuota && strings.TrimSpace(plan.ModelPrices) != "" && strings.TrimSpace(plan.ModelPrices) != "[]" {
		return planModelPriceSnapshot(plan, channel)
	}
	if plan.Mode == constant.MarketplacePackageModeQuota && plan.LegacyPricing != "" {
		if plan.LegacyPriceQuota == nil || *plan.LegacyPriceQuota < 0 || *plan.LegacyPriceQuota > common.MaxWalletQuota {
			return "", common.NewMessage("Invalid parameters")
		}
		prices, err := model.ParseListingModels(plan.LegacyPricing)
		if err != nil {
			return "", common.NewMessage("Invalid parameters")
		}
		priceByModel := make(map[string]model.MarketplaceModelPrice, len(prices))
		for _, price := range prices {
			if price.Model == "" || price.InputPrice < 0 || price.OutputPrice < 0 || math.IsNaN(price.InputPrice) || math.IsNaN(price.OutputPrice) || math.IsInf(price.InputPrice, 0) || math.IsInf(price.OutputPrice, 0) {
				return "", common.NewMessage("Invalid parameters")
			}
			if _, exists := priceByModel[price.Model]; exists {
				return "", common.NewMessage("Invalid parameters")
			}
			priceByModel[price.Model] = price
		}
		if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
			return "", common.NewMessage("Quota unit is misconfigured")
		}
		var endpoints []string
		if err := common.UnmarshalJsonStr(plan.Endpoints, &endpoints); err != nil {
			return "", common.NewMessage("Invalid parameters")
		}
		for _, endpoint := range endpoints {
			if !slices.Contains(MarketplaceTokenMeteredEndpoints(), endpoint) {
				return "", common.NewMessage("Legacy pricing supports token-metered text endpoints only")
			}
		}
		snapshot := PackagePricingSnapshot{SchemaVersion: 2, PricingKind: "legacy_token_rates", QuotaPerUnit: common.QuotaPerUnit, Models: make([]PackageModelPricing, 0, len(names))}
		var mapping map[string]string
		if err := common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping); err != nil && channel.GetModelMapping() != "" {
			return "", common.NewMessage("Invalid parameters")
		}
		for _, name := range names {
			price, ok := priceByModel[name]
			if !ok || !slices.Contains(channel.GetModels(), name) {
				return "", common.NewMessage("Legacy package model pricing is incomplete")
			}
			upstream := name
			seen := map[string]bool{}
			for mapping[upstream] != "" && mapping[upstream] != upstream {
				if seen[upstream] {
					return "", common.NewMessage("Invalid parameters")
				}
				seen[upstream] = true
				upstream = mapping[upstream]
			}
			inputPrice, outputPrice := price.InputPrice, price.OutputPrice
			snapshot.Models = append(snapshot.Models, PackageModelPricing{
				ModelName: name, UpstreamModelName: upstream,
				LegacyInputPrice: &inputPrice, LegacyOutputPrice: &outputPrice,
			})
		}
		data, err := common.Marshal(snapshot)
		if err != nil {
			return "", err
		}
		if _, err := DecodePackagePricingSnapshot(&model.MarketplaceOrder{SnapshotVersion: 2, Mode: plan.Mode, PricingSnapshot: string(data)}); err != nil {
			return "", err
		}
		return string(data), nil
	}
	snapshot := PackagePricingSnapshot{SchemaVersion: 1, QuotaPerUnit: common.QuotaPerUnit, Models: make([]PackageModelPricing, 0, len(names))}
	if math.IsNaN(snapshot.QuotaPerUnit) || math.IsInf(snapshot.QuotaPerUnit, 0) || snapshot.QuotaPerUnit <= 0 {
		return "", common.NewMessage("Quota unit is misconfigured")
	}
	generation := jsplugin.DefaultRegistry.Generation()
	bindings := channel.GetSetting().TaskPluginBindings()
	for _, name := range names {
		var mapping map[string]string
		if err := common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping); err != nil && channel.GetModelMapping() != "" {
			return "", common.NewMessage("Invalid parameters")
		}
		upstream := name
		seen := map[string]bool{}
		for mapping[upstream] != "" && mapping[upstream] != upstream {
			if seen[upstream] {
				return "", common.NewMessage("Invalid parameters")
			}
			seen[upstream] = true
			upstream = mapping[upstream]
		}
		providers := []string{""}
		candidates := slices.Clone(bindings)
		if plugin, exists := generation.GetByChannelType(channel.Type); exists && plugin != nil {
			candidates = append(candidates, plugin.Meta.Key)
		}
		// A legacy channel type (e.g. OpenAI shared with sora) or an explicit
		// binding grants upstream compatibility, not ownership of every model.
		// Only providers declaring the client model or its final mapped target
		// can execute it; other models fall through to the ordinary Go relay.
		for _, key := range candidates {
			plugin, exists := generation.Get(key)
			if !exists || plugin == nil {
				continue
			}
			for _, candidate := range []string{name, upstream} {
				if declared, ok := generation.CanonicalModel(candidate); ok && slices.Contains(plugin.Meta.Models, declared) {
					providers = append(providers, key)
					break
				}
			}
		}
		slices.Sort(providers)
		providers = slices.Compact(providers)
		for _, provider := range providers {
			row, err := model.GetUserModelPricing(tx, plan.OwnerUserId, name, provider)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// A provider-only task configuration is valid without a generic text price.
				if provider == "" && len(providers) > 1 {
					continue
				}
				if plan.Mode != "quota" {
					snapshot.Models = append(snapshot.Models, PackageModelPricing{ModelName: name, UpstreamModelName: upstream, ProviderKey: provider})
					continue
				}
				return "", common.NewMessage("Configure personal pricing for every package model")
			}
			if err != nil {
				return "", err
			}
			config, err := row.DecodePricing()
			if err != nil {
				return "", err
			}
			entry := PackageModelPricing{ModelName: name, UpstreamModelName: upstream, ProviderKey: provider, Version: strconv.FormatInt(row.Version, 10), Pricing: config}
			if provider != "" {
				plugin, exists := generation.Get(provider)
				if !exists || plugin == nil {
					return "", common.NewMessage("Channel is unavailable")
				}

				entry.UsageSchema, _ = plugin.Meta.UsageForModels(upstream, name)
			}
			snapshot.Models = append(snapshot.Models, entry)
		}
	}
	data, err := common.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	// Publication and purchase must never sell a contract the relay cannot decode.
	if _, err := DecodePackagePricingSnapshot(&model.MarketplaceOrder{SnapshotVersion: 1, Mode: plan.Mode, PricingSnapshot: string(data)}); err != nil {
		return "", err
	}
	return string(data), nil
}

func packageOfferProjection(plan *model.SubscriptionPlan, snapshot *PackagePricingSnapshot, seller *model.User, priceAmount float64, paidQuota int64, riskLabel string, expiresAt int64) (PackageOffer, error) {
	var models, endpoints []string
	if err := common.UnmarshalJsonStr(plan.Models, &models); err != nil {
		return PackageOffer{}, err
	}
	if err := common.UnmarshalJsonStr(plan.Endpoints, &endpoints); err != nil {
		return PackageOffer{}, err
	}
	offer := PackageOffer{
		SchemaVersion: 1, PlanId: plan.Id, PlanVersion: plan.Version, Title: plan.Title, Description: plan.Subtitle,
		SellerId: plan.OwnerUserId, SellerName: seller.DisplayName, PriceAmount: priceAmount, Currency: plan.Currency,
		PaidQuota: paidQuota, Mode: plan.Mode, TotalAmount: plan.TotalAmount, TotalTokens: plan.TotalTokens,
		DurationSeconds: plan.CustomSeconds, MaxRequestsPerMinute: plan.MaxRequestsPerMinute,
		MaxConcurrency: plan.MaxConcurrency, BillingMultiplier: plan.BillingMultiplier,
		ServiceStartTime: plan.ServiceStartTime, ServiceEndTime: plan.ServiceEndTime,
		Quantity: plan.Quantity,
		Models:   models, Endpoints: endpoints, RiskLabel: riskLabel, ExpiresAt: expiresAt,
		PricingRuleVersion: snapshot.SchemaVersion, PricingModels: []PackageOfferModel{},
	}
	if plan.LegacyPriceQuota != nil {
		offer.SalePriceSource = "legacy_wallet_quota"
	} else {
		offer.SalePriceSource = "plan_price"
	}
	if plan.Mode != constant.MarketplacePackageModeQuota {
		offer.PricingSource = "included_in_entitlement"
		return offer, nil
	}
	offer.QuotaPerUnit = snapshot.QuotaPerUnit
	if snapshot.SchemaVersion == 2 {
		offer.PricingSource = "legacy_model_rates"
	} else if snapshot.SchemaVersion == 3 {
		offer.PricingSource = "plan_model_prices"
	} else {
		offer.PricingSource = "personal_model_pricing"
	}
	for _, item := range snapshot.Models {
		public := PackageOfferModel{Model: item.ModelName, ProviderKey: item.ProviderKey, UsageSchema: item.UsageSchema}
		if snapshot.SchemaVersion >= 2 {
			public.LegacyInputPrice = item.LegacyInputPrice
			public.LegacyOutputPrice = item.LegacyOutputPrice
		} else if item.Pricing != nil {
			public.Effective = item.Pricing.Effective
			public.CacheWriteMode = item.Pricing.CacheWriteMode
			public.BillingDetails = item.Pricing.BillingDetails
		}
		offer.PricingModels = append(offer.PricingModels, public)
	}
	return offer, nil
}

func buildPackageQuote(tx *gorm.DB, buyerID, planID int, expiresAt int64) (*PackageQuote, string, *model.SubscriptionPlan, *model.Channel, error) {
	var plan model.SubscriptionPlan
	if err := tx.Where("id = ? AND service_scope = ? AND publication_status = ? AND fulfillment_status = ?", planID, model.SubscriptionServiceChannel, model.PlanPublicationPublished, model.PlanFulfillmentActive).First(&plan).Error; err != nil {
		return nil, "", nil, nil, gorm.ErrRecordNotFound
	}
	if plan.OwnerUserId == buyerID {
		return nil, "", nil, nil, common.NewMessage("You cannot purchase your own package")
	}
	now := common.GetTimestamp()
	if !plan.PlanServiceWindowActive(now) {
		return nil, "", nil, nil, common.NewMessage("This package is not on sale right now")
	}
	if err := validateChannelPlanInTx(tx, &plan, true); err != nil {
		return nil, "", nil, nil, err
	}
	var channel model.Channel
	if err := tx.Where("id = ? AND owner_user_id = ?", plan.ChannelId, plan.OwnerUserId).First(&channel).Error; err != nil {
		return nil, "", nil, nil, err
	}
	var seller model.User
	if err := tx.Select("id", "display_name").First(&seller, "id = ?", plan.OwnerUserId).Error; err != nil {
		return nil, "", nil, nil, err
	}
	snapshot, err := freezePackagePricing(tx, &plan, &channel)
	if err != nil {
		return nil, "", nil, nil, err
	}
	var pricingSnapshot PackagePricingSnapshot
	if err := common.UnmarshalJsonStr(snapshot, &pricingSnapshot); err != nil {
		return nil, "", nil, nil, err
	}
	riskLabel := "official_upstream"
	if channel.TrustLevel == constant.ChannelTrustLevelCustom {
		riskLabel = "custom_upstream_risk"
	}
	paid := 0
	if plan.LegacyPriceQuota != nil {
		if *plan.LegacyPriceQuota < 0 || *plan.LegacyPriceQuota > common.MaxWalletQuota {
			return nil, "", nil, nil, common.NewMessage("Invalid parameters")
		}
		paid = int(*plan.LegacyPriceQuota)
	} else {
		paid, err = model.SubscriptionPriceToWalletQuota(plan.PriceAmount)
		if err != nil {
			return nil, "", nil, nil, err
		}
	}
	fee := marketplace_setting.GetMarketplaceSetting().FeeRate
	if math.IsNaN(fee) || math.IsInf(fee, 0) || fee < 0 || fee > 1 {
		return nil, "", nil, nil, common.NewMessage("Invalid parameters")
	}
	settingsJSON, err := common.Marshal(channel.GetSetting())
	if err != nil {
		return nil, "", nil, nil, err
	}
	channelFingerprint, err := PackagePlanReviewFingerprint(&plan, &channel)
	if err != nil {
		return nil, "", nil, nil, err
	}
	priceAmount := plan.PriceAmount
	if plan.LegacyPriceQuota != nil {
		priceAmount = float64(paid) / pricingSnapshot.QuotaPerUnit
	}
	offer, err := packageOfferProjection(&plan, &pricingSnapshot, &seller, priceAmount, int64(paid), riskLabel, expiresAt)
	if err != nil {
		return nil, "", nil, nil, err
	}
	contract := packageQuoteContract{Plan: plan, ChannelFingerprint: channelFingerprint, ChannelType: channel.Type, ChannelModels: channel.Models, ModelMapping: channel.GetModelMapping(), ChannelSettings: string(settingsJSON), TrustLevel: channel.TrustLevel, Snapshot: snapshot, FeeRate: fee, PaidQuota: int64(paid), BuyerID: buyerID, ExpiresAt: expiresAt, Offer: offer}
	data, err := common.Marshal(contract)
	if err != nil {
		return nil, "", nil, nil, err
	}
	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	_, _ = mac.Write(data)
	digest := mac.Sum(nil)
	quoteVersion := fmt.Sprintf("%d.%x", expiresAt, digest)
	offer.QuoteVersion = quoteVersion
	quote := &PackageQuote{PlanId: planID, SnapshotVersion: pricingSnapshot.SchemaVersion, QuoteVersion: quoteVersion, Offer: offer, PriceAmount: priceAmount, Currency: plan.Currency, PaidQuota: int64(paid), ExpiresAt: expiresAt, RiskLabel: riskLabel, Models: offer.Models, Endpoints: offer.Endpoints, ServiceStartTime: plan.ServiceStartTime, ServiceEndTime: plan.ServiceEndTime, Quantity: plan.Quantity}
	return quote, snapshot, &plan, &channel, nil
}

func QuoteChannelPlan(buyerID, planID int) (*PackageQuote, error) {
	if buyerID <= 0 || planID <= 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	var buyer model.User
	if err := model.DB.Where("id = ? AND status = ?", buyerID, common.UserStatusEnabled).First(&buyer).Error; err != nil {
		return nil, gorm.ErrRecordNotFound
	}
	quote, _, _, _, err := buildPackageQuote(model.DB, buyerID, planID, common.GetTimestamp()+300)
	return quote, err
}

// PurchaseChannelPlan serializes price changes with the seller's user lock and
// wallet races with the buyer's lock. All writers lock participants by ascending
// ID, then plan/channel. Replay happens before availability/version checks.
func PurchaseChannelPlan(buyerID int, req PackagePurchaseRequest) (*model.MarketplaceOrder, error) {
	key := strings.TrimSpace(req.IdempotencyKey)
	if buyerID <= 0 || req.PlanId <= 0 || key == "" || len(key) > 64 || strings.ContainsAny(key, "\r\n\t") {
		return nil, common.NewMessage("Invalid parameters")
	}
	var result *model.MarketplaceOrder
	replay := func(tx *gorm.DB) (bool, error) {
		var order model.MarketplaceOrder
		err := tx.Where("buyer_id = ? AND idempotency_key = ?", buyerID, key).First(&order).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if order.SubscriptionPlanId != req.PlanId {
			return false, common.NewMessage("Idempotency key was already used for a different purchase")
		}
		result = &order
		return true, nil
	}
	if found, err := replay(model.DB); found || err != nil {
		return result, err
	}
	settings := marketplace_setting.GetMarketplaceSetting()
	if !settings.Enabled || !settings.PurchasesEnabled {
		return nil, common.NewMessage("New marketplace purchases are temporarily disabled")
	}
	expiryText, _, ok := strings.Cut(req.QuoteVersion, ".")
	expires, err := strconv.ParseInt(expiryText, 10, 64)
	if !ok || err != nil || expires <= common.GetTimestamp() || expires > common.GetTimestamp()+300 {
		return nil, ErrPackageQuoteChanged
	}
	var hint model.SubscriptionPlan
	if err := model.DB.Select("id", "owner_user_id").First(&hint, req.PlanId).Error; err != nil {
		return nil, gorm.ErrRecordNotFound
	}
	charged := 0
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		ids := []int{buyerID, hint.OwnerUserId}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		for _, id := range ids {
			user, err := model.LockPackageParticipant(tx, id)
			if err != nil || user.Status != common.UserStatusEnabled {
				return common.NewMessage("User does not exist")
			}
		}
		if found, err := replay(tx); found || err != nil {
			return err
		}
		locked, err := model.LockSubscriptionPlan(tx, req.PlanId)
		if err != nil {
			return err
		}
		if locked.OwnerUserId != hint.OwnerUserId {
			return ErrPackageQuoteChanged
		}
		if _, err := model.LockPackageChannel(tx, locked.ChannelId); err != nil {
			return err
		}
		quote, snapshot, plan, channel, err := buildPackageQuote(tx, buyerID, req.PlanId, expires)
		if err != nil {
			return err
		}
		if quote.QuoteVersion != req.QuoteVersion {
			return ErrPackageQuoteChanged
		}
		if quote.RiskLabel == "custom_upstream_risk" && !req.Consent {
			return common.NewMessage("Confirm the custom upstream risk before purchasing")
		}
		if plan.MaxPurchasePerUser > 0 {
			var count int64
			if err := tx.Model(&model.MarketplaceOrder{}).Where("buyer_id = ? AND subscription_plan_id = ?", buyerID, plan.Id).Count(&count).Error; err != nil {
				return err
			}
			if count >= int64(plan.MaxPurchasePerUser) {
				return common.NewMessage("Purchase limit for this plan has been reached")
			}
		}
		// Quantity is the number of copies the seller released for sale. Refunded
		// and cancelled orders give their seat back; everything else, including an
		// exhausted order, consumed one.
		if plan.Quantity > 0 {
			var sold int64
			if err := tx.Model(&model.MarketplaceOrder{}).
				Where("subscription_plan_id = ? AND status NOT IN ?", plan.Id, []string{constant.MarketplaceOrderStatusRefunded, constant.MarketplaceOrderStatusCancelled}).
				Count(&sold).Error; err != nil {
				return err
			}
			if sold >= int64(plan.Quantity) {
				return common.NewMessage("This package is sold out")
			}
		}
		paid, err := model.MarketplaceWalletQuotaFromInt64(quote.PaidQuota)
		if err != nil {
			return err
		}
		success, err := model.DeductUserQuotaInTx(tx, buyerID, paid)
		if err != nil {
			return err
		}
		if !success {
			return common.NewMessage("Insufficient balance")
		}
		now := common.GetTimestamp()
		orderWindowSeconds := plan.PlanOrderWindowSeconds(now)
		pkg := model.MarketplacePackage{Id: strconv.Itoa(plan.Id), Mode: plan.Mode, Price: quote.PaidQuota, Quota: plan.TotalAmount, TotalTokens: plan.TotalTokens, DurationSeconds: orderWindowSeconds, StartedAt: plan.ServiceStartTime, MaxRequestsPerMinute: plan.MaxRequestsPerMinute, MaxConcurrency: plan.MaxConcurrency, Title: plan.Title, BillingMultiplier: plan.BillingMultiplier}
		pkgData, err := common.Marshal(pkg)
		if err != nil {
			return err
		}
		prices := make([]model.MarketplaceModelPrice, 0, len(quote.Models))
		for _, name := range quote.Models {
			prices = append(prices, model.MarketplaceModelPrice{Model: name})
		}
		modelData, err := common.Marshal(prices)
		if err != nil {
			return err
		}
		endpointData, err := common.Marshal(quote.Endpoints)
		if err != nil {
			return err
		}
		order := &model.MarketplaceOrder{SubscriptionPlanId: plan.Id, ChannelId: channel.Id, BuyerId: buyerID, SellerId: plan.OwnerUserId, IdempotencyKey: &key, SnapshotVersion: quote.SnapshotVersion, PricingSnapshot: snapshot, PriceRatioSnapshot: plan.BillingMultiplier, UpstreamModeSnapshot: constant.MarketplaceUpstreamModeOfficial, PackageSnapshot: string(pkgData), ModelsSnapshot: string(modelData), EndpointsSnapshot: string(endpointData), Mode: plan.Mode, PaidQuota: quote.PaidQuota, FeeRate: settings.FeeRate, SellerPending: quote.PaidQuota, Status: constant.MarketplaceOrderStatusActive, CreatedTime: now, LastAccrualAt: now, MaxRequestsPerMinute: plan.MaxRequestsPerMinute, MaxConcurrency: plan.MaxConcurrency}
		if quote.RiskLabel == "custom_upstream_risk" {
			order.UpstreamModeSnapshot = constant.MarketplaceUpstreamModeCustom
			order.ConsentTime = now
		}
		if plan.Mode == constant.MarketplacePackageModeQuota {
			order.TotalQuota = plan.TotalAmount
			order.RemainQuota = plan.TotalAmount
		}
		// Every order ends when the plan's service window ends, whichever mode
		// funds it: the buyer purchases access to that window, not a duration
		// counted from their own purchase moment.
		order.ExpiredTime = plan.PlanOrderExpiredTime(now)
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		tokenKey, err := common.GenerateKey()
		if err != nil {
			return err
		}
		token := &model.Token{UserId: buyerID, Key: tokenKey, Status: common.TokenStatusEnabled, Name: "Package: " + plan.Title, CreatedTime: now, AccessedTime: now, ExpiredTime: order.ExpiredTime, UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: strings.Join(quote.Models, ","), MarketplaceOrderId: order.Id}
		// Credentials are not a second wallet. The order remains the sole source of
		// quota/token/time funds; token quota checks must not reserve it twice.
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		if err := tx.Model(order).Update("token_id", token.Id).Error; err != nil {
			return err
		}
		order.TokenId = token.Id
		if quote.PaidQuota > 0 {
			if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{UserId: plan.OwnerUserId, OrderId: order.Id, Type: constant.MarketplaceLedgerTypePending, Amount: quote.PaidQuota}); err != nil {
				return err
			}
		}
		result = order
		charged = paid
		return nil
	})
	if err != nil {
		if found, replayErr := replay(model.DB); found && replayErr == nil {
			return result, nil
		}
		return nil, err
	}
	if charged > 0 {
		model.SyncWalletQuotaCacheDelta(buyerID, -charged)
	}
	return result, nil
}
