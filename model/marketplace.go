package model

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ---------------------------------------------------------------------------
// 表结构
// ---------------------------------------------------------------------------

// MarketplaceListing 是一个挂单：卖家渠道 + 模型价格表 + 套餐列表。
type MarketplaceListing struct {
	Id           int    `json:"id"`
	SellerId     int    `json:"seller_id" gorm:"index"`
	ChannelId    int    `json:"channel_id" gorm:"uniqueIndex"`
	Title        string `json:"title" gorm:"type:varchar(128)"`
	Description  string `json:"description" gorm:"type:text"`
	UpstreamMode string `json:"upstream_mode" gorm:"type:varchar(16);default:'official'"`
	Models       string `json:"models" gorm:"type:text"`
	Packages     string `json:"packages" gorm:"type:text"`
	// Endpoints 是卖家为本挂单声明的可售端点（JSON 数组，元素为稳定端点键）。
	//
	// 声明制而不是「渠道类型理论上支持的全部端点」：一个渠道通常只实现了少数
	// 端点，把候选全集当成可售范围会让发布时对未实现的端点探测失败，也会把
	// 卖家从未打算出售的端点卖给买家。空值表示历史挂单，按文本端点解释。
	Endpoints   string  `json:"endpoints" gorm:"type:text"`
	Status      string  `json:"status" gorm:"type:varchar(32);index;default:'draft'"`
	FeeRate     float64 `json:"fee_rate" gorm:"type:decimal(10,6);default:0"`
	PausedTime  int64   `json:"paused_time" gorm:"bigint;default:0"`
	Stats       string  `json:"stats" gorm:"type:text"`
	CreatedTime int64   `json:"created_time" gorm:"bigint"`
	UpdatedTime int64   `json:"updated_time" gorm:"bigint"`
}

func (MarketplaceListing) TableName() string {
	return "marketplace_listings"
}

// MarketplaceOrder 是买家购买一个套餐产生的订单。它持有余额、定价快照与卖家待释放收入。
//
// Mode 决定订单使用哪一组计量字段，三组互不混用：
//
//	quota  TotalQuota / RemainQuota / UsedQuota（金额额度，legacy）
//	tokens TotalTokens = RemainingTokens + ReservedTokens + UsedTokens
//	time   DurationSeconds 由 ExpiredTime 承载，用量记在 ServedSeconds
//
// 历史订单 Mode 为空，一律按 quota 解释。
type MarketplaceOrder struct {
	Id                   int     `json:"id"`
	ListingId            int     `json:"listing_id" gorm:"index"`
	SubscriptionPlanId   int     `json:"subscription_plan_id" gorm:"index;not null;default:0"`
	ChannelId            int     `json:"channel_id" gorm:"index;not null;default:0"`
	PricingSnapshot      string  `json:"-" gorm:"type:text"`
	SnapshotVersion      int     `json:"snapshot_version" gorm:"not null;default:0"`
	PriceRatioSnapshot   float64 `json:"price_ratio_snapshot" gorm:"not null;default:1"`
	UpstreamModeSnapshot string  `json:"upstream_mode_snapshot" gorm:"type:varchar(16);not null;default:''"`
	BuyerId              int     `json:"buyer_id" gorm:"index;uniqueIndex:idx_mkt_order_buyer_idem,priority:1"`
	SellerId             int     `json:"seller_id" gorm:"index"`
	TokenId              int     `json:"token_id" gorm:"uniqueIndex"`
	// IdempotencyKey 是客户端提供的购买幂等键，未提供时为 NULL。
	//
	// 它与 BuyerId 组成唯一索引，是「客户端重试不会重复扣款」的执行点：数据库的
	// 唯一约束而不是应用层的先查后写，保证并发重试也只会留下第一张订单。
	//
	// 指针类型是有意的：SQLite / MySQL / PostgreSQL 的唯一索引都允许多行 NULL，
	// 因此「买家连续购买多个不带幂等键的套餐」仍然合法；如果用空字符串，第二次
	// 购买就会被唯一约束拒绝。
	IdempotencyKey  *string `json:"idempotency_key,omitempty" gorm:"type:varchar(64);uniqueIndex:idx_mkt_order_buyer_idem,priority:2"`
	PackageSnapshot string  `json:"package_snapshot" gorm:"type:text"`
	ModelsSnapshot  string  `json:"models_snapshot" gorm:"type:text"`
	// EndpointsSnapshot 是购买时冻结的可售端点集合（JSON 数组）。
	//
	// 端点资格随渠道配置变化，而买家买的是「当时承诺能调用的东西」。把端点冻结在
	// 订单上，后续卖家或平台的编辑就不会追溯影响已售订单，也不是「能买但调用才
	// 发现不支持」。空值表示该订单来自本次改动之前：调用方按不限制端点处理，保持
	// 历史订单可用。
	EndpointsSnapshot string `json:"endpoints_snapshot" gorm:"type:text"`
	Mode              string `json:"mode" gorm:"type:varchar(16);default:''"`
	TotalQuota        int64  `json:"total_quota" gorm:"bigint"`
	RemainQuota       int64  `json:"remain_quota" gorm:"bigint"`
	UsedQuota         int64  `json:"used_quota" gorm:"bigint;default:0"`
	TotalTokens       int64  `json:"total_tokens" gorm:"bigint;default:0"`
	RemainingTokens   int64  `json:"remaining_tokens" gorm:"bigint;default:0"`
	UsedTokens        int64  `json:"used_tokens" gorm:"bigint;default:0"`
	ReservedTokens    int64  `json:"reserved_tokens" gorm:"bigint;default:0"`
	// ReservedAt 是当前预留的起始时间，0 表示没有未结算的预留。
	//
	// 它是「预留悬挂」可被观测与回收的唯一依据：预留发生在调用上游之前，正常
	// 路径由结算或退款归还，但进程在两者之间崩溃会把额度永久留在 reserved_tokens
	// 上——订单余额恒等式仍然成立，买家却再也用不到这部分额度。没有起始时间就
	// 无法区分「正在进行的请求」和「已经没人负责的预留」。
	ReservedAt    int64 `json:"reserved_at" gorm:"bigint;default:0"`
	ServedSeconds int64 `json:"served_seconds" gorm:"bigint;default:0"`
	LastAccrualAt int64 `json:"last_accrual_at" gorm:"bigint;default:0"`
	// AccrualStoppedAt 是「该订单最后一次停止计费的时刻」，0 表示从未停止。
	//
	// 时间套餐按实际可服务秒数确认收入，而挂单可能在两次维护任务之间被暂停再恢复。
	// 只按「当前是否 active」判断会让维护任务把整个区间都算成服务时间（若恢复后
	// 才轮到任务）或整个区间都不算（若任务正好在暂停期间运行）。记录停止时刻后，
	// 任务可以按 [上次观察点, 停止时刻] 与 [恢复时刻, 现在] 两段分别累计。
	AccrualStoppedAt int64 `json:"accrual_stopped_at" gorm:"bigint;default:0"`
	// AccrualResumedAt 是挂单恢复上线、订单重新开始计费的时刻，0 表示尚未恢复。
	//
	// 与 AccrualStoppedAt 配对使用：`[StoppedAt, ResumedAt]` 就是必须被排除的暂停
	// 区间。恢复时只清空停止标记是不够的——那样 [上次观察点, 恢复时刻] 这段已经
	// 发生的服务时长会因为失去起点而被一起丢掉。两个标记都在区间结算后一起清零。
	AccrualResumedAt int64   `json:"accrual_resumed_at" gorm:"bigint;default:0"`
	RealizedGross    int64   `json:"realized_gross" gorm:"bigint;default:0"`
	PaidQuota        int64   `json:"paid_quota" gorm:"bigint;default:0"`
	FeeRate          float64 `json:"fee_rate" gorm:"type:decimal(10,6);default:0"`
	SellerPending    int64   `json:"seller_pending" gorm:"bigint;default:0"`
	SellerReleased   int64   `json:"seller_released" gorm:"bigint;default:0"`
	Status           string  `json:"status" gorm:"type:varchar(32);index;default:'active'"`
	// MaxRequestsPerMinute / MaxConcurrency 只服务 time 模式：它们是购买时从套餐
	// 快照下来的每订单限速与并发上限，0 表示不限制。卖家之后修改挂单不会追溯
	// 已有订单（P3 的准入控制直接读这两个字段）。
	MaxRequestsPerMinute int   `json:"max_requests_per_minute" gorm:"default:0"`
	MaxConcurrency       int   `json:"max_concurrency" gorm:"default:0"`
	ConsentTime          int64 `json:"consent_time" gorm:"bigint;default:0"`
	CreatedTime          int64 `json:"created_time" gorm:"bigint"`
	ExpiredTime          int64 `json:"expired_time" gorm:"bigint;default:0"`
	ClosedTime           int64 `json:"closed_time" gorm:"bigint;default:0"`
}

func (MarketplaceOrder) TableName() string {
	return "marketplace_orders"
}

// MarketplaceLedger 是卖家账本的只追加流水。
type MarketplaceLedger struct {
	Id               int    `json:"id"`
	UserId           int    `json:"user_id" gorm:"index"`
	OrderId          int    `json:"order_id" gorm:"index;default:0"`
	Type             string `json:"type" gorm:"type:varchar(16)"`
	Amount           int64  `json:"amount" gorm:"bigint"`
	HoldUntil        int64  `json:"hold_until" gorm:"bigint;default:0"`
	BalancePending   int64  `json:"balance_pending" gorm:"bigint"`
	BalanceAvailable int64  `json:"balance_available" gorm:"bigint"`
	CreatedTime      int64  `json:"created_time" gorm:"bigint"`
}

func (MarketplaceLedger) TableName() string {
	return "marketplace_ledger"
}

