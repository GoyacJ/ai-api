package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// MigrateChannelResourceScopes only records the legacy routing meaning. It never
// assigns an owner or deletes historical platform resources.
func MigrateChannelResourceScopes() error {
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, entry := range []struct {
			ownerCondition string
			scope          string
		}{{"owner_user_id = 0", ChannelResourceScopePlatform}, {"owner_user_id > 0", ChannelResourceScopePersonal}} {
			if err := tx.Model(&Channel{}).
				Where("resource_scope = '' OR resource_scope IS NULL").
				Where(entry.ownerCondition).Update("resource_scope", entry.scope).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// MigrateLegacyMarketplaceChannelGroups repairs channels whose Group was
// rewritten to a marketplace group by the previous implementation.
//
// The old publish path overwrote Channel.Group with `mkt_<listing_id>` and the
// old pause path wrote `" mkt_pending"`. Both destroyed the seller's own group
// configuration: the configured name is not recorded anywhere else, and audit
// logs only store listing ids, so it cannot be reconstructed for every row.
//
// The migration therefore separates the two cases:
//
//   - The channel still serves an active listing. The listing relation already
//     grants the marketplace route, so the stale group value only needs to stop
//     being treated as configuration. Those channels get an explicit,
//     non-routable pending marker and are reported so the seller is asked to
//     pick a group again. Their marketplace ability is preserved.
//   - Nothing is invented. A guessed group name would silently widen the
//     owner's routing pool, which is worse than asking.
//
// Channels that hold a real configured group are left untouched, so the
// migration is idempotent: a second run finds no marketplace value in a Group
// column that already holds the owner's own name.
func MigrateLegacyMarketplaceChannelGroups() error {
	var channels []*Channel
	if err := ApplyChannelResourceScopeFilter(DB.Model(&Channel{}), ChannelResourceScopePersonal).Where("owner_user_id > 0").Find(&channels).Error; err != nil {
		return err
	}
	for _, channel := range channels {
		if !legacyMarketplaceGroupNeedsRepair(channel.Group) {
			continue
		}
		// The marketplace route is derived from the listing relation, not from
		// this column, so clearing it cannot drop a live listing. An active
		// listing keeps serving; the seller only has to re-pick a private group.
		if err := DB.Model(&Channel{}).Where("id = ?", channel.Id).
			Update("group", legacyOwnedGroupPending).Error; err != nil {
			return err
		}
		common.SysLog(common.LogText(
			"marketplace migration: channel %d (owner %d) had a marketplace group in its configuration; reset to %q, the seller must choose a group again",
			channel.Id, channel.OwnerUserId, legacyOwnedGroupPending))
	}
	return nil
}

// legacyOwnedGroupPending marks a user-owned channel whose original configured
// group could not be recovered. It occupies the Group column so the value is
// never mistaken for a real group, and GetRoutingGroups skips it, so the channel
// has no private route until the seller picks a real group. The leading space
// keeps it out of any group comparison the UI performs.
const legacyOwnedGroupPending = " unset"

// legacyMarketplaceGroupNeedsRepair reports whether a Group value is a
// marketplace-era artifact rather than a name the owner configured.
func legacyMarketplaceGroupNeedsRepair(group string) bool {
	for part := range strings.SplitSeq(group, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if constant.IsMarketplaceGroup(part) || part == strings.TrimSpace(legacyOwnedGroupPending) {
			return true
		}
	}
	return false
}

// LegacyMarketplacePendingChannelCount counts user-owned channels still waiting
// for their seller to choose a private group.
func LegacyMarketplacePendingChannelCount() (int64, error) {
	var count int64
	// A map condition lets GORM quote the reserved `group` column per dialect.
	err := ApplyChannelResourceScopeFilter(DB.Model(&Channel{}), ChannelResourceScopePersonal).
		Where("owner_user_id > 0").
		Where(map[string]any{"group": legacyOwnedGroupPending}).
		Count(&count).Error
	return count, err
}

// IsLegacyPendingOwnedGroup reports whether a channel group is the marker left
// by MigrateLegacyMarketplaceChannelGroups, i.e. the seller has not yet chosen a
// private group for a channel whose original name could not be recovered.
func IsLegacyPendingOwnedGroup(group string) bool {
	return strings.TrimSpace(group) == strings.TrimSpace(legacyOwnedGroupPending)
}

// MarketplaceRollbackDamage describes orders that a rolled-back (older) process
// created or mutated in a way the current rules cannot serve.
type MarketplaceRollbackDamage struct {
	// OrderId identifies the affected order.
	OrderId int
	// Mode is the order's recorded package mode.
	Mode string
	// Reason states what is wrong, in operator-readable terms.
	Reason string
}

// IsMarketplaceRollbackDamagedOrder reports whether an order was paid for but
// grants the buyer nothing at all, which is what the previous implementation
// produces when it is handed a token or time package it does not understand.
//
// This predicate is shared by the startup detector and the refund path on
// purpose: the detector reports these orders to the operator, and the refund path
// must recover them in full (the normal formula floors to zero, which would close
// the order and strand the buyer's money). Two copies of the rule would let one
// path recover an order the other still considers healthy.
//
// A legitimate time order has no quota and no tokens either, so it is excluded by
// its validity period: that is the quantity it was actually sold for.
func IsMarketplaceRollbackDamagedOrder(order *MarketplaceOrder) bool {
	if order == nil {
		return false
	}
	if order.PaidQuota <= 0 || order.TotalQuota != 0 ||
		order.TotalTokens != 0 || order.RemainingTokens != 0 || order.UsedTokens != 0 {
		return false
	}
	if order.Mode == constant.MarketplacePackageModeTime && order.ExpiredTime > 0 {
		return false
	}
	return true
}

// DetectMarketplaceRollbackDamage looks for orders that only a rolled-back
// process could have produced, so an operator can halt purchases instead of
// letting buyers pay for orders that cannot serve.
//
// The concrete hazard: the previous implementation does not know about package
// modes. Confronted with a token (or time) package it reads the absent `quota`
// field as 0, charges the buyer the full price, and writes an order whose
// TOTAL_QUOTA is 0. That order has no balance and no token allowance, so every
// request against it is refused — the buyer paid and received nothing. The
// database cannot distinguish that order from a legitimate one by its status, but
// it is identifiable by the combination of a fixed price with no granted
// quantity in any unit.
//
// The check is read-only and reports rather than repairs: the correct recovery is
// a refund through the normal path, which is an operator decision.
func DetectMarketplaceRollbackDamage(limit int) ([]MarketplaceRollbackDamage, error) {
	if limit <= 0 {
		limit = 500
	}
	var orders []MarketplaceOrder
	if err := DB.Where("status = ?", constant.MarketplaceOrderStatusActive).
		Where("paid_quota > 0 AND total_quota = 0 AND total_tokens = 0").
		Order("id").Limit(limit).Find(&orders).Error; err != nil {
		return nil, err
	}
	damaged := make([]MarketplaceRollbackDamage, 0, len(orders))
	for i := range orders {
		order := &orders[i]
		if !IsMarketplaceRollbackDamagedOrder(order) {
			continue
		}
		damaged = append(damaged, MarketplaceRollbackDamage{
			OrderId: order.Id,
			Mode:    order.Mode,
			Reason: "order was paid for but grants no quota, tokens or validity; " +
				"it was most likely created by a rolled-back process that did not understand the package mode",
		})
	}
	return damaged, nil
}

// MarketplaceRollbackRisk summarises the data that a rollback to the previous
// implementation would endanger.
type MarketplaceRollbackRisk struct {
	// NewFormatListings counts active listings that sell a token or time package.
	// A rolled-back process cannot read those packages, serves them with a zero
	// quantity, and will still accept payment for them.
	NewFormatListings int
	// NewFormatOrders counts orders already sold under those modes.
	NewFormatOrders int
	// ExampleListingId is one affected listing, for the operator's message.
	ExampleListingId int
}

// DetectMarketplaceRollbackRisk reports what would be at risk if this database were
// served by the previous implementation again.
//
// The damage check tells an operator what has already gone wrong. This one answers the
// question asked BEFORE a rollback, which is the one that can actually prevent the
// loss: a database holding token or time packages is not safe to hand back to a
// process that does not understand them, because that process reads the missing
// `quota` as zero, charges the buyer the full price, and writes an order granting
// nothing. The safe sequence is to stop new purchases first.
func DetectMarketplaceRollbackRisk() (MarketplaceRollbackRisk, error) {
	var risk MarketplaceRollbackRisk
	var listings []MarketplaceListing
	if err := DB.Where("status = ?", constant.MarketplaceListingStatusActive).Find(&listings).Error; err != nil {
		return risk, err
	}
	for i := range listings {
		packages, err := ParseListingPackages(listings[i].Packages)
		if err != nil {
			// An unreadable snapshot cannot be sold by either implementation.
			continue
		}
		for _, pkg := range packages {
			if ResolvePackageMode(pkg) == constant.MarketplacePackageModeQuota {
				continue
			}
			risk.NewFormatListings++
			if risk.ExampleListingId == 0 {
				risk.ExampleListingId = listings[i].Id
			}
			break
		}
	}
	var orders int64
	if err := DB.Model(&MarketplaceOrder{}).
		Where("mode IN ?", []string{
			constant.MarketplacePackageModeTokens,
			constant.MarketplacePackageModeTime,
		}).Count(&orders).Error; err != nil {
		return risk, err
	}
	risk.NewFormatOrders = int(orders)
	return risk, nil
}
