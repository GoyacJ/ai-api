package service

import (
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"gorm.io/gorm"
)

// PackageOrderCurrentlyServing intentionally does not consult publication.
// Removing a package from sale must not revoke an already-purchased entitlement.
// Read from the primary database to enforce revocation across gateway instances.
func PackageOrderCurrentlyServing(state *MarketplaceOrderState) bool {
	if !MarketplaceOrderUsable(state, common.GetTimestamp()) || state.SubscriptionPlanId <= 0 || state.ChannelId <= 0 || state.SnapshotVersion < 0 || state.SnapshotVersion > 3 {
		return false
	}
	var plan model.SubscriptionPlan
	if err := model.DB.Select("id", "owner_user_id", "service_scope", "fulfillment_status").Where("id = ?", state.SubscriptionPlanId).First(&plan).Error; err != nil {
		return false
	}
	if plan.ServiceScope != model.SubscriptionServiceChannel || plan.OwnerUserId != state.SellerId || plan.FulfillmentStatus != model.PlanFulfillmentActive {
		return false
	}
	var channel model.Channel
	if err := model.DB.Select("id", "owner_user_id", "resource_scope", "status").Where("id = ?", state.ChannelId).First(&channel).Error; err != nil {
		return false
	}
	return channel.IsPersonal() && channel.OwnerUserId == state.SellerId && channel.Status == common.ChannelStatusEnabled
}

func ValidateChannelPlanInTx(tx *gorm.DB, plan *model.SubscriptionPlan, requirePricing bool) error {
	return validateChannelPlanInTx(tx, plan, requirePricing)
}

// ValidatePackageRequest enforces purchased authorization independently of mutable
// token filters. Unknown/corrupt versioned snapshots never become unrestricted.
func ValidatePackageRequest(orderID int, modelName, path string) error {
	order, err := model.GetMarketplaceOrderById(orderID)
	if err != nil {
		return err
	}
	if order.SnapshotVersion == 0 {
		return nil
	}
	if order.SnapshotVersion < 1 || order.SnapshotVersion > 3 {
		return fmt.Errorf("unsupported package snapshot")
	}
	models, err := model.ParseListingModels(order.ModelsSnapshot)
	if err != nil || !slices.ContainsFunc(models, func(price model.MarketplaceModelPrice) bool { return price.Model == modelName }) {
		return fmt.Errorf("model is outside purchased package")
	}
	endpoint := MarketplaceEndpointKeyForRequest(path, types.RelayFormatOpenAI)
	if !MarketplaceOrderAllowsEndpoint(order, endpoint) {
		return fmt.Errorf("endpoint is outside purchased package")
	}
	return nil
}

// PackageOrderChannelMatches verifies the logical channel against the immutable
// pricing target even before the protocol handler performs model mapping.
func PackageOrderChannelMatches(orderID int, channel *model.Channel, name string) bool {
	if channel == nil {
		return false
	}
	order, err := model.GetMarketplaceOrderById(orderID)
	if err != nil {
		return false
	}
	if order.SnapshotVersion == 0 {
		return true
	}
	snapshot, err := DecodePackagePricingSnapshot(order)
	if err != nil {
		return false
	}
	var mapping map[string]string
	raw := channel.GetModelMapping()
	if strings.TrimSpace(raw) != "" {
		if common.UnmarshalJsonStr(raw, &mapping) != nil {
			return false
		}
	}
	tail := name
	visited := map[string]bool{}
	for mapping[tail] != "" && mapping[tail] != tail {
		if visited[tail] {
			return false
		}
		visited[tail] = true
		tail = mapping[tail]
	}
	found := false
	for _, entry := range snapshot.Models {
		if entry.ModelName == name {
			found = true
			if entry.UpstreamModelName != tail {
				return false
			}
		}
	}
	return found
}
