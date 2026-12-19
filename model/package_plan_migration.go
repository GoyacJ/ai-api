package model

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// LegacyPackagePlanMigrationIssue contains identifiers and a fixed reason only,
// never source JSON, channel credentials, or order tokens.
type LegacyPackagePlanMigrationIssue struct {
	ListingID int
	OrderID   int
	Reason    string
}

type LegacyPackagePlanMigrationReport struct {
	CreatedPlans int
	LinkedOrders int
	Issues       []LegacyPackagePlanMigrationIssue
}

// MigrateLegacyPackagePlans runs after schema migration. Bad historical records
// are reported and never turned into saleable plans; they retain their legacy
// runtime path. Operational/database failures still abort startup.
func MigrateLegacyPackagePlans() error {
	report, err := MigrateLegacyPackagePlansWithReport(DB)
	if err != nil {
		return err
	}
	for _, issue := range report.Issues {
		common.SysError(fmt.Sprintf("legacy package migration: listing=%d order=%d reason=%s", issue.ListingID, issue.OrderID, issue.Reason))
	}
	return nil
}

// MigrateLegacyPackagePlansWithReport preserves all historical financial and
// runtime fields. In particular linking an order does not upgrade its billing
// snapshot version, change its listing, or create a shadow listing for new orders.
func MigrateLegacyPackagePlansWithReport(db *gorm.DB) (*LegacyPackagePlanMigrationReport, error) {
	if db == nil {
		return nil, errors.New("database is nil")
	}
	if err := db.AutoMigrate(&SubscriptionPlanModel{}); err != nil {
		return nil, err
	}
	report := &LegacyPackagePlanMigrationReport{}
	invalidListings := map[int]bool{}
	var listings []MarketplaceListing
	if err := db.Order("id ASC").Find(&listings).Error; err != nil {
		return report, err
	}
	for _, listing := range listings {
		err := db.Transaction(func(tx *gorm.DB) error {
			// Serialize reruns on the source row; the composite unique index is
			// also required so separate processes cannot duplicate the mapping.
			if err := lockForUpdate(tx).First(&listing, "id = ?", listing.Id).Error; err != nil {
				return err
			}
			plans, err := legacyListingPackagePlans(tx, &listing)
			if err != nil {
				if !errors.Is(err, errLegacyPackageSource) {
					return err
				}
				invalidListings[listing.Id] = true
				report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: listing.Id, Reason: err.Error()})
				// A previously migrated source that becomes corrupt must not
				// continue selling via a stale published plan. Legacy runtime
				// remains untouched, as do balances, reservations and snapshots.
				return tx.Model(&SubscriptionPlan{}).Where("legacy_listing_id = ?", listing.Id).
					Updates(map[string]any{"publication_status": PlanPublicationUnpublished, "fulfillment_status": PlanFulfillmentSuspended, "enabled": false}).Error
			}
			for i := range plans {
				plan := &plans[i]
				var existing SubscriptionPlan
				err := tx.Where("legacy_listing_id = ? AND legacy_package_id = ?", listing.Id, *plan.LegacyPackageId).First(&existing).Error
				if err == nil {
					// MySQL's configured collation may compare IDs case-insensitively.
					// Never attach two distinct source IDs to the same plan.
					if existing.LegacyPackageId == nil || *existing.LegacyPackageId != *plan.LegacyPackageId {
						return fmt.Errorf("legacy package mapping collation collision for listing %d", listing.Id)
					}
					continue // Do not overwrite seller edits or restore suspended plans.
				}
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				// Enabled has a historical default:true tag; a map update after
				// creation preserves false for draft/paused/banned resources.
				if err := tx.Create(plan).Error; err != nil {
					return err
				}
				var modelNames []string
				if err := common.UnmarshalJsonStr(plan.Models, &modelNames); err != nil {
					return err
				}
				if err := ReplaceSubscriptionPlanModels(tx, plan.Id, modelNames); err != nil {
					return err
				}
				if plan.PublicationStatus != PlanPublicationPublished {
					if err := tx.Model(plan).Update("enabled", false).Error; err != nil {
						return err
					}
				}
				report.CreatedPlans++
			}
			return nil
		})
		if err != nil {
			return report, err
		}
	}

	var orders []MarketplaceOrder
	if err := db.Where("listing_id > ? AND snapshot_version = ?", 0, 0).Order("id ASC").Find(&orders).Error; err != nil {
		return report, err
	}
	for _, order := range orders {
		if invalidListings[order.ListingId] {
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: order.ListingId, OrderID: order.Id, Reason: "invalid legacy listing source"})
			continue
		}
		var listing MarketplaceListing
		if err := db.First(&listing, "id = ?", order.ListingId).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return report, err
			}
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: order.ListingId, OrderID: order.Id, Reason: "missing legacy listing"})
			continue
		}
		var snapshot MarketplacePackage
		if common.UnmarshalJsonStr(order.PackageSnapshot, &snapshot) != nil || snapshot.Id == "" || snapshot.Id != strings.TrimSpace(snapshot.Id) {
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: listing.Id, OrderID: order.Id, Reason: "corrupt legacy package snapshot"})
			continue
		}
		if _, err := NormalizeListingPackages([]MarketplacePackage{snapshot}, ListingPackageLimits{}); err != nil || ResolvePackageMode(snapshot) != MarketplaceOrderMode(&order) {
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: listing.Id, OrderID: order.Id, Reason: "invalid legacy package snapshot fields"})
			continue
		}
		prices, priceErr := ParseListingModels(order.ModelsSnapshot)
		if _, err := NormalizeListingModels(prices); priceErr != nil || err != nil {
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: listing.Id, OrderID: order.Id, Reason: "corrupt legacy order pricing"})
			continue
		}
		var plan SubscriptionPlan
		err := db.Where("legacy_listing_id = ? AND legacy_package_id = ?", listing.Id, snapshot.Id).First(&plan).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return report, err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) || plan.LegacyPackageId == nil || *plan.LegacyPackageId != snapshot.Id {
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: listing.Id, OrderID: order.Id, Reason: "unmapped legacy package snapshot ID"})
			continue
		}
		var channel Channel
		err = db.First(&channel, "id = ?", listing.ChannelId).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return report, err
		}
		if err != nil || order.SellerId != listing.SellerId || channel.OwnerUserId != listing.SellerId || plan.OwnerUserId != listing.SellerId || plan.ChannelId != listing.ChannelId ||
			(order.SubscriptionPlanId != 0 && order.SubscriptionPlanId != plan.Id) || (order.ChannelId != 0 && order.ChannelId != listing.ChannelId) {
			report.Issues = append(report.Issues, LegacyPackagePlanMigrationIssue{ListingID: listing.Id, OrderID: order.Id, Reason: "conflicting legacy ownership or binding"})
			continue
		}
		if order.SubscriptionPlanId == plan.Id && order.ChannelId == listing.ChannelId {
			continue
		}
		result := db.Model(&MarketplaceOrder{}).Where("id = ? AND snapshot_version = ? AND subscription_plan_id = ? AND channel_id = ?", order.Id, 0, order.SubscriptionPlanId, order.ChannelId).
			Updates(map[string]any{"subscription_plan_id": plan.Id, "channel_id": listing.ChannelId})
		if result.Error != nil {
			return report, result.Error
		}
		report.LinkedOrders += int(result.RowsAffected)
	}
	return report, nil
}

