package controller

import (
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 买家退款
// ---------------------------------------------------------------------------

// RequestMarketplaceOrderRefund 买家申请退款。仅当挂单处于 paused 或 banned
// 时允许，退款金额按 7.4 计算。管理员强制退款走管理员接口。
func RequestMarketplaceOrderRefund(c *gin.Context) {
	buyerId := c.GetInt("id")
	orderId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	order, err := service.GetMarketplaceOrderForBuyer(orderId, buyerId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondMarketplaceNotFound(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	if order.Status != constant.MarketplaceOrderStatusActive {
		common.ApiErrorMsg(c, "订单已结束，无法退款")
		return
	}
	listing, err := model.GetMarketplaceListingById(order.ListingId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	// 只有卖家侧出问题（挂单下架/封禁）才允许买家主动退款，
	// 否则买家可以在用完额度后反悔。
	if listing.Status != constant.MarketplaceListingStatusPaused &&
		listing.Status != constant.MarketplaceListingStatusBanned {
		common.ApiErrorMsg(c, "挂单仍在正常服务，暂不支持退款")
		return
	}
	outcome, err := service.RefundMarketplaceOrder(orderId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !outcome.AlreadyClosed {
		model.RecordAuditLog(c, model.AuditLog{
			UserId:    buyerId,
			Username:  c.GetString("username"),
			ActorRole: c.GetInt("role"),
			Category:  model.AuditCategoryOperation,
			Action:    "marketplace.order.refund",
			Content:   "order=" + strconv.Itoa(orderId) + " refund=" + strconv.FormatInt(outcome.RefundQuota, 10),
		})
	}
	common.ApiSuccess(c, gin.H{
		"order_id":     orderId,
		"refund_quota": outcome.RefundQuota,
		// 卖家余额不足时产生的差额，前端可提示平台介入对账。
		"seller_debt": outcome.SellerDebt,
	})
}

// ---------------------------------------------------------------------------
// 卖家账本与提现
// ---------------------------------------------------------------------------

// GetMarketplaceSellerLedger 返回卖家的账本流水。
func GetMarketplaceSellerLedger(c *gin.Context) {
	sellerId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	entries, total, err := model.QueryMarketplaceLedger(sellerId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(entries)
	common.ApiSuccess(c, pageInfo)
}

// GetMarketplaceSellerLedgerSummary 返回卖家的 pending / available / held。
func GetMarketplaceSellerLedgerSummary(c *gin.Context) {
	sellerId := c.GetInt("id")
	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"pending":   balance.Pending,
		"available": balance.Available,
		"held":      balance.Held,
		// available 为负时（退款导致卖家欠款）提现会被拒绝，前端据此禁用按钮。
		"withdrawable": max(balance.Available, 0),
	})
}

// marketplaceWithdrawRequest 是提现请求体。
type marketplaceWithdrawRequest struct {
	Amount int64 `json:"amount"`
}

// WithdrawMarketplaceBalance 把卖家可提现余额转入平台钱包。
func WithdrawMarketplaceBalance(c *gin.Context) {
	sellerId := c.GetInt("id")
	var request marketplaceWithdrawRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	if request.Amount <= 0 {
		common.ApiErrorMsg(c, "提现额度必须大于 0")
		return
	}
	if err := service.WithdrawMarketplaceBalance(sellerId, request.Amount); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    sellerId,
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.withdraw",
		Content:   "amount=" + strconv.FormatInt(request.Amount, 10),
	})
	balance, err := model.GetMarketplaceSellerBalance(sellerId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"available": balance.Available,
		"pending":   balance.Pending,
	})
}

// ---------------------------------------------------------------------------
// 管理员
// ---------------------------------------------------------------------------

// GetAdminMarketplaceListings 管理员查看全部挂单（含 draft / paused / banned）。
func GetAdminMarketplaceListings(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	listings, total, err := model.QueryMarketplaceListings(model.MarketplaceListingQuery{
		Status:   c.Query("status"),
		SellerId: parseOptionalInt(c.Query("seller_id")),
		Model:    c.Query("model"),
		Keyword:  c.Query("keyword"),
		Offset:   pageInfo.GetStartIdx(),
		Limit:    pageInfo.GetPageSize(),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	result := make([]marketplaceListingResponse, 0, len(listings))
	for i := range listings {
		item, err := buildMarketplaceListingResponse(&listings[i])
		if err != nil {
			common.ApiError(c, err)
			return
		}
		result = append(result, item)
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(result)
	common.ApiSuccess(c, pageInfo)
}

func parseOptionalInt(value string) int {
	if value == "" {
		return 0
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return parsed
}

// BanMarketplaceListing 管理员封禁挂单：禁用渠道、置 banned，并立即退款全部 active 订单。
func BanMarketplaceListing(c *gin.Context) {
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := model.GetMarketplaceListingById(listingId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	if listing.Status == constant.MarketplaceListingStatusBanned {
		common.ApiSuccess(c, gin.H{"id": listing.Id, "status": listing.Status, "refunded": 0})
		return
	}
	if err := service.BanMarketplaceListing(listing); err != nil {
		common.ApiError(c, err)
		return
	}
	refunded, err := service.MarketplacePauseRefundListing(listing.Id, common.GetTimestamp())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    c.GetInt("id"),
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.listing.ban",
		Content:   "listing=" + strconv.Itoa(listing.Id) + " refunded=" + strconv.Itoa(refunded),
	})
	common.ApiSuccess(c, gin.H{"id": listing.Id, "status": constant.MarketplaceListingStatusBanned, "refunded": refunded})
}

// GetAdminMarketplaceOrders 管理员查看全部订单。
func GetAdminMarketplaceOrders(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	orders, total, err := model.QueryMarketplaceOrders(model.MarketplaceOrderQuery{
		ListingId: parseOptionalInt(c.Query("listing_id")),
		BuyerId:   parseOptionalInt(c.Query("buyer_id")),
		SellerId:  parseOptionalInt(c.Query("seller_id")),
		Status:    c.Query("status"),
		Offset:    pageInfo.GetStartIdx(),
		Limit:     pageInfo.GetPageSize(),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	result, err := buildMarketplaceOrderResponses(orders)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(result)
	common.ApiSuccess(c, pageInfo)
}

// AdminRefundMarketplaceOrder 管理员强制退款，不要求挂单已暂停。
func AdminRefundMarketplaceOrder(c *gin.Context) {
	orderId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	outcome, err := service.RefundMarketplaceOrder(orderId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    c.GetInt("id"),
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.order.admin_refund",
		Content:   "order=" + strconv.Itoa(orderId) + " refund=" + strconv.FormatInt(outcome.RefundQuota, 10),
	})
	common.ApiSuccess(c, gin.H{
		"order_id":     orderId,
		"refund_quota": outcome.RefundQuota,
		"seller_debt":  outcome.SellerDebt,
	})
}

// GetAdminMarketplaceSettings 读取市场运营配置。
func GetAdminMarketplaceSettings(c *gin.Context) {
	common.ApiSuccess(c, marketplaceSettingsResponse())
}

// marketplaceSettingsRequest 是配置更新请求体；nil 字段表示不修改。
type marketplaceSettingsRequest struct {
	Enabled                    *bool    `json:"enabled"`
	FeeRate                    *float64 `json:"fee_rate"`
	AllowedChannelTypes        []int    `json:"allowed_channel_types"`
	PauseRefundAfterSeconds    *int64   `json:"pause_refund_after_seconds"`
	MaxListingsPerSeller       *int     `json:"max_listings_per_seller"`
	MaxPackageDurationSeconds  *int64   `json:"max_package_duration_seconds"`
	MaxPackageQuota            *int64   `json:"max_package_quota"`
	CustomEnabled              *bool    `json:"custom_enabled"`
	CustomHoldSeconds          *int64   `json:"custom_hold_seconds"`
	CustomRequireReview        *bool    `json:"custom_require_review"`
	CustomSellerMinAccountAge  *int64   `json:"custom_seller_min_account_age_seconds"`
	CustomProbeIntervalSeconds *int64   `json:"custom_probe_interval_seconds"`
	// CustomChannelUsageDeviationThreshold 见 setting/marketplace_setting（C2）。
	CustomChannelUsageDeviationThreshold *float64 `json:"custom_channel_usage_deviation_threshold"`
}

// UpdateAdminMarketplaceSettings 更新市场运营配置。费率与上限在服务端校验，
// 非法值直接拒绝而不是悄悄钳制。
func UpdateAdminMarketplaceSettings(c *gin.Context) {
	var request marketplaceSettingsRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := service.UpdateMarketplaceSettings(service.MarketplaceSettingsUpdate{
		Enabled:                              request.Enabled,
		FeeRate:                              request.FeeRate,
		AllowedChannelTypes:                  request.AllowedChannelTypes,
		PauseRefundAfterSeconds:              request.PauseRefundAfterSeconds,
		MaxListingsPerSeller:                 request.MaxListingsPerSeller,
		MaxPackageDurationSeconds:            request.MaxPackageDurationSeconds,
		MaxPackageQuota:                      request.MaxPackageQuota,
		CustomEnabled:                        request.CustomEnabled,
		CustomHoldSeconds:                    request.CustomHoldSeconds,
		CustomRequireReview:                  request.CustomRequireReview,
		CustomSellerMinAccountAge:            request.CustomSellerMinAccountAge,
		CustomProbeIntervalSeconds:           request.CustomProbeIntervalSeconds,
		CustomChannelUsageDeviationThreshold: request.CustomChannelUsageDeviationThreshold,
	}); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    c.GetInt("id"),
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.settings.update",
	})
	common.ApiSuccess(c, marketplaceSettingsResponse())
}

// marketplaceSettingsResponse 是市场配置的响应结构。
func marketplaceSettingsResponse() gin.H {
	settings := marketplace_setting.GetMarketplaceSetting()
	return gin.H{
		"enabled":                                  settings.Enabled,
		"fee_rate":                                 settings.FeeRate,
		"allowed_channel_types":                    settings.AllowedChannelTypes,
		"pause_refund_after_seconds":               settings.PauseRefundAfterSeconds,
		"max_listings_per_seller":                  settings.MaxListingsPerSeller,
		"max_package_duration_seconds":             settings.MaxPackageDurationSeconds,
		"max_package_quota":                        settings.MaxPackageQuota,
		"custom_enabled":                           settings.CustomEnabled,
		"custom_hold_seconds":                      settings.CustomHoldSeconds,
		"custom_require_review":                    settings.CustomRequireReview,
		"custom_seller_min_account_age_seconds":    settings.CustomSellerMinAccountAge,
		"custom_probe_interval_seconds":            settings.CustomProbeIntervalSeconds,
		"custom_channel_usage_deviation_threshold": settings.CustomChannelUsageDeviationThreshold,
	}
}
