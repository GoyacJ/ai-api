package model

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	SubscriptionServicePlatform = "platform"
	SubscriptionServiceChannel  = "channel"
	PlanPublicationDraft        = "draft"
	PlanPublicationPublished    = "published"
	PlanPublicationUnpublished  = "unpublished"
	PlanPublicationArchived     = "archived"
	PlanFulfillmentActive       = "active"
	PlanFulfillmentSuspended    = "suspended"
	PlanFulfillmentBanned       = "banned"
)

// IsPlatformPlan treats the empty scope of historical plans as platform-only.
func (p *SubscriptionPlan) IsPlatformPlan() bool {
	return p != nil && (p.ServiceScope == "" || p.ServiceScope == SubscriptionServicePlatform)
}

// PlatformSubscriptionPlans is deliberately explicit: seller plans must never
// enter payment-provider or global subscription selection paths.
func PlatformSubscriptionPlans(query *gorm.DB) *gorm.DB {
	return query.Where("service_scope = ? OR service_scope = '' OR service_scope IS NULL", SubscriptionServicePlatform)
}

// RequireOwnedPlatformPlan enforces business ownership independently of role.
func RequireOwnedPlatformPlan(ownerID, planID int) (*SubscriptionPlan, error) {
	if ownerID <= 0 || planID <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var plan SubscriptionPlan
	err := PlatformSubscriptionPlans(DB).Where("id = ? AND owner_user_id = ?", planID, ownerID).First(&plan).Error
	return &plan, err
}

// ValidateChannelPlanFields rejects platform-only privileges before a channel
// package can be persisted, even if they were injected outside the UI.
//
// Personal packages sell an amount quota or a service window; the token-quantity
// mode is retired and can no longer be created or republished.
func (p *SubscriptionPlan) ValidateChannelPlanFields() error {
	if p.ServiceScope != SubscriptionServiceChannel || p.OwnerUserId <= 0 || p.ChannelId <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	if p.UpgradeGroup != "" || p.DowngradeGroup != "" || p.StripePriceId != "" || p.CreemProductId != "" || p.WaffoPancakeProductId != "" || (p.QuotaResetPeriod != "" && p.QuotaResetPeriod != SubscriptionResetNever) || p.QuotaResetCustomSeconds != 0 || (p.AllowWalletOverflow != nil && *p.AllowWalletOverflow) {
		return common.NewMessage("Invalid parameters")
	}
	if strings.TrimSpace(p.Title) == "" || math.IsNaN(p.PriceAmount) || math.IsInf(p.PriceAmount, 0) || p.PriceAmount < 0 || p.PriceAmount > 9999 || p.Currency != "USD" {
		return common.NewMessage("Invalid parameters")
	}
	// A missing window keeps the historical per-purchase duration: plans created
	// before service windows existed must stay purchasable until the seller edits
	// them, and the editor always submits a window.
	if p.ServiceStartTime != 0 || p.ServiceEndTime != 0 {
		if p.ServiceStartTime <= 0 || p.ServiceEndTime <= p.ServiceStartTime || p.ServiceStartTime > math.MaxInt64-common.GetTimestamp() {
			return common.NewMessage("Invalid parameters")
		}
		p.CustomSeconds = p.ServiceEndTime - p.ServiceStartTime
	} else if p.CustomSeconds <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	if p.Quantity < 0 || p.Quantity > MaxPackagePlanQuantity {
		return common.NewMessage("Invalid parameters")
	}
	if p.TotalTokens != 0 {
		// Token-quantity packages are retired; a residual token balance on a
		// quota or time plan is a cross-mode quantity and is rejected, not zeroed.
		return common.NewMessage("Invalid parameters")
	}
	switch p.Mode {
	case SubscriptionPackageModeQuota:
		if p.TotalAmount <= 0 || math.IsNaN(p.BillingMultiplier) || math.IsInf(p.BillingMultiplier, 0) || p.BillingMultiplier <= 0 {
			return common.NewMessage("Invalid parameters")
		}
	case SubscriptionPackageModeTime:
		if p.TotalAmount != 0 {
			return common.NewMessage("Invalid parameters")
		}
		p.BillingMultiplier = 1
	default:
		return common.NewMessage("Invalid parameters")
	}
	if p.MaxRequestsPerMinute < 0 || p.MaxConcurrency < 0 {
		return common.NewMessage("Invalid parameters")
	}
	return nil
}

const (
	SubscriptionPackageModeQuota = "quota"
	SubscriptionPackageModeTime  = "time"

	// MaxPackagePlanQuantity bounds the number of copies one plan may sell.
	MaxPackagePlanQuantity = 1_000_000
)