// MigrateLegacyChannelGroupDefault removes the released PostgreSQL default only
// when it exists. The current channel model deliberately has no group default:
// personal channels must persist an actual empty string. GORM postgres v1.5.9
// detects the old default but its AlterColumn does not DROP a default for a
// no-default model, repeatedly issuing TYPE varchar(64) instead. No row values
// change here; SQLite needs no table rebuild and MySQL reconciles this itself.
func MigrateLegacyChannelGroupDefault(db *gorm.DB) error {
	if db == nil {
		return errors.New("database is nil")
	}
	if db.Dialector.Name() != "postgres" || !db.Migrator().HasTable(&Channel{}) {
		return nil
	}
	columns, err := db.Migrator().ColumnTypes(&Channel{})
	if err != nil {
		return err
	}
	for _, column := range columns {
		if column.Name() == "group" {
			if _, hasDefault := column.DefaultValue(); hasDefault {
				// Fixed table/column identifiers, PostgreSQL branch only.
				stmt := &gorm.Statement{DB: db}
				if err := stmt.Parse(&Channel{}); err != nil {
					return err
				}
				return db.Exec("ALTER TABLE " + stmt.Quote(stmt.Table) + ` ALTER COLUMN "group" DROP DEFAULT`).Error
			}
			break
		}
	}
	return nil
}

var errLegacyPackageSource = errors.New("invalid legacy source")

