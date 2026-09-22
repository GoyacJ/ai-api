package controller

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// 公开挂单浏览
// ---------------------------------------------------------------------------

// publicMarketplaceModelPrice 是公开挂单的模型价格，不含任何渠道信息。
type publicMarketplaceModelPrice struct {
	Model       string  `json:"model"`
	InputPrice  float64 `json:"input_price"`
	OutputPrice float64 `json:"output_price"`
}

// publicMarketplaceListing 是公开挂单详情。除 channel_id 外不暴露渠道字段。
type publicMarketplaceListing struct {
	Id           int                           `json:"id"`
	Title        string                        `json:"title"`
	Description  string                        `json:"description"`
	UpstreamMode string                        `json:"upstream_mode"`
	RiskLabel    string                        `json:"risk_label"`
	Stats        model.MarketplaceListingStats `json:"stats"`
	Models       []publicMarketplaceModelPrice `json:"models"`
	Packages     []model.MarketplacePackage    `json:"packages"`
	Status       string                        `json:"status"`
	CreatedTime  int64                         `json:"created_time"`
	UpdatedTime  int64                         `json:"updated_time"`
}

func marketplaceRiskLabel(listing *model.MarketplaceListing) string {
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom {
		return "custom_upstream_risk"
	}
	return "official_upstream"
}

func buildPublicMarketplaceListing(listing *model.MarketplaceListing) (publicMarketplaceListing, error) {
	models, err := model.ParseListingModels(listing.Models)
	if err != nil {
		return publicMarketplaceListing{}, err
	}
	packages, err := model.ParseListingPackages(listing.Packages)
	if err != nil {
		return publicMarketplaceListing{}, err
	}
	publicModels := make([]publicMarketplaceModelPrice, 0, len(models))
	for _, item := range models {
		publicModels = append(publicModels, publicMarketplaceModelPrice{
			Model:       item.Model,
			InputPrice:  item.InputPrice,
			OutputPrice: item.OutputPrice,
		})
	}
	return publicMarketplaceListing{
		Id:           listing.Id,
		Title:        listing.Title,
		Description:  listing.Description,
		UpstreamMode: listing.UpstreamMode,
		RiskLabel:    marketplaceRiskLabel(listing),
		Stats:        model.ParseListingStats(listing.Stats),
		Models:       publicModels,
		Packages:     packages,
		Status:       listing.Status,
		CreatedTime:  listing.CreatedTime,
		UpdatedTime:  listing.UpdatedTime,
	}, nil
}

