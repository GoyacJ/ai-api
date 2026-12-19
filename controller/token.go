package controller

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type tokenAutoGroupsInput struct {
	Set    bool
	Groups []string
}

func (input *tokenAutoGroupsInput) UnmarshalJSON(data []byte) error {
	input.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		input.Groups = nil
		return nil
	}
	return common.Unmarshal(data, &input.Groups)
}

type tokenRequest struct {
	model.Token
	AutoGroups tokenAutoGroupsInput `json:"auto_groups"`
}

type tokenResponse struct {
	*model.Token
	AutoGroups []string `json:"auto_groups"`
	// MarketplaceToken 让前端在令牌列表中把市场令牌渲染为只读项（D4）。
	MarketplaceToken bool `json:"marketplace_token"`
	// MarketplaceOrder 是市场令牌所属订单的计量快照。
	//
	// 令牌自身的额度字段对 tokens/time 订单没有意义（它们是 UnlimitedQuota），
	// 只按金额渲染会让买家看到「无限额度」而不知道自己买的是 token 数量还是
	// 有效期。这里只发布展示与审计所需的单位信息，不含卖家身份或上游细节。
	MarketplaceOrder *tokenMarketplaceOrderSnapshot `json:"marketplace_order,omitempty"`
}

// tokenMarketplaceOrderSnapshot 是市场订单在令牌页上的计量摘要。
type tokenMarketplaceOrderSnapshot struct {
	OrderId int `json:"order_id"`
	// Mode 是套餐模式：quota 金额额度、tokens token 数量、time 有效期。
	Mode string `json:"mode"`
	// TotalTokens / RemainingTokens / UsedTokens 只在 tokens 模式下有意义。
	TotalTokens     int64 `json:"total_tokens"`
	RemainingTokens int64 `json:"remaining_tokens"`
	UsedTokens      int64 `json:"used_tokens"`
	// DurationSeconds / ServedSeconds / RemainingSeconds 只在 time 模式下有意义。
	DurationSeconds  int64  `json:"duration_seconds"`
	ServedSeconds    int64  `json:"served_seconds"`
	RemainingSeconds int64  `json:"remaining_seconds"`
	Status           string `json:"status"`
	ExpiredTime      int64  `json:"expired_time"`
}

