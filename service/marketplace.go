package service

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"gorm.io/gorm"
)

// MarketplaceChannelCreateFields 列出卖家渠道创建接口接受的字段。白名单之外的
// 字段出现在请求体中一律 400（D9 / 8.2）。base_url 只在 custom 上游模式下被接受，
// 由 ValidateMarketplaceChannelInput 按模式判定（一期 official 一律拒绝）。
var MarketplaceChannelCreateFields = map[string]struct{}{
	"type":          {},
	"key":           {},
	"models":        {},
	"name":          {},
	"base_url":      {},
	"upstream_mode": {},
}

// MarketplaceChannelUpdateFields 是允许在更新接口中修改的字段子集。
var MarketplaceChannelUpdateFields = map[string]struct{}{
	"key":    {},
	"models": {},
	"name":   {},
}

// MarketplaceChannelModelFetchFields lists the seller-supplied draft fields
// required to fetch upstream models before the channel has been saved.
var MarketplaceChannelModelFetchFields = map[string]struct{}{
	"type":          {},
	"key":           {},
	"base_url":      {},
	"upstream_mode": {},
}

// MarketplaceChannelInput 是卖家创建/更新渠道的白名单输入。
type MarketplaceChannelInput struct {
	Type         int
	Key          string
	Models       string
	Name         string
	BaseURL      string
	UpstreamMode string
}

// MarketplaceUpstreamMode 归一化上游模式：空值按官方模式处理。
func MarketplaceUpstreamMode(raw string) string {
	if strings.TrimSpace(raw) == constant.MarketplaceUpstreamModeCustom {
		return constant.MarketplaceUpstreamModeCustom
	}
	return constant.MarketplaceUpstreamModeOfficial
}

// ValidateMarketplaceChannelFields 拒绝白名单外的任何字段。allowed 决定是否
// 接受 base_url（一期不接受）。
func ValidateMarketplaceChannelFields(requestData map[string]any, allowed map[string]struct{}) error {
	for field := range requestData {
		if _, ok := allowed[field]; !ok {
			return fmt.Errorf("不支持的字段: %s", field)
		}
	}
	return nil
}

// ValidateMarketplaceChannelInput 校验卖家渠道字段取值是否符合当前模式规则。
//
// official（默认）：base_url 由渠道类型映射，请求体中出现即拒绝（D8）。
// custom：要求 custom_enabled 已开启、渠道类型在 custom 白名单内、base_url 通过
// ValidateMarketplaceCustomBaseURL（https/443、禁私网与保留地址）。
func ValidateMarketplaceChannelInput(input MarketplaceChannelInput, requestData map[string]any) error {
	mode := MarketplaceUpstreamMode(input.UpstreamMode)
	if mode == constant.MarketplaceUpstreamModeOfficial {
		if _, ok := requestData["base_url"]; ok {
			return errors.New("official 模式不允许自定义 base_url")
		}
	} else {
		if !marketplace_setting.GetMarketplaceSetting().CustomEnabled {
			return errors.New("自定义上游模式未开放")
		}
		if !constant.IsMarketplaceCustomChannelType(input.Type) {
			return fmt.Errorf("渠道类型 %d 不支持自定义上游", input.Type)
		}
		if strings.TrimSpace(input.BaseURL) == "" {
			return errors.New("自定义上游必须提供 base_url")
		}
		if err := ValidateMarketplaceCustomBaseURL(input.BaseURL); err != nil {
			return err
		}
	}
	if strings.TrimSpace(input.Key) == "" {
		return errors.New("渠道密钥不能为空")
	}
	models := strings.TrimSpace(input.Models)
	if models == "" {
		return errors.New("渠道模型列表不能为空")
	}
	return nil
}

// BuildMarketplaceChannel 由卖家输入构造渠道实体，强制 D8/D9 约束。
func BuildMarketplaceChannel(sellerId int, input MarketplaceChannelInput) *model.Channel {
	autoBan := 1
	// Group 的列默认值是 'default'，而市场渠道在上线前必须不属于任何路由分组：
	// 否则卖家渠道会在发布前就进入平台 default 分组的候选池。这里显式写成单个
	// 空格占位，它不会被解析为任何可路由分组；卖家之后在“我的渠道”里为自己
	// 选择一个真实分组，两种路由都从那次配置派生。
	channel := &model.Channel{
		Type:        input.Type,
		Key:         input.Key,
		Status:      common.ChannelStatusManuallyDisabled,
		Name:        input.Name,
		Models:      NormalizeModelList(input.Models),
		Group:       marketplacePlaceholderGroup,
		OwnerUserId: sellerId,
		TrustLevel:  constant.ChannelTrustLevelOfficial,
		AutoBan:     &autoBan,
		CreatedTime: common.GetTimestamp(),
	}
	if MarketplaceUpstreamMode(input.UpstreamMode) == constant.MarketplaceUpstreamModeCustom {
		baseURL := strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
		channel.BaseURL = &baseURL
		channel.TrustLevel = constant.ChannelTrustLevelCustom
	} else if baseURL := constant.GetChannelBaseURL(input.Type); baseURL != "" {
		channel.BaseURL = &baseURL
	}
	// D9：卖家渠道禁止这些字段。
	channel.ModelMapping = nil
	channel.ParamOverride = nil
	channel.HeaderOverride = nil
	channel.Setting = nil
	channel.StatusCodeMapping = nil
	return channel
}

