package model

import (
	"errors"
	"fmt"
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
	Id           int     `json:"id"`
	SellerId     int     `json:"seller_id" gorm:"index"`
	ChannelId    int     `json:"channel_id" gorm:"uniqueIndex"`
	Title        string  `json:"title" gorm:"type:varchar(128)"`
	Description  string  `json:"description" gorm:"type:text"`
	UpstreamMode string  `json:"upstream_mode" gorm:"type:varchar(16);default:'official'"`
	Models       string  `json:"models" gorm:"type:text"`
	Packages     string  `json:"packages" gorm:"type:text"`
	Status       string  `json:"status" gorm:"type:varchar(32);index;default:'draft'"`
	FeeRate      float64 `json:"fee_rate" gorm:"type:decimal(10,6);default:0"`
	PausedTime   int64   `json:"paused_time" gorm:"bigint;default:0"`
	Stats        string  `json:"stats" gorm:"type:text"`
	CreatedTime  int64   `json:"created_time" gorm:"bigint"`
	UpdatedTime  int64   `json:"updated_time" gorm:"bigint"`
}

func (MarketplaceListing) TableName() string {
	return "marketplace_listings"
}

// MarketplaceOrder 是买家购买一个套餐产生的订单。它持有余额、定价快照与卖家待释放收入。
type MarketplaceOrder struct {
	Id              int     `json:"id"`
	ListingId       int     `json:"listing_id" gorm:"index"`
	BuyerId         int     `json:"buyer_id" gorm:"index"`
	SellerId        int     `json:"seller_id" gorm:"index"`
	TokenId         int     `json:"token_id" gorm:"uniqueIndex"`
	PackageSnapshot string  `json:"package_snapshot" gorm:"type:text"`
	ModelsSnapshot  string  `json:"models_snapshot" gorm:"type:text"`
	TotalQuota      int64   `json:"total_quota" gorm:"bigint"`
	RemainQuota     int64   `json:"remain_quota" gorm:"bigint"`
	UsedQuota       int64   `json:"used_quota" gorm:"bigint;default:0"`
	PaidQuota       int64   `json:"paid_quota" gorm:"bigint;default:0"`
	FeeRate         float64 `json:"fee_rate" gorm:"type:decimal(10,6);default:0"`
	SellerPending   int64   `json:"seller_pending" gorm:"bigint;default:0"`
	SellerReleased  int64   `json:"seller_released" gorm:"bigint;default:0"`
	Status          string  `json:"status" gorm:"type:varchar(32);index;default:'active'"`
	ConsentTime     int64   `json:"consent_time" gorm:"bigint;default:0"`
	CreatedTime     int64   `json:"created_time" gorm:"bigint"`
	ExpiredTime     int64   `json:"expired_time" gorm:"bigint;default:0"`
	ClosedTime      int64   `json:"closed_time" gorm:"bigint;default:0"`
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
	Id           int     `json:"id"`
	OrderId      int     `json:"order_id" gorm:"index"`
	ListingId    int     `json:"listing_id" gorm:"index"`
	BuyerId      int     `json:"buyer_id" gorm:"index"`
	SellerId     int     `json:"seller_id" gorm:"index"`
	Reason       string  `json:"reason" gorm:"type:varchar(512)"`
	Status       string  `json:"status" gorm:"type:varchar(16);index;default:'open'"`
	RefundRate   float64 `json:"refund_rate" gorm:"type:decimal(10,6);default:0"`
	Resolution   string  `json:"resolution" gorm:"type:varchar(512)"`
	RefundQuota  int64   `json:"refund_quota" gorm:"bigint;default:0"`
	ResolverId   int64   `json:"resolver_id" gorm:"bigint;default:0"`
	CreatedTime  int64   `json:"created_time" gorm:"bigint"`
	ResolvedTime int64   `json:"resolved_time" gorm:"bigint;default:0"`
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

// MarketplacePackage 是挂单中一个可购买套餐，quota 与 price 都是平台额度单位。
type MarketplacePackage struct {
	Id              string `json:"id"`
	Quota           int64  `json:"quota"`
	DurationSeconds int64  `json:"duration_seconds"`
	Price           int64  `json:"price"`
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

// ListingPackageLimits 是套餐校验时使用的平台上限。
type ListingPackageLimits struct {
	MaxQuota           int64
	MaxDurationSeconds int64
}

// NormalizeListingPackages 校验并规范化套餐列表：ID 唯一非空、额度/时长/售价在平台上限内。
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
		if item.Price < 0 {
			return nil, fmt.Errorf("套餐 %s 的售价不能为负", id)
		}
		normalized = append(normalized, item)
	}
	return normalized, nil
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
