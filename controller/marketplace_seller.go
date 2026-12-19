package controller

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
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
// 卖家渠道
// ---------------------------------------------------------------------------

func marketplaceSellerId(c *gin.Context) int {
	return c.GetInt("id")
}

// respondMarketplaceNotFound 让「不存在」与「无权限」返回一致的结果（8.1）。
func respondMarketplaceNotFound(c *gin.Context) {
	c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "资源不存在"})
}

// marketplaceChannelResponse 是卖家渠道的响应结构，任何情况下都不含 Key 原文（8.2）。
type marketplaceChannelModelImpact struct {
	ListingId     int      `json:"listing_id"`
	RemovedModels []string `json:"removed_models"`
	StatusBefore  string   `json:"status_before"`
	StatusAfter   string   `json:"status_after"`
	AutoPaused    bool     `json:"auto_paused"`
}

type marketplaceChannelResponse struct {
	Id            int                            `json:"id"`
	Type          int                            `json:"type"`
	Name          string                         `json:"name"`
	Models        string                         `json:"models"`
	Group         string                         `json:"group"`
	Status        int                            `json:"status"`
	KeyMasked     string                         `json:"key_masked"`
	TrustLevel    int                            `json:"trust_level"`
	ListingImpact *marketplaceChannelModelImpact `json:"listing_impact,omitempty"`
	// BaseURL 是渠道实际使用的上游地址：official 模式为类型映射值，custom 模式
	// 为卖家填写的地址。它不含密钥，可以回显给卖家本人。
	BaseURL     string `json:"base_url"`
	CreatedTime int64  `json:"created_time"`
	ListingId   int    `json:"listing_id"`
}

func buildMarketplaceChannelResponse(channel *model.Channel, listingId int) marketplaceChannelResponse {
	return marketplaceChannelResponse{
		Id:          channel.Id,
		Type:        channel.Type,
		Name:        channel.Name,
		Models:      channel.Models,
		Group:       channel.Group,
		Status:      channel.Status,
		KeyMasked:   model.MaskTokenKey(channel.Key),
		TrustLevel:  channel.TrustLevel,
		BaseURL:     channel.GetBaseURL(),
		CreatedTime: channel.CreatedTime,
		ListingId:   listingId,
	}
}

// GetMarketplaceSellableEndpoints 返回各套餐模式可售的端点清单与不可售原因。
//
// 发布与购买页面据此明确展示「能买什么、哪个模式不能卖什么」，与服务端在
// 发布校验和每次 relay 前使用的规则同源（见 service.MarketplaceEndpointEligibilityFor）。
func GetMarketplaceSellableEndpoints(c *gin.Context) {
	common.ApiSuccess(c, gin.H{"endpoints": service.MarketplaceEndpointEligibilityFor()})
}

// GetMarketplaceSellerChannels 返回当前卖家的渠道列表。
func GetMarketplaceSellerChannels(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	var channels []*model.Channel
	if err := model.ApplyChannelResourceScopeFilter(model.DB, model.ChannelResourceScopePersonal).Where("owner_user_id = ?", sellerId).Order("id DESC").Find(&channels).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	// 一次性取出该卖家的挂单，避免逐条查询。
	var listings []model.MarketplaceListing
	if err := model.DB.Where("seller_id = ?", sellerId).Find(&listings).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	listingByChannel := make(map[int]int, len(listings))
	for _, listing := range listings {
		listingByChannel[listing.ChannelId] = listing.Id
	}

	result := make([]marketplaceChannelResponse, 0, len(channels))
	for _, channel := range channels {
		result = append(result, buildMarketplaceChannelResponse(channel, listingByChannel[channel.Id]))
	}
	common.ApiSuccess(c, result)
}

// marketplaceChannelRequest 是卖家渠道创建/更新的请求体。
type marketplaceChannelRequest struct {
	Type         int    `json:"type"`
	Key          string `json:"key"`
	Models       string `json:"models"`
	Name         string `json:"name"`
	BaseURL      string `json:"base_url"`
	UpstreamMode string `json:"upstream_mode"`
}