// marketplacePlaceholderGroup 是市场渠道未上线时使用的分组名。取一个不可能成为
// 真实分组的值，避免落入平台的 default 分组。
const marketplacePlaceholderGroup = " " + constant.MarketplaceGroupPrefix + "pending"

// NormalizeModelList 去空白、去空项、去重后重新拼接为逗号分隔的模型列表。
func NormalizeModelList(models string) string {
	seen := make(map[string]struct{})
	names := make([]string, 0)
	for name := range strings.SplitSeq(models, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return strings.Join(names, ",")
}

// MarketplaceListingInput 是挂单创建/更新的输入。
type MarketplaceListingInput struct {
	Title       string
	Description string
	Models      []model.MarketplaceModelPrice
	Packages    []model.MarketplacePackage
	// Endpoints 是卖家声明要出售的端点键。留空表示按默认文本端点解释。
	Endpoints []string
}

// NormalizeMarketplaceListingInput 校验并规范化挂单输入，返回可直接入库的 JSON。
func NormalizeMarketplaceListingInput(input MarketplaceListingInput) (modelsJSON string, packagesJSON string, err error) {
	settings := marketplace_setting.GetMarketplaceSetting()
	normalizedModels, err := model.NormalizeListingModels(input.Models)
	if err != nil {
		return "", "", err
	}
	normalizedPackages, err := model.NormalizeListingPackages(input.Packages, model.ListingPackageLimits{
		MaxQuota:             settings.MaxPackageQuota,
		MaxDurationSeconds:   settings.MaxPackageDurationSeconds,
		MaxTokens:            settings.MaxPackageTokens,
		MaxRequestsPerMinute: settings.MaxPackageRequestsPerMinute,
		MaxConcurrency:       settings.MaxPackageMaxConcurrency,
	})
	if err != nil {
		return "", "", err
	}
	modelsBytes, err := common.Marshal(normalizedModels)
	if err != nil {
		return "", "", err
	}
	packagesBytes, err := common.Marshal(normalizedPackages)
	if err != nil {
		return "", "", err
	}
	return string(modelsBytes), string(packagesBytes), nil
}

// NormalizeMarketplaceListingEndpoints 校验并去重卖家声明的端点。
//
// 只接受已登记的稳定端点键：未登记的值无法映射到真实路径，也就无法在运行时校验，
// 写进挂单只会让买家买到无法验证的端点。空输入返回空串，表示按默认文本端点处理。
func NormalizeMarketplaceListingEndpoints(endpoints []string) (string, error) {
	if len(endpoints) == 0 {
		return "", nil
	}
	unique := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" {
			continue
		}
		if !IsMarketplaceKnownEndpoint(endpoint) {
			return "", fmt.Errorf("端点 %s 不是已登记的端点", endpoint)
		}
		if !slices.Contains(unique, endpoint) {
			unique = append(unique, endpoint)
		}
	}
	if len(unique) == 0 {
		return "", nil
	}
	encoded, err := common.Marshal(unique)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// IsMarketplaceKnownEndpoint reports whether the value is a registered endpoint key.
func IsMarketplaceKnownEndpoint(endpoint string) bool {
	return slices.Contains(marketplaceProbeableEndpoints, endpoint)
}

// GetMarketplaceListingForSeller 读取属于该卖家的挂单，不存在或不属于该卖家
// 时统一返回 gorm.ErrRecordNotFound，避免泄露存在性（8.1）。
func GetMarketplaceListingForSeller(listingId int, sellerId int) (*model.MarketplaceListing, error) {
	listing, err := model.GetMarketplaceListingById(listingId)
	if err != nil {
		return nil, err
	}
	if listing.SellerId != sellerId {
		return nil, gorm.ErrRecordNotFound
	}
	return listing, nil
}

// GetMarketplaceChannelForSeller 读取属于该卖家的渠道，语义同上。
func GetMarketplaceChannelForSeller(channelId int, sellerId int) (*model.Channel, error) {
	channel, err := model.GetChannelById(channelId, true)
	if err != nil {
		return nil, err
	}
	if channel.OwnerUserId != sellerId || !channel.IsPersonal() {
		return nil, gorm.ErrRecordNotFound
	}
	return channel, nil
}

