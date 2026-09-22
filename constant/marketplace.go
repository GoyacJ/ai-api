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
	// MarketplaceListingStatusDisputed 是二期投诉期间的挂单状态：路由效果等同
	// paused（渠道 abilities 不可用，存量订单的请求被拒）。它同样进入「暂停超时
	// 自动退款」链路，作为管理员未及时裁定时买家的兜底；管理员裁定后挂单恢复
	// active（C3）。
	MarketplaceListingStatusDisputed = "disputed"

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

// 投诉状态（C3）。
const (
	MarketplaceDisputeStatusOpen     = "open"
	MarketplaceDisputeStatusResolved = "resolved"
	MarketplaceDisputeStatusRejected = "rejected"
)

// MarketplaceProbeFailureLimit 是探针连续失败多少次后自动下架 custom 挂单（C3）。
const MarketplaceProbeFailureLimit = 3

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
