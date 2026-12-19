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
// 公开挂单浏览
// ---------------------------------------------------------------------------

// publicMarketplaceModelPrice 是公开挂单的模型价格，不含任何渠道信息。
type publicMarketplaceModelPrice struct {
	Model       string  `json:"model"`
	InputPrice  float64 `json:"input_price"`
	OutputPrice float64 `json:"output_price"`
}

// publicMarketplaceListing 是公开挂单详情。除 channel_id 外不暴露渠道字段。
//
// Packages 里每个套餐都带显式 mode 与各自的单位字段（quota 金额 / total_tokens
// 数量 / duration_seconds 秒数与限速），历史套餐在读取时就补成 quota。
type publicMarketplaceListing struct {
	Id           int                           `json:"id"`
	Title        string                        `json:"title"`
	Description  string                        `json:"description"`
	UpstreamMode string                        `json:"upstream_mode"`
	RiskLabel    string                        `json:"risk_label"`
	Stats        model.MarketplaceListingStats `json:"stats"`
	Models       []publicMarketplaceModelPrice `json:"models"`
	Packages     []model.MarketplacePackage    `json:"packages"`
	// Endpoints 是按套餐模式列出的可售端点，与该挂单自己的渠道类型一致。
	//
	// 买家在购买前必须能看到「这张挂单到底能调用什么」：只按模型名判断会让买家
	// 买下之后才发现自己需要的端点（例如 images）不在 token 套餐的销售范围内。
	// 这里返回的是该渠道真实可服务的端点，购买时冻结的就是同一份清单，因此页面
	// 展示、购买校验与 relay 校验三者不会分叉。
	Endpoints   []service.MarketplaceEndpointEligibility `json:"endpoints"`
	Status      string                                   `json:"status"`
	CreatedTime int64                                    `json:"created_time"`
	UpdatedTime int64                                    `json:"updated_time"`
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
		Packages:     model.ResolveListingPackageModes(packages),
		Endpoints:    service.MarketplaceEndpointEligibilityForListing(listing),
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
//
// IdempotencyKey 是可选的客户端幂等键：同一买家重复提交同一个键只会产生一张
// 订单、一次扣款，第二次及以后的请求回放第一张订单的响应。没有它时服务端无法
// 区分「重试」与「再买一份」，因此重试语义只能由客户端提供这个键来建立。
type marketplacePurchaseRequest struct {
	ListingId      int    `json:"listing_id"`
	PackageId      string `json:"package_id"`
	Consent        bool   `json:"consent"`
	ConsentTime    int64  `json:"consent_time"`
	IdempotencyKey string `json:"idempotency_key"`
}

// marketplaceIdempotencyKeyLimit 是幂等键的长度上限，与订单列宽一致。
const marketplaceIdempotencyKeyLimit = 64

// errMarketplaceInsufficientQuota 是事务内的余额不足哨兵。
//
// 购买事务需要在「余额不够」时中止，但这不是系统故障：调用方据此返回业务拒绝，
// 而不是把一条内部错误暴露给客户端。事务整体回滚，因此中止时不会留下任何写入。
var errMarketplaceInsufficientQuota = errors.New("marketplace purchase: insufficient wallet quota")

// normalizeMarketplaceIdempotencyKey 校验并归一化客户端幂等键。
// 空字符串表示客户端没有提供幂等保护，购买按每次请求各生成一张订单处理。
func normalizeMarketplaceIdempotencyKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", nil
	}
	if len(key) > marketplaceIdempotencyKeyLimit {
		return "", errors.New("幂等键过长")
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("幂等键包含非法字符")
		}
	}
	return key, nil
}