// ActivateMarketplaceListing 让挂单上线：重建该渠道的 abilities，使它在原有
// 私人路由组之外再增加 mkt_<id> 市场路由组。调用方负责先完成渠道测试。
//
// 渠道配置里的 Group 保持卖家原值。市场能力完全由挂单关系派生（见
// model.ActiveMarketplaceListingByChannel 与 Channel.GetRoutingGroups），
// 因此发布不会覆盖卖家的私人分组，也不会剥夺其自用能力。
//
// 可从 draft（首次发布）、paused / disputed（重新上线）迁移；active 与 banned 不在
// 允许集合内，因此并发封禁不会被发布覆盖。
func ActivateMarketplaceListing(listing *model.MarketplaceListing, channel *model.Channel) error {
	activatable := []string{
		constant.MarketplaceListingStatusDraft,
		constant.MarketplaceListingStatusPaused,
		constant.MarketplaceListingStatusDisputed,
	}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockMarketplaceListing(tx, listing.Id)
		if err != nil {
			return err
		}
		*listing = *locked
		return activateMarketplaceListingInTx(tx, listing, channel, activatable)
	})
	if err != nil {
		return err
	}
	RefreshChannelRouting(channel.Id, true)
	InvalidateMarketplaceListingFulfillmentCaches(listing.Id)
	return nil
}

// activateMarketplaceListingInTx 在调用方事务内让挂单上线：置挂单 active 并重建
// 该渠道的 abilities，使 mkt_<id> 与卖家的私人路由组同时存在。调用方负责在提交后
// 刷新渠道缓存。
//
// 状态更新带 `status IN fromStatuses` 谓词，保证并发封禁/裁定不会把一个已被别人
// 改成终态的挂单重新拉回 active：谓词不匹配时受影响行数为 0，返回
// errMarketplaceListingStateChanged 而不是静默成功。
func activateMarketplaceListingInTx(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel, fromStatuses []string) error {
	return activateMarketplaceListingAtInTx(tx, listing, channel, fromStatuses, common.GetTimestamp())
}

func activateMarketplaceListingAtInTx(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel, fromStatuses []string, at int64) error {
	if at <= 0 {
		return errors.New("invalid marketplace listing activation time")
	}
	plans, err := LockMarketplaceListingFulfillmentState(tx, listing.Id)
	if err != nil {
		return err
	}
	if err := transitionLegacyListingPackagePlansInTx(tx, plans, listing.Id, model.PlanFulfillmentActive, at); err != nil {
		return err
	}
	// Unmapped legacy orders remain governed by the listing. Mapped orders were
	// already advanced from their plan state above.
	if err := advanceMarketplaceListingTimeOrdersInTx(tx, listing.Id, at,
		listing.Status == constant.MarketplaceListingStatusActive); err != nil {
		return err
	}
	result := tx.Model(&model.MarketplaceListing{}).
		Where("id = ? AND status IN ?", listing.Id, fromStatuses).
		Updates(map[string]any{
			"status":       constant.MarketplaceListingStatusActive,
			"updated_time": at,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errMarketplaceListingStateChanged
	}
	// 发布是卖家的显式服务意图，因此让渠道进入可服务状态：市场渠道创建时是
	// 手动禁用，没有这一步就永远不会被选中。两种路由（私人 / 市场）都以渠道
	// Status 为前提，所以这里只做「启用」，不涉及分组改写。
	if err := tx.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Update("status", common.ChannelStatusEnabled).Error; err != nil {
		return err
	}
	updated := *channel
	updated.Status = common.ChannelStatusEnabled
	updated.MarketplaceListingId = listing.Id
	if err := updated.UpdateAbilities(tx); err != nil {
		return err
	}
	return nil
}

// errMarketplaceListingStateChanged 表示挂单在读取与写入之间被其他路径改变了状态
// （例如并发裁定、封禁或探针下架）。调用方应放弃本次迁移而不是覆盖新状态。
var errMarketplaceListingStateChanged = errors.New("挂单状态已变化，请重试")

// SubmitMarketplaceListingForReview 把 custom 挂单送进待审核队列（custom_require_review）。
//
// 送审只改状态：渠道继续处于禁用，不产生任何 abilities，因此审核期间挂单不会
// 对外服务；管理员 approve 后才由 ActivateMarketplaceListing 上线。
func SubmitMarketplaceListingForReview(listing *model.MarketplaceListing) error {
	if err := model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Updates(map[string]any{
			"status":       constant.MarketplaceListingStatusPendingReview,
			"updated_time": common.GetTimestamp(),
		}).Error; err != nil {
		return err
	}
	listing.Status = constant.MarketplaceListingStatusPendingReview
	return nil
}

// ApproveMarketplaceListing 让待审核的 custom 挂单上线。
//
// 审核通过不再重跑渠道测试：custom 上游是否可用由运行期探针持续判定（C3），
// 审核只负责确认卖家身份门槛与地址合法性。
func ApproveMarketplaceListing(listingId int) (*model.MarketplaceListing, error) {
	settings := marketplace_setting.GetMarketplaceSetting()
	var listing model.MarketplaceListing
	var channel model.Channel
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockMarketplaceListing(tx, listingId)
		if err != nil {
			return err
		}
		if locked.Status != constant.MarketplaceListingStatusPendingReview {
			return errors.New("挂单不在待审核状态")
		}
		if locked.UpstreamMode == constant.MarketplaceUpstreamModeCustom {
			if !settings.CustomEnabled {
				return errors.New("自定义上游模式未开放")
			}
			var customChannel model.Channel
			if err := tx.Where("id = ?", locked.ChannelId).First(&customChannel).Error; err != nil {
				return err
			}
			if err := ValidateMarketplaceCustomBaseURL(customChannel.GetBaseURL()); err != nil {
				return fmt.Errorf("自定义上游地址校验失败: %w", err)
			}
		}
		if err := tx.Where("id = ?", locked.ChannelId).First(&channel).Error; err != nil {
			return err
		}
		if err := activateMarketplaceListingInTx(tx, locked, &channel,
			[]string{constant.MarketplaceListingStatusPendingReview}); err != nil {
			return err
		}
		listing = *locked
		listing.Status = constant.MarketplaceListingStatusActive
		listing.ChannelId = channel.Id
		return nil
	}); err != nil {
		return nil, err
	}
	// 提交后重建该渠道的两类路由能力。
	//
	// 这里绝不能再改写渠道的 Group：渠道配置组是卖家自己的值，市场能力由挂单
	// 关系派生（见 Channel.GetRoutingGroups）。旧实现把内存里的 Group 覆盖成
	// mkt_<id> 并只调 CacheUpdateChannel，结果是分组索引停留在审核前的状态——
	// 刚通过的挂单在 mkt_ 组下选不到渠道，而卖家的私人组又因为被覆盖而从缓存
	// 里消失。RefreshChannelRouting 同时重建缓存快照与分组索引，与普通发布路径
	// 保持一致。
	RefreshChannelRouting(channel.Id, true)
	InvalidateMarketplaceListingFulfillmentCaches(listingId)
	return model.GetMarketplaceListingById(listingId)
}