func maxTokenQuota() int {
	quota, err := common.WalletQuotaFromDecimalStrict(
		decimal.NewFromInt(1_000_000_000).Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
	if err != nil {
		return common.MaxWalletQuota
	}
	return quota
}

func buildMaskedTokenResponse(token *model.Token) *tokenResponse {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	autoGroups, err := token.GetAutoGroups()
	if err != nil {
		common.SysError(common.LogText("failed to parse auto groups for token %d: %v", token.Id, err))
		autoGroups = nil
	}
	if len(autoGroups) == 0 {
		autoGroups = nil
	}
	response := &tokenResponse{
		Token:            &maskedToken,
		AutoGroups:       autoGroups,
		MarketplaceToken: token.MarketplaceOrderId != 0,
	}
	if token.MarketplaceOrderId != 0 {
		response.MarketplaceOrder = buildTokenMarketplaceOrderSnapshot(token.MarketplaceOrderId)
	}
	return response
}

// buildTokenMarketplaceOrderSnapshot 读取订单并构造令牌页需要的计量摘要。
//
// 读不到订单时返回 nil 而不是零值快照：零值会让页面显示成「0 / 0」的已耗尽
// 订单，比不显示更容易误导买家。令牌的可用性仍由订单状态在鉴权时决定。
func buildTokenMarketplaceOrderSnapshot(orderId int) *tokenMarketplaceOrderSnapshot {
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil || order == nil {
		return nil
	}
	return &tokenMarketplaceOrderSnapshot{
		OrderId:          order.Id,
		Mode:             model.MarketplaceOrderMode(order),
		TotalTokens:      order.TotalTokens,
		RemainingTokens:  order.RemainingTokens,
		UsedTokens:       order.UsedTokens,
		DurationSeconds:  model.MarketplaceOrderDurationSeconds(order),
		ServedSeconds:    order.ServedSeconds,
		RemainingSeconds: model.MarketplaceTimeOrderRemainingSeconds(order, common.GetTimestamp()),
		Status:           order.Status,
		ExpiredTime:      order.ExpiredTime,
	}
}

func buildMaskedTokenResponses(tokens []*model.Token) []*tokenResponse {
	maskedTokens := make([]*tokenResponse, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func getTokenRequestUserGroup(c *gin.Context) (string, error) {
	if userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup); userGroup != "" {
		return userGroup, nil
	}
	if userGroup := c.GetString("group"); userGroup != "" {
		return userGroup, nil
	}
	return model.GetUserGroup(c.GetInt("id"), false)
}

func setTokenAutoGroups(c *gin.Context, token *model.Token, groups []string) bool {
	if len(groups) == 0 {
		if err := token.SetAutoGroups(nil); err != nil {
			common.ApiError(c, err)
			return false
		}
		return true
	}

	maxCount := setting.GetMaxTokenAutoGroups()
	if len(groups) > maxCount {
		common.ApiErrorT(c, "A token can select at most {{max}} Auto groups", map[string]any{"max": maxCount})
		return false
	}

	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if _, ok := seen[group]; ok {
			common.ApiErrorT(c, "Auto group {{group}} is duplicated", map[string]any{"group": group})
			return false
		}
		seen[group] = struct{}{}
		if !service.IsUserSelectableGroup(userGroup, group) {
			common.ApiErrorT(c, "Auto group {{group}} is unavailable or unauthorized", map[string]any{"group": group})
			return false
		}
	}

	if err := token.SetAutoGroups(groups); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

// normalizeTokenRouteScope validates and canonicalizes the routing source of a
// 普通 token.
//
// The client only ever supplies the group name it configured on its own channel.
// The private routing group (owner_<uid>:<digest>) is derived server-side from
// the authenticated user, so a request can never name another user's pool, a
// marketplace group, or an owner id. The group must also really exist on one of
// the caller's own channels, which keeps a token from being pointed at a group
// that only exists in somebody else's configuration.
func normalizeTokenRouteScope(c *gin.Context, token *model.Token) bool {
	// 市场令牌的路由来源由订单独占定义，不接受用户提供的 scope。
	//
	// 授权路径按 MarketplaceOrderId 优先分支，因此即使这个组合被写进数据库也不会
	// 让令牌越过订单边界；但「市场令牌同时带着自用组」本身就是矛盾状态，会让
	// 运维、审计和后续按 scope 的分析得到错误结论。这里明确拒绝，而不是依赖分支
	// 顺序把它变成惰性字段。
	if token.MarketplaceOrderId != 0 {
		scope := strings.TrimSpace(token.RouteScope)
		// Clear the user-editable routing fields either way: on rejection the caller
		// must not be able to leave a contradictory scope behind in memory, and the
		// handler writes the token it was handed.
		token.RouteScope = ""
		token.OwnedGroup = ""
		token.OwnedChannelId = 0
		if scope != "" && scope != string(model.RouteScopePlatform) {
			common.ApiErrorT(c, "Invalid route scope")
			return false
		}
		return true
	}
	scope := strings.TrimSpace(token.RouteScope)
	switch scope {
	case "", string(model.RouteScopePlatform):
		// An absent scope is stored as-is: EffectiveRouteScope already reads it
		// as platform, so rewriting the column would make every legacy token
		// look modified in the audit trail for no behavioural gain.
		token.RouteScope = scope
		// Owned-only fields are meaningless for a platform token; dropping them
		// keeps a later scope switch from silently reusing a stale group.
		token.OwnedGroup = ""
		token.OwnedChannelId = 0
		return true
	case string(model.RouteScopeOwned):
		token.RouteScope = string(model.RouteScopeOwned)
	default:
		common.ApiErrorT(c, "Invalid route scope")
		return false
	}

	if token.OwnedChannelId > 0 {
		if token.OwnedGroup != "" || service.ValidateOwnedChannelForUser(c.GetInt("id"), token.OwnedChannelId) != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return false
		}
		token.Group = ""
		token.CrossGroupRetry = false
		_ = token.SetAutoGroups(nil)
		return true
	}
	// A legacy group key may retain precisely its saved scope. New owned keys
	// must select one channel rather than acquiring all future group members.
	if token.Id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return false
	}
	var original model.Token
	if err := model.DB.Where("id = ? AND user_id = ?", token.Id, c.GetInt("id")).First(&original).Error; err != nil || original.OwnedChannelId != 0 || original.EffectiveRouteScope() != model.RouteScopeOwned || original.OwnedGroup != token.OwnedGroup {
		common.ApiErrorT(c, "Invalid parameters")
		return false
	}
	ownedGroup := strings.TrimSpace(token.OwnedGroup)
	if ownedGroup == "" {
		common.ApiErrorT(c, "Select a group for my channels")
		return false
	}
	// Reject the derived group shapes outright: they are server-side concepts,
	// and accepting one would let a client address a pool by name.
	if constant.IsOwnedGroup(ownedGroup) || constant.IsMarketplaceGroup(ownedGroup) {
		common.ApiErrorT(c, "Invalid group")
		return false
	}
	userId := c.GetInt("id")
	if err := service.ValidateOwnedGroupForUser(userId, ownedGroup); err != nil {
		common.ApiErrorT(c, "Group {{group}} is unavailable or unauthorized", map[string]any{"group": ownedGroup})
		return false
	}
	token.OwnedGroup = ownedGroup
	// A token routing through the owner's channels has no platform group and no
	// auto-group list: those describe platform routing only.
	token.Group = ""
	token.CrossGroupRetry = false
	_ = token.SetAutoGroups(nil)
	return true
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenAutoGroups(c *gin.Context) {
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"groups":    service.GetUserAutoGroup(userGroup),
		"max_count": setting.GetMaxTokenAutoGroups(),
	})
}