// GetPublicMarketplaceListings 分页返回 active 挂单，可按模型筛选。
func GetPublicMarketplaceListings(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	listings, total, err := model.QueryMarketplaceListings(model.MarketplaceListingQuery{
		Status:    constant.MarketplaceListingStatusActive,
		Model:     strings.TrimSpace(c.Query("model")),
		Keyword:   strings.TrimSpace(c.Query("keyword")),
		SortBy:    c.Query("sort_by"),
		SortOrder: c.Query("sort_order"),
		Offset:    pageInfo.GetStartIdx(),
		Limit:     pageInfo.GetPageSize(),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	result := make([]publicMarketplaceListing, 0, len(listings))
	for i := range listings {
		item, err := buildPublicMarketplaceListing(&listings[i])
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

// GetPublicMarketplaceListing 返回单个 active 挂单详情。
func GetPublicMarketplaceListing(c *gin.Context) {
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := model.GetMarketplaceListingById(listingId)
	if err != nil || listing.Status != constant.MarketplaceListingStatusActive {
		// 非 active 挂单对公开接口一律表现为不存在。
		respondMarketplaceNotFound(c)
		return
	}
	response, err := buildPublicMarketplaceListing(listing)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// ---------------------------------------------------------------------------
// 购买
// ---------------------------------------------------------------------------

// marketplacePurchaseRequest 是购买请求体。
type marketplacePurchaseRequest struct {
	ListingId   int    `json:"listing_id"`
	PackageId   string `json:"package_id"`
	Consent     bool   `json:"consent"`
	ConsentTime int64  `json:"consent_time"`
}

// marketplaceOrderResponse 是订单响应，Token Key 只返回打码值。
type marketplaceOrderResponse struct {
	Id             int      `json:"id"`
	ListingId      int      `json:"listing_id"`
	ListingTitle   string   `json:"listing_title"`
	BuyerId        int      `json:"buyer_id"`
	SellerId       int      `json:"seller_id"`
	TokenId        int      `json:"token_id"`
	TokenName      string   `json:"token_name"`
	TokenKeyMasked string   `json:"token_key_masked"`
	TotalQuota     int64    `json:"total_quota"`
	RemainQuota    int64    `json:"remain_quota"`
	UsedQuota      int64    `json:"used_quota"`
	PaidQuota      int64    `json:"paid_quota"`
	Status         string   `json:"status"`
	CreatedTime    int64    `json:"created_time"`
	ExpiredTime    int64    `json:"expired_time"`
	ClosedTime     int64    `json:"closed_time"`
	ModelCount     int      `json:"model_count"`
	Models         []string `json:"models"`
}

func buildMarketplaceOrderResponse(order *model.MarketplaceOrder, listingTitle string, token *model.Token) (marketplaceOrderResponse, error) {
	models, err := model.ParseListingModels(order.ModelsSnapshot)
	if err != nil {
		return marketplaceOrderResponse{}, err
	}
	names := make([]string, 0, len(models))
	for _, item := range models {
		names = append(names, item.Model)
	}
	response := marketplaceOrderResponse{
		Id:           order.Id,
		ListingId:    order.ListingId,
		ListingTitle: listingTitle,
		BuyerId:      order.BuyerId,
		SellerId:     order.SellerId,
		TokenId:      order.TokenId,
		TotalQuota:   order.TotalQuota,
		RemainQuota:  order.RemainQuota,
		UsedQuota:    order.UsedQuota,
		PaidQuota:    order.PaidQuota,
		Status:       order.Status,
		CreatedTime:  order.CreatedTime,
		ExpiredTime:  order.ExpiredTime,
		ClosedTime:   order.ClosedTime,
		ModelCount:   len(names),
		Models:       names,
	}
	if token != nil && token.Id == order.TokenId {
		response.TokenName = token.Name
		response.TokenKeyMasked = token.GetMaskedKey()
	}
	return response, nil
}

// PurchaseMarketplaceOrder 购买套餐：钱包一次付清，创建订单与市场 Token。
func PurchaseMarketplaceOrder(c *gin.Context) {
	buyerId := c.GetInt("id")
	var request marketplacePurchaseRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := model.GetMarketplaceListingById(request.ListingId)
	if err != nil || listing.Status != constant.MarketplaceListingStatusActive {
		common.ApiErrorMsg(c, "挂单不存在或未上架")
		return
	}
	// 运营者关闭 custom 开关后，既有 custom 挂单不得再被购买（C1）。
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom &&
		!marketplace_setting.GetMarketplaceSetting().CustomEnabled {
		common.ApiErrorMsg(c, "挂单不存在或未上架")
		return
	}
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom && !request.Consent {
		common.ApiErrorMsg(c, "购买 custom 挂单必须确认风险")
		return
	}
	if listing.SellerId == buyerId {
		common.ApiErrorMsg(c, "不能购买自己的挂单")
		return
	}
	packages, err := model.ParseListingPackages(listing.Packages)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pkg, ok := model.FindPackage(packages, request.PackageId)
	if !ok {
		common.ApiErrorMsg(c, "套餐不存在")
		return
	}
	modelsSnapshot, err := model.ParseListingModels(listing.Models)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(modelsSnapshot) == 0 {
		common.ApiErrorMsg(c, "挂单没有可用模型")
		return
	}
	modelNames := make([]string, 0, len(modelsSnapshot))
	for _, item := range modelsSnapshot {
		modelNames = append(modelNames, item.Model)
	}
	modelsJSON, err := common.Marshal(modelsSnapshot)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	packageJSON, err := common.Marshal(pkg)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	now := common.GetTimestamp()
	consentTime := request.ConsentTime
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom {
		if !request.Consent {
			common.ApiErrorMsg(c, "购买 custom 挂单必须确认风险")
			return
		}
		if consentTime <= 0 {
			consentTime = now
		}
		if consentTime > now || now-consentTime > 300 {
			common.ApiErrorMsg(c, "风险确认时间无效")
			return
		}
	}
	if pkg.Price > 0 {
		reserved, err := model.TryReserveUserQuota(buyerId, int(pkg.Price))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if !reserved {
			common.ApiErrorMsg(c, "额度不足，无法购买该套餐")
			return
		}
	}

	tokenKey, err := common.GenerateKey()
	if err != nil {
		if pkg.Price > 0 {
			_ = model.IncreaseUserQuota(buyerId, int(pkg.Price), true)
		}
		common.ApiErrorMsg(c, "生成市场 Token 失败")
		return
	}

	order := &model.MarketplaceOrder{
		ListingId:       listing.Id,
		BuyerId:         buyerId,
		SellerId:        listing.SellerId,
		PackageSnapshot: string(packageJSON),
		ModelsSnapshot:  string(modelsJSON),
		TotalQuota:      pkg.Quota,
		RemainQuota:     pkg.Quota,
		UsedQuota:       0,
		PaidQuota:       pkg.Price,
		FeeRate:         listing.FeeRate,
		SellerPending:   pkg.Price,
		SellerReleased:  0,
		Status:          constant.MarketplaceOrderStatusActive,
		ConsentTime:     consentTime,
		CreatedTime:     now,
		ExpiredTime:     now + pkg.DurationSeconds,
	}
	token := &model.Token{
		UserId:             buyerId,
		Key:                tokenKey,
		Status:             common.TokenStatusEnabled,
		Name:               "Marketplace: " + listing.Title,
		CreatedTime:        now,
		AccessedTime:       now,
		ExpiredTime:        now + pkg.DurationSeconds,
		RemainQuota:        int(pkg.Quota),
		UnlimitedQuota:     false,
		ModelLimitsEnabled: true,
		ModelLimits:        strings.Join(modelNames, ","),
		Group:              constant.MarketplaceGroup(listing.Id),
	}

	// 订单、市场 Token 与卖家账本必须一起成功或一起失败。
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		token.MarketplaceOrderId = order.Id
		if err := tx.Create(token).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
			Update("token_id", token.Id).Error; err != nil {
			return err
		}
		order.TokenId = token.Id
		if pkg.Price > 0 {
			return model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
				UserId:  listing.SellerId,
				OrderId: order.Id,
				Type:    constant.MarketplaceLedgerTypePending,
				Amount:  pkg.Price,
			})
		}
		return nil
	})
	if err != nil {
		// 事务失败时把已预扣的钱包额度退回，避免买家付款后没有订单。
		if pkg.Price > 0 {
			if refundErr := model.IncreaseUserQuota(buyerId, int(pkg.Price), true); refundErr != nil {
				common.SysError("failed to refund marketplace purchase after order failure: " + refundErr.Error())
			}
		}
		common.ApiError(c, err)
		return
	}

	response, err := buildMarketplaceOrderResponse(order, listing.Title, token)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// ---------------------------------------------------------------------------
// 订单查询
// ---------------------------------------------------------------------------

// GetMarketplaceBuyerOrders 返回当前买家的订单列表。
func GetMarketplaceBuyerOrders(c *gin.Context) {
	buyerId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	orders, total, err := model.QueryMarketplaceOrders(model.MarketplaceOrderQuery{
		BuyerId: buyerId,
		Offset:  pageInfo.GetStartIdx(),
		Limit:   pageInfo.GetPageSize(),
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

func buildMarketplaceOrderResponses(orders []model.MarketplaceOrder) ([]marketplaceOrderResponse, error) {
	tokenIds := make([]int, 0, len(orders))
	for _, order := range orders {
		tokenIds = append(tokenIds, order.TokenId)
	}
	tokenById := map[int]*model.Token{}
	if len(tokenIds) > 0 {
		var tokens []*model.Token
		if err := model.DB.Where("id IN ?", tokenIds).Find(&tokens).Error; err != nil {
			return nil, err
		}
		for _, token := range tokens {
			tokenById[token.Id] = token
		}
	}
	listingIds := make([]int, 0, len(orders))
	for _, order := range orders {
		listingIds = append(listingIds, order.ListingId)
	}
	titleById := map[int]string{}
	if len(listingIds) > 0 {
		var listings []model.MarketplaceListing
		if err := model.DB.Where("id IN ?", listingIds).Find(&listings).Error; err != nil {
			return nil, err
		}
		for _, listing := range listings {
			titleById[listing.Id] = listing.Title
		}
	}

	result := make([]marketplaceOrderResponse, 0, len(orders))
	for i := range orders {
		item, err := buildMarketplaceOrderResponse(&orders[i], titleById[orders[i].ListingId], tokenById[orders[i].TokenId])
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, nil
}

// GetMarketplaceBuyerOrder 返回单个订单详情，Token 只返回打码值。
func GetMarketplaceBuyerOrder(c *gin.Context) {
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
	listing, _ := model.GetMarketplaceListingById(order.ListingId)
	title := ""
	if listing != nil {
		title = listing.Title
	}
	var token *model.Token
	if order.TokenId > 0 {
		token, _ = model.GetTokenById(order.TokenId)
	}
	response, err := buildMarketplaceOrderResponse(order, title, token)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}