// DeactivateMarketplaceListing 让挂单下线：只撤销市场路由能力，渠道与其私人路由
// 分组保持原样，卖家的自用令牌继续可用。
//
// 这与「渠道本身被手动禁用」是两件事：暂停/封禁/投诉只影响市场路由，因此这里
// 不写渠道 Status，也不改写渠道 Group。
func DeactivateMarketplaceListing(listing *model.MarketplaceListing, channel *model.Channel, status string) error {
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		locked, err := model.LockMarketplaceListing(tx, listing.Id)
		if err != nil {
			return err
		}
		*listing = *locked
		return DeactivateMarketplaceListingInTx(tx, listing, channel, status)
	})
	if err != nil {
		return err
	}
	RefreshChannelRouting(channel.Id, false)
	InvalidateMarketplaceListingFulfillmentCaches(listing.Id)
	if status == constant.MarketplaceListingStatusPaused ||
		status == constant.MarketplaceListingStatusDisputed {
		listing.Status = status
		listing.PausedTime = common.GetTimestamp()
	}
	return nil
}

// DeactivateMarketplaceListingInTx updates listing and abilities in the caller's
// transaction, leaving the channel row (status and configured groups) untouched.
func DeactivateMarketplaceListingInTx(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel, status string) error {
	return DeactivateMarketplaceListingAtInTx(tx, listing, channel, status, common.GetTimestamp())
}

func DeactivateMarketplaceListingAtInTx(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel, status string, at int64) error {
	if at <= 0 {
		return errors.New("invalid marketplace listing deactivation time")
	}
	plans, err := LockMarketplaceListingFulfillmentState(tx, listing.Id)
	if err != nil {
		return err
	}
	fulfillmentStatus := model.PlanFulfillmentSuspended
	if status == constant.MarketplaceListingStatusBanned {
		fulfillmentStatus = model.PlanFulfillmentBanned
	}
	if err := transitionLegacyListingPackagePlansInTx(tx, plans, listing.Id, fulfillmentStatus, at); err != nil {
		return err
	}
	// Unmapped legacy orders remain governed by the listing. Mapped orders were
	// already advanced from their plan state above.
	if err := advanceMarketplaceListingTimeOrdersInTx(tx, listing.Id, at,
		listing.Status == constant.MarketplaceListingStatusActive); err != nil {
		return err
	}
	updates := map[string]any{
		"status":       status,
		"updated_time": at,
	}
	// disputed 与 paused 一样要让挂单停止服务并开始计时：投诉挂单同样受
	// pause_refund_after_seconds 的自动退款保护（C3）。
	if status == constant.MarketplaceListingStatusPaused ||
		status == constant.MarketplaceListingStatusDisputed {
		updates["paused_time"] = at
	}
	result := tx.Model(&model.MarketplaceListing{}).
		Where("id = ? AND status = ?", listing.Id, listing.Status).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errMarketplaceListingStateChanged
	}
	// 市场能力随挂单状态消失，重建 abilities 时不再包含 mkt_<id>；
	// 卖家配置的私人路由组不受影响。
	updated := *channel
	updated.MarketplaceListingId = 0
	return updated.UpdateAbilities(tx)
}

