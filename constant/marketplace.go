package constant

import (
	"strconv"
	"strings"
)

// 市场挂单与订单状态。
const (
	MarketplaceListingStatusDraft         = "draft"
	MarketplaceListingStatusPendingReview = "pending_review"
	MarketplaceListingStatusActive        = "active"
	MarketplaceListingStatusPaused        = "paused"
	MarketplaceListingStatusBanned        = "banned"

	MarketplaceOrderStatusActive    = "active"
	MarketplaceOrderStatusExhausted = "exhausted"
	MarketplaceOrderStatusExpired   = "expired"
	MarketplaceOrderStatusRefunded  = "refunded"
	MarketplaceOrderStatusCancelled = "cancelled"
)

// 上游模式。一期只允许 official。
const (
	MarketplaceUpstreamModeOfficial = "official"
	MarketplaceUpstreamModeCustom   = "custom"
)

// 账本流水类型。
const (
	MarketplaceLedgerTypePending  = "pending"
	MarketplaceLedgerTypeRelease  = "release"
	MarketplaceLedgerTypeRefund   = "refund"
	MarketplaceLedgerTypeFee      = "fee"
	MarketplaceLedgerTypeWithdraw = "withdraw"
)

// 渠道信任级别。
const (
	ChannelTrustLevelPlatform = 0
	ChannelTrustLevelOfficial = 1
	ChannelTrustLevelCustom   = 2
)

// MarketplaceGroupPrefix is the fixed prefix of a marketplace routing group;
// the full group name is mkt_<listing_id>.
const MarketplaceGroupPrefix = "mkt_"

// MarketplaceGroup builds the marketplace routing group for a listing.
func MarketplaceGroup(listingId int) string {
	return MarketplaceGroupPrefix + strconv.Itoa(listingId)
}

// IsMarketplaceGroup reports whether a group name belongs to the marketplace.
func IsMarketplaceGroup(group string) bool {
	return strings.HasPrefix(group, MarketplaceGroupPrefix)
}