// marketplaceOrderResponse 是订单响应，Token Key 只返回打码值。
//
// 三种模式共用这一个结构，各模式只填自己那一组数量字段，其余保持零值；旧字段
// （total_quota / remain_quota / used_quota）始终存在，因此 legacy 客户端继续
// 按金额额度解析 quota 订单不受影响。
type marketplaceOrderResponse struct {
	SubscriptionPlanId int    `json:"subscription_plan_id"`
	ChannelId          int    `json:"channel_id"`
	SnapshotVersion    int    `json:"snapshot_version"`
	Id                 int    `json:"id"`
	ListingId          int    `json:"listing_id"`
	ListingTitle       string `json:"listing_title"`
	BuyerId            int    `json:"buyer_id"`
	SellerId           int    `json:"seller_id"`
	TokenId            int    `json:"token_id"`
	TokenName          string `json:"token_name"`
	TokenKeyMasked     string `json:"token_key_masked"`
	// Mode 是订单的模式快照：quota | tokens | time。历史订单为空，读取时按
	// quota 解释后回显。
	Mode string `json:"mode"`
	// quota 模式的单位是平台额度。
	TotalQuota  int64 `json:"total_quota"`
	RemainQuota int64 `json:"remain_quota"`
	UsedQuota   int64 `json:"used_quota"`
	// tokens 模式的单位是归一化 token 数。
	TotalTokens     int64 `json:"total_tokens"`
	RemainingTokens int64 `json:"remaining_tokens"`
	UsedTokens      int64 `json:"used_tokens"`
	ReservedTokens  int64 `json:"reserved_tokens"`
	// ReservedAt 让买家与运营者看出「这笔预留是什么时候开始的」，从而使悬挂的
	// 预留可被观测：运维门禁要求监视预留悬挂，而只有金额没有起始时间就无法区分
	// 正在进行的请求与已经没人负责的预留。
	ReservedAt int64 `json:"reserved_at"`
	// time 模式的单位是秒。
	DurationSeconds      int64 `json:"duration_seconds"`
	ServedSeconds        int64 `json:"served_seconds"`
	RemainingSeconds     int64 `json:"remaining_seconds"`
	MaxRequestsPerMinute int   `json:"max_requests_per_minute"`
	MaxConcurrency       int   `json:"max_concurrency"`
	PaidQuota            int64 `json:"paid_quota"`
	// RealizedGross 是已确认的累计毛收入，供结算与对账展示。
	RealizedGross int64    `json:"realized_gross"`
	Status        string   `json:"status"`
	CreatedTime   int64    `json:"created_time"`
	ExpiredTime   int64    `json:"expired_time"`
	ClosedTime    int64    `json:"closed_time"`
	ModelCount    int      `json:"model_count"`
	Models        []string `json:"models"`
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
	// 历史订单 mode 为空：回显解析后的模式，让新客户端拿到明确的值。
	mode := model.ResolveMarketplaceOrderMode(order)
	if order.SubscriptionPlanId > 0 {
		var pkg model.MarketplacePackage
		if err := common.UnmarshalJsonStr(order.PackageSnapshot, &pkg); err != nil {
			return marketplaceOrderResponse{}, err
		}
		listingTitle = pkg.Title
	}
	response := marketplaceOrderResponse{
		SubscriptionPlanId: order.SubscriptionPlanId,
		ChannelId:          order.ChannelId,
		SnapshotVersion:    order.SnapshotVersion,
		Id:                 order.Id,
		ListingId:          order.ListingId,
		ListingTitle:       listingTitle,
		BuyerId:            order.BuyerId,
		SellerId:           order.SellerId,
		TokenId:            order.TokenId,
		Mode:               mode,
		PaidQuota:          order.PaidQuota,
		RealizedGross:      order.RealizedGross,
		Status:             order.Status,
		CreatedTime:        order.CreatedTime,
		ExpiredTime:        order.ExpiredTime,
		ClosedTime:         order.ClosedTime,
		ModelCount:         len(names),
		Models:             names,
	}
	// 每个模式只回显自己那一组数量，避免把金额、token、秒混在同一个响应里。
	switch mode {
	case constant.MarketplacePackageModeTokens:
		response.TotalTokens = order.TotalTokens
		response.RemainingTokens = order.RemainingTokens
		response.UsedTokens = order.UsedTokens
		response.ReservedTokens = order.ReservedTokens
		response.ReservedAt = order.ReservedAt
	case constant.MarketplacePackageModeTime:
		response.DurationSeconds = model.MarketplaceOrderDurationSeconds(order)
		response.ServedSeconds = order.ServedSeconds
		response.RemainingSeconds = model.MarketplaceTimeOrderRemainingSeconds(order, common.GetTimestamp())
		response.MaxRequestsPerMinute = order.MaxRequestsPerMinute
		response.MaxConcurrency = order.MaxConcurrency
	default:
		response.TotalQuota = order.TotalQuota
		response.RemainQuota = order.RemainQuota
		response.UsedQuota = order.UsedQuota
	}
	if token != nil && token.Id == order.TokenId {
		response.TokenName = token.Name
		response.TokenKeyMasked = token.GetMaskedKey()
	}
	return response, nil
}