// RefreshChannelRouting 在挂单状态提交后刷新该渠道的能力与缓存。
//
// 发布与下架都会改变渠道的路由组集合，因此必须重建 group2model2channels：
// CacheUpdateChannel 只更新单渠道快照，不重建分组索引，单靠它会让路由池停留在
// 旧状态（新发布的市场组选不到，已下架的市场组仍可选）。
func RefreshChannelRouting(channelId int, _ bool) {
	channel, err := model.GetChannelById(channelId, true)
	if err != nil {
		common.SysError(common.LogText("failed to reload channel %d after listing state change: %v", channelId, err))
		model.InitChannelCache()
		return
	}
	if listingByChannel, err := model.ActiveMarketplaceListingByChannel(); err == nil {
		channel.MarketplaceListingId = listingByChannel[channel.Id]
	} else {
		common.SysError(common.LogText("failed to resolve active listing for channel %d: %v", channelId, err))
	}
	model.CacheUpdateChannel(channel)
	model.InitChannelCache()
}

// MarketplaceEndpointEligibility 描述一个可售端点在某套餐模式下的资格。
type MarketplaceEndpointEligibility struct {
	// Endpoint is the canonical protocol key (for example "chat_completions").
	Endpoint string `json:"endpoint"`
	// Modes 列出该端点可以放进哪些套餐模式。
	Modes []string `json:"modes"`
	// Reason 说明为什么某个模式不能售卖这个端点；全部模式都可售时为空。
	Reason string `json:"reason,omitempty"`
}

// MarketplaceEndpointEligibilityForListing 返回某个挂单按套餐模式可售的端点清单。
//
// 与全局清单的区别在于它读该挂单的真实渠道：同一张挂单在 Anthropic 渠道上能卖
// messages，在 OpenAI 兼容渠道上不能；tokens 模式又只接受可计量的文本端点。页面
// 展示、购买时冻结与 relay 校验都使用这一份结果，因此三者不会分叉。
func MarketplaceEndpointEligibilityForListing(listing *model.MarketplaceListing) []MarketplaceEndpointEligibility {
	if listing == nil {
		return nil
	}
	channel, err := model.GetChannelById(listing.ChannelId, false)
	if err != nil || channel == nil {
		// 渠道读不到时不给任何承诺：宁可不展示可售端点，也不要让买家按一份
		// 无法验证的清单下单。
		return nil
	}
	result := make([]MarketplaceEndpointEligibility, 0, 4)
	for _, endpoint := range marketplaceChannelEndpointCandidates(channel) {
		if !IsMarketplaceEndpointProbeable(endpoint) {
			continue
		}
		modes := []string{constant.MarketplacePackageModeQuota, constant.MarketplacePackageModeTime}
		reason := "token packages only sell token-metered text endpoints"
		if slices.Contains(marketplaceTokenMeteredEndpoints, endpoint) {
			modes = append([]string{constant.MarketplacePackageModeTokens}, modes...)
			reason = ""
		}
		result = append(result, MarketplaceEndpointEligibility{
			Endpoint: endpoint,
			Modes:    modes,
			Reason:   reason,
		})
	}
	return result
}

// MarketplaceEndpointEligibilityFor 返回各套餐模式可售端点的全局清单与不可售原因。
//
// 它是发布/购买页面与服务端校验的同一份契约：token 套餐只卖有可靠归一化 token
// 口径的文本端点，时间套餐按有效期售卖因此可以覆盖全部已支持端点，legacy 额度
// 套餐沿用原有行为。让页面直接展示这份清单，可以避免出现「能买但调用才发现不支持」
// （见计划 §2 与 P4）。
func MarketplaceEndpointEligibilityFor() []MarketplaceEndpointEligibility {
	tokenEndpoints := []string{
		MarketplaceEndpointChatCompletions,
		MarketplaceEndpointResponses,
		MarketplaceEndpointMessages,
		MarketplaceEndpointGeminiGenerate,
	}
	timeOnlyEndpoints := []string{
		"images",
		"embeddings",
		"rerank",
	}
	result := make([]MarketplaceEndpointEligibility, 0, len(tokenEndpoints)+len(timeOnlyEndpoints))
	for _, endpoint := range tokenEndpoints {
		result = append(result, MarketplaceEndpointEligibility{
			Endpoint: endpoint,
			Modes: []string{
				constant.MarketplacePackageModeQuota,
				constant.MarketplacePackageModeTokens,
				constant.MarketplacePackageModeTime,
			},
		})
	}
	for _, endpoint := range timeOnlyEndpoints {
		result = append(result, MarketplaceEndpointEligibility{
			Endpoint: endpoint,
			Modes: []string{
				constant.MarketplacePackageModeQuota,
				constant.MarketplacePackageModeTime,
			},
			// token 套餐按归一化 token 计量，这些端点没有可用的 token 口径。
			Reason: "token packages only sell token-metered text endpoints",
		})
	}
	return result
}