// GetTokenOwnedGroups lists the group names the caller configured on their own
// channels, for the self-use token selector.
//
// Only names already present on the caller's own channels are returned, so the
// list is exactly the set a route_scope=owned token may be pointed at. Derived
// private groups (owner_<uid>:<digest>) are deliberately not exposed: they are a
// server-side routing detail, and the token API takes the configured name.
func GetTokenOwnedGroups(c *gin.Context) {
	groups, err := model.ListUserChannelGroups(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	unique := make([]string, 0, len(groups))
	for _, group := range groups {
		// A channel awaiting a seller-chosen group must not be selectable.
		if model.IsLegacyPendingOwnedGroup(group) {
			continue
		}
		if !slices.Contains(unique, group) {
			unique = append(unique, group)
		}
	}
	slices.Sort(unique)
	common.ApiSuccess(c, gin.H{"groups": unique})
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError(common.LogText("failed to get token by key: %s", err.Error()))
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data": gin.H{
			"object":               "token_usage",
			"name":                 token.Name,
			"total_granted":        token.RemainQuota + token.UsedQuota,
			"total_used":           token.UsedQuota,
			"total_available":      token.RemainQuota,
			"unlimited_quota":      token.UnlimitedQuota,
			"model_limits":         token.GetModelLimitsMap(),
			"model_limits_enabled": token.ModelLimitsEnabled,
			"expires_at":           expiredAt,
		},
	})
}