// ParsePlanModelPrices decodes the plan's per-model price list.
func ParsePlanModelPrices(raw string) ([]MarketplaceModelPrice, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return ParseListingModels(raw)
}

// NormalizePlanModelPrices validates and returns a stably ordered price list.
func NormalizePlanModelPrices(prices []MarketplaceModelPrice) ([]MarketplaceModelPrice, error) {
	if len(prices) == 0 {
		return nil, nil
	}
	return NormalizeListingModels(prices)
}

// PlanServiceWindowActive reports whether now falls inside the sale window.
//
// Plans written before service windows existed keep selling with their historic
// per-purchase duration until the seller edits them; refusing them here would
// silently withdraw already published packages.
func (p *SubscriptionPlan) PlanServiceWindowActive(now int64) bool {
	if p == nil {
		return false
	}
	if p.ServiceStartTime <= 0 || p.ServiceEndTime <= 0 {
		return true
	}
	return now >= p.ServiceStartTime && now < p.ServiceEndTime
}

// PlanOrderExpiredTime returns when an order bought now stops being usable.
func (p *SubscriptionPlan) PlanOrderExpiredTime(now int64) int64 {
	if p == nil {
		return 0
	}
	if p.ServiceEndTime > 0 {
		return p.ServiceEndTime
	}
	return now + p.CustomSeconds
}

// PlanOrderWindowSeconds returns the validity granted to an order bought at now.
func (p *SubscriptionPlan) PlanOrderWindowSeconds(now int64) int64 {
	if p == nil || p.ServiceEndTime <= 0 {
		return p.CustomSeconds
	}
	start := max(p.ServiceStartTime, now)
	if p.ServiceEndTime <= start {
		return 0
	}
	return p.ServiceEndTime - start
}

// MigratePackagePlanColumns adds fields through GORM's dialect migrator. SQLite
// uses ADD COLUMN here, not table reconstruction of the historical plan schema.
func MigratePackagePlanColumns(db *gorm.DB) error {
	if db == nil {
		return errors.New("database is nil")
	}
	fields := []string{"OwnerUserId", "ServiceScope", "ChannelId", "PublicationStatus", "FulfillmentStatus", "FulfillmentStoppedAt", "FulfillmentSuspensionReason", "ReviewStatus", "ReviewFingerprint", "Version", "Models", "Endpoints", "Mode", "TotalTokens", "MaxRequestsPerMinute", "MaxConcurrency", "BillingMultiplier", "ModelPrices", "ServiceStartTime", "ServiceEndTime", "Quantity", "CoverImage", "LegacyListingId", "LegacyPackageId", "LegacyPricing", "LegacyPriceQuota"}
	for _, field := range fields {
		if !db.Migrator().HasColumn(&SubscriptionPlan{}, field) {
			if err := db.Migrator().AddColumn(&SubscriptionPlan{}, field); err != nil {
				return err
			}
		}
	}
	for _, index := range []string{"idx_subscription_plans_owner_user_id", "idx_subscription_plans_service_scope", "idx_subscription_plans_channel_id", "idx_subscription_plans_publication_status", "idx_subscription_legacy_package"} {
		if !db.Migrator().HasIndex(&SubscriptionPlan{}, index) {
			if err := db.Migrator().CreateIndex(&SubscriptionPlan{}, index); err != nil {
				return err
			}
		}
	}
	indexReport, err := MigrateSubscriptionPlanModelIndex(db)
	if err != nil {
		return err
	}
	for _, issue := range indexReport.Issues {
		common.SysError(fmt.Sprintf("subscription plan model index: plan=%d reason=%s", issue.PlanID, issue.Reason))
	}
	return nil
}

// LockSubscriptionPlan is shared by the editor and purchase transaction so CAS
// mutations and purchases serialize on the same trusted plan row.
func LockSubscriptionPlan(tx *gorm.DB, id int) (*SubscriptionPlan, error) {
	var plan SubscriptionPlan
	err := lockForUpdate(tx).First(&plan, "id = ?", id).Error
	return &plan, err
}

func LockPackageParticipant(tx *gorm.DB, id int) (*User, error) {
	var user User
	err := lockForUpdate(tx).First(&user, "id = ?", id).Error
	return &user, err
}

func LockPackageChannel(tx *gorm.DB, id int) (*Channel, error) {
	var channel Channel
	err := lockForUpdate(tx).First(&channel, "id = ?", id).Error
	return &channel, err
}

func SubscriptionPriceToWalletQuota(price float64) (int, error) {
	return calcSubscriptionBalanceQuota(price)
}
