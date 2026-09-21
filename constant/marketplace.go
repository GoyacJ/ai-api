package constant

import (
	"slices"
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

// MarketplaceCustomChannelTypes 是 custom 上游模式允许的渠道类型：只有
// OpenAI、Anthropic、Gemini 三种协议族允许卖家自定义 base_url。其他渠道类型的
// 请求构造依赖各自的官方地址或私有签名逻辑，指向任意主机没有意义，也放大了
// SSRF 暴露面（C1）。
var MarketplaceCustomChannelTypes = []int{
	ChannelTypeOpenAI,
	ChannelTypeAnthropic,
	ChannelTypeGemini,
}

// IsMarketplaceCustomChannelType reports whether a channel type may be used with
// a seller-provided base_url.
func IsMarketplaceCustomChannelType(channelType int) bool {
	return slices.Contains(MarketplaceCustomChannelTypes, channelType)
}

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