// marketplaceOrderModeInit 按模式算出订单的模式专属计数字段。
//
// 三个模式各自只写自己那一组字段，其余保持零值——这是「金额、token、秒三种单位
// 不在同一张订单里混用」的执行点。
func marketplaceOrderModeInit(pkg model.MarketplacePackage, mode string, now int64) (map[string]any, int64, error) {
	switch mode {
	case constant.MarketplacePackageModeQuota:
		return map[string]any{
			"total_quota":  pkg.Quota,
			"remain_quota": pkg.Quota,
			"used_quota":   0,
		}, now + pkg.DurationSeconds, nil
	case constant.MarketplacePackageModeTokens:
		// tokens 订单没有时间到期：停止条件是 token 耗尽。
		return map[string]any{
			"total_quota":      0,
			"remain_quota":     0,
			"used_quota":       0,
			"total_tokens":     pkg.TotalTokens,
			"remaining_tokens": pkg.TotalTokens,
			"used_tokens":      0,
			"reserved_tokens":  0,
		}, 0, nil
	case constant.MarketplacePackageModeTime:
		return map[string]any{
			"total_quota":             0,
			"remain_quota":            0,
			"used_quota":              0,
			"served_seconds":          0,
			"last_accrual_at":         0,
			"max_requests_per_minute": pkg.MaxRequestsPerMinute,
			"max_concurrency":         pkg.MaxConcurrency,
		}, now + pkg.DurationSeconds, nil
	default:
		return nil, 0, fmt.Errorf("套餐模式 %s 无效", mode)
	}
}

// marketplaceTokenQuotaForMode 返回市场 Token 自身 RemainQuota 应当被设置成的值。
//
// 关键点：市场 Token 的额度字段绝不能成为订单的资金来源。钱包计费被
// OrderFunding 完全绕开（见 service.NewBillingSession 的市场分支），因此
// Token.RemainQuota 在这里没有任何计费含义，它只影响两件事：
//
//  1. model.ValidateUserToken 的「额度耗尽」检查：
//     `!UnlimitedQuota && RemainQuota <= 0` 直接判为 ErrTokenInvalid。
//  2. service.PreConsumeTokenQuota -> model.TryReserveTokenQuota，它按
//     RemainQuota 做原子预扣。
//
// 所以「0 且 UnlimitedQuota=false」会让每一个 tokens / time 订单的密钥在鉴权
// 阶段就被拒绝——这正是计划要求避免的「用 Token 的旧金额 quota 冒充 token 余额」
// 的另一种失败形式。取值 UnlimitedQuota=true 让上面两项都短路（ValidateUserToken
// 跳过耗尽检查，TryReserveTokenQuota 直接放行），订单状态与快照才是唯一的授权
// 与计量依据。这不构成绕过：Token 的状态、过期、模型限制、IP 白名单以及订单
// 可用性检查全部照旧执行（见 middleware/auth.go 的市场分支）。
//
// quota 模式保持旧行为（RemainQuota = pkg.Quota, UnlimitedQuota = false），
// 因为它的 Token 额度与订单额度本来就是同一个单位、同一个数值。
func marketplaceTokenQuotaForMode(pkg model.MarketplacePackage, mode string) (remainQuota int, unlimited bool, err error) {
	if mode == constant.MarketplacePackageModeQuota {
		// 走 checked 转换而不是 int(pkg.Quota)：套餐额度上限是可配置的
		// （默认 5e11），超出钱包域 int 的表示范围时裸转换会静默截断，把一张
		// 大额套餐的 Token 额度写成一个完全不同的数。宁可拒绝购买，也不要
		// 写下一个错的金额。
		quota, convErr := model.MarketplaceWalletQuotaFromInt64(pkg.Quota)
		if convErr != nil {
			return 0, false, convErr
		}
		return quota, false, nil
	}
	return 0, true, nil
}

// marketplaceTokenExpiredTimeForMode 返回市场 Token 自身的到期时间。
//
// quota / time 模式与订单同时到期（旧行为）；tokens 模式没有时间到期，Token 用
// -1（never expire）而不是 0：Token 的 0 会被 ValidateUserToken 判为已过期
// （`ExpiredTime != -1 && ExpiredTime < now`），从而在第一次请求时就拒绝密钥。
// tokens 订单的停止条件是 token 耗尽，由订单状态控制。
func marketplaceTokenExpiredTimeForMode(mode string, orderExpiredTime int64) int64 {
	if mode == constant.MarketplacePackageModeTokens {
		return -1
	}
	return orderExpiredTime
}

// findMarketplaceOrderByBuyerIdempotencyKey 按 (buyer, key) 读取既有订单，未找到
// 时返回 (nil, nil)。
func findMarketplaceOrderByBuyerIdempotencyKey(buyerId int, key string) (*model.MarketplaceOrder, error) {
	if key == "" {
		return nil, nil
	}
	var order model.MarketplaceOrder
	err := model.DB.Where("buyer_id = ? AND idempotency_key = ?", buyerId, key).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &order, nil
}

