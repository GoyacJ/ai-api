package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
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
		if !marketplace_setting.IsChannelTypeAllowed(input.Type) {
			return fmt.Errorf("渠道类型 %d 不在市场允许的范围内", input.Type)
		}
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
	// 空格占位，发布时会被覆盖为 mkt_<id>，且不会被解释为可路由分组。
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

// IsMarketplacePlaceholderGroup reports whether a channel group is the
// placeholder used before a listing is published.
func IsMarketplacePlaceholderGroup(group string) bool {
	return group == marketplacePlaceholderGroup
}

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
}

// NormalizeMarketplaceListingInput 校验并规范化挂单输入，返回可直接入库的 JSON。
func NormalizeMarketplaceListingInput(input MarketplaceListingInput) (modelsJSON string, packagesJSON string, err error) {
	settings := marketplace_setting.GetMarketplaceSetting()
	normalizedModels, err := model.NormalizeListingModels(input.Models)
	if err != nil {
		return "", "", err
	}
	normalizedPackages, err := model.NormalizeListingPackages(input.Packages, model.ListingPackageLimits{
		MaxQuota:           settings.MaxPackageQuota,
		MaxDurationSeconds: settings.MaxPackageDurationSeconds,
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

// MarketplaceListingModelSet 返回挂单的模型名集合，用于 Token 的 ModelLimits。
func MarketplaceListingModelSet(models []model.MarketplaceModelPrice) []string {
	names := make([]string, 0, len(models))
	for _, item := range models {
		names = append(names, item.Model)
	}
	return names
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
	if channel.OwnerUserId != sellerId {
		return nil, gorm.ErrRecordNotFound
	}
	return channel, nil
}

// ActivateMarketplaceListing 让挂单上线：把渠道切到 mkt_<id> 分组并重建 abilities。
// 调用方负责先完成渠道测试。
//
// 可从 draft（首次发布）、paused / disputed（重新上线）迁移；active 与 banned 不在
// 允许集合内，因此并发封禁不会被发布覆盖。
func ActivateMarketplaceListing(listing *model.MarketplaceListing, channel *model.Channel) error {
	group := constant.MarketplaceGroup(listing.Id)
	activatable := []string{
		constant.MarketplaceListingStatusDraft,
		constant.MarketplaceListingStatusPaused,
		constant.MarketplaceListingStatusDisputed,
	}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		return activateMarketplaceListingInTx(tx, listing, channel, activatable)
	})
	if err != nil {
		return err
	}
	channel.Group = group
	channel.Status = common.ChannelStatusEnabled
	model.CacheUpdateChannel(channel)
	return nil
}

// activateMarketplaceListingInTx 在调用方事务内让挂单上线：把渠道切到
// mkt_<id> 分组、置挂单 active 并重建 abilities。调用方负责在提交后刷新渠道缓存。
//
// 状态更新带 `status IN fromStatuses` 谓词，保证并发封禁/裁定不会把一个已被别人
// 改成终态的挂单重新拉回 active：谓词不匹配时受影响行数为 0，返回
// errMarketplaceListingStateChanged 而不是静默成功。
func activateMarketplaceListingInTx(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel, fromStatuses []string) error {
	group := constant.MarketplaceGroup(listing.Id)
	result := tx.Model(&model.MarketplaceListing{}).
		Where("id = ? AND status IN ?", listing.Id, fromStatuses).
		Updates(map[string]any{
			"status":       constant.MarketplaceListingStatusActive,
			"updated_time": common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return errMarketplaceListingStateChanged
	}
	if err := tx.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Updates(map[string]any{
			"group":  group,
			"status": common.ChannelStatusEnabled,
		}).Error; err != nil {
		return err
	}
	updated := *channel
	updated.Group = group
	updated.Status = common.ChannelStatusEnabled
	return updated.UpdateAbilities(tx)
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
		if err := tx.Model(&model.Channel{}).Where("id = ?", channel.Id).
			Updates(map[string]any{"group": constant.MarketplaceGroup(locked.Id), "status": common.ChannelStatusEnabled}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.MarketplaceListing{}).Where("id = ? AND status = ?", locked.Id, constant.MarketplaceListingStatusPendingReview).
			Updates(map[string]any{"status": constant.MarketplaceListingStatusActive, "updated_time": common.GetTimestamp()}).Error; err != nil {
			return err
		}
		updated := channel
		updated.Group = constant.MarketplaceGroup(locked.Id)
		updated.Status = common.ChannelStatusEnabled
		if err := updated.UpdateAbilities(tx); err != nil {
			return err
		}
		listing = *locked
		listing.Status = constant.MarketplaceListingStatusActive
		listing.ChannelId = channel.Id
		return nil
	}); err != nil {
		return nil, err
	}
	channel.Group = constant.MarketplaceGroup(listing.Id)
	channel.Status = common.ChannelStatusEnabled
	model.CacheUpdateChannel(&channel)
	return model.GetMarketplaceListingById(listingId)
}

// DeactivateMarketplaceListing 让挂单下线：禁用渠道的 abilities，但不删除渠道。
func DeactivateMarketplaceListing(listing *model.MarketplaceListing, channel *model.Channel, status string) error {
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		return deactivateMarketplaceListingInTx(tx, listing, channel, status)
	})
	if err != nil {
		return err
	}
	channel.Group = constant.MarketplaceGroup(listing.Id)
	channel.Status = common.ChannelStatusManuallyDisabled
	model.CacheUpdateChannel(channel)
	if status == constant.MarketplaceListingStatusPaused ||
		status == constant.MarketplaceListingStatusDisputed {
		listing.Status = status
		listing.PausedTime = common.GetTimestamp()
	}
	return nil
}

// deactivateMarketplaceListingInTx 在调用方事务内把挂单下线：禁用渠道、置挂单
// 状态并重建（禁用）abilities。调用方负责在提交后刷新渠道缓存。
//
// 与 DeactivateMarketplaceListing 共用同一实现，是为了让「投诉受理」这类需要把
// 状态迁移和别的写入放进同一事务的调用方，拿到完全一致的停服语义（含 abilities），
// 而不是只改 listing.status 却把渠道留在可路由状态。
func deactivateMarketplaceListingInTx(tx *gorm.DB, listing *model.MarketplaceListing, channel *model.Channel, status string) error {
	if err := tx.Model(&model.Channel{}).Where("id = ?", channel.Id).
		Update("status", common.ChannelStatusManuallyDisabled).Error; err != nil {
		return err
	}
	updates := map[string]any{
		"status":       status,
		"updated_time": common.GetTimestamp(),
	}
	// disputed 与 paused 一样要让挂单停止服务并开始计时：投诉挂单同样受
	// pause_refund_after_seconds 的自动退款保护（C3）。
	if status == constant.MarketplaceListingStatusPaused ||
		status == constant.MarketplaceListingStatusDisputed {
		updates["paused_time"] = common.GetTimestamp()
	}
	if err := tx.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Updates(updates).Error; err != nil {
		return err
	}
	updated := *channel
	updated.Group = constant.MarketplaceGroup(listing.Id)
	updated.Status = common.ChannelStatusManuallyDisabled
	return updated.UpdateAbilities(tx)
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