// MarketplaceSellerBalance 是账本的物化视图，供快速读取与提现校验。
//
// Held 是已 release 但仍在冻结期内的额度（C3）：custom 挂单的释放先进入 held，
// 解冻期到达后由 marketplace_release_hold 任务转回 available。它不参与提现，
// 因此可提现额度就是 available，不需要再减去 held。
type MarketplaceSellerBalance struct {
	UserId      int   `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Pending     int64 `json:"pending" gorm:"bigint;default:0"`
	Available   int64 `json:"available" gorm:"bigint;default:0"`
	Held        int64 `json:"held" gorm:"bigint;default:0"`
	UpdatedTime int64 `json:"updated_time" gorm:"bigint;default:0"`
}

func (MarketplaceSellerBalance) TableName() string {
	return "marketplace_seller_balances"
}

// MarketplaceDispute 是买家对一张市场订单的投诉（C3）。管理员裁定后写入
// 退款比例与实退额度，订单本身走正常退款记账。
type MarketplaceDispute struct {
	Id                 int     `json:"id"`
	OrderId            int     `json:"order_id" gorm:"index"`
	ListingId          int     `json:"listing_id" gorm:"index"`
	SubscriptionPlanId int     `json:"subscription_plan_id" gorm:"index;not null;default:0"`
	BuyerId            int     `json:"buyer_id" gorm:"index"`
	SellerId           int     `json:"seller_id" gorm:"index"`
	Reason             string  `json:"reason" gorm:"type:varchar(512)"`
	Status             string  `json:"status" gorm:"type:varchar(16);index;default:'open'"`
	RefundRate         float64 `json:"refund_rate" gorm:"type:decimal(10,6);default:0"`
	Resolution         string  `json:"resolution" gorm:"type:varchar(512)"`
	RefundQuota        int64   `json:"refund_quota" gorm:"bigint;default:0"`
	ResolverId         int64   `json:"resolver_id" gorm:"bigint;default:0"`
	CreatedTime        int64   `json:"created_time" gorm:"bigint"`
	ResolvedTime       int64   `json:"resolved_time" gorm:"bigint;default:0"`
}

func (MarketplaceDispute) TableName() string {
	return "marketplace_disputes"
}

// ---------------------------------------------------------------------------
// 快照 JSON 结构
// ---------------------------------------------------------------------------

// MarketplaceModelPrice 是挂单中单个模型的卖家定价，单位为 USD / 1M tokens。
type MarketplaceModelPrice struct {
	Model       string  `json:"model"`
	InputPrice  float64 `json:"input_price"`
	OutputPrice float64 `json:"output_price"`
}

// MarketplacePackage 是挂单中一个可购买套餐。三个模式的字段互斥，由 Mode 决定
// 哪一组生效；quota 与 price 都是平台额度单位。
//
//	quota  Quota + DurationSeconds + Price
//	tokens TotalTokens + Price（无时间到期，历史挂单市场仍在售）
//	time   DurationSeconds + Price（+ 可选 MaxRequestsPerMinute / MaxConcurrency）
//
// 历史套餐没有 mode 字段，读取时按 quota 解释（见 ResolvePackageMode）。
type MarketplacePackage struct {
	Title                string  `json:"title,omitempty"`
	BillingMultiplier    float64 `json:"billing_multiplier,omitempty"`
	Id                   string  `json:"id"`
	Mode                 string  `json:"mode,omitempty"`             // quota | tokens | time
	Quota                int64   `json:"quota,omitempty"`            // quota mode only
	TotalTokens          int64   `json:"total_tokens,omitempty"`     // tokens mode only
	DurationSeconds      int64   `json:"duration_seconds,omitempty"` // quota + time modes
	Price                int64   `json:"price"`
	MaxRequestsPerMinute int     `json:"max_requests_per_minute,omitempty"` // time mode only
	MaxConcurrency       int     `json:"max_concurrency,omitempty"`         // time mode only
	// StartedAt is when the package's service window opened. Orders expire at
	// their own ExpiredTime, so reading the window start from the snapshot keeps
	// the served-seconds denominator tied to what was actually sold.
	StartedAt int64 `json:"started_at,omitempty"`
}

// ResolvePackageMode 返回套餐实际生效的模式：缺失或空值按 legacy 的 quota 解释。
// 未知模式原样返回，由 NormalizeListingPackages 负责拒绝。
func ResolvePackageMode(pkg MarketplacePackage) string {
	mode := strings.TrimSpace(pkg.Mode)
	if mode == "" {
		return constant.MarketplacePackageModeQuota
	}
	return mode
}

// MarketplaceOrderMode 返回订单实际生效的模式：空值（历史订单）按 legacy 的
// quota 解释，与 ResolvePackageMode 对历史套餐的解释保持一致。nil 安全。
func MarketplaceOrderMode(order *MarketplaceOrder) string {
	if order == nil {
		return constant.MarketplacePackageModeQuota
	}
	mode := strings.TrimSpace(order.Mode)
	if mode == "" {
		return constant.MarketplacePackageModeQuota
	}
	return mode
}

// ResolveMarketplaceOrderMode 是 MarketplaceOrderMode 的别名，供结算、准入控制
// 与响应构造等需要显式读取模式的调用方使用。
func ResolveMarketplaceOrderMode(order *MarketplaceOrder) string {
	return MarketplaceOrderMode(order)
}

// ResolveListingPackageModes 给每个套餐补上显式模式后返回，供响应构造使用。
//
// 存储中的历史套餐没有 mode 字段，直接回显会让新客户端收到一个「模式未知」的
// 套餐。读取路径统一按 quota 解释（与 ResolvePackageMode 一致），因此老挂单在
// 新接口下也总是带着明确的 mode，而写路径由 NormalizeListingPackages 保证落库
// 的就是显式值。入参不会被就地修改。
func ResolveListingPackageModes(packages []MarketplacePackage) []MarketplacePackage {
	if len(packages) == 0 {
		return packages
	}
	resolved := make([]MarketplacePackage, 0, len(packages))
	for _, item := range packages {
		item.Mode = ResolvePackageMode(item)
		resolved = append(resolved, item)
	}
	return resolved
}

// MarketplaceListingStats 是挂单的信誉快照（C3），以 JSON 存在
// listings.stats 里，由定时任务回写。它只有展示与运维价值，不参与任何计费。
type MarketplaceListingStats struct {
	CompletedOrders   int64   `json:"completed_orders"`
	RefundedOrders    int64   `json:"refunded_orders"`
	OutstandingOrders int64   `json:"outstanding_orders"`
	RefundRate        float64 `json:"refund_rate"`
	ProbeSuccessTotal int64   `json:"probe_success_total"`
	ProbeFailureTotal int64   `json:"probe_failure_total"`
	// ProbeConsecutiveFailures 是当前连续失败次数，达到阈值即自动下架。
	ProbeConsecutiveFailures int     `json:"probe_consecutive_failures"`
	ProbeSuccessRate         float64 `json:"probe_success_rate"`
	LastProbeTime            int64   `json:"last_probe_time"`
	LastProbeModel           string  `json:"last_probe_model"`
	LastProbeError           string  `json:"last_probe_error"`
}

// ParseListingStats 解析挂单信誉快照，缺失或损坏时返回零值。
// 信誉只是展示数据，解析失败不应阻断挂单本身的服务能力。
func ParseListingStats(raw string) MarketplaceListingStats {
	var stats MarketplaceListingStats
	if strings.TrimSpace(raw) == "" {
		return stats
	}
	if err := common.UnmarshalJsonStr(raw, &stats); err != nil {
		return MarketplaceListingStats{}
	}
	return stats
}

// MarshalListingStats 序列化挂单信誉快照。
func MarshalListingStats(stats MarketplaceListingStats) (string, error) {
	data, err := common.Marshal(stats)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ParseListingModels 解析挂单的模型价格表。
func ParseListingModels(raw string) ([]MarketplaceModelPrice, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var models []MarketplaceModelPrice
	if err := common.UnmarshalJsonStr(raw, &models); err != nil {
		return nil, fmt.Errorf("挂单模型价格表解析失败: %w", err)
	}
	return models, nil
}

// ParseListingPackages 解析挂单的套餐列表。
func ParseListingPackages(raw string) ([]MarketplacePackage, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var packages []MarketplacePackage
	if err := common.UnmarshalJsonStr(raw, &packages); err != nil {
		return nil, fmt.Errorf("挂单套餐解析失败: %w", err)
	}
	return packages, nil
}

// NormalizeListingModels 校验并规范化模型价格表：模型名非空且去重、价格非负。
func NormalizeListingModels(models []MarketplaceModelPrice) ([]MarketplaceModelPrice, error) {
	if len(models) == 0 {
		return nil, errors.New("挂单至少需要一个模型")
	}
	normalized := make([]MarketplaceModelPrice, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, item := range models {
		name := strings.TrimSpace(item.Model)
		if name == "" {
			return nil, errors.New("模型名不能为空")
		}
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("模型 %s 重复", name)
		}
		seen[name] = struct{}{}
		if item.InputPrice < 0 || item.OutputPrice < 0 {
			return nil, fmt.Errorf("模型 %s 的价格不能为负", name)
		}
		normalized = append(normalized, MarketplaceModelPrice{
			Model:       name,
			InputPrice:  item.InputPrice,
			OutputPrice: item.OutputPrice,
		})
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i].Model < normalized[j].Model })
	return normalized, nil
}

// ListingPackageLimits 是套餐校验时使用的平台上限。三个模式各有自己的上限，
// 0 表示该项不限制（沿用既有 MaxQuota / MaxDurationSeconds 的约定）。
type ListingPackageLimits struct {
	MaxQuota           int64
	MaxDurationSeconds int64
	// MaxTokens 是 tokens 模式的总 token 上限。
	MaxTokens int64
	// MaxRequestsPerMinute / MaxConcurrency 是 time 模式每订单限速与并发上限。
	MaxRequestsPerMinute int
	MaxConcurrency       int
}

// NormalizeListingPackages 校验并规范化套餐列表：ID 唯一非空、按模式校验字段
// 互斥与上限，并给每个套餐写上显式 mode。
//
// 互斥规则集中在这里，因为它是「一个套餐只卖一种东西」的唯一执行点：让 quota
// 与 total_tokens 同时存在，或者让 time 套餐带上金额额度，都会让购买与结算
// 对同一个字段产生两种解释。
func NormalizeListingPackages(packages []MarketplacePackage, limits ListingPackageLimits) ([]MarketplacePackage, error) {
	if len(packages) == 0 {
		return nil, errors.New("挂单至少需要一个套餐")
	}
	normalized := make([]MarketplacePackage, 0, len(packages))
	seen := make(map[string]struct{}, len(packages))
	for _, item := range packages {
		id := strings.TrimSpace(item.Id)
		if id == "" {
			return nil, errors.New("套餐 ID 不能为空")
		}
		if _, ok := seen[id]; ok {
			return nil, fmt.Errorf("套餐 ID %s 重复", id)
		}
		seen[id] = struct{}{}
		if item.Price < 0 {
			return nil, fmt.Errorf("套餐 %s 的售价不能为负", id)
		}
		if item.TotalTokens < 0 || item.Quota < 0 || item.DurationSeconds < 0 ||
			item.MaxRequestsPerMinute < 0 || item.MaxConcurrency < 0 {
			return nil, fmt.Errorf("套餐 %s 的数值字段不能为负", id)
		}

		mode := strings.TrimSpace(item.Mode)
		if mode == "" {
			// 写入路径必须落显式模式；空值只有读取历史套餐时才有意义。
			mode = constant.MarketplacePackageModeQuota
		}
		if !constant.IsMarketplacePackageMode(mode) {
			return nil, fmt.Errorf("套餐 %s 的模式 %s 无效", id, mode)
		}

		switch mode {
		case constant.MarketplacePackageModeQuota:
			if item.Quota <= 0 {
				return nil, fmt.Errorf("套餐 %s 的额度必须大于 0", id)
			}
			if limits.MaxQuota > 0 && item.Quota > limits.MaxQuota {
				return nil, fmt.Errorf("套餐 %s 的额度超过上限", id)
			}
			if item.DurationSeconds <= 0 {
				return nil, fmt.Errorf("套餐 %s 的有效期必须大于 0", id)
			}
			if limits.MaxDurationSeconds > 0 && item.DurationSeconds > limits.MaxDurationSeconds {
				return nil, fmt.Errorf("套餐 %s 的有效期超过上限", id)
			}
			if item.TotalTokens != 0 || item.MaxRequestsPerMinute != 0 || item.MaxConcurrency != 0 {
				return nil, fmt.Errorf("套餐 %s 是额度套餐，不能设置 token 或限速字段", id)
			}
		case constant.MarketplacePackageModeTokens:
			if item.TotalTokens <= 0 {
				return nil, fmt.Errorf("套餐 %s 的 token 总量必须大于 0", id)
			}
			if limits.MaxTokens > 0 && item.TotalTokens > limits.MaxTokens {
				return nil, fmt.Errorf("套餐 %s 的 token 总量超过上限", id)
			}
			// tokens 套餐没有时间到期，也没有每订单限速：它的边界就是总量。
			if item.Quota != 0 || item.DurationSeconds != 0 ||
				item.MaxRequestsPerMinute != 0 || item.MaxConcurrency != 0 {
				return nil, fmt.Errorf("套餐 %s 是 token 套餐，不能设置额度、有效期或限速字段", id)
			}
		case constant.MarketplacePackageModeTime:
			if item.DurationSeconds <= 0 {
				return nil, fmt.Errorf("套餐 %s 的有效期必须大于 0", id)
			}
			if limits.MaxDurationSeconds > 0 && item.DurationSeconds > limits.MaxDurationSeconds {
				return nil, fmt.Errorf("套餐 %s 的有效期超过上限", id)
			}
			if item.Quota != 0 || item.TotalTokens != 0 {
				return nil, fmt.Errorf("套餐 %s 是时间套餐，不能设置额度或 token 字段", id)
			}
			if item.Price == 0 {
				// 时间套餐的停止条件是到期，不是余额耗尽。零价会让「无限免费
				// 时间订单」变成默认结果：买家不付钱就拿到一段可无限请求的
				// 有效期。计划明确禁止这种无意创建，因此这里直接拒绝。
				return nil, fmt.Errorf("套餐 %s 是时间套餐，售价必须大于 0", id)
			}
			if limits.MaxRequestsPerMinute > 0 && item.MaxRequestsPerMinute > limits.MaxRequestsPerMinute {
				return nil, fmt.Errorf("套餐 %s 的每分钟请求上限超过平台上限", id)
			}
			if limits.MaxConcurrency > 0 && item.MaxConcurrency > limits.MaxConcurrency {
				return nil, fmt.Errorf("套餐 %s 的并发上限超过平台上限", id)
			}
		}

		item.Id = id
		item.Mode = mode
		normalized = append(normalized, item)
	}
	return normalized, nil
}

// MarketplaceDefaultListingEndpoints 是历史挂单（未声明 Endpoints）的可售端点。
//
// 旧实现只按 RelayFormatOpenAI 宽泛放行，等价于「文本对话端点可用」，因此历史
// 挂单按这三个端点解释，保持已发布挂单与其订单继续可用。
func MarketplaceDefaultListingEndpoints() []string {
	return []string{"chat_completions", "completions", "responses"}
}

// ParseListingEndpoints 解析挂单声明的可售端点。
//
// 第二个返回值为 false 表示挂单没有声明（历史挂单），调用方应按默认文本端点处理。
func ParseListingEndpoints(listing *MarketplaceListing) ([]string, bool) {
	if listing == nil || strings.TrimSpace(listing.Endpoints) == "" {
		return nil, false
	}
	var endpoints []string
	if err := common.UnmarshalJsonStr(listing.Endpoints, &endpoints); err != nil {
		return nil, false
	}
	return endpoints, true
}

// ResolveListingEndpoints 返回挂单实际可售的端点集合：声明的端点，或在未声明时
// 取默认文本端点。返回值已去重。
func ResolveListingEndpoints(listing *MarketplaceListing) []string {
	declared, hasDeclared := ParseListingEndpoints(listing)
	if !hasDeclared {
		return MarketplaceDefaultListingEndpoints()
	}
	result := make([]string, 0, len(declared))
	for _, endpoint := range declared {
		if endpoint == "" || slices.Contains(result, endpoint) {
			continue
		}
		result = append(result, endpoint)
	}
	return result
}

// FindPackage 在套餐列表中按 ID 查找。
func FindPackage(packages []MarketplacePackage, id string) (MarketplacePackage, bool) {
	for _, item := range packages {
		if item.Id == id {
			return item, true
		}
	}
	return MarketplacePackage{}, false
}

// ---------------------------------------------------------------------------
// 订单额度：预扣与结算
// ---------------------------------------------------------------------------

// ErrMarketplaceOrderQuotaInsufficient 表示订单余额不足以完成本次预扣。
var ErrMarketplaceOrderQuotaInsufficient = errors.New("marketplace order quota insufficient")

// TryConsumeMarketplaceOrderQuota 在事务内锁定订单行并扣减 amount。
// 订单已关闭或余额不足时不做任何修改并返回 (false, nil)，让调用方把它映射为
// 「额度不足」而不是数据库错误。
//
// 只有 quota 模式（含 Mode 为空的历史订单）才走这条路径：tokens / time 订单的
// 余额字段不承载金额，在它们上面扣额度会把两种计量单位混在一起。
func TryConsumeMarketplaceOrderQuota(orderId int, amount int) (bool, error) {
	if amount < 0 {
		return false, errors.New("amount 不能为负数")
	}
	consumed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
			return err
		}
		if order.Status != constant.MarketplaceOrderStatusActive {
			return nil
		}
		if MarketplaceOrderMode(&order) != constant.MarketplacePackageModeQuota {
			return nil
		}
		if order.RemainQuota < int64(amount) {
			return nil
		}
		if err := tx.Model(&MarketplaceOrder{}).Where("id = ?", orderId).
			Updates(map[string]any{
				"remain_quota": gorm.Expr("remain_quota - ?", amount),
				"used_quota":   gorm.Expr("used_quota + ?", amount),
			}).Error; err != nil {
			return err
		}
		consumed = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return consumed, nil
}

// SettleMarketplaceOrderQuota 按差额调整订单余额：delta > 0 补扣，delta < 0 退还。
// 补扣时余额不足则扣到 0 并返回 (applied, shortfall, nil)，订单余额不会变成负数。
// applied 是实际应用到订单余额的额度增量（正数为扣减，负数为退还）。
func SettleMarketplaceOrderQuota(orderId int, delta int) (applied int, shortfall int, err error) {
	if delta == 0 {
		return 0, 0, nil
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
			return err
		}
		// tokens / time 订单不走金额结算：它们的计量单位不是额度，按金额补扣
		// 或退还只会污染另一套计数。调用方必须先用各自的结算路径。
		if MarketplaceOrderMode(&order) != constant.MarketplacePackageModeQuota {
			return nil
		}
		if delta > 0 {
			if order.RemainQuota < int64(delta) {
				shortfall = delta - int(order.RemainQuota)
				applied = int(order.RemainQuota)
			} else {
				applied = delta
			}
			if applied == 0 {
				return nil
			}
			return tx.Model(&MarketplaceOrder{}).Where("id = ?", orderId).
				Updates(map[string]any{
					"remain_quota": gorm.Expr("remain_quota - ?", applied),
					"used_quota":   gorm.Expr("used_quota + ?", applied),
				}).Error
		}
		refund := -delta
		if int64(refund) > order.TotalQuota-order.RemainQuota {
			// 退还不能超过已消耗量，避免凭空增加订单价值。
			refund = int(order.TotalQuota - order.RemainQuota)
		}
		if refund == 0 {
			return nil
		}
		applied = -refund
		return tx.Model(&MarketplaceOrder{}).Where("id = ?", orderId).
			Updates(map[string]any{
				"remain_quota": gorm.Expr("remain_quota + ?", refund),
				"used_quota":   gorm.Expr("used_quota - ?", refund),
			}).Error
	})
	if err != nil {
		return 0, 0, err
	}
	return applied, shortfall, nil
}

// ---------------------------------------------------------------------------
// tokens 模式：预留与结算
// ---------------------------------------------------------------------------

// errMarketplaceOrderNotTokens 表示本次 token 操作打在了非 tokens 模式的订单上。
var errMarketplaceOrderNotTokens = errors.New("marketplace order is not a tokens-mode order")

// TryReserveMarketplaceOrderTokens 在事务内锁定订单行，把 amount 个 token 从
// RemainingTokens 移到 ReservedTokens。
//
// 只有 status = active 且模式为 tokens 的订单可以预留：其他模式（含历史订单）
// 一律返回 (false, nil)，让调用方把它映射为「订单不适用」而不是数据库错误。
// 余额不足时同样不做任何修改并返回 (false, nil)。
//
// 预留是 tokens 模式的并发安全点：请求在调用上游前先占住用量上界，结算时由
// ReleaseMarketplaceOrderTokens 归还多余部分，因此并发请求不会共享同一份余额。
func TryReserveMarketplaceOrderTokens(orderId int, amount int) (bool, error) {
	if amount < 0 {
		return false, errors.New("amount 不能为负数")
	}
	if amount == 0 {
		return true, nil
	}
	reserved := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
			return err
		}
		if order.Status != constant.MarketplaceOrderStatusActive ||
			MarketplaceOrderMode(&order) != constant.MarketplacePackageModeTokens {
			return nil
		}
		// 条件更新同时充当 SQLite 的并发安全点：SQLite 没有行锁，
		// remaining_tokens >= amount 的谓词保证两个并发预留只有一个能命中。
		result := tx.Model(&MarketplaceOrder{}).
			Where("id = ? AND status = ? AND remaining_tokens >= ?",
				orderId, constant.MarketplaceOrderStatusActive, amount).
			Updates(map[string]any{
				"remaining_tokens": gorm.Expr("remaining_tokens - ?", amount),
				"reserved_tokens":  gorm.Expr("reserved_tokens + ?", amount),
				// 只有从「无预留」进入「有预留」时才记录起始时间：并发预留会把同一
				// 起点保留下来，而重新预留不会把旧时间戳续成新的，回收任务因此不会
				// 误伤仍在等待结算的那一笔。
				"reserved_at": gorm.Expr("CASE WHEN reserved_tokens = 0 THEN ? ELSE reserved_at END", common.GetTimestamp()),
			})
		if result.Error != nil {
			return result.Error
		}
		reserved = result.RowsAffected == 1
		return nil
	})
	if err != nil {
		return false, err
	}
	return reserved, nil
}

// ReleaseMarketplaceOrderTokens 结算一次预留：把 reserved 个 token 从
// ReservedTokens 移出，其中 used 个记入 UsedTokens，剩下的归还 RemainingTokens。
//
// 返回的 shortfall 是「上游实际用量超过预留量、订单已无余额可补扣」的 token
// 差额。它只可能非零，且只在计划允许的那一种情况下出现：上游报出的用量超过本次
// 预留。此时按计划「最多从订单剩余量补扣，不得使余额变负」——超出 reserved 的
// 部分向 RemainingTokens 补扣，补不满的余额记入 shortfall 供调用方审计。
// 其余任何情况 shortfall 都为 0。签名把 shortfall 放在第一位，调用方无法忽略它。
//
// UsedTokens 只累加实际扣到的 token（reserved + 从剩余量补扣到的部分），因此
// TotalTokens = RemainingTokens + ReservedTokens + UsedTokens 在任何情况下都成立；
// 未扣到的部分只体现在 shortfall 里，不会被记成一个没有资金来源的用量。
//
// 参数约束（任一不满足即返回错误，绝不静默调整计数）：
//
//	reserved >= 0
//	used     >= 0
//	used     <= reserved + RemainingTokens   （超用时的累计上界）
//	reserved <= 订单当前 ReservedTokens      （防止重复结算同一笔预留）
func ReleaseMarketplaceOrderTokens(orderId int, reserved int, used int) (shortfall int, err error) {
	if reserved < 0 || used < 0 {
		return 0, errors.New("reserved 与 used 不能为负数")
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
			return err
		}
		if MarketplaceOrderMode(&order) != constant.MarketplacePackageModeTokens {
			// 非 tokens 订单上的 token 结算属于调用方错误，必须报错而不是
			// 悄悄写坏 quota 模式的计数。
			return fmt.Errorf("%w: order %d mode=%s", errMarketplaceOrderNotTokens,
				orderId, MarketplaceOrderMode(&order))
		}
		if int64(reserved) > order.ReservedTokens {
			return fmt.Errorf("结算的预留量 %d 超过订单已预留量 %d", reserved, order.ReservedTokens)
		}

		// extra 是本次要从剩余量额外补扣的部分：上游用量超出预留时才会 > 0。
		extra := max(used-reserved, 0)
		if int64(extra) > order.RemainingTokens {
			shortfall = extra - int(order.RemainingTokens)
			extra = int(order.RemainingTokens)
		}
		// collected 是本次真正从订单扣到的 token 数：预扣里被上游用掉的部分
		// （min(used, reserved)）加上从剩余量补扣到的 extra。UsedTokens 只能按
		// 它累加：记入整段 used 会让 total = remaining + reserved + used 失效
		//（多出来的那部分根本没有从订单里扣走），shortfall 才是没扣到的差额。
		collected := min(used, reserved) + extra

		returned := reserved - min(used, reserved)
		result := tx.Model(&MarketplaceOrder{}).
			Where("id = ? AND reserved_tokens >= ? AND remaining_tokens >= ?",
				orderId, reserved, extra).
			Updates(map[string]any{
				"reserved_tokens":  gorm.Expr("reserved_tokens - ?", reserved),
				"used_tokens":      gorm.Expr("used_tokens + ?", collected),
				"remaining_tokens": gorm.Expr("remaining_tokens + ? - ?", returned, extra),
				// 预留清零即没有未结算的预留，起始时间随之清空，回收任务不会
				// 把已经结算过的订单再算成悬挂。
				"reserved_at": gorm.Expr("CASE WHEN reserved_tokens - ? = 0 THEN 0 ELSE reserved_at END", reserved),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("市场订单 token 结算失败：预留量或剩余量已被并发修改")
		}
		updated, err := getMarketplaceOrderTx(tx, orderId)
		if err != nil {
			return err
		}
		if !MarketplaceTokenOrderBalanced(updated) {
			return fmt.Errorf("市场订单 %d 的 token 守恒不变式被破坏: total=%d remaining=%d reserved=%d used=%d",
				orderId, updated.TotalTokens, updated.RemainingTokens,
				updated.ReservedTokens, updated.UsedTokens)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return shortfall, nil
}

// ReleaseStaleMarketplaceOrderTokens reaps reservations whose persisted deadline
// has passed. The old order-level ReservedAt timestamp is intentionally ignored:
// it cannot distinguish an old request from a fresh concurrent request.
func ReleaseStaleMarketplaceOrderTokens(now int64, limit int) (reclaimed int64, orders int, err error) {
	if now <= 0 {
		return 0, 0, nil
	}
	if limit <= 0 {
		limit = 200
	}
	var candidates []MarketplaceTokenReservation
	if err = DB.Where("status = ? AND (expires_at = 0 OR expires_at <= ?)",
		MarketplaceTokenReservationReserved, now).
		Order("id ASC").Limit(limit).Find(&candidates).Error; err != nil {
		return 0, 0, err
	}
	processedOrders := make(map[int]struct{}, len(candidates))
	for i := range candidates {
		candidate := candidates[i]
		var applied, quarantined bool
		if txErr := DB.Transaction(func(tx *gorm.DB) error {
			var reservation MarketplaceTokenReservation
			if err := lockForUpdate(tx).Where("id = ?", candidate.Id).First(&reservation).Error; err != nil {
				return err
			}
			if reservation.Status != MarketplaceTokenReservationReserved {
				return nil
			}
			var order MarketplaceOrder
			if err := lockForUpdate(tx).Where("id = ?", reservation.OrderId).First(&order).Error; err != nil {
				return err
			}
			if reservation.ExpiresAt == 0 || reservation.UpstreamStartedAt > 0 {
				result := tx.Model(&MarketplaceTokenReservation{}).
					Where("id = ? AND status = ?", reservation.Id, MarketplaceTokenReservationReserved).
					Updates(map[string]any{
						"status":      MarketplaceTokenReservationUnknown,
						"closed_time": now,
					})
				if result.Error != nil {
					return result.Error
				}
				quarantined = result.RowsAffected == 1
				return nil
			}
			if reservation.ExpiresAt > now {
				return nil
			}
			amount := reservation.ReservedTokens
			result := tx.Model(&MarketplaceOrder{}).
				Where("id = ? AND reserved_tokens >= ?", order.Id, amount).
				Updates(map[string]any{
					"reserved_tokens":  gorm.Expr("reserved_tokens - ?", amount),
					"remaining_tokens": gorm.Expr("remaining_tokens + ?", amount),
					"reserved_at":      gorm.Expr("CASE WHEN reserved_tokens - ? = 0 THEN 0 ELSE reserved_at END", amount),
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("reservation %s exceeds order %d aggregate reserved tokens", reservation.UsageId, order.Id)
			}
			result = tx.Model(&MarketplaceTokenReservation{}).
				Where("id = ? AND status = ?", reservation.Id, MarketplaceTokenReservationReserved).
				Updates(map[string]any{
					"status":      MarketplaceTokenReservationReleased,
					"closed_time": now,
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("marketplace token reservation changed during recovery")
			}
			updated, err := getMarketplaceOrderTx(tx, order.Id)
			if err != nil {
				return err
			}
			if !MarketplaceTokenOrderBalanced(updated) {
				return fmt.Errorf("reservation recovery broke order %d token conservation", order.Id)
			}
			applied = true
			return nil
		}); txErr != nil {
			return reclaimed, orders, txErr
		}
		if quarantined {
			common.SysError(common.LogText(
				"marketplace token reservation %d for order %d has unknown upstream outcome; %d reserved tokens remain held",
				candidate.Id, candidate.OrderId, candidate.ReservedTokens))
		}
		if applied {
			if candidate.ReservedTokens > int64(^uint64(0)>>1)-reclaimed {
				return reclaimed, orders, errors.New("marketplace reservation recovery total overflow")
			}
			reclaimed += candidate.ReservedTokens
			processedOrders[candidate.OrderId] = struct{}{}
		}
	}
	orders = len(processedOrders)
	// Aggregate reservations created by old binaries may have no matching usage
	// receipt. Keep their value locked and emit a correlated alert for manual review.
	var legacyOrders []MarketplaceOrder
	if err = DB.Where("mode = ? AND reserved_tokens > 0", constant.MarketplacePackageModeTokens).
		Order("id ASC").Limit(limit).Find(&legacyOrders).Error; err != nil {
		return reclaimed, orders, err
	}
	for i := range legacyOrders {
		var receipted int64
		if err = DB.Model(&MarketplaceTokenReservation{}).
			Where("order_id = ? AND status IN ?", legacyOrders[i].Id,
				[]string{MarketplaceTokenReservationReserved, MarketplaceTokenReservationUnknown}).
			Select("COALESCE(SUM(reserved_tokens), 0)").Scan(&receipted).Error; err != nil {
			return reclaimed, orders, err
		}
		if receipted < legacyOrders[i].ReservedTokens {
			common.SysError(common.LogText(
				"marketplace order %d has %d aggregate reserved tokens without usage receipts; automatic recovery is disabled for the unmatched amount",
				legacyOrders[i].Id, legacyOrders[i].ReservedTokens-receipted))
		}
	}
	return reclaimed, orders, nil
}

// getMarketplaceOrderTx 在事务内读取订单，用于写后不变量校验。
func getMarketplaceOrderTx(tx *gorm.DB, orderId int) (*MarketplaceOrder, error) {
	var order MarketplaceOrder
	if err := tx.Where("id = ?", orderId).First(&order).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

// ---------------------------------------------------------------------------
// time 模式：可服务秒数累计
// ---------------------------------------------------------------------------

// AccrueMarketplaceServedSeconds 推进 time 订单的累计可服务秒数。
//
// seconds 是本次要累加的增量（由 P3 的 PlanMarketplaceTimeAccrual 算出），at 是
// 本次推进的时间观察点。幂等由单调时间戳保证：只有 at > LastAccrualAt 才会写入。
// 注意 seconds == 0 时仍然前进 LastAccrualAt——挂单暂停期间时间照走但不计费，
// 否则恢复后会把暂停的那段区间重新算成可服务时间。
//
// ServedSeconds 的硬上界是套餐有效期（从 PackageSnapshot 读取，见
// MarketplaceOrderDurationSeconds），因此并发或损坏的调用不会把它推过套餐时长。
// 订单不是 time 模式时返回错误，避免写坏其他模式的字段。
func AccrueMarketplaceServedSeconds(orderId int, seconds int64, at int64) error {
	if seconds < 0 {
		return fmt.Errorf("%w: 可服务秒数增量不能为负: %d", ErrMarketplaceSettlementInput, seconds)
	}
	if at <= 0 {
		return fmt.Errorf("%w: 非法的推进时间 %d", ErrMarketplaceSettlementInput, at)
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
			return err
		}
		return accrueMarketplaceServedSecondsInTx(tx, &order, seconds, at)
	})
}

// AccrueMarketplaceServedSecondsInTx 是 AccrueMarketplaceServedSeconds 的事务内
// 版本：到期与退款路径必须在自己的事务里同时完成「推进秒数 + 确认收入 + 退款」，
// 因此不能调用会另开事务的公开入口——后者在外层已持有订单行锁时会自锁，而且
// 不会与外层的记账一起回滚。调用方负责持有订单行锁。
func AccrueMarketplaceServedSecondsInTx(tx *gorm.DB, order *MarketplaceOrder, seconds int64, at int64) error {
	if order == nil {
		return fmt.Errorf("%w: nil marketplace order", ErrMarketplaceSettlementInput)
	}
	if seconds < 0 {
		return fmt.Errorf("%w: 可服务秒数增量不能为负: %d", ErrMarketplaceSettlementInput, seconds)
	}
	if at <= 0 {
		return fmt.Errorf("%w: 非法的推进时间 %d", ErrMarketplaceSettlementInput, at)
	}
	return accrueMarketplaceServedSecondsInTx(tx, order, seconds, at)
}

func accrueMarketplaceServedSecondsInTx(tx *gorm.DB, order *MarketplaceOrder, seconds int64, at int64) error {
	if MarketplaceOrderMode(order) != constant.MarketplacePackageModeTime {
		return fmt.Errorf("市场订单 %d 不是时间套餐，不能累计可服务秒数", order.Id)
	}
	if at <= order.LastAccrualAt {
		return nil
	}
	if order.ServedSeconds > int64(^uint64(0)>>1)-seconds {
		return fmt.Errorf("%w: served seconds overflow", ErrMarketplaceSettlementInput)
	}
	served := order.ServedSeconds + seconds
	if duration := MarketplaceOrderDurationSeconds(order); duration > 0 && served > duration {
		// 套餐时长是硬上界：多出来的部分不是可服务时间。
		served = duration
	}
	result := tx.Model(&MarketplaceOrder{}).Where("id = ? AND last_accrual_at = ?", order.Id, order.LastAccrualAt).
		Updates(map[string]any{
			"served_seconds":  served,
			"last_accrual_at": at,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("marketplace time order %d changed during accrual", order.Id)
	}
	// 让调用方看到推进后的快照：紧接着的结算读的是这些字段，用陈旧值会按旧的
	// 可服务秒数确认收入。
	order.ServedSeconds = served
	order.LastAccrualAt = at
	return nil
}

// ---------------------------------------------------------------------------
// 账本
// ---------------------------------------------------------------------------

// MarketplaceLedgerEntry 是一次账本写入请求。Amount 为带符号的变更量，
// 含义由 Type 决定（见 AppendMarketplaceLedger 的类型效果表）。
//
// HoldUntil 只在 release 流水上使用：> 0 表示这笔释放先进入 held 冻结期，
// 到期由解冻任务转回 available（C3）。
type MarketplaceLedgerEntry struct {
	UserId    int
	OrderId   int
	Type      string
	Amount    int64
	HoldUntil int64
}

// AppendMarketplaceLedger 在同一事务内锁定卖家余额行、追加流水并更新余额快照。
//
// 类型效果表（Amount 始终是 Type 所指主余额的增量）：
//
//	pending   Amount = +paid         pending += Amount
//	release   Amount = -release      pending += Amount；冻结则 held += release，
//	                                 否则 available += release
//	fee       Amount = -fee          pending += Amount
//	refund    Amount = -refund       pending += Amount
//	withdraw  Amount = -withdraw     available += Amount
//
// 因此余额可由账本完整重建：pending 是 (pending, release, fee, refund) 的
// Amount 之和，available 是 hold_until = 0 的 release 与 withdraw 流水的
// -Amount 之和，held 是 hold_until > 0 的 release 流水的 -Amount 之和。
func AppendMarketplaceLedger(tx *gorm.DB, entry MarketplaceLedgerEntry) error {
	var balance MarketplaceSellerBalance
	err := lockForUpdate(tx).Where("user_id = ?", entry.UserId).First(&balance).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 并发首次写入时只有一个事务能插入成功，其余依靠 OnConflict 静默跳过，
		// 之后再取一次行锁即可读到已提交的余额行。
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&MarketplaceSellerBalance{UserId: entry.UserId, UpdatedTime: common.GetTimestamp()}).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where("user_id = ?", entry.UserId).First(&balance).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	switch entry.Type {
	case constant.MarketplaceLedgerTypePending:
		balance.Pending += entry.Amount
	case constant.MarketplaceLedgerTypeRelease:
		balance.Pending += entry.Amount
		if entry.HoldUntil > 0 {
			balance.Held -= entry.Amount
		} else {
			balance.Available -= entry.Amount
		}
	case constant.MarketplaceLedgerTypeFee:
		balance.Pending += entry.Amount
	case constant.MarketplaceLedgerTypeRefund:
		balance.Pending += entry.Amount
	case constant.MarketplaceLedgerTypeWithdraw:
		balance.Available += entry.Amount
	default:
		return fmt.Errorf("未知的账本流水类型: %s", entry.Type)
	}
	balance.UpdatedTime = common.GetTimestamp()

	record := MarketplaceLedger{
		UserId:           entry.UserId,
		OrderId:          entry.OrderId,
		Type:             entry.Type,
		Amount:           entry.Amount,
		HoldUntil:        entry.HoldUntil,
		BalancePending:   balance.Pending,
		BalanceAvailable: balance.Available,
		CreatedTime:      common.GetTimestamp(),
	}
	if err := tx.Create(&record).Error; err != nil {
		return err
	}
	return tx.Model(&MarketplaceSellerBalance{}).Where("user_id = ?", entry.UserId).
		Updates(map[string]any{
			"pending":      balance.Pending,
			"available":    balance.Available,
			"held":         balance.Held,
			"updated_time": balance.UpdatedTime,
		}).Error
}

// UnfreezeMarketplaceHeld 解冻卖家到期的 release 流水，把额度从 held 转回
// available，返回实际解冻的额度。
//
// dueBefore > 0 时只解冻 hold_until <= dueBefore 的流水。
//
// hold_until 是这笔额度的冻结归属：清零即表示它从 held 转到 available。为了让
// 账本自身保持可审计，解冻时同步刷新被解冻流水的 balance_available 快照——否则
// 那些行会永远停留在「解冻前」的余额，事后无法据此复盘。
func UnfreezeMarketplaceHeld(tx *gorm.DB, sellerId int, dueBefore int64) (int64, error) {
	query := lockForUpdate(tx).Where("user_id = ? AND type = ? AND hold_until > 0",
		sellerId, constant.MarketplaceLedgerTypeRelease)
	if dueBefore > 0 {
		query = query.Where("hold_until <= ?", dueBefore)
	}
	var rows []MarketplaceLedger
	if err := query.Order("id ASC").Find(&rows).Error; err != nil {
		return 0, err
	}
	ids := make([]int, 0, len(rows))
	var unfrozen int64
	for _, row := range rows {
		value := -row.Amount
		if value <= 0 {
			continue
		}
		ids = append(ids, row.Id)
		unfrozen += value
	}
	if unfrozen <= 0 {
		return 0, nil
	}
	balance, err := LockMarketplaceSellerBalance(tx, sellerId)
	if err != nil {
		return 0, err
	}
	balance.Held -= unfrozen
	balance.Available += unfrozen
	balance.UpdatedTime = common.GetTimestamp()
	if err := tx.Model(&MarketplaceLedger{}).Where("id IN ?", ids).
		Updates(map[string]any{
			"hold_until":        0,
			"balance_available": balance.Available,
		}).Error; err != nil {
		return 0, err
	}
	if err := tx.Model(&MarketplaceSellerBalance{}).Where("user_id = ?", sellerId).
		Updates(map[string]any{
			"held":         balance.Held,
			"available":    balance.Available,
			"updated_time": balance.UpdatedTime,
		}).Error; err != nil {
		return 0, err
	}
	return unfrozen, nil
}

// RebuildMarketplaceSellerBalance 从账本重算卖家的 pending / available / held，
// 不读取余额表的现有值。它是 §5.5「余额表是账本的物化视图」的可执行定义，供
// 运维对账与不变量测试使用。
//
//	pending   = Σ amount over (pending, release, fee, refund)
//	available = Σ -amount over release(hold_until = 0) 与 withdraw
//	held      = Σ -amount over release(hold_until > 0)
func RebuildMarketplaceSellerBalance(userId int) (MarketplaceSellerBalance, error) {
	var rows []MarketplaceLedger
	if err := DB.Where("user_id = ?", userId).Find(&rows).Error; err != nil {
		return MarketplaceSellerBalance{}, err
	}
	balance := MarketplaceSellerBalance{UserId: userId}
	for _, row := range rows {
		switch row.Type {
		case constant.MarketplaceLedgerTypePending,
			constant.MarketplaceLedgerTypeFee,
			constant.MarketplaceLedgerTypeRefund:
			balance.Pending += row.Amount
		case constant.MarketplaceLedgerTypeRelease:
			balance.Pending += row.Amount
			if row.HoldUntil > 0 {
				balance.Held -= row.Amount
			} else {
				balance.Available -= row.Amount
			}
		case constant.MarketplaceLedgerTypeWithdraw:
			balance.Available += row.Amount
		}
	}
	return balance, nil
}

// QueryMarketplaceHeldSellers 返回存在已到期冻结流水的卖家 id，供解冻任务分批处理。
func QueryMarketplaceHeldSellers(dueBefore int64, limit int) ([]int, error) {
	if dueBefore <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var sellerIds []int
	err := DB.Model(&MarketplaceLedger{}).
		Distinct("user_id").
		Where("type = ? AND hold_until > 0 AND hold_until <= ?",
			constant.MarketplaceLedgerTypeRelease, dueBefore).
		Order("user_id ASC").Limit(limit).
		Pluck("user_id", &sellerIds).Error
	return sellerIds, err
}

// GetMarketplaceSellerBalance 读取卖家余额，不存在时返回零值。
func GetMarketplaceSellerBalance(userId int) (MarketplaceSellerBalance, error) {
	var balance MarketplaceSellerBalance
	err := DB.Where("user_id = ?", userId).First(&balance).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return MarketplaceSellerBalance{UserId: userId}, nil
	}
	if err != nil {
		return MarketplaceSellerBalance{}, err
	}
	return balance, nil
}

// ---------------------------------------------------------------------------
// 查询
// ---------------------------------------------------------------------------

// MarketplaceListingQuery 是挂单列表的分页与筛选条件。
type MarketplaceListingQuery struct {
	SellerId  int
	Status    string
	Statuses  []string
	Model     string
	Keyword   string
	SortBy    string
	SortOrder string
	Offset    int
	Limit     int
}

// QueryMarketplaceListings 按条件分页查询挂单。
func QueryMarketplaceListings(query MarketplaceListingQuery) ([]MarketplaceListing, int64, error) {
	tx := DB.Model(&MarketplaceListing{})
	if query.SellerId != 0 {
		tx = tx.Where("seller_id = ?", query.SellerId)
	}
	if query.Status != "" {
		tx = tx.Where("status = ?", query.Status)
	}
	if len(query.Statuses) > 0 {
		tx = tx.Where("status IN ?", query.Statuses)
	}
	if query.Model != "" {
		tx = tx.Where("models LIKE ?", "%"+query.Model+"%")
	}
	if query.Keyword != "" {
		keyword := "%" + query.Keyword + "%"
		tx = tx.Where("title LIKE ? OR description LIKE ?", keyword, keyword)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	column := "id"
	switch query.SortBy {
	case "created_time", "id", "updated_time":
		column = query.SortBy
	}
	direction := "DESC"
	if strings.EqualFold(query.SortOrder, "asc") {
		direction = "ASC"
	}
	limit := query.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var listings []MarketplaceListing
	if err := tx.Order(column + " " + direction).
		Offset(query.Offset).Limit(limit).Find(&listings).Error; err != nil {
		return nil, 0, err
	}
	return listings, total, nil
}

// GetMarketplaceListingById 读取单个挂单，不存在时返回 gorm.ErrRecordNotFound。
func GetMarketplaceListingById(id int) (*MarketplaceListing, error) {
	var listing MarketplaceListing
	if err := DB.Where("id = ?", id).First(&listing).Error; err != nil {
		return nil, err
	}
	return &listing, nil
}

// LockMarketplaceListing 在事务内锁定一条挂单，供状态机转移使用。
func LockMarketplaceListing(tx *gorm.DB, id int) (*MarketplaceListing, error) {
	var listing MarketplaceListing
	if err := lockForUpdate(tx).Where("id = ?", id).First(&listing).Error; err != nil {
		return nil, err
	}
	return &listing, nil
}

// GetMarketplaceListingByChannelId 按渠道读取挂单，不存在时返回 nil。
func GetMarketplaceListingByChannelId(channelId int) (*MarketplaceListing, error) {
	var listing MarketplaceListing
	err := DB.Where("channel_id = ?", channelId).First(&listing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &listing, nil
}

// ActiveMarketplaceListingByChannel returns, for every channel currently
// published to the marketplace, the listing that grants it marketplace routing.
//
// Only `active` listings qualify. A listing that is paused, banned, in review or
// still a draft contributes no marketplace group, which is what makes pausing a
// listing stop the buyer's dedicated keys without touching the seller's own
// private groups. A channel has at most one listing (unique index on channel_id),
// so the result is a plain channel -> listing map.
func ActiveMarketplaceListingByChannel() (map[int]int, error) {
	var rows []MarketplaceListing
	err := DB.Select("id", "channel_id").
		Where("status = ?", constant.MarketplaceListingStatusActive).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	byChannel := make(map[int]int, len(rows))
	for i := range rows {
		byChannel[rows[i].ChannelId] = rows[i].Id
	}
	return byChannel, nil
}

// MarketplaceOrderQuery 是订单列表的分页与筛选条件。
type MarketplaceOrderQuery struct {
	BuyerId   int
	SellerId  int
	ListingId int
	Status    string
	Statuses  []string
	Offset    int
	Limit     int
}

// QueryMarketplaceOrders 按条件分页查询订单。
func QueryMarketplaceOrders(query MarketplaceOrderQuery) ([]MarketplaceOrder, int64, error) {
	tx := DB.Model(&MarketplaceOrder{})
	if query.BuyerId != 0 {
		tx = tx.Where("buyer_id = ?", query.BuyerId)
	}
	if query.SellerId != 0 {
		tx = tx.Where("seller_id = ?", query.SellerId)
	}
	if query.ListingId != 0 {
		tx = tx.Where("listing_id = ?", query.ListingId)
	}
	if query.Status != "" {
		tx = tx.Where("status = ?", query.Status)
	}
	if len(query.Statuses) > 0 {
		tx = tx.Where("status IN ?", query.Statuses)
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit := query.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var orders []MarketplaceOrder
	if err := tx.Order("id DESC").Offset(query.Offset).Limit(limit).Find(&orders).Error; err != nil {
		return nil, 0, err
	}
	return orders, total, nil
}

// GetMarketplaceOrderById 读取单个订单。
func GetMarketplaceOrderById(id int) (*MarketplaceOrder, error) {
	var order MarketplaceOrder
	if err := DB.Where("id = ?", id).First(&order).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

// GetMarketplaceOrderByTokenId 按 Token 读取订单，不存在时返回 nil。
func GetMarketplaceOrderByTokenId(tokenId int) (*MarketplaceOrder, error) {
	var order MarketplaceOrder
	err := DB.Where("token_id = ?", tokenId).First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &order, nil
}

// QueryMarketplaceLedger 分页查询卖家流水。
func QueryMarketplaceLedger(userId int, offset int, limit int) ([]MarketplaceLedger, int64, error) {
	tx := DB.Model(&MarketplaceLedger{}).Where("user_id = ?", userId)
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var entries []MarketplaceLedger
	if err := tx.Order("id DESC").Offset(offset).Limit(limit).Find(&entries).Error; err != nil {
		return nil, 0, err
	}
	return entries, total, nil
}

// MarketplaceDisputeQuery 是投诉列表的分页与筛选条件。
type MarketplaceDisputeQuery struct {
	OrderId  int
	SellerId int
	BuyerId  int
	Status   string
	Offset   int
	Limit    int
}

// QueryMarketplaceDisputes 按条件分页查询投诉。
func QueryMarketplaceDisputes(query MarketplaceDisputeQuery) ([]MarketplaceDispute, int64, error) {
	tx := DB.Model(&MarketplaceDispute{})
	if query.OrderId != 0 {
		tx = tx.Where("order_id = ?", query.OrderId)
	}
	if query.SellerId != 0 {
		tx = tx.Where("seller_id = ?", query.SellerId)
	}
	if query.BuyerId != 0 {
		tx = tx.Where("buyer_id = ?", query.BuyerId)
	}
	if query.Status != "" {
		tx = tx.Where("status = ?", query.Status)
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit := query.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var disputes []MarketplaceDispute
	if err := tx.Order("id DESC").Offset(query.Offset).Limit(limit).Find(&disputes).Error; err != nil {
		return nil, 0, err
	}
	return disputes, total, nil
}

// GetMarketplaceDisputeById 读取单个投诉。
func GetMarketplaceDisputeById(id int) (*MarketplaceDispute, error) {
	var dispute MarketplaceDispute
	if err := DB.Where("id = ?", id).First(&dispute).Error; err != nil {
		return nil, err
	}
	return &dispute, nil
}

// LockMarketplaceDispute 在事务内锁定一条投诉行，供管理员裁定使用。
func LockMarketplaceDispute(tx *gorm.DB, id int) (*MarketplaceDispute, error) {
	var dispute MarketplaceDispute
	if err := lockForUpdate(tx).Where("id = ?", id).First(&dispute).Error; err != nil {
		return nil, err
	}
	return &dispute, nil
}

// ---------------------------------------------------------------------------
// 结算辅助
// ---------------------------------------------------------------------------

// MarketplaceFloorWalletQuota truncates a non-negative wallet-domain decimal
// toward zero, matching the floor() in the 7.3 and 7.4 formulas.
//
// WalletQuotaFromDecimalStrict rounds half-away-from-zero, so every formula that
// the plan specifies as floor must truncate first; otherwise a settlement could
// pay out one quota more than the formula allows.
func MarketplaceFloorWalletQuota(value decimal.Decimal) (int64, error) {
	converted, err := common.WalletQuotaFromDecimalStrict(value.Truncate(0))
	if err != nil {
		return 0, err
	}
	return int64(converted), nil
}

// MarketplaceGrossForUsage 计算一次结算对应的毛收入：floor(paid × used / total)。
func MarketplaceGrossForUsage(paidQuota int64, totalQuota int64, usedDelta int64) (int64, error) {
	if totalQuota <= 0 || usedDelta <= 0 || paidQuota <= 0 {
		return 0, nil
	}
	gross := decimal.NewFromInt(paidQuota).
		Mul(decimal.NewFromInt(usedDelta)).
		Div(decimal.NewFromInt(totalQuota))
	value, err := MarketplaceFloorWalletQuota(gross)
	if err != nil {
		return 0, err
	}
	if value > paidQuota {
		return paidQuota, nil
	}
	return value, nil
}

// MarketplaceSplitGross 按费率把毛收入拆成卖家释放额与平台手续费：
// release = floor(gross × (1 − fee_rate))，fee = gross − release。
func MarketplaceSplitGross(gross int64, feeRate float64) (release int64, fee int64, err error) {
	if gross <= 0 {
		return 0, 0, nil
	}
	if feeRate < 0 {
		feeRate = 0
	}
	if feeRate > 1 {
		feeRate = 1
	}
	net := decimal.NewFromInt(gross).
		Mul(decimal.NewFromInt(1).Sub(decimal.NewFromFloat(feeRate)))
	value, err := MarketplaceFloorWalletQuota(net)
	if err != nil {
		return 0, 0, err
	}
	release = value
	if release > gross {
		release = gross
	}
	fee = gross - release
	return release, fee, nil
}

// MarketplaceSettlementSplit 按 7.3 计算一次用量结算的卖家释放额与平台手续费。
func MarketplaceSettlementSplit(paidQuota int64, totalQuota int64, usedDelta int64, feeRate float64) (release int64, fee int64, err error) {
	gross, err := MarketplaceGrossForUsage(paidQuota, totalQuota, usedDelta)
	if err != nil {
		return 0, 0, err
	}
	return MarketplaceSplitGross(gross, feeRate)
}

// MarketplaceRefundAmount 按 7.4 的公式计算退款额度。
func MarketplaceRefundAmount(paidQuota int64, remainQuota int64, totalQuota int64) (int64, error) {
	if totalQuota <= 0 || remainQuota <= 0 || paidQuota <= 0 {
		return 0, nil
	}
	refund := decimal.NewFromInt(paidQuota).
		Mul(decimal.NewFromInt(remainQuota)).
		Div(decimal.NewFromInt(totalQuota))
	value, err := MarketplaceFloorWalletQuota(refund)
	if err != nil {
		return 0, err
	}
	if value > paidQuota {
		return paidQuota, nil
	}
	return value, nil
}

// LockMarketplaceSellerBalance 在事务内锁定卖家余额行，不存在时创建零值行。
func LockMarketplaceSellerBalance(tx *gorm.DB, userId int) (*MarketplaceSellerBalance, error) {
	var balance MarketplaceSellerBalance
	err := lockForUpdate(tx).Where("user_id = ?", userId).First(&balance).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
			Create(&MarketplaceSellerBalance{UserId: userId, UpdatedTime: common.GetTimestamp()}).Error; err != nil {
			return nil, err
		}
		if err := lockForUpdate(tx).Where("user_id = ?", userId).First(&balance).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	return &balance, nil
}

// IncreaseUserQuotaInTx 在给定事务内增加用户钱包额度，并把上限校验留在同一条
// UPDATE 里，避免与并发提现竞争。退款与提现必须使用它，否则事务回滚后钱包
// 变动会残留。
func IncreaseUserQuotaInTx(tx *gorm.DB, id int, quota int) error {
	if quota < 0 {
		return errors.New("quota 不能为负数")
	}
	if quota == 0 {
		return nil
	}
	if err := common.ValidateWalletQuota(quota); err != nil {
		return err
	}
	result := tx.Model(&User{}).
		Where("id = ? AND quota <= ?", id, common.MaxWalletQuota-quota).
		Update("quota", gorm.Expr("quota + ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var count int64
	if err := tx.Model(&User{}).Where("id = ?", id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return gorm.ErrRecordNotFound
	}
	return ErrWalletQuotaLimitExceeded
}

// DeductUserQuotaInTx 在给定事务内原子扣减用户钱包额度。
//
// 它是 IncreaseUserQuotaInTx 的对手方，供「扣款必须与建单同时成功或同时失败」的
// 购买路径使用：余额校验与扣减写在同一条 UPDATE 的 WHERE 里，因此两个并发购买
// 不会各自读到旧余额后一起放行；返回 false 表示余额不足（而不是错误）。
//
// 与 TryReserveUserQuota 的区别：后者先改 Redis 缓存再落库，扣款发生在事务之外，
// 进程在「已扣款、未建单」之间退出就会留下扣款无订单。购买路径不能用它，必须用
// 这个函数把扣款纳入建单事务，让回滚自动撤销扣款，从而不需要补偿状态机。
func DeductUserQuotaInTx(tx *gorm.DB, id int, quota int) (bool, error) {
	if quota < 0 {
		return false, errors.New("quota 不能为负数")
	}
	if quota == 0 {
		return true, nil
	}
	if err := common.ValidateWalletQuota(quota); err != nil {
		return false, err
	}
	result := tx.Model(&User{}).
		Where("id = ? AND quota >= ?", id, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

// SyncWalletQuotaCacheDelta 在事务提交后把钱包增量补进 Redis 缓存。
//
// 事务路径以数据库余额为准（DeductUserQuotaInTx），缓存只是读加速：不同步会让
// 缓存在 TTL 内继续报出扣款前的余额。缓存未命中时无需处理，下次读取会从已提交的
// 数据库余额水合，因此这里的失败只是性能问题，不是资金问题。
func SyncWalletQuotaCacheDelta(userId int, delta int) {
	if !common.RedisEnabled || userId <= 0 || delta == 0 {
		return
	}
	if err := cacheIncrUserQuota(userId, int64(delta)); err != nil {
		common.SysLog(common.LogText("failed to sync marketplace wallet delta to user cache: %s", err.Error()))
	}
}

// CachedUserQuota 返回缓存中的钱包余额，第二个返回值表示是否存在可信缓存值。
//
// 批量更新模式下数据库余额可能领先于缓存（增量还在队列里），因此购买路径在做
// 数据库条件扣减之前先用它做一次咨询性判断：缓存说不够就直接拒绝，不必进入事务。
// 它不承担正确性责任——真正的下界由 DeductUserQuotaInTx 的 WHERE 谓词保证。
func CachedUserQuota(userId int) (int, bool) {
	if !common.RedisEnabled || userId <= 0 {
		return 0, false
	}
	quota, err := getUserQuotaCache(userId)
	if err != nil {
		return 0, false
	}
	return quota, true
}

// LockMarketplaceOrder 在事务内锁定订单行并返回最新快照。
// 结清与退款等需要基于最新 pending / remain 计算的路径必须先调用它，
// 否则并发结算会用陈旧快照重复释放或重复退款。
func LockMarketplaceOrder(tx *gorm.DB, orderId int) (*MarketplaceOrder, error) {
	var order MarketplaceOrder
	if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

// SetMarketplaceOrderStatus 更新订单状态与关闭时间；若不是 active → 终态，
// 同时禁用其市场 Token。
func SetMarketplaceOrderStatus(tx *gorm.DB, orderId int, tokenId int, status string) error {
	if err := tx.Model(&MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"status":      status,
			"closed_time": common.GetTimestamp(),
		}).Error; err != nil {
		return err
	}
	if tokenId > 0 {
		return tx.Model(&Token{}).Where("id = ?", tokenId).
			Update("status", common.TokenStatusDisabled).Error
	}
	return nil
}

// AddMarketplaceSellerReleased 累加订单的累计释放额并同步 pending。
// pendingDelta 为负（扣减），releasedDelta 为正（累加）。
func AddMarketplaceSellerReleased(tx *gorm.DB, orderId int, pendingDelta int64, releasedDelta int64) error {
	return tx.Model(&MarketplaceOrder{}).Where("id = ?", orderId).
		Updates(map[string]any{
			"seller_pending":  gorm.Expr("seller_pending + ?", pendingDelta),
			"seller_released": gorm.Expr("seller_released + ?", releasedDelta),
		}).Error
}

// ---------------------------------------------------------------------------
// tokens 模式的逐请求预留言据
// ---------------------------------------------------------------------------

// MarketplaceTokenReservationStatus 是预留言据的状态。
const (
	// MarketplaceTokenReservationReserved 表示预留仍在进行中。
	MarketplaceTokenReservationReserved = "reserved"
	// MarketplaceTokenReservationSettled 表示已按实际用量结算。
	MarketplaceTokenReservationSettled = "settled"
	// MarketplaceTokenReservationReleased 表示请求失败，预留已整笔归还。
	MarketplaceTokenReservationReleased = "released"
	// MarketplaceTokenReservationUnknown means recovery cannot prove whether the
	// upstream was called. Its reserved balance stays locked until reliable usage
	// evidence arrives or an operator resolves the request.
	MarketplaceTokenReservationUnknown = "unknown"

	MarketplaceTokenRequestMaxSeconds      = int64(6 * 60 * 60)
	MarketplaceTokenSettlementGraceSeconds = int64(10 * 60)
)

var ErrMarketplaceTokenReservationOutcomeUnknown = errors.New("marketplace token reservation outcome is unknown")

func MarketplaceTokenReservationExpiry(now int64) int64 {
	if now <= 0 || now > int64(^uint64(0)>>1)-MarketplaceTokenRequestMaxSeconds-MarketplaceTokenSettlementGraceSeconds {
		return 0
	}
	return now + MarketplaceTokenRequestMaxSeconds + MarketplaceTokenSettlementGraceSeconds
}

// MarketplaceTokenReservation 是一次请求在 tokens 订单上的预留言据。
//
// 订单上的 reserved_tokens / used_tokens 是聚合计数，只能回答「一共预留了多少」，
// 无法回答「这笔预留给的是哪一次请求」。缺少这个对应关系时，重放一次结算就会
// 消耗掉另一个并发请求的预留：两个请求各预留 100 后，A 重复 Release(100, 50) 会
// 再扣掉 100 的预留并多记 50 的用量，而守恒式仍然成立，B 随后结算时才发现自己的
// 预留已经不存在了。
//
// UsageId 上的唯一索引让「预留 / 结算 / 归还」三个动作都以请求为单位幂等：
// 重复调用只会看到既有字据并返回同一结果，不会二次调整聚合计数。
type MarketplaceTokenReservation struct {
	Id      int    `json:"id"`
	OrderId int    `json:"order_id" gorm:"index"`
	UsageId string `json:"usage_id" gorm:"type:varchar(64);uniqueIndex"`
	// ReservedTokens 是本次请求预留的 token 上界。
	ReservedTokens int64 `json:"reserved_tokens" gorm:"bigint"`
	// UsedTokens 是本次请求最终结算的实际用量（未结算时为 0）。
	UsedTokens int64 `json:"used_tokens" gorm:"bigint;default:0"`
	// CollectedTokens 是本次请求真正从订单扣到的量（含超出预留的补扣）。
	CollectedTokens   int64  `json:"collected_tokens" gorm:"bigint;default:0"`
	Status            string `json:"status" gorm:"type:varchar(16);index:idx_mkt_token_res_reap,priority:1;default:'reserved'"`
	ExpiresAt         int64  `json:"expires_at" gorm:"bigint;index:idx_mkt_token_res_reap,priority:2"`
	UpstreamStartedAt int64  `json:"upstream_started_at" gorm:"bigint;default:0"`
	CreatedTime       int64  `json:"created_time" gorm:"bigint;default:0"`
	ClosedTime        int64  `json:"closed_time" gorm:"bigint;default:0"`
}

func (MarketplaceTokenReservation) TableName() string {
	return "marketplace_token_reservations"
}

// MarketplaceTokenReserveOutcome 是一次按 usageId 预留的结果。
type MarketplaceTokenReserveOutcome int

const (
	// MarketplaceTokenReserveCreated 表示本次调用新建了预留。
	MarketplaceTokenReserveCreated MarketplaceTokenReserveOutcome = iota
	// MarketplaceTokenReserveReplayed 表示该 usageId 已有预留，本次是幂等重放。
	MarketplaceTokenReserveReplayed
	// MarketplaceTokenReserveInsufficient 表示订单余量不足，未产生任何预留。
	MarketplaceTokenReserveInsufficient
)

// ReserveMarketplaceOrderTokensForUsage 按 usageId 预留 token 并写入字据。
//
// 与 TryReserveMarketplaceOrderTokens 的区别是幂等边界：这里以 usageId 为单位，
// 同一个 usageId 重复预留只会返回既有字据，不会二次扣减订单余额。
//
// 三种结果必须区分清楚：把「余量不足」误报成「已预留」会让一次没有资金来源的
// 请求继续打到上游，而把「幂等重放」误报成「新建」会让失败退款归还双份。
//
// 字据与聚合计数在同一事务内写入，因此不存在「计数加了但没有字据」的中间状态。
func ReserveMarketplaceOrderTokensForUsage(orderId int, usageId string, amount int) (MarketplaceTokenReserveOutcome, error) {
	return ReserveMarketplaceOrderTokensForUsageUntil(orderId, usageId, amount,
		MarketplaceTokenReservationExpiry(common.GetTimestamp()))
}

// ReserveMarketplaceOrderTokensForUsageUntil writes the request's bounded
// recovery deadline with the reservation. The upstream request deadline is six
// hours; the extra ten minutes are reserved for billing settlement.
func ReserveMarketplaceOrderTokensForUsageUntil(orderId int, usageId string, amount int, expiresAt int64) (MarketplaceTokenReserveOutcome, error) {
	if amount < 0 {
		return MarketplaceTokenReserveInsufficient, errors.New("amount 不能为负数")
	}
	if usageId == "" {
		return MarketplaceTokenReserveInsufficient, errors.New("usage id 不能为空")
	}
	if expiresAt <= common.GetTimestamp() {
		return MarketplaceTokenReserveInsufficient, errors.New("marketplace token reservation expiry must be in the future")
	}
	if amount == 0 {
		return MarketplaceTokenReserveReplayed, nil
	}
	outcome := MarketplaceTokenReserveInsufficient
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing MarketplaceTokenReservation
		findErr := tx.Where("usage_id = ?", usageId).First(&existing).Error
		if findErr == nil {
			if existing.OrderId != orderId || existing.ReservedTokens != int64(amount) {
				return errors.New("marketplace token usage id was replayed with a different order or reservation")
			}
			// 同一请求重复预留：它是幂等重放，不是新的预留。
			outcome = MarketplaceTokenReserveReplayed
			return nil
		}
		if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", orderId).First(&order).Error; err != nil {
			return err
		}
		if order.Status != constant.MarketplaceOrderStatusActive ||
			MarketplaceOrderMode(&order) != constant.MarketplacePackageModeTokens {
			// 订单已不可服务：按余量不足处理，调用方据此拒绝请求。
			return nil
		}
		result := tx.Model(&MarketplaceOrder{}).
			Where("id = ? AND status = ? AND remaining_tokens >= ?",
				orderId, constant.MarketplaceOrderStatusActive, amount).
			Updates(map[string]any{
				"remaining_tokens": gorm.Expr("remaining_tokens - ?", amount),
				"reserved_tokens":  gorm.Expr("reserved_tokens + ?", amount),
				"reserved_at": gorm.Expr("CASE WHEN reserved_tokens = 0 THEN ? ELSE reserved_at END",
					common.GetTimestamp()),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			// 余量不足：不写字据，结果保持 Insufficient。
			return nil
		}
		// 唯一索引是并发下的最终保证：两个同 usageId 的请求同时走到这里时，
		// 只有一个能插入成功，另一个会撞约束并整笔回滚（含上面的计数调整）。
		if err := tx.Create(&MarketplaceTokenReservation{
			OrderId:        orderId,
			UsageId:        usageId,
			ReservedTokens: int64(amount),
			Status:         MarketplaceTokenReservationReserved,
			ExpiresAt:      expiresAt,
			CreatedTime:    common.GetTimestamp(),
		}).Error; err != nil {
			return err
		}
		outcome = MarketplaceTokenReserveCreated
		return nil
	})
	if err != nil {
		return MarketplaceTokenReserveInsufficient, err
	}
	return outcome, nil
}

// MarkMarketplaceTokenReservationUpstreamStarted persists the point after which
// a process crash cannot safely be treated as an unused request.
func MarkMarketplaceTokenReservationUpstreamStarted(usageId string, at int64) error {
	if usageId == "" || at <= 0 {
		return errors.New("invalid marketplace usage start marker")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var reservation MarketplaceTokenReservation
		if err := lockForUpdate(tx).Where("usage_id = ?", usageId).First(&reservation).Error; err != nil {
			return err
		}
		if reservation.Status != MarketplaceTokenReservationReserved {
			return ErrMarketplaceTokenReservationOutcomeUnknown
		}
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", reservation.OrderId).First(&order).Error; err != nil {
			return err
		}
		if order.Status != constant.MarketplaceOrderStatusActive {
			return errors.New("marketplace order stopped admitting new requests")
		}
		if reservation.UpstreamStartedAt != 0 {
			return nil
		}
		result := tx.Model(&MarketplaceTokenReservation{}).
			Where("id = ? AND status = ? AND upstream_started_at = 0", reservation.Id, MarketplaceTokenReservationReserved).
			Update("upstream_started_at", at)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrMarketplaceTokenReservationOutcomeUnknown
		}
		return nil
	})
}

// SettleMarketplaceOrderTokensForUsage 按 usageId 结算一次预留。
//
// 幂等：字据已是 settled/released 时直接返回既有结果，不再调整聚合计数。因此
// 重复回调、重放结算和乱序任务都不会二次扣减，也不会吃掉别的请求的预留。
//
// used 是本次请求的实际归一化用量；超过预留的部分最多从订单余量补扣，仍不足的
// 部分通过 shortfall 返回，由调用方审计，绝不使订单计数为负。
func SettleMarketplaceOrderTokensForUsage(usageId string, used int) (shortfall int, err error) {
	if usageId == "" {
		return 0, errors.New("usage id 不能为空")
	}
	if used < 0 {
		return 0, fmt.Errorf("%w: negative used tokens %d", ErrMarketplaceSettlementInput, used)
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var reservation MarketplaceTokenReservation
		if err := lockForUpdate(tx).Where("usage_id = ?", usageId).First(&reservation).Error; err != nil {
			return err
		}
		if reservation.Status != MarketplaceTokenReservationReserved &&
			reservation.Status != MarketplaceTokenReservationUnknown {
			// 已经结算或归还过：重放不改变任何计数。
			shortfall = int(max(reservation.UsedTokens-reservation.CollectedTokens, 0))
			return nil
		}
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", reservation.OrderId).First(&order).Error; err != nil {
			return err
		}
		if int64(reservation.ReservedTokens) > order.ReservedTokens {
			return fmt.Errorf("字据预留量 %d 超过订单已预留量 %d", reservation.ReservedTokens, order.ReservedTokens)
		}
		reserved := int(reservation.ReservedTokens)
		extra := max(used-reserved, 0)
		if int64(extra) > order.RemainingTokens {
			shortfall = extra - int(order.RemainingTokens)
			extra = int(order.RemainingTokens)
		}
		collected := min(used, reserved) + extra
		returned := reserved - min(used, reserved)
		result := tx.Model(&MarketplaceOrder{}).
			Where("id = ? AND reserved_tokens >= ? AND remaining_tokens >= ?", order.Id, reserved, extra).
			Updates(map[string]any{
				"reserved_tokens":  gorm.Expr("reserved_tokens - ?", reserved),
				"used_tokens":      gorm.Expr("used_tokens + ?", collected),
				"remaining_tokens": gorm.Expr("remaining_tokens + ? - ?", returned, extra),
				"reserved_at":      gorm.Expr("CASE WHEN reserved_tokens - ? = 0 THEN 0 ELSE reserved_at END", reserved),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("市场订单 token 结算失败：预留量或剩余量已被并发修改")
		}
		result = tx.Model(&MarketplaceTokenReservation{}).
			Where("id = ? AND status IN ?", reservation.Id,
				[]string{MarketplaceTokenReservationReserved, MarketplaceTokenReservationUnknown}).
			Updates(map[string]any{
				"status":           MarketplaceTokenReservationSettled,
				"used_tokens":      used,
				"collected_tokens": collected,
				"closed_time":      common.GetTimestamp(),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("marketplace token reservation changed before settlement")
		}
		updated, err := getMarketplaceOrderTx(tx, order.Id)
		if err != nil {
			return err
		}
		if !MarketplaceTokenOrderBalanced(updated) {
			return fmt.Errorf("市场订单 %d 的 token 守恒不变式被破坏: total=%d remaining=%d reserved=%d used=%d",
				order.Id, updated.TotalTokens, updated.RemainingTokens, updated.ReservedTokens, updated.UsedTokens)
		}
		return nil
	})
	return shortfall, err
}

// ReleaseMarketplaceOrderTokensForUsage 按 usageId 整笔归还一次预留（请求失败）。
//
// 幂等：字据已结算或已归还时不做任何调整，因此失败退款不会被重复执行，也不会
// 影响另一个并发请求的预留。
func ReleaseMarketplaceOrderTokensForUsage(usageId string) error {
	if usageId == "" {
		return errors.New("usage id 不能为空")
	}
	unknownOutcome := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var reservation MarketplaceTokenReservation
		if err := lockForUpdate(tx).Where("usage_id = ?", usageId).First(&reservation).Error; err != nil {
			return err
		}
		if reservation.Status == MarketplaceTokenReservationUnknown {
			unknownOutcome = true
			return nil
		}
		if reservation.Status != MarketplaceTokenReservationReserved {
			return nil
		}
		if reservation.UpstreamStartedAt > 0 {
			result := tx.Model(&MarketplaceTokenReservation{}).
				Where("id = ? AND status = ?", reservation.Id, MarketplaceTokenReservationReserved).
				Updates(map[string]any{
					"status":      MarketplaceTokenReservationUnknown,
					"closed_time": common.GetTimestamp(),
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("marketplace token reservation changed during failure recovery")
			}
			unknownOutcome = true
			return nil
		}
		var order MarketplaceOrder
		if err := lockForUpdate(tx).Where("id = ?", reservation.OrderId).First(&order).Error; err != nil {
			return err
		}
		amount := reservation.ReservedTokens
		if amount > order.ReservedTokens {
			return fmt.Errorf("字据预留量 %d 超过订单已预留量 %d", amount, order.ReservedTokens)
		}
		result := tx.Model(&MarketplaceOrder{}).
			Where("id = ? AND reserved_tokens >= ?", order.Id, amount).
			Updates(map[string]any{
				"reserved_tokens":  gorm.Expr("reserved_tokens - ?", amount),
				"remaining_tokens": gorm.Expr("remaining_tokens + ?", amount),
				"reserved_at":      gorm.Expr("CASE WHEN reserved_tokens - ? = 0 THEN 0 ELSE reserved_at END", amount),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("市场订单 token 归还失败：预留量已被并发修改")
		}
		result = tx.Model(&MarketplaceTokenReservation{}).
			Where("id = ? AND status = ?", reservation.Id, MarketplaceTokenReservationReserved).
			Updates(map[string]any{
				"status":      MarketplaceTokenReservationReleased,
				"closed_time": common.GetTimestamp(),
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("marketplace token reservation changed before release")
		}
		updated, err := getMarketplaceOrderTx(tx, order.Id)
		if err != nil {
			return err
		}
		if !MarketplaceTokenOrderBalanced(updated) {
			return fmt.Errorf("市场订单 %d 的 token 守恒不变式被破坏: total=%d remaining=%d reserved=%d used=%d",
				order.Id, updated.TotalTokens, updated.RemainingTokens, updated.ReservedTokens, updated.UsedTokens)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if unknownOutcome {
		return ErrMarketplaceTokenReservationOutcomeUnknown
	}
	return nil
}

// MarkMarketplaceTimeOrdersStoppedAt 把挂单下所有 active 的 time 订单标记为「自 at
// 起停止计费」。
//
// 挂单被暂停/封禁/投诉时调用：时间套餐按实际可服务秒数确认收入，因此停服时刻必须
// 落库，否则维护任务无法区分「两次运行之间的可服务段」与「暂停段」。已在停止状态
// 的订单保留最早的那一刻，避免重复暂停把停止点推迟。
func MarkMarketplaceTimeOrdersStoppedAt(tx *gorm.DB, listingId int, at int64) error {
	if listingId <= 0 || at <= 0 {
		return nil
	}
	return tx.Model(&MarketplaceOrder{}).
		Where("listing_id = ? AND mode = ? AND status = ? AND accrual_stopped_at = 0",
			listingId, constant.MarketplacePackageModeTime, constant.MarketplaceOrderStatusActive).
		Update("accrual_stopped_at", at).Error
}

// MarkMarketplaceTimeOrdersResumedAt 把挂单下所有 active 的 time 订单标记为
// 「自 at 起恢复计费」。
//
// 与停止标记配对：两者一起界定必须排除的暂停区间。已恢复过的订单保留最早的恢复
// 时刻，避免重复激活把恢复点推迟。
func MarkMarketplaceTimeOrdersResumedAt(tx *gorm.DB, listingId int, at int64) error {
	if listingId <= 0 || at <= 0 {
		return nil
	}
	return tx.Model(&MarketplaceOrder{}).
		Where("listing_id = ? AND mode = ? AND status = ? AND accrual_stopped_at > 0 AND accrual_resumed_at = 0",
			listingId, constant.MarketplacePackageModeTime, constant.MarketplaceOrderStatusActive).
		Update("accrual_resumed_at", at).Error
}

// ClearMarketplaceTimeOrderAccrualPause 在订单的暂停区间已经结算完毕后清除两个标记。
//
// 只有推进逻辑已经按这两个时刻切分过区间后才能调用：清除表示「这段暂停已经计入
// 历史」，之后再暂停会写入新的一组时刻。
func ClearMarketplaceTimeOrderAccrualPause(tx *gorm.DB, orderId int) error {
	if orderId <= 0 {
		return nil
	}
	return tx.Model(&MarketplaceOrder{}).
		Where("id = ? AND mode = ?", orderId, constant.MarketplacePackageModeTime).
		Updates(map[string]any{"accrual_stopped_at": 0, "accrual_resumed_at": 0}).Error
}