func AddToken(c *gin.Context) {
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	params := tokenAuditParams(c)
	params["name"] = token.Name
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		common.ApiErrorT(c, "Maximum number of tokens reached ({{max}})", map[string]any{"max": maxTokens})
		return
	}
	if token.Group == "auto" {
		if !setTokenAutoGroups(c, &token, request.AutoGroups.Groups) {
			return
		}
	} else {
		token.CrossGroupRetry = false
		_ = token.SetAutoGroups(nil)
	}
	if !normalizeTokenRouteScope(c, &token) {
		return
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorT(c, "Failed to generate token")
		common.SysLog(common.LogText("failed to generate token key: %s", err.Error()))
		return
	}
	cleanToken := model.Token{
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
		CrossGroupRetry:    token.CrossGroupRetry,
		AutoGroups:         token.AutoGroups,
		RouteScope:         token.RouteScope,
		OwnedGroup:         token.OwnedGroup,
		OwnedChannelId:     token.OwnedChannelId,
	}
	err = cleanToken.Insert()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["id"] = cleanToken.Id
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// 市场 Token 由系统创建，随订单结束由系统处理，买家不能删除（D4）。
	if token.MarketplaceOrderId != 0 {
		common.ApiErrorMsg(c, "市场令牌不能删除，请等待订单结束")
		return
	}
	params := tokenAuditParams(c)
	params["id"], params["name"] = token.Id, token.Name
	err = token.Delete()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	params := tokenAuditParams(c)
	if token.Id > 0 {
		params["id"] = token.Id
	}
	if len(token.Name) > 50 {
		common.ApiErrorT(c, "Token name is too long")
		return
	}
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorT(c, "Quota value cannot be negative")
			return
		}
		maxQuotaValue := maxTokenQuota()
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorT(c, "Quota value exceeds valid range, maximum is {{max}}", map[string]any{"max": logger.FormatQuota(maxQuotaValue)})
			return
		}
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// 市场 Token 由系统创建并绑定订单，买家只能改名与启停（D4）。
	if cleanToken.MarketplaceOrderId != 0 && statusOnly == "" {
		cleanToken.Name = token.Name
		// 0 不是合法的 Token 状态（合法值为 1..4），因此视为「本次请求未提供」：
		// 保留原状态。否则一个只改名字的局部更新会把 Token 置为 0 并让买家
		// 立刻失去自己的市场令牌。
		if token.Status != 0 {
			cleanToken.Status = token.Status
		}
		if err := cleanToken.Update(); err != nil {
			common.ApiError(c, err)
			return
		}
		params["name"] = cleanToken.Name
		common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"message": "",
			"data":    buildMaskedTokenResponse(cleanToken),
		})
		return
	}
	params["name"] = cleanToken.Name
	previous := *cleanToken
	if token.Status == common.TokenStatusEnabled {
		if cleanToken.Status == common.TokenStatusExpired && cleanToken.ExpiredTime <= common.GetTimestamp() && cleanToken.ExpiredTime != -1 {
			common.ApiErrorT(c, "Token has expired and cannot be enabled. Please modify the expiration time or set it to never expire")
			return
		}
		if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !cleanToken.UnlimitedQuota {
			common.ApiErrorT(c, "Token quota is exhausted and cannot be enabled. Please modify the remaining quota or set it to unlimited")
			return
		}
	}
	if statusOnly != "" {
		cleanToken.Status = token.Status
	} else {
		// If you add more fields, please also update token.Update()
		cleanToken.Name = token.Name
		cleanToken.ExpiredTime = token.ExpiredTime
		cleanToken.RemainQuota = token.RemainQuota
		cleanToken.UnlimitedQuota = token.UnlimitedQuota
		cleanToken.ModelLimitsEnabled = token.ModelLimitsEnabled
		cleanToken.ModelLimits = token.ModelLimits
		cleanToken.AllowIps = token.AllowIps
		cleanToken.Group = token.Group
		cleanToken.CrossGroupRetry = token.CrossGroupRetry
		cleanToken.RouteScope = token.RouteScope
		cleanToken.OwnedGroup = token.OwnedGroup
		cleanToken.OwnedChannelId = token.OwnedChannelId
		if token.Group != "auto" {
			cleanToken.CrossGroupRetry = false
			_ = cleanToken.SetAutoGroups(nil)
		} else if request.AutoGroups.Set {
			if !setTokenAutoGroups(c, cleanToken, request.AutoGroups.Groups) {
				return
			}
		}
		if !normalizeTokenRouteScope(c, cleanToken) {
			return
		}
	}
	err = cleanToken.Update()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["name"] = cleanToken.Name
	if statusOnly != "" {
		params["from"], params["to"] = previous.Status, cleanToken.Status
	} else {
		changedFields := []string{}
		for _, field := range []struct {
			name    string
			changed bool
		}{
			{"name", previous.Name != cleanToken.Name},
			{"expired_time", previous.ExpiredTime != cleanToken.ExpiredTime},
			{"remain_quota", previous.RemainQuota != cleanToken.RemainQuota},
			{"unlimited_quota", previous.UnlimitedQuota != cleanToken.UnlimitedQuota},
			{"model_limits_enabled", previous.ModelLimitsEnabled != cleanToken.ModelLimitsEnabled},
			{"model_limits", previous.ModelLimits != cleanToken.ModelLimits},
			{"allow_ips", (previous.AllowIps == nil) != (cleanToken.AllowIps == nil) ||
				(previous.AllowIps != nil && cleanToken.AllowIps != nil && *previous.AllowIps != *cleanToken.AllowIps)},
			{"group", previous.Group != cleanToken.Group},
			{"cross_group_retry", previous.CrossGroupRetry != cleanToken.CrossGroupRetry},
			{"auto_groups", previous.AutoGroups != cleanToken.AutoGroups},
			{"route_scope", previous.RouteScope != cleanToken.RouteScope},
			{"owned_group", previous.OwnedGroup != cleanToken.OwnedGroup},
			{"owned_channel_id", previous.OwnedChannelId != cleanToken.OwnedChannelId},
		} {
			if field.changed {
				changedFields = append(changedFields, field.name)
			}
		}
		params["changed_fields"] = changedFields
	}
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	params["count"] = count
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	params := tokenBatchAuditParams(c, tokenBatch.Ids)
	if len(tokenBatch.Ids) == 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	returnedIDs := make([]int, 0, len(tokens))
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
		returnedIDs = append(returnedIDs, t.Id)
	}
	params["count"] = len(tokens)
	params["returned_ids"] = returnedIDs
	common.SetContextKey(c, constant.ContextKeyTokenAuditSucceeded, true)
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}