func readMarketplaceChannelRequest(c *gin.Context, allowed map[string]struct{}) (marketplaceChannelRequest, map[string]any, error) {
	rawBody, err := c.GetRawData()
	if err != nil {
		return marketplaceChannelRequest{}, nil, err
	}
	var request marketplaceChannelRequest
	if err := common.Unmarshal(rawBody, &request); err != nil {
		return marketplaceChannelRequest{}, nil, err
	}
	var requestData map[string]any
	if err := common.Unmarshal(rawBody, &requestData); err != nil {
		return marketplaceChannelRequest{}, nil, err
	}
	if err := service.ValidateMarketplaceChannelFields(requestData, allowed); err != nil {
		return marketplaceChannelRequest{}, nil, err
	}
	return request, requestData, nil
}

// AddMarketplaceSellerChannel 创建卖家渠道。渠道初始为禁用状态，发布挂单时启用。
func AddMarketplaceSellerChannel(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	request, requestData, err := readMarketplaceChannelRequest(c, service.MarketplaceChannelCreateFields)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	input := service.MarketplaceChannelInput{
		Type: request.Type, Key: request.Key, Models: request.Models, Name: request.Name,
		BaseURL: request.BaseURL, UpstreamMode: request.UpstreamMode,
	}
	if err := service.ValidateMarketplaceChannelInput(input, requestData); err != nil {
		common.ApiError(c, err)
		return
	}
	channel := service.BuildMarketplaceChannel(sellerId, input)
	if err := channel.ValidateSettings(); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DB.Create(channel).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMarketplaceChannelResponse(channel, 0))
}

// UpdateMarketplaceSellerChannel 只允许修改 key / models / name。
func UpdateMarketplaceSellerChannel(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(channelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	request, requestData, err := readMarketplaceChannelRequest(c, service.MarketplaceChannelUpdateFields)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	updates := map[string]any{}
	modelsUpdated := false
	if _, ok := requestData["key"]; ok {
		if strings.TrimSpace(request.Key) == "" {
			common.ApiErrorMsg(c, "渠道密钥不能为空")
			return
		}
		updates["key"] = request.Key
	}
	if _, ok := requestData["name"]; ok {
		updates["name"] = request.Name
	}
	if _, ok := requestData["models"]; ok {
		models := service.NormalizeModelList(request.Models)
		if models == "" {
			common.ApiErrorMsg(c, "渠道模型列表不能为空")
			return
		}
		updates["models"] = models
		modelsUpdated = true
	}
	if len(updates) == 0 {
		common.ApiSuccess(c, buildMarketplaceChannelResponse(channel, 0))
		return
	}

	var updated *model.Channel
	var listingId int
	var impact *marketplaceChannelModelImpact
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		var listing model.MarketplaceListing
		err := tx.Where("channel_id = ? AND seller_id = ?", channelId, sellerId).First(&listing).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		hasListing := err == nil
		if hasListing {
			lockedListing, err := model.LockMarketplaceListing(tx, listing.Id)
			if err != nil {
				return err
			}
			listing = *lockedListing
			listingId = listing.Id
			if _, err := service.LockMarketplaceListingFulfillmentState(tx, listing.Id); err != nil {
				return err
			}
		}
		locked, err := model.LockPackageChannel(tx, channelId)
		if err != nil {
			return err
		}
		current := *locked
		if current.OwnerUserId != sellerId || !current.IsPersonal() {
			return gorm.ErrRecordNotFound
		}
		candidate := current
		if models, ok := updates["models"].(string); ok {
			candidate.Models = models
		}
		if err := validateChannelEntitlementChanges(tx, &candidate, &current, updates); err != nil {
			return err
		}

		if err := tx.Model(&model.Channel{}).Where("id = ? AND owner_user_id = ?", channelId, sellerId).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ? AND owner_user_id = ?", channelId, sellerId).First(&current).Error; err != nil {
			return err
		}
		autoPaused := false
		if hasListing && modelsUpdated {
			impact, err = syncMarketplaceListingModels(tx, &listing, &current)
			if err != nil {
				return err
			}
			if impact != nil && impact.AutoPaused {
				if err := service.DeactivateMarketplaceListingInTx(tx, &listing, &current, constant.MarketplaceListingStatusPaused); err != nil {
					return err
				}
				current.Status = common.ChannelStatusManuallyDisabled
				autoPaused = true
			}
		}
		if modelsUpdated && !autoPaused {
			if err := current.UpdateAbilities(tx); err != nil {
				return err
			}
		}
		updated = &current
		return nil
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			respondMarketplaceNotFound(c)
			return
		}
		common.ApiError(c, err)
		return
	}
	model.CacheUpdateChannel(updated)
	if listingId > 0 {
		service.RefreshChannelRouting(updated.Id, false)
		service.InvalidateMarketplaceListingFulfillmentCaches(listingId)
	}
	response := buildMarketplaceChannelResponse(updated, listingId)
	response.ListingImpact = impact
	common.ApiSuccess(c, response)
}

