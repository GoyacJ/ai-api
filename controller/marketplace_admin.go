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
	if order.SnapshotVersion == 0 {
		listing, err := model.GetMarketplaceListingById(order.ListingId)
		if err != nil {
			respondMarketplaceNotFound(c)
			return
		}
		if listing.Status != constant.MarketplaceListingStatusPaused && listing.Status != constant.MarketplaceListingStatusBanned && listing.Status != constant.MarketplaceListingStatusDisputed {
			common.ApiErrorT(c, "Package is still serving; a refund is not available")
			return
		}
	}
	outcome, err := service.RefundMarketplaceOrderForBuyer(orderId, buyerId)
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
		// held 不计入 available，因此可提现额度就是 available；为负时（退款导致
		// 卖家欠款）提现会被拒绝，前端据此禁用按钮。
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
	// 回滚损坏的订单（旧版进程写下的 total_quota=0）由 RefundMarketplaceOrder
	// 自身识别并整额退还：它必须在订单被置为终态之前判定，否则订单会被「零退款
	// 地关闭」，买家的钱永久取不回来。这里只负责把它记进审计。
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    c.GetInt("id"),
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.order.admin_refund",
		Content: "order=" + strconv.Itoa(orderId) +
			" refund=" + strconv.FormatInt(outcome.RefundQuota, 10) +
			" rollback_recovery=" + strconv.FormatBool(outcome.RollbackRecovered),
	})
	common.ApiSuccess(c, gin.H{
		"order_id":     orderId,
		"refund_quota": outcome.RefundQuota,
		"seller_debt":  outcome.SellerDebt,
	})
}

// ---------------------------------------------------------------------------
// 投诉裁定
// ---------------------------------------------------------------------------

// CreateMarketplaceOrderDispute 买家对一张市场订单发起投诉（C3）。
func CreateMarketplaceOrderDispute(c *gin.Context) {
	buyerId := c.GetInt("id")
	orderId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var request marketplaceDisputeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	dispute, err := service.OpenMarketplaceDispute(orderId, buyerId, request.Reason)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondMarketplaceNotFound(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    buyerId,
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.order.dispute",
		Content:   "order=" + strconv.Itoa(orderId) + " dispute=" + strconv.Itoa(dispute.Id),
	})
	common.ApiSuccess(c, dispute)
}

// GetAdminMarketplaceDisputes 管理员查看投诉列表。
func GetAdminMarketplaceDisputes(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	disputes, total, err := model.QueryMarketplaceDisputes(model.MarketplaceDisputeQuery{
		OrderId:  parseOptionalInt(c.Query("order_id")),
		SellerId: parseOptionalInt(c.Query("seller_id")),
		BuyerId:  parseOptionalInt(c.Query("buyer_id")),
		Status:   c.Query("status"),
		Offset:   pageInfo.GetStartIdx(),
		Limit:    pageInfo.GetPageSize(),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(disputes)
	common.ApiSuccess(c, pageInfo)
}

// marketplaceDisputeRequest 是投诉请求体。
type marketplaceDisputeRequest struct {
	Reason string `json:"reason"`
}

// marketplaceDisputeResolveRequest 是投诉裁定请求体：reject 为真时按驳回处理，
// 否则按 refund_rate 比例退款。
type marketplaceDisputeResolveRequest struct {
	RefundRate float64 `json:"refund_rate"`
	Reject     bool    `json:"reject"`
	Resolution string  `json:"resolution"`
}

// ResolveMarketplaceDispute 管理员裁定投诉：按比例退款或驳回（C3）。
func ResolveMarketplaceDispute(c *gin.Context) {
	disputeId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var request marketplaceDisputeResolveRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	result, err := service.ResolveMarketplaceDispute(
		disputeId, request.Reject, request.RefundRate, request.Resolution, int64(c.GetInt("id")))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondMarketplaceNotFound(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    c.GetInt("id"),
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.dispute.resolve",
		Content: "dispute=" + strconv.Itoa(disputeId) +
			" status=" + result.Dispute.Status +
			" refund=" + strconv.FormatInt(result.Outcome.RefundQuota, 10),
	})
	common.ApiSuccess(c, gin.H{
		"dispute":      result.Dispute,
		"refund_quota": result.Outcome.RefundQuota,
		"seller_debt":  result.Outcome.SellerDebt,
	})
}

// ApproveMarketplaceListing 管理员审核通过待审核的 custom 挂单（C3）。
func ApproveMarketplaceListing(c *gin.Context) {
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := service.ApproveMarketplaceListing(listingId)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondMarketplaceNotFound(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    c.GetInt("id"),
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.listing.approve",
		Content:   "listing=" + strconv.Itoa(listing.Id) + " title=" + listing.Title,
	})
	common.ApiSuccess(c, gin.H{"id": listing.Id, "status": listing.Status})
}

// GetAdminMarketplaceSettings 读取市场运营配置。
func GetAdminMarketplaceSettings(c *gin.Context) {
	common.ApiSuccess(c, marketplaceSettingsResponse())
}