// CountSellerListings 统计卖家的挂单数量，用于 max_listings_per_seller。
func CountSellerListings(sellerId int) (int64, error) {
	var count int64
	err := model.DB.Model(&model.MarketplaceListing{}).Where("seller_id = ?", sellerId).Count(&count).Error
	return count, err
}

// CountListingActiveOrders 统计挂单下仍未结束的订单数量。
func CountListingActiveOrders(listingId int) (int64, error) {
	var count int64
	err := model.DB.Model(&model.MarketplaceOrder{}).
		Where("listing_id = ? AND status = ?", listingId, constant.MarketplaceOrderStatusActive).
		Count(&count).Error
	return count, err
}

// GetMarketplaceOrderForBuyer 读取属于该买家的订单，语义同 GetMarketplaceListingForSeller。
func GetMarketplaceOrderForBuyer(orderId int, buyerId int) (*model.MarketplaceOrder, error) {
	order, err := model.GetMarketplaceOrderById(orderId)
	if err != nil {
		return nil, err
	}
	if order.BuyerId != buyerId {
		return nil, gorm.ErrRecordNotFound
	}
	return order, nil
}

// ---------------------------------------------------------------------------
// 端点资格与订单端点快照（P7）
// ---------------------------------------------------------------------------

// 端点键是稳定、与语言无关的标识，同时用于：发布时声明可售端点、订单快照、
// 购买校验与每次 relay 前的校验。用同一组常量而不是路径片段，是为了让页面展示的
// 清单与运行时的判断不会分叉。
const (
	MarketplaceEndpointChatCompletions = "chat_completions"
	MarketplaceEndpointCompletions     = "completions"
	MarketplaceEndpointResponses       = "responses"
	MarketplaceEndpointMessages        = "messages"
	MarketplaceEndpointGeminiGenerate  = "gemini_generate_content"
	MarketplaceEndpointEmbeddings      = "embeddings"
	MarketplaceEndpointImages          = "images"
	MarketplaceEndpointAudio           = "audio"
	MarketplaceEndpointRerank          = "rerank"
	MarketplaceEndpointModerations     = "moderations"
	MarketplaceEndpointTasks           = "tasks"
	MarketplaceEndpointRealtime        = "realtime"
)

// MarketplaceTokenMeteredEndpoints 返回能给出可靠归一化 token 用量的端点清单。
//
// 它是 tokens 套餐发布资格与运行时校验共用的唯一来源。
func MarketplaceTokenMeteredEndpoints() []string {
	return marketplaceTokenMeteredEndpoints
}

// marketplaceTokenMeteredEndpoints 是能给出可靠归一化 token 用量的端点。
//
// tokens 套餐按 token 数量出货，因此只有这些端点可以进入该模式；其余端点即使
// 能路由也无法计量，卖它们等于「能买但调用才发现不支持」。
var marketplaceTokenMeteredEndpoints = []string{
	MarketplaceEndpointChatCompletions,
	MarketplaceEndpointCompletions,
	MarketplaceEndpointResponses,
	MarketplaceEndpointMessages,
	MarketplaceEndpointGeminiGenerate,
	// Realtime is deliberately absent: it reports token usage on completion events,
	// but there is no way to probe-verify the endpoint before selling it, and the
	// plan requires real relay plus ledger coverage before an endpoint is offered.
	// It therefore stays out of the sellable range (see marketplaceProbeableEndpoints).
}

// marketplaceProbeableEndpoints 是发布前能够被逐端点探测验证的端点。
//
// 可售清单只包含两者交集：一个无法验证的端点不允许出售，否则「已验证」就变成了
// 一句空话。Realtime 目前没有对应的探测方式，因此它虽然是可计量的，也不进入
// 发布资格；等该端点具备真实探测与账本测试后再纳入。
var marketplaceProbeableEndpoints = []string{
	MarketplaceEndpointChatCompletions,
	MarketplaceEndpointResponses,
	MarketplaceEndpointMessages,
	MarketplaceEndpointGeminiGenerate,
	MarketplaceEndpointEmbeddings,
	MarketplaceEndpointImages,
	MarketplaceEndpointRerank,
	// Completions/audio/moderations/tasks/realtime have no matching real probe.
	// A chat or responses success is not evidence that those endpoints work.

}

// IsMarketplaceEndpointProbeable reports whether an endpoint can be verified before
// it is offered for sale.
func IsMarketplaceEndpointProbeable(endpoint string) bool {
	return slices.Contains(marketplaceProbeableEndpoints, endpoint)
}