// syncMarketplaceListingModels intersects listing prices with the channel model set.
// Added channel models are intentionally not added because they have no seller price.
func syncMarketplaceListingModels(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel) (*marketplaceChannelModelImpact, error) {
	prices, err := model.ParseListingModels(listing.Models)
	if err != nil {
		return nil, err
	}
	available := make(map[string]struct{})
	for _, name := range channel.GetModels() {
		available[strings.TrimSpace(name)] = struct{}{}
	}
	kept := make([]model.MarketplaceModelPrice, 0, len(prices))
	removed := make([]string, 0)
	for _, price := range prices {
		if _, ok := available[price.Model]; ok {
			kept = append(kept, price)
			continue
		}
		removed = append(removed, price.Model)
	}
	if len(removed) == 0 {
		return nil, nil
	}
	encoded, err := common.Marshal(kept)
	if err != nil {
		return nil, err
	}
	autoPaused := len(kept) == 0 && listing.Status == constant.MarketplaceListingStatusActive
	updates := map[string]any{
		"models":       string(encoded),
		"updated_time": common.GetTimestamp(),
	}
	statusAfter := listing.Status
	if autoPaused {
		statusAfter = constant.MarketplaceListingStatusPaused
	}
	if err := tx.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).Updates(updates).Error; err != nil {
		return nil, err
	}
	return &marketplaceChannelModelImpact{
		ListingId:     listing.Id,
		RemovedModels: removed,
		StatusBefore:  listing.Status,
		StatusAfter:   statusAfter,
		AutoPaused:    autoPaused,
	}, nil
}