// marketplaceSettingsRequest 是配置更新请求体；nil 字段表示不修改。
type marketplaceSettingsRequest struct {
	Enabled                   *bool    `json:"enabled"`
	PurchasesEnabled          *bool    `json:"purchases_enabled"`
	FeeRate                   *float64 `json:"fee_rate"`
	PauseRefundAfterSeconds   *int64   `json:"pause_refund_after_seconds"`
	MaxListingsPerSeller      *int     `json:"max_listings_per_seller"`
	MaxPackageDurationSeconds *int64   `json:"max_package_duration_seconds"`
	MaxPackageQuota           *int64   `json:"max_package_quota"`
	MaxPackageTokens          *int64   `json:"max_package_tokens"`
	// MaxPackageRequestsPerMinute / MaxPackageMaxConcurrency 约束 time 套餐的
	// 每订单限速与并发上限。
	MaxPackageRequestsPerMinute *int   `json:"max_package_requests_per_minute"`
	MaxPackageMaxConcurrency    *int   `json:"max_package_max_concurrency"`
	CustomEnabled               *bool  `json:"custom_enabled"`
	CustomHoldSeconds           *int64 `json:"custom_hold_seconds"`
	CustomRequireReview         *bool  `json:"custom_require_review"`
	CustomSellerRequireEmail    *bool  `json:"custom_seller_require_email"`
	CustomSellerMinAccountAge   *int64 `json:"custom_seller_min_account_age_seconds"`
	CustomProbeIntervalSeconds  *int64 `json:"custom_probe_interval_seconds"`
	// CustomChannelUsageDeviationThreshold 见 setting/marketplace_setting（C2）。
	CustomChannelUsageDeviationThreshold *float64 `json:"custom_channel_usage_deviation_threshold"`
	CustomChannelQPSLimit                *int     `json:"custom_channel_qps_limit"`
	CustomChannelConcurrencyLimit        *int     `json:"custom_channel_concurrency_limit"`
	CustomChannelDailyRequestAlert       *int64   `json:"custom_channel_daily_request_alert"`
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
		PurchasesEnabled:                     request.PurchasesEnabled,
		FeeRate:                              request.FeeRate,
		PauseRefundAfterSeconds:              request.PauseRefundAfterSeconds,
		MaxListingsPerSeller:                 request.MaxListingsPerSeller,
		MaxPackageDurationSeconds:            request.MaxPackageDurationSeconds,
		MaxPackageQuota:                      request.MaxPackageQuota,
		MaxPackageTokens:                     request.MaxPackageTokens,
		MaxPackageRequestsPerMinute:          request.MaxPackageRequestsPerMinute,
		MaxPackageMaxConcurrency:             request.MaxPackageMaxConcurrency,
		CustomEnabled:                        request.CustomEnabled,
		CustomHoldSeconds:                    request.CustomHoldSeconds,
		CustomRequireReview:                  request.CustomRequireReview,
		CustomSellerRequireEmail:             request.CustomSellerRequireEmail,
		CustomSellerMinAccountAge:            request.CustomSellerMinAccountAge,
		CustomProbeIntervalSeconds:           request.CustomProbeIntervalSeconds,
		CustomChannelUsageDeviationThreshold: request.CustomChannelUsageDeviationThreshold,
		CustomChannelQPSLimit:                request.CustomChannelQPSLimit,
		CustomChannelConcurrencyLimit:        request.CustomChannelConcurrencyLimit,
		CustomChannelDailyRequestAlert:       request.CustomChannelDailyRequestAlert,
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
		"purchases_enabled":                        settings.PurchasesEnabled,
		"fee_rate":                                 settings.FeeRate,
		"pause_refund_after_seconds":               settings.PauseRefundAfterSeconds,
		"max_listings_per_seller":                  settings.MaxListingsPerSeller,
		"max_package_duration_seconds":             settings.MaxPackageDurationSeconds,
		"max_package_quota":                        settings.MaxPackageQuota,
		"max_package_tokens":                       settings.MaxPackageTokens,
		"max_package_requests_per_minute":          settings.MaxPackageRequestsPerMinute,
		"max_package_max_concurrency":              settings.MaxPackageMaxConcurrency,
		"custom_enabled":                           settings.CustomEnabled,
		"custom_hold_seconds":                      settings.CustomHoldSeconds,
		"custom_require_review":                    settings.CustomRequireReview,
		"custom_seller_require_email":              settings.CustomSellerRequireEmail,
		"custom_seller_min_account_age_seconds":    settings.CustomSellerMinAccountAge,
		"custom_probe_interval_seconds":            settings.CustomProbeIntervalSeconds,
		"custom_channel_usage_deviation_threshold": settings.CustomChannelUsageDeviationThreshold,
		"custom_channel_qps_limit":                 settings.CustomChannelQPSLimit,
		"custom_channel_concurrency_limit":         settings.CustomChannelConcurrencyLimit,
		"custom_channel_daily_request_alert":       settings.CustomChannelDailyRequestAlert,
	}
}