// MarketplaceEndpointEligibilityForChannel 返回某个渠道在指定套餐模式下可售的端点。
//
// 与只返回全局清单的版本相比，这里按渠道类型与信任级别收敛：例如 messages 端点
// 只有 Anthropic 协议族能服务，gemini 端点只有 Gemini 渠道能服务。发布资格因此是
// 「这个渠道能做什么」而不是「平台理论上支持什么」。
func MarketplaceEndpointEligibilityForChannel(channel *model.Channel, mode string) []string {
	if channel == nil {
		return nil
	}
	candidates := marketplaceChannelEndpointCandidates(channel)
	result := make([]string, 0, len(candidates))
	for _, endpoint := range candidates {
		// 无法探测验证的端点不进入可售清单：发布资格必须是「验证过的」。
		if !IsMarketplaceEndpointProbeable(endpoint) {
			continue
		}
		if mode == constant.MarketplacePackageModeTokens &&
			!slices.Contains(marketplaceTokenMeteredEndpoints, endpoint) {
			continue
		}
		result = append(result, endpoint)
	}
	return result
}

// MarketplaceTextEndpointCandidates 返回该渠道实际支持的文本端点候选。
//
// 历史挂单（未声明端点）用它推导可售范围：只取能给出可靠 token 口径的文本端点，
// 与旧实现「文本对话类端点可用」的语义一致，不会把图片/音频等未计量端点带进来。
func MarketplaceTextEndpointCandidates(channel *model.Channel) []string {
	if channel == nil {
		return nil
	}
	candidates := marketplaceChannelEndpointCandidates(channel)
	result := make([]string, 0, len(candidates))
	for _, endpoint := range candidates {
		if !slices.Contains(marketplaceTokenMeteredEndpoints, endpoint) {
			continue
		}
		if !IsMarketplaceEndpointProbeable(endpoint) {
			continue
		}
		result = append(result, endpoint)
	}
	return result
}

// MarketplaceCustomTextEndpoints 是自定义上游允许服务的文本端点。
//
// custom 上游由卖家提供地址，属于较低的信任级别，因此只开放能给出可核对 token
// 用量的文本端点；图片、音频、embedding、rerank、任务等一律不开放。这既是计量
// 边界，也是 SSRF 暴露面的边界。官方挂单不受此限制。
func MarketplaceCustomTextEndpoints() []string {
	return []string{
		MarketplaceEndpointChatCompletions,
		MarketplaceEndpointCompletions,
		MarketplaceEndpointResponses,
		MarketplaceEndpointMessages,
		MarketplaceEndpointGeminiGenerate,
	}
}

// MarketplaceCustomChannelSupportsEndpoint 判断该渠道类型在自定义上游模式下是否
// 可以服务这个端点。
//
// 两个条件同时满足才算支持：端点属于自定义上游的文本白名单，且该渠道类型确实能
// 构造这个端点的请求（例如 messages 只有 Anthropic 协议族能服务）。
func MarketplaceCustomChannelSupportsEndpoint(channel *model.Channel, endpoint string) bool {
	if channel == nil || endpoint == "" {
		return false
	}
	if !slices.Contains(MarketplaceCustomTextEndpoints(), endpoint) {
		return false
	}
	return slices.Contains(marketplaceChannelEndpointCandidates(channel), endpoint)
}

// marketplaceChannelEndpointCandidates 列出某个渠道类型理论上可服务的端点。
//
// 只按协议族判断「能不能构造出这个端点的请求」；计量能力由调用方按套餐模式过滤。
func marketplaceChannelEndpointCandidates(channel *model.Channel) []string {
	switch channel.Type {
	case constant.ChannelTypeAnthropic:
		return []string{
			MarketplaceEndpointMessages, MarketplaceEndpointChatCompletions,
			MarketplaceEndpointCompletions, MarketplaceEndpointResponses,
		}
	case constant.ChannelTypeGemini:
		return []string{
			MarketplaceEndpointGeminiGenerate, MarketplaceEndpointChatCompletions,
			MarketplaceEndpointEmbeddings,
		}
	default:
		// OpenAI 兼容族覆盖绝大多数渠道类型：文本、embedding、图片、音频、
		// 审核与 rerank 都能构造，但只有文本端点可计量。
		return []string{
			MarketplaceEndpointChatCompletions, MarketplaceEndpointCompletions,
			MarketplaceEndpointResponses, MarketplaceEndpointEmbeddings,
			MarketplaceEndpointImages, MarketplaceEndpointAudio,
			MarketplaceEndpointRerank, MarketplaceEndpointModerations,
			MarketplaceEndpointTasks, MarketplaceEndpointRealtime,
		}
	}
}