// DeleteMarketplaceSellerChannel 仅在没有关联挂单时允许删除。
func DeleteMarketplaceSellerChannel(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(channelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	listing, err := model.GetMarketplaceListingByChannelId(channelId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if listing != nil {
		common.ApiErrorMsg(c, "渠道仍有关联挂单，请先删除挂单")
		return
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("channel_id = ?", channelId).Delete(&model.Ability{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Channel{}, channelId).Error
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"id": channel.Id})
}

// TestMarketplaceSellerChannel 对挂单模型逐个测试渠道连通性。
func TestMarketplaceSellerChannel(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(channelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	models := channel.GetModels()
	if requested := strings.TrimSpace(c.Query("model")); requested != "" {
		if !slices.Contains(models, requested) {
			common.ApiErrorMsg(c, "模型不在渠道模型列表中")
			return
		}
		models = []string{requested}
	}
	results := make(map[string]string, len(models))
	allOK := true
	for _, modelName := range models {
		result := testChannel(c.Request.Context(), channel, sellerId, modelName, c.Query("endpoint_type"), false)
		message := "ok"
		testErr := result.localErr
		if testErr == nil {
			testErr = result.newAPIError
		}
		if testErr != nil {
			for _, key := range channel.GetKeys() {
				testErr = sanitizeFetchModelsError(testErr, key)
			}
			if channel.TrustLevel == constant.ChannelTrustLevelCustom {
				testErr = sanitizeAdvancedCustomRequestError(testErr, "", channel.GetBaseURL())
			}
			message = testErr.Error()
			allOK = false
		}
		results[modelName] = message
	}
	common.ApiSuccess(c, gin.H{"success_all": allOK, "results": results})
}

// FetchMarketplaceSellerChannelModels 从渠道上游拉取模型列表，供卖家填充「模型」
// 字段（对应后台渠道抽屉的「从上游获取」）。它只读取已保存的渠道，不接受请求体，
// 因此不会把密钥经此接口转发出去；失败信息会先做脱敏，避免回显密钥或完整请求 URL。
func FetchMarketplaceSellerChannelModels(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(channelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	fetchMarketplaceSellerChannelModels(c, channel)
}

// FetchMarketplaceSellerChannelDraftModels fetches models using unsaved seller
// configuration. Custom upstream addresses are validated and routed through
// the marketplace SSRF-restricted client before any outbound request.
func FetchMarketplaceSellerChannelDraftModels(c *gin.Context) {
	request, requestData, err := readMarketplaceChannelRequest(c, service.MarketplaceChannelModelFetchFields)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if strings.TrimSpace(request.Key) == "" {
		common.ApiErrorMsg(c, "渠道密钥不能为空")
		return
	}
	if request.Type == 0 {
		common.ApiErrorMsg(c, "渠道类型不能为空")
		return
	}
	if err := service.ValidateMarketplaceChannelInput(service.MarketplaceChannelInput{
		Type: request.Type, Key: request.Key, Models: "draft-model-probe",
		Name: "model probe", BaseURL: request.BaseURL, UpstreamMode: request.UpstreamMode,
	}, requestData); err != nil {
		common.ApiError(c, err)
		return
	}
	channel := service.BuildMarketplaceChannel(marketplaceSellerId(c), service.MarketplaceChannelInput{
		Type: request.Type, Key: request.Key, Models: "draft-model-probe",
		Name: "model probe", BaseURL: request.BaseURL, UpstreamMode: request.UpstreamMode,
	})
	fetchMarketplaceSellerChannelModels(c, channel)
}

func fetchMarketplaceSellerChannelModels(c *gin.Context, channel *model.Channel) {
	models, err := fetchChannelUpstreamModelIDs(channel)
	if err != nil {
		key, _, _ := channel.GetNextEnabledKey()
		common.ApiErrorMsg(c, fmt.Sprintf("获取模型列表失败: %s", sanitizeFetchModelsError(err, key).Error()))
		return
	}
	common.ApiSuccess(c, models)
}

// ---------------------------------------------------------------------------
// 卖家挂单
// ---------------------------------------------------------------------------

// marketplaceListingRequest 是挂单创建/更新的请求体。
type marketplaceListingRequest struct {
	Title        string                        `json:"title"`
	Description  string                        `json:"description"`
	ChannelId    int                           `json:"channel_id"`
	UpstreamMode string                        `json:"upstream_mode"`
	Models       []model.MarketplaceModelPrice `json:"models"`
	Packages     []model.MarketplacePackage    `json:"packages"`
	// Endpoints 是卖家声明出售的端点键。留空表示按默认文本端点解释。
	Endpoints []string `json:"endpoints"`
}

// marketplaceListingUpstreamMode 由渠道信任级别推导挂单的上游模式。挂单模式不允许
// 与渠道实际信任级别不一致：否则卖家可以用 official 挂单包装一个 custom 渠道，
// 绕过 C4 的知情确认与 C3 的审核门槛。
func marketplaceListingUpstreamMode(channel *model.Channel) string {
	if channel.TrustLevel == constant.ChannelTrustLevelCustom {
		return constant.MarketplaceUpstreamModeCustom
	}
	return constant.MarketplaceUpstreamModeOfficial
}

// marketplaceListingResponse 是挂单响应。管理员/卖家视角可以带渠道 ID。
type marketplaceListingResponse struct {
	Id           int                           `json:"id"`
	SellerId     int                           `json:"seller_id"`
	ChannelId    int                           `json:"channel_id"`
	Title        string                        `json:"title"`
	Description  string                        `json:"description"`
	UpstreamMode string                        `json:"upstream_mode"`
	Models       []model.MarketplaceModelPrice `json:"models"`
	Packages     []model.MarketplacePackage    `json:"packages"`
	// DeclaredEndpoints 是卖家为该挂单声明出售的端点键。它与公开挂单响应里的
	// Endpoints（资格清单，含可用套餐模式）是两个不同的概念，因此用不同字段名，
	// 避免编辑表单把资格清单误当成声明写回。
	DeclaredEndpoints []string                      `json:"declared_endpoints"`
	Status            string                        `json:"status"`
	RiskLabel         string                        `json:"risk_label"`
	Stats             model.MarketplaceListingStats `json:"stats"`
	FeeRate           float64                       `json:"fee_rate"`
	CreatedTime       int64                         `json:"created_time"`
	UpdatedTime       int64                         `json:"updated_time"`
}

func buildMarketplaceListingResponse(listing *model.MarketplaceListing) (marketplaceListingResponse, error) {
	models, err := model.ParseListingModels(listing.Models)
	if err != nil {
		return marketplaceListingResponse{}, err
	}
	packages, err := model.ParseListingPackages(listing.Packages)
	if err != nil {
		return marketplaceListingResponse{}, err
	}
	return marketplaceListingResponse{
		Id:           listing.Id,
		SellerId:     listing.SellerId,
		ChannelId:    listing.ChannelId,
		Title:        listing.Title,
		Description:  listing.Description,
		UpstreamMode: listing.UpstreamMode,
		RiskLabel:    marketplaceRiskLabel(listing),
		Stats:        model.ParseListingStats(listing.Stats),
		Models:       models,
		// 未声明时回填默认文本端点，使编辑表单展示的正是当前生效的范围。
		DeclaredEndpoints: model.ResolveListingEndpoints(listing),
		// 历史套餐在读取时补上显式 mode，卖家端与公开接口看到的是同一份契约。
		Packages:    model.ResolveListingPackageModes(packages),
		Status:      listing.Status,
		FeeRate:     listing.FeeRate,
		CreatedTime: listing.CreatedTime,
		UpdatedTime: listing.UpdatedTime,
	}, nil
}

// GetMarketplaceSellerListings 返回当前卖家的挂单列表。
func GetMarketplaceSellerListings(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	listings, _, err := model.QueryMarketplaceListings(model.MarketplaceListingQuery{
		SellerId: sellerId,
		Limit:    100,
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
	common.ApiSuccess(c, result)
}

// GetMarketplaceSellerListing 返回单个挂单详情。
func GetMarketplaceSellerListing(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	response, err := buildMarketplaceListingResponse(listing)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// CreateMarketplaceSellerListing 创建草稿挂单。一个渠道只能有一个挂单。
func CreateMarketplaceSellerListing(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	var request marketplaceListingRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	count, err := service.CountSellerListings(sellerId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if limit := marketplace_setting.GetMarketplaceSetting().MaxListingsPerSeller; limit > 0 && count >= int64(limit) {
		common.ApiErrorMsg(c, "挂单数量已达上限")
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(request.ChannelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	existing, err := model.GetMarketplaceListingByChannelId(channel.Id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if existing != nil {
		common.ApiErrorMsg(c, "该渠道已有挂单")
		return
	}
	if err := validateListingModelsAgainstChannel(request.Models, channel); err != nil {
		common.ApiError(c, err)
		return
	}
	modelsJSON, packagesJSON, err := service.NormalizeMarketplaceListingInput(service.MarketplaceListingInput{
		Models: request.Models, Packages: request.Packages,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	endpointsJSON, err := service.NormalizeMarketplaceListingEndpoints(request.Endpoints)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing := &model.MarketplaceListing{
		SellerId:     sellerId,
		ChannelId:    channel.Id,
		Title:        strings.TrimSpace(request.Title),
		Description:  request.Description,
		UpstreamMode: marketplaceListingUpstreamMode(channel),
		Models:       modelsJSON,
		Packages:     packagesJSON,
		Endpoints:    endpointsJSON,
		Status:       constant.MarketplaceListingStatusDraft,
		FeeRate:      marketplace_setting.GetMarketplaceSetting().FeeRate,
		CreatedTime:  common.GetTimestamp(),
		UpdatedTime:  common.GetTimestamp(),
	}
	if listing.Title == "" {
		common.ApiErrorMsg(c, "挂单标题不能为空")
		return
	}
	if err := model.DB.Create(listing).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	response, err := buildMarketplaceListingResponse(listing)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// validateListingModelsAgainstChannel 要求挂单模型都在渠道模型列表内。
func validateListingModelsAgainstChannel(prices []model.MarketplaceModelPrice, channel *model.Channel) error {
	available := make(map[string]struct{})
	for _, name := range channel.GetModels() {
		available[strings.TrimSpace(name)] = struct{}{}
	}
	for _, price := range prices {
		if _, ok := available[strings.TrimSpace(price.Model)]; !ok {
			return errors.New("模型 " + price.Model + " 不在渠道模型列表中")
		}
	}
	return nil
}

// UpdateMarketplaceSellerListing 更新挂单。draft 可改一切；active 只改价与套餐，
// 存量订单持快照因此天然不受影响（D5）。
func UpdateMarketplaceSellerListing(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	if listing.Status == constant.MarketplaceListingStatusBanned {
		common.ApiErrorMsg(c, "挂单已被封禁，不可修改")
		return
	}
	var request marketplaceListingRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(listing.ChannelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	if err := validateListingModelsAgainstChannel(request.Models, channel); err != nil {
		common.ApiError(c, err)
		return
	}
	modelsJSON, packagesJSON, err := service.NormalizeMarketplaceListingInput(service.MarketplaceListingInput{
		Models: request.Models, Packages: request.Packages,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	endpointsJSON, err := service.NormalizeMarketplaceListingEndpoints(request.Endpoints)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	updates := map[string]any{
		"models":       modelsJSON,
		"packages":     packagesJSON,
		"endpoints":    endpointsJSON,
		"updated_time": common.GetTimestamp(),
	}
	if listing.Status == constant.MarketplaceListingStatusDraft {
		title := strings.TrimSpace(request.Title)
		if title == "" {
			common.ApiErrorMsg(c, "挂单标题不能为空")
			return
		}
		updates["title"] = title
		updates["description"] = request.Description
	}
	if err := model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listingId).
		Updates(updates).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	updated, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	response, err := buildMarketplaceListingResponse(updated)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// PublishMarketplaceSellerListing 发布挂单：需要每个模型测试通过。
func PublishMarketplaceSellerListing(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	if listing.Status == constant.MarketplaceListingStatusBanned {
		common.ApiErrorMsg(c, "挂单已被封禁，不可发布")
		return
	}
	// custom 上游可被运营者随时关闭；关闭后既有 custom 挂单不得重新上线。
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom &&
		!marketplace_setting.GetMarketplaceSetting().CustomEnabled {
		common.ApiErrorMsg(c, "自定义上游模式未开放")
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(listing.ChannelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	// 运营者可能在上架后收紧了域名/IP 白名单，发布前按当前策略重新校验一次。
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom {
		if err := service.ValidateMarketplaceCustomBaseURL(channel.GetBaseURL()); err != nil {
			common.ApiErrorMsg(c, "自定义上游地址校验失败: "+err.Error())
			return
		}
	}
	prices, err := model.ParseListingModels(listing.Models)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(prices) == 0 {
		common.ApiErrorMsg(c, "挂单没有可用模型")
		return
	}
	// custom 挂单先过发布门槛：账户年龄与邮箱绑定是运营者对新卖家的信任前提，
	// 审核开启时改为进入待审核队列，由管理员决定是否上线。
	if listing.UpstreamMode == constant.MarketplaceUpstreamModeCustom {
		settings := marketplace_setting.GetMarketplaceSetting()
		seller, err := model.GetUserById(sellerId, false)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if settings.CustomSellerMinAccountAge > 0 &&
			common.GetTimestamp()-seller.CreatedAt < settings.CustomSellerMinAccountAge {
			common.ApiErrorMsg(c, "账户注册时长不足，暂不能发布自定义上游挂单")
			return
		}
		if settings.CustomSellerRequireEmail && strings.TrimSpace(seller.Email) == "" {
			common.ApiErrorMsg(c, "发布自定义上游挂单需要先绑定邮箱")
			return
		}
		if settings.CustomRequireReview {
			if err := service.SubmitMarketplaceListingForReview(listing); err != nil {
				common.ApiError(c, err)
				return
			}
			model.RecordAuditLog(c, model.AuditLog{
				UserId:    sellerId,
				Username:  c.GetString("username"),
				ActorRole: c.GetInt("role"),
				Category:  model.AuditCategoryOperation,
				Action:    "marketplace.listing.submit_review",
				Content:   fmt.Sprintf("listing=%d title=%s", listing.Id, listing.Title),
			})
			updated, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
			if err != nil {
				respondMarketplaceNotFound(c)
				return
			}
			response, err := buildMarketplaceListingResponse(updated)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			common.ApiSuccess(c, response)
			return
		}
	}
	// 发布前必须逐个模型、逐个可售端点测试通过。
	//
	// 只测默认端点的旧实现无法证明「买家能调用什么」：一个只支持 chat 的渠道可能
	// 在 responses 上失败，而买家购买后才会发现。这里对该渠道在各套餐模式下承诺的
	// 每个端点都探一次，探测结果就是发布资格，购买时冻结的也是同一份清单。
	sellableEndpoints := selectProbeEndpoints(channel, listing)
	if len(sellableEndpoints) == 0 {
		common.ApiErrorMsg(c, "该挂单没有声明任何可售端点")
		return
	}
	for _, endpoint := range sellableEndpoints {
		endpointType := service.MarketplaceProbeEndpointType(endpoint)
		if endpointType == "" {
			// 没有对应探测方式的端点不允许进入可售清单，否则等于把它当作已验证。
			common.ApiErrorMsg(c, "端点 "+endpoint+" 无法验证，不能发布")
			return
		}
		for _, price := range prices {
			result := testChannel(c.Request.Context(), channel, sellerId, price.Model, endpointType, false)
			if result.localErr != nil {
				common.ApiErrorMsg(c, "端点 "+endpoint+" 模型 "+price.Model+" 测试失败: "+result.localErr.Error())
				return
			}
			if result.newAPIError != nil {
				common.ApiErrorMsg(c, "端点 "+endpoint+" 模型 "+price.Model+" 测试失败: "+result.newAPIError.Error())
				return
			}
		}
	}
	if err := service.ActivateMarketplaceListing(listing, channel); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    sellerId,
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.listing.publish",
		Content:   fmt.Sprintf("listing=%d title=%s", listing.Id, listing.Title),
	})
	updated, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	response, err := buildMarketplaceListingResponse(updated)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// PauseMarketplaceSellerListing 下架挂单：禁用 abilities，但不删除渠道。
func PauseMarketplaceSellerListing(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	if listing.Status != constant.MarketplaceListingStatusActive {
		common.ApiErrorMsg(c, "只有 active 挂单可以下架")
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(listing.ChannelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	if err := service.DeactivateMarketplaceListing(listing, channel, constant.MarketplaceListingStatusPaused); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    sellerId,
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.listing.pause",
		Content:   fmt.Sprintf("listing=%d title=%s", listing.Id, listing.Title),
	})
	common.ApiSuccess(c, gin.H{"id": listing.Id, "status": constant.MarketplaceListingStatusPaused})
}

// DeleteMarketplaceSellerListing 仅在没有 active 订单时允许删除。
func DeleteMarketplaceSellerListing(c *gin.Context) {
	sellerId := marketplaceSellerId(c)
	listingId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	listing, err := service.GetMarketplaceListingForSeller(listingId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	activeOrders, err := service.CountListingActiveOrders(listingId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if activeOrders > 0 {
		common.ApiErrorMsg(c, "挂单仍有未结束的订单，不能删除")
		return
	}
	channel, err := service.GetMarketplaceChannelForSeller(listing.ChannelId, sellerId)
	if err != nil {
		respondMarketplaceNotFound(c)
		return
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Channel{}).Where("id = ?", channel.Id).
			Update("status", common.ChannelStatusManuallyDisabled).Error; err != nil {
			return err
		}
		return tx.Delete(&model.MarketplaceListing{}, listingId).Error
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel.Status = common.ChannelStatusManuallyDisabled
	model.CacheUpdateChannel(channel)
	model.RecordAuditLog(c, model.AuditLog{
		UserId:    sellerId,
		Username:  c.GetString("username"),
		ActorRole: c.GetInt("role"),
		Category:  model.AuditCategoryOperation,
		Action:    "marketplace.listing.delete",
		Content:   fmt.Sprintf("listing=%d title=%s", listing.Id, listing.Title),
	})
	common.ApiSuccess(c, gin.H{"id": listing.Id})
}

// selectProbeEndpoints 返回该挂单需要逐端点探测的清单：卖家声明的端点，或在未
// 声明时取渠道的文本候选端点。
//
// 只探测「卖家声称要卖的端点」。把渠道类型理论上的候选全集都探一遍是错的：一个
// 渠道通常只实现了少数端点，对未实现端点探测必然失败，发布会被无理由拒绝；而且
// 那会把卖家从未打算出售的端点写进可售范围。声明制让发布资格等于「卖家声明 +
// 探测通过」，购买时冻结的也是这份交集。
func selectProbeEndpoints(channel *model.Channel, listing *model.MarketplaceListing) []string {
	declared, hasDeclared := model.ParseListingEndpoints(listing)
	if !hasDeclared {
		// 历史挂单没有声明：按渠道实际支持的文本端点取候选。
		return service.MarketplaceTextEndpointCandidates(channel)
	}
	return declared
}