// legacyListingPackagePlans validates an entire listing before constructing any
// plan, so a duplicate or corrupt package cannot partially publish that listing.
func legacyListingPackagePlans(tx *gorm.DB, listing *MarketplaceListing) ([]SubscriptionPlan, error) {
	invalid := func(reason string) error { return fmt.Errorf("%w: %s", errLegacyPackageSource, reason) }
	var channel Channel
	if err := tx.First(&channel, "id = ?", listing.ChannelId).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, invalid("missing channel")
		}
		return nil, err
	}
	if listing.SellerId <= 0 || listing.ChannelId <= 0 || channel.OwnerUserId != listing.SellerId || strings.TrimSpace(listing.Title) == "" {
		return nil, invalid("missing or conflicting owner/channel/title")
	}
	if listing.UpstreamMode != constant.MarketplaceUpstreamModeOfficial && listing.UpstreamMode != constant.MarketplaceUpstreamModeCustom {
		return nil, invalid("unknown upstream mode")
	}
	publication, fulfillment := PlanPublicationUnpublished, PlanFulfillmentSuspended
	fulfillmentReason := "legacy_listing"
	switch listing.Status {
	case constant.MarketplaceListingStatusActive:
		publication, fulfillment, fulfillmentReason = PlanPublicationPublished, PlanFulfillmentActive, ""
	case constant.MarketplaceListingStatusPaused, constant.MarketplaceListingStatusDisputed:
	case constant.MarketplaceListingStatusBanned:
		fulfillment = PlanFulfillmentBanned
	case constant.MarketplaceListingStatusDraft, constant.MarketplaceListingStatusPendingReview:
		publication = PlanPublicationDraft
	default:
		return nil, invalid("unknown listing status")
	}
	models, err := ParseListingModels(listing.Models)
	if err != nil {
		return nil, invalid("corrupt pricing")
	}
	models, err = NormalizeListingModels(models)
	if err != nil {
		return nil, invalid("invalid pricing")
	}
	names := make([]string, 0, len(models))
	for _, price := range models {
		if math.IsNaN(price.InputPrice) || math.IsInf(price.InputPrice, 0) || math.IsNaN(price.OutputPrice) || math.IsInf(price.OutputPrice, 0) {
			return nil, invalid("non-finite pricing")
		}
		names = append(names, price.Model)
	}
	modelJSON, err := common.Marshal(names)
	if err != nil {
		return nil, err
	}
	endpoints := MarketplaceDefaultListingEndpoints()
	if strings.TrimSpace(listing.Endpoints) != "" {
		if common.UnmarshalJsonStr(listing.Endpoints, &endpoints) != nil || len(endpoints) == 0 {
			return nil, invalid("corrupt endpoints")
		}
		seen := map[string]bool{}
		for _, endpoint := range endpoints {
			if strings.TrimSpace(endpoint) == "" || endpoint != strings.TrimSpace(endpoint) || seen[endpoint] {
				return nil, invalid("invalid endpoints")
			}
			seen[endpoint] = true
		}
	}
	endpointJSON, err := common.Marshal(endpoints)
	if err != nil {
		return nil, err
	}
	packages, err := ParseListingPackages(listing.Packages)
	if err != nil {
		return nil, invalid("corrupt packages")
	}
	// IDs are opaque: normalization must not silently change a historical key.
	for _, pkg := range packages {
		if pkg.Id != strings.TrimSpace(pkg.Id) || len(pkg.Id) > 64 {
			return nil, invalid("invalid package ID")
		}
	}
	packages, err = NormalizeListingPackages(packages, ListingPackageLimits{})
	if err != nil {
		return nil, invalid("invalid packages")
	}
	if common.QuotaPerUnit <= 0 || math.IsInf(common.QuotaPerUnit, 0) || math.IsNaN(common.QuotaPerUnit) {
		return nil, invalid("invalid quota conversion unit")
	}
	plans := make([]SubscriptionPlan, 0, len(packages))
	for _, pkg := range packages {
		// Legacy price is quota, NOT dollars. Preserve the integer exactly;
		// decimal(10,6) is only the display-money representation. Never round
		// the legacy quota from this display amount when charging a new order.
		amount := decimal.NewFromInt(pkg.Price).Div(decimal.NewFromFloat(common.QuotaPerUnit))
		if amount.GreaterThan(decimal.RequireFromString("9999.999999")) || pkg.Price > common.MaxWalletQuota {
			return nil, invalid("price exceeds supported money representation")
		}
		price, _ := amount.Float64()
		title := listing.Title
		if strings.TrimSpace(pkg.Title) != "" {
			title = pkg.Title
		}
		plans = append(plans, SubscriptionPlan{
			OwnerUserId: listing.SellerId, ServiceScope: SubscriptionServiceChannel, ChannelId: listing.ChannelId,
			Title: title, Subtitle: listing.Description, PublicationStatus: publication, FulfillmentStatus: fulfillment,
			FulfillmentStoppedAt: listing.PausedTime, FulfillmentSuspensionReason: fulfillmentReason, Version: 1, Models: string(modelJSON), Endpoints: string(endpointJSON),
			Mode: pkg.Mode, TotalAmount: pkg.Quota, TotalTokens: pkg.TotalTokens, CustomSeconds: pkg.DurationSeconds,
			MaxRequestsPerMinute: pkg.MaxRequestsPerMinute, MaxConcurrency: pkg.MaxConcurrency, BillingMultiplier: 1,
			PriceAmount: price, Currency: "USD", DurationUnit: SubscriptionDurationCustom, DurationValue: 1,
			Enabled: publication == PlanPublicationPublished, AllowBalancePay: common.GetPointer(true), AllowWalletOverflow: common.GetPointer(false),
			QuotaResetPeriod: SubscriptionResetNever, LegacyListingId: common.GetPointer(listing.Id), LegacyPackageId: common.GetPointer(pkg.Id),
			LegacyPricing: listing.Models, LegacyPriceQuota: common.GetPointer(pkg.Price),
		})
	}
	return plans, nil
}