// MarketplaceEndpointKeyForRequest 把一次 relay 请求映射为端点键。
//
// 判断依据是真实路径，而不是 RelayFormat 大类：RelayFormatOpenAI 同时覆盖 chat、
// completions、moderations、images、audio 等端点，只看大类会让不可计量的端点被
// 当成文本端点放行。无法从路径识别的请求返回空串，调用方按「不在快照内」拒绝，
// 因此新增路径在显式登记之前一律是关闭的（fail-closed）。
//
// relayFormat 只在路径本身不足以判定时参与：Gemini 的动作写在 URL 上，/v1/messages
// 属于 Claude 协议族的固定路径，两者都由路径直接决定。
func MarketplaceEndpointKeyForRequest(path string, relayFormat types.RelayFormat) string {
	// Gemini 的动作在 URL 里（:generateContent / :embedContent），因此先按路径判定。
	if strings.HasPrefix(path, "/v1beta/") || strings.HasPrefix(path, "/v1/models") {
		switch {
		case strings.Contains(path, ":embedContent"), strings.Contains(path, ":batchEmbedContents"),
			strings.HasSuffix(path, "/embeddings"):
			return MarketplaceEndpointEmbeddings
		case strings.Contains(path, "generateContent"):
			return MarketplaceEndpointGeminiGenerate
		}
		return ""
	}
	// Claude 协议族的 messages 端点有固定路径。
	if strings.Contains(path, "/v1/messages") {
		return MarketplaceEndpointMessages
	}
	switch relayconstant.Path2RelayMode(path) {
	case relayconstant.RelayModeChatCompletions:
		return MarketplaceEndpointChatCompletions
	case relayconstant.RelayModeCompletions:
		return MarketplaceEndpointCompletions
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		return MarketplaceEndpointResponses
	case relayconstant.RelayModeAlphaSearch:
		return MarketplaceEndpointResponses
	case relayconstant.RelayModeEmbeddings:
		return MarketplaceEndpointEmbeddings
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		return MarketplaceEndpointImages
	case relayconstant.RelayModeAudioSpeech, relayconstant.RelayModeAudioTranscription,
		relayconstant.RelayModeAudioTranslation:
		return MarketplaceEndpointAudio
	case relayconstant.RelayModeRerank:
		return MarketplaceEndpointRerank
	case relayconstant.RelayModeModerations:
		return MarketplaceEndpointModerations
	case relayconstant.RelayModeRealtime:
		return MarketplaceEndpointRealtime
	case relayconstant.RelayModeVideoSubmit, relayconstant.RelayModeVideoFetchByID:
		return MarketplaceEndpointTasks
	default:
		// 路径无法识别：一律视为不在任何快照内，调用方拒绝。
		return ""
	}
}

// ParseMarketplaceOrderEndpoints 读取订单的端点快照。空快照表示该订单来自本次改动
// 之前，调用方必须按「不限制端点」处理以保持历史订单可用（旧版没有这一约束）。
func ParseMarketplaceOrderEndpoints(order *model.MarketplaceOrder) ([]string, bool) {
	if order == nil || strings.TrimSpace(order.EndpointsSnapshot) == "" {
		return nil, false
	}
	var endpoints []string
	if err := common.UnmarshalJsonStr(order.EndpointsSnapshot, &endpoints); err != nil {
		return nil, false
	}
	return endpoints, true
}

// MarketplaceOrderAllowsEndpoint 判断订单快照是否允许该端点。
//
// 没有快照（历史订单）时放行，保持旧订单可用；有快照时端点必须在其中。空端点键
// （无法识别的路径）一律拒绝，避免绕过快照。
func MarketplaceOrderAllowsEndpoint(order *model.MarketplaceOrder, endpoint string) bool {
	endpoints, hasSnapshot := ParseMarketplaceOrderEndpoints(order)
	if !hasSnapshot {
		return order != nil && order.SnapshotVersion == 0
	}
	if endpoint == "" {
		return false
	}
	return slices.Contains(endpoints, endpoint)
}

// MarketplaceProbeEndpointType 把端点键映射为渠道测试使用的端点类型。
//
// 发布前必须逐端点探测，而渠道测试按 EndpointType 构造请求，因此两者之间需要一份
// 显式对应；没有对应的端点返回空串，调用方跳过探测（该端点也不会进入快照）。
func MarketplaceProbeEndpointType(endpoint string) string {
	switch endpoint {
	case MarketplaceEndpointChatCompletions:
		return string(constant.EndpointTypeOpenAI)
	case MarketplaceEndpointImages:
		return string(constant.EndpointTypeImageGeneration)
	case MarketplaceEndpointEmbeddings:
		return string(constant.EndpointTypeEmbeddings)
	case MarketplaceEndpointResponses:
		return string(constant.EndpointTypeOpenAIResponse)
	case MarketplaceEndpointMessages:
		return string(constant.EndpointTypeAnthropic)
	case MarketplaceEndpointGeminiGenerate:
		return string(constant.EndpointTypeGemini)
	case MarketplaceEndpointRerank:
		return string(constant.EndpointTypeJinaRerank)
	default:
		return ""
	}
}