// respondMarketplaceOrderReplay 回放同一购买意图对应的订单。
func respondMarketplaceOrderReplay(c *gin.Context, order *model.MarketplaceOrder, listingId int, packageId string) {
	var packageSnapshot model.MarketplacePackage
	if order.ListingId != listingId ||
		common.Unmarshal([]byte(order.PackageSnapshot), &packageSnapshot) != nil ||
		packageSnapshot.Id != packageId {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Idempotency key was already used for a different purchase"))
		return
	}
	title := ""
	if listing, err := model.GetMarketplaceListingById(order.ListingId); err == nil && listing != nil {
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

// PurchaseMarketplaceOrder 购买套餐：钱包一次付清，创建订单与市场 Token。
//
// 原子性与幂等：钱包扣款、订单、市场 Token 与卖家待结算账本全部写在同一个事务里
// （见 model.DeductUserQuotaInTx）。因此进程在任何断点退出都只会得到两种结果：
// 事务整体提交（买家有订单、钱包已扣、卖家有 pending）或整体回滚（什么都没发生）。
// 不存在「已扣款但无订单」的中间状态，也就不需要补偿状态机。
//
// 可选的客户端幂等键 idempotency_key 由 (buyer_id, idempotency_key) 唯一索引兜底：
// 并发重试只会留下第一张订单，后到者撞唯一约束后回放首单。
//
// 余额竞争由扣款 UPDATE 的 `quota >= ?` 谓词在数据库内判定，因此两个并发购买不会
// 各自读到旧余额后一起放行；失败者得到「额度不足」而不是负数余额。
func PurchaseMarketplaceOrder(c *gin.Context) {
	buyerId := c.GetInt("id")
	var request marketplacePurchaseRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	idempotencyKey, err := normalizeMarketplaceIdempotencyKey(request.IdempotencyKey)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// 幂等重试：同一个买家带同一个键再次提交时直接回放第一张订单，不再扣款。
	// 这里是快路径，真正的并发保证在下面的唯一索引上。
	if replay, err := findMarketplaceOrderByBuyerIdempotencyKey(buyerId, idempotencyKey); err != nil {
		common.ApiError(c, err)
		return
	} else if replay != nil {
		respondMarketplaceOrderReplay(c, replay, request.ListingId, request.PackageId)
		return
	}
	if !marketplace_setting.GetMarketplaceSetting().PurchasesEnabled {
		common.ApiErrorMsg(c, "New marketplace purchases are temporarily disabled")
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
	// 套餐模式在购买时冻结进订单：卖家之后改套餐不会追溯已有订单。
	mode := model.ResolvePackageMode(pkg)
	if !constant.IsMarketplacePackageMode(mode) {
		common.ApiErrorMsg(c, "套餐模式无效")
		return
	}
	pkg.Mode = mode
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
	// 端点范围在购买时冻结：买家买的是「当时承诺能调用的端点」，卖家之后修改
	// 渠道或平台调整资格都不应追溯影响已售订单，也避免「能买但调用才发现不支持」。
	//
	// 取「挂单声明的端点」与「该渠道在当前套餐模式下确实可售的端点」的交集：
	// 声明之外的不卖（卖家没打算卖），声明之内但该模式不能计量的也不卖（例如
	// tokens 套餐里的图片端点）。历史挂单未声明时按默认文本端点解释。
	channel, err := model.GetChannelById(listing.ChannelId, false)
	if err != nil {
		common.ApiErrorMsg(c, "挂单渠道不可用")
		return
	}
	supported := service.MarketplaceEndpointEligibilityForChannel(channel, mode)
	declared := model.ResolveListingEndpoints(listing)
	sellableEndpoints := make([]string, 0, len(declared))
	for _, endpoint := range declared {
		if slices.Contains(supported, endpoint) {
			sellableEndpoints = append(sellableEndpoints, endpoint)
		}
	}
	if len(sellableEndpoints) == 0 {
		common.ApiErrorMsg(c, "该挂单在此套餐模式下没有可售端点")
		return
	}
	endpointsJSON, err := common.Marshal(sellableEndpoints)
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
	// 咨询性余额检查：批量更新模式下数据库余额可能领先于缓存，这一步只在缓存
	// 明确不够时提前拒绝。真正的原子性判定在下面事务内的条件扣减里。
	if pkg.Price > 0 {
		if cached, ok := model.CachedUserQuota(buyerId); ok && int64(cached) < pkg.Price {
			common.ApiErrorMsg(c, "额度不足，无法购买该套餐")
			return
		}
	}

	tokenKey, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorMsg(c, "生成市场 Token 失败")
		return
	}

	modeFields, orderExpiredTime, err := marketplaceOrderModeInit(pkg, mode, now)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	order := &model.MarketplaceOrder{
		ListingId:         listing.Id,
		BuyerId:           buyerId,
		SellerId:          listing.SellerId,
		PackageSnapshot:   string(packageJSON),
		ModelsSnapshot:    string(modelsJSON),
		EndpointsSnapshot: string(endpointsJSON),
		Mode:              mode,
		PaidQuota:         pkg.Price,
		FeeRate:           listing.FeeRate,
		SellerPending:     pkg.Price,
		SellerReleased:    0,
		Status:            constant.MarketplaceOrderStatusActive,
		ConsentTime:       consentTime,
		CreatedTime:       now,
		ExpiredTime:       orderExpiredTime,
		RealizedGross:     0,
	}
	if idempotencyKey != "" {
		order.IdempotencyKey = &idempotencyKey
	}
	tokenRemainQuota, tokenUnlimited, quotaErr := marketplaceTokenQuotaForMode(pkg, mode)
	if quotaErr != nil {
		common.ApiError(c, quotaErr)
		return
	}
	token := &model.Token{
		UserId:             buyerId,
		Key:                tokenKey,
		Status:             common.TokenStatusEnabled,
		Name:               "Marketplace: " + listing.Title,
		CreatedTime:        now,
		AccessedTime:       now,
		ExpiredTime:        marketplaceTokenExpiredTimeForMode(mode, orderExpiredTime),
		RemainQuota:        tokenRemainQuota,
		UnlimitedQuota:     tokenUnlimited,
		ModelLimitsEnabled: true,
		ModelLimits:        strings.Join(modelNames, ","),
		Group:              constant.MarketplaceGroup(listing.Id),
	}

	// 订单、钱包扣款、市场 Token 与卖家账本必须一起成功或一起失败。
	//
	// 扣款排在最前：余额不足时用哨兵错误中止事务，此时还没有写入任何记录，回滚
	// 是空操作。把扣款放在事务内（而不是事务外的 TryReserveUserQuota）是「不存在
	// 已扣款但无订单」这一不变式的执行点。
	var insufficient bool
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		if pkg.Price > 0 {
			paid, deductErr := model.DeductUserQuotaInTx(tx, buyerId, int(pkg.Price))
			if deductErr != nil {
				return deductErr
			}
			if !paid {
				insufficient = true
				return errMarketplaceInsufficientQuota
			}
		}
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		// 模式专属计数在创建后写入：上面用 modeFields 构造，避免把三个模式的
		// 字段混在一个 struct 字面量里，写错一个就会有订单同时带两组计量。
		if len(modeFields) > 0 {
			if err := tx.Model(&model.MarketplaceOrder{}).Where("id = ?", order.Id).
				Updates(modeFields).Error; err != nil {
				return err
			}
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
		// 余额不足是业务拒绝，不是故障：事务已整体回滚，钱包与账本都没有变化。
		if insufficient || errors.Is(err, errMarketplaceInsufficientQuota) {
			common.ApiErrorMsg(c, "额度不足，无法购买该套餐")
			return
		}
		// 并发重试会撞上 (buyer_id, idempotency_key) 唯一约束：此时第一张订单
		// 已经成功，这次请求应当回放它而不是报错。事务已回滚，本次扣款（如有）
		// 已随之一并撤销，因此不需要额外补偿。
		if idempotencyKey != "" {
			if replay, replayErr := findMarketplaceOrderByBuyerIdempotencyKey(buyerId, idempotencyKey); replayErr == nil && replay != nil {
				respondMarketplaceOrderReplay(c, replay, request.ListingId, request.PackageId)
				return
			}
		}
		common.ApiError(c, err)
		return
	}

	// 事务已提交：把钱包增量同步进 Redis 缓存，否则缓存在 TTL 内仍会报出扣款前
	// 的余额，让买家在下一次读取时以为自己还能再买一单。缓存不同步只影响读
	// 性能与展示，数据库余额才是资金来源。
	model.SyncWalletQuotaCacheDelta(buyerId, -int(pkg.Price))

	// 模式专属计数不是在 Create 时写入的（见上面的 modeFields），因此必须重新
	// 读取订单再构造响应，否则响应里会全是零值。
	if err := model.DB.Where("id = ?", order.Id).First(order).Error; err != nil {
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
