package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// marketplaceTextQuota 按订单快照的单价计算本次请求的额度：
// prompt tokens 按 input_price，completion tokens 按 output_price。
//
// 缓存、图片、音频、推理 token 全部按普通输入 token 计价，不给任何折扣（D6）；
// 也不使用分组倍率（D5）。所有 quota 换算经 common.QuotaFromDecimalChecked。
func marketplaceTextQuota(relayInfo *relaycommon.RelayInfo, summary *textQuotaSummary) int {
	quotaPerUnit := common.QuotaPerUnit
	priceRatio := 1.0
	if relayInfo.MarketplaceSnapshotVersion >= 2 {
		quotaPerUnit = relayInfo.MarketplaceQuotaPerUnit
		priceRatio = relayInfo.MarketplacePriceRatio
	}
	inputRate := decimal.NewFromFloat(
		relayInfo.MarketplaceInputPrice / 1_000_000 * quotaPerUnit,
	)
	outputRate := decimal.NewFromFloat(
		relayInfo.MarketplaceOutputPrice / 1_000_000 * quotaPerUnit,
	)
	prompt := decimal.NewFromInt(int64(max(summary.PromptTokens, 0))).Mul(inputRate)
	completion := decimal.NewFromInt(int64(max(summary.CompletionTokens, 0))).Mul(outputRate)
	quota, clamp := common.QuotaFromDecimalChecked(prompt.Add(completion).Mul(decimal.NewFromFloat(priceRatio)))
	noteQuotaClamp(relayInfo, clamp)
	if quota < 0 {
		// 防御性兜底：负额度会变成贷记，绝不能进入结算。
		return 0
	}
	return quota
}

// SettleMarketplaceOrderUsage 是按套餐模式分派的结算入口。
//
// 三种模式结算的量纲不同，绝不能混用：
//
//	quota  按本次的金额用量增量释放（7.3，legacy）
//	tokens 按订单累计已用 token 的累计目标释放（G = floor(P × U / T)）
//	time   按订单累计可服务秒数的累计目标释放（G = floor(P × min(S, D) / D)）
//
// token 与时间模式都从订单自身的累计计数器（UsedTokens / ServedSeconds）读取
// 进度，而不是接受调用方传入的数量：调用方手上往往只有金额额度或本次增量，
// 把它们当成 token 或秒数会直接把卖家的收入算错，而且错得没有痕迹。计数器由
// 各自的结算路径（ReleaseMarketplaceOrderTokens / AccrueMarketplaceServedSeconds）
// 统一维护，这里只负责把进度换成钱。
//
// 每次只入账「本次累计目标 − 订单已入账的累计毛收入」的差额，因此重复调用、
// 乱序调用与进程重启都不会重复记账；差额为 0 时是纯粹的 no-op。
//
// 结算量越界（负数、超过套餐总量、损坏快照）一律返回错误且不写任何账，
// 由调用方记录告警，而不是按一个猜出来的数字入账。
func SettleMarketplaceOrderUsage(orderId int, usedQuotaDelta int) error {
	if orderId <= 0 {
		return nil
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		return settleMarketplaceOrderUsageInTx(tx, orderId, usedQuotaDelta)
	})
}

// SettleMarketplaceOrderUsageInTx 是 SettleMarketplaceOrderUsage 的事务内版本。
//
// 到期、退款与自动关闭等路径必须在自己的事务里同时完成「推进进度 + 确认收入 +
// 退款」，因此不能调用会另开事务的公开入口：嵌套事务在外层持有订单行锁时会自锁，
// 或让两部分记账无法一起回滚。调用方负责持有订单行锁。
func SettleMarketplaceOrderUsageInTx(tx *gorm.DB, orderId int, usedQuotaDelta int) error {
	if orderId <= 0 {
		return nil
	}
	return settleMarketplaceOrderUsageInTx(tx, orderId, usedQuotaDelta)
}

func settleMarketplaceOrderUsageInTx(tx *gorm.DB, orderId int, usedQuotaDelta int) error {
	order, err := model.LockMarketplaceOrder(tx, orderId)
	if err != nil {
		return err
	}
	// 已关闭订单的收入已经结清，不再按用量调整（退款另有专门路径）。
	if order.Status != constant.MarketplaceOrderStatusActive &&
		order.Status != constant.MarketplaceOrderStatusSettlingRefund &&
		order.Status != constant.MarketplaceOrderStatusSettlingExpired {
		return nil
	}
	mode := model.MarketplaceOrderMode(order)
	var (
		consumed     int64
		packageTotal int64
	)
	switch mode {
	case constant.MarketplacePackageModeTokens:
		consumed = order.UsedTokens
		packageTotal = order.TotalTokens
	case constant.MarketplacePackageModeTime:
		consumed = order.ServedSeconds
		packageTotal = model.MarketplaceOrderDurationSeconds(order)
	default:
		// quota 模式仍走原有的按增量比例结算路径，并在余额耗尽时结清订单。
		if err := settleQuotaModeUsage(tx, order, usedQuotaDelta); err != nil {
			return err
		}
		if order.RemainQuota <= 0 {
			// 余额耗尽即终态：结清剩余 pending 并禁用市场 Token，否则订单会
			// 停留在 active，买家还能继续用一张已经没有余额的密钥。
			return closeMarketplaceOrder(tx, order, constant.MarketplaceOrderStatusExhausted)
		}
		return nil
	}
	plan, err := model.PlanMarketplaceSettlement(
		mode, order.PaidQuota, packageTotal, consumed, order.RealizedGross, order.FeeRate)
	if err != nil {
		return err
	}
	if plan.Release <= 0 && plan.Fee <= 0 {
		return nil
	}
	// 先按「结算前的累计目标」做条件累加，再释放收入：若并发或重放的结算
	// 已经推进过 realized_gross，这里的比较失败，本次不记账也不释放，
	// 避免把同一笔增量入账两次。
	booked, err := model.AddMarketplaceOrderRealizedGrossFrom(
		tx, order.Id, order.RealizedGross, plan.Release+plan.Fee)
	if err != nil {
		return err
	}
	if !booked {
		return nil
	}
	if err := releaseMarketplaceIncome(tx, order, plan.Release, plan.Fee); err != nil {
		return err
	}
	// Fully consumed: settle the remaining pending and close the order so the
	// buyer's dedicated key stops working. Tokens are exhausted when they run
	// out; a time order closes at its own expiry instead, which the expiry task
	// handles by calling this same settlement path.
	if order.Status == constant.MarketplaceOrderStatusActive &&
		mode == constant.MarketplacePackageModeTokens && packageTotal > 0 && consumed >= packageTotal {
		return closeMarketplaceOrder(tx, order, constant.MarketplaceOrderStatusExhausted)
	}
	return nil
}

// settleQuotaModeUsage 保留 legacy 额度模式的按用量比例结算语义。
func settleQuotaModeUsage(tx *gorm.DB, order *model.MarketplaceOrder, usedQuota int) error {
	if usedQuota < 0 {
		return reverseMarketplaceSellerIncome(tx, order, -usedQuota)
	}
	if usedQuota == 0 {
		return nil
	}
	gross, err := model.MarketplaceGrossForUsage(order.PaidQuota, order.TotalQuota, int64(usedQuota))
	if err != nil {
		return err
	}
	if gross > order.SellerPending {
		gross = order.SellerPending
	}
	release, fee, err := model.MarketplaceSplitGross(gross, order.FeeRate)
	if err != nil {
		return err
	}
	return releaseMarketplaceIncome(tx, order, release, fee)
}

// SettleMarketplaceSeller 在买家用量结算后释放卖家收入。
//
// 按 7.3：
//
//	gross_i   = floor(paid_quota × used_i / total_quota)
//	release_i = floor(gross_i × (1 − fee_rate))
//	fee_i     = gross_i − release_i
//
// 释放与手续费在同一事务内写入账本流水并更新卖家余额：pending 减少 gross_i，
// available 增加 release_i，毛利中未释放的部分即平台手续费。
//
// 订单行在整个计算期间持有 FOR UPDATE 锁，因此并发的两次结算不会各自用陈旧
// 快照重复释放同一笔收入。订单余额耗尽时，同一事务内按同一费率一次结清剩余
// pending、置订单为 exhausted 并禁用市场 Token。
//
// usedQuota 可以为负：任务型计费在失败退款或差额下修时传入负值，此时按同一
// 公式反向冲回已释放的卖家收入（见 reverseMarketplaceSellerIncome）。
func SettleMarketplaceSeller(orderId int, usedQuota int) error {
	if orderId <= 0 || usedQuota == 0 {
		return nil
	}
	return model.DB.Transaction(func(tx *gorm.DB) error {
		order, err := model.LockMarketplaceOrder(tx, orderId)
		if err != nil {
			return err
		}
		// 已关闭的订单其收入已经结清，不再按用量调整（退款另有专门路径）。
		if order.Status != constant.MarketplaceOrderStatusActive {
			return nil
		}
		if usedQuota < 0 {
			return reverseMarketplaceSellerIncome(tx, order, -usedQuota)
		}

		gross, err := model.MarketplaceGrossForUsage(order.PaidQuota, order.TotalQuota, int64(usedQuota))
		if err != nil {
			return err
		}
		// 释放额不能超过订单剩余 pending：跨多个请求累计的 gross 不会超过 paid，
		// 因此正常情况下这里的截断不会触发，仅作为防御。
		if gross > order.SellerPending {
			gross = order.SellerPending
		}
		release, fee, err := model.MarketplaceSplitGross(gross, order.FeeRate)
		if err != nil {
			return err
		}
		if err := releaseMarketplaceIncome(tx, order, release, fee); err != nil {
			return err
		}
		if order.RemainQuota <= 0 {
			return closeMarketplaceOrder(tx, order, constant.MarketplaceOrderStatusExhausted)
		}
		return nil
	})
}

// marketplaceIncomeHoldUntil 返回本次释放的冻结截止时间，0 表示立即可提现。
//
// 只有 custom 挂单的释放进入冻结期（C3）：custom 上游的用量由本地计数得出，
// 需要给买家投诉与探针留出发现异常的时间窗，因此先冻结再解冻。官方挂单的
// 用量来自上游计费响应，立即可提。
//
// custom_hold_seconds <= 0 视为不冻结：配置成非正数时若仍写入 hold_until，
// 卖家资金会被永久锁死，这里选择让错误的配置退化为「不冻结」。
func marketplaceIncomeHoldUntil(tx *gorm.DB, order *model.MarketplaceOrder) (int64, error) {
	upstreamMode := order.UpstreamModeSnapshot
	if order.SnapshotVersion == 0 {
		var listing model.MarketplaceListing
		err := tx.Select("id", "upstream_mode").Where("id = ?", order.ListingId).First(&listing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		upstreamMode = listing.UpstreamMode
	} else if (order.SnapshotVersion < 1 || order.SnapshotVersion > 3) || (upstreamMode != constant.MarketplaceUpstreamModeOfficial && upstreamMode != constant.MarketplaceUpstreamModeCustom) {
		return 0, errors.New("invalid marketplace upstream mode snapshot")
	}
	if upstreamMode != constant.MarketplaceUpstreamModeCustom {
		return 0, nil
	}
	holdSeconds := marketplace_setting.GetMarketplaceSetting().CustomHoldSeconds
	if holdSeconds <= 0 {
		return 0, nil
	}
	return common.GetTimestamp() + holdSeconds, nil
}

// releaseMarketplaceIncome 在已持有订单行锁的事务内扣减 pending、写入
// release/fee 流水并累加累计释放额。
//
// custom 挂单的 release 流水带 hold_until，这笔额度先进入卖家余额的 held，
// 到期后由解冻任务转回 available（见 model.UnfreezeMarketplaceHeld）。
func releaseMarketplaceIncome(tx *gorm.DB, order *model.MarketplaceOrder, release int64, fee int64) error {
	if release <= 0 && fee <= 0 {
		return nil
	}
	holdUntil, err := marketplaceIncomeHoldUntil(tx, order)
	if err != nil {
		return err
	}
	if err := model.AddMarketplaceSellerReleased(tx, order.Id, -(release + fee), release); err != nil {
		return err
	}
	if release > 0 {
		if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
			UserId: order.SellerId, OrderId: order.Id,
			Type: constant.MarketplaceLedgerTypeRelease, Amount: -release,
			HoldUntil: holdUntil,
		}); err != nil {
			return err
		}
	}
	if fee > 0 {
		if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
			UserId: order.SellerId, OrderId: order.Id,
			Type: constant.MarketplaceLedgerTypeFee, Amount: -fee,
		}); err != nil {
			return err
		}
	}
	return nil
}

// reverseMarketplaceSellerIncome 在任务失败退款或差额下修时冲回已释放的卖家收入。
//
// 冲回必须与正向释放严格对称，否则 settle(+u) 后 settle(−u) 无法回到原状态：
// gross 用同一公式由 reversedQuota 重新算出，再受「本订单尚未归属卖家的额度池」
// paid − pending 约束。这个上界同时覆盖了两侧：它不允许冲回从未释放过的收入
// （released 为 0 时是 no-op），也不允许重复冲回同一笔手续费。
//
// release 另受累计释放额限制并向下取整，差额由 fee 吸收，因此
// paid = pending + released + Σfee 始终成立，released 与 pending 都不会变负。
//
// 冲回从 available 扣，不足时允许 available 变负：这样卖家无法通过
// 「先提现、再让任务失败」套取已释放的收入，而负余额会让后续提现被拒绝（7.4）。
//
// 被冲回的 release 可能还在冻结期内，此时额度在 held 而不在 available。冲回
// 必须先把这部分解冻，否则扣减只落在 available 上，held 会留下一笔永远解不
// 掉的死钱（它的 release 流水已经被这笔冲回抵消）。因此这里按需解冻，且只
// 解冻要冲回的额度。
//
// 调用方必须已持有订单行锁。
func reverseMarketplaceSellerIncome(tx *gorm.DB, order *model.MarketplaceOrder, reversedQuota int) error {
	gross, err := model.MarketplaceGrossForUsage(order.PaidQuota, order.TotalQuota, int64(reversedQuota))
	if err != nil {
		return err
	}
	if pool := order.PaidQuota - order.SellerPending; gross > pool {
		gross = pool
	}
	if gross <= 0 {
		return nil
	}
	release, _, err := model.MarketplaceSplitGross(gross, order.FeeRate)
	if err != nil {
		return err
	}
	if release > order.SellerReleased {
		release = order.SellerReleased
	}
	fee := gross - release
	if err := model.AddMarketplaceSellerReleased(tx, order.Id, gross, -release); err != nil {
		return err
	}
	if release > 0 {
		if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
			UserId: order.SellerId, OrderId: order.Id,
			Type: constant.MarketplaceLedgerTypeRelease, Amount: release,
		}); err != nil {
			return err
		}
	}
	if fee > 0 {
		if err := model.AppendMarketplaceLedger(tx, model.MarketplaceLedgerEntry{
			UserId: order.SellerId, OrderId: order.Id,
			Type: constant.MarketplaceLedgerTypeFee, Amount: fee,
		}); err != nil {
			return err
		}
	}
	return nil
}

// closeMarketplaceOrder 结清订单：按同一费率释放剩余 pending，置终态并禁用市场 Token。
// 调用方必须已持有订单行锁，且在调用前已释放过本轮用量对应的收入。
//
// pending 必须重新读取：调用方在本次事务里已经扣减过一轮 release/fee，
// 用事务开头读到的快照会把这部分再释放一次（pending 变负、released 翻倍）。
func closeMarketplaceOrder(tx *gorm.DB, order *model.MarketplaceOrder, status string) error {
	current, err := model.LockMarketplaceOrder(tx, order.Id)
	if err != nil {
		return err
	}
	remaining := max(current.SellerPending, 0)
	release, fee, err := model.MarketplaceSplitGross(remaining, current.FeeRate)
	if err != nil {
		return err
	}
	if err := releaseMarketplaceIncome(tx, current, release, fee); err != nil {
		return err
	}
	if err := model.SetMarketplaceOrderStatus(tx, current.Id, current.TokenId, status); err != nil {
		return err
	}
	// 让调用方看到结清后的余额，避免后续逻辑使用陈旧快照。
	order.SellerPending = 0
	order.SellerReleased = current.SellerReleased + release
	order.Status = status
	return nil
}

// CheckAndSendMarketplaceOrderQuotaNotify 在订单余额首次跌破 10% 时给买家发一次通知。
// 市场订单不发送钱包余额通知，因为买家钱包在购买后不再变化（D2）。
func CheckAndSendMarketplaceOrderQuotaNotify(relayInfo *relaycommon.RelayInfo) {
	if relayInfo == nil || relayInfo.MarketplaceOrderId == 0 {
		return
	}
	order, err := model.GetMarketplaceOrderById(relayInfo.MarketplaceOrderId)
	if err != nil || order.TotalQuota <= 0 {
		return
	}
	if order.RemainQuota*10 > order.TotalQuota {
		return
	}
	// 只在跨过阈值的那个请求上通知：本次扣费前还在阈值之上。
	if order.RemainQuota+int64(relayInfo.FinalPreConsumedQuota)*10 > order.TotalQuota {
		return
	}
	remaining := order.RemainQuota
	userEmail := relayInfo.UserEmail
	userSetting := relayInfo.UserSetting
	buyerId := order.BuyerId
	gopool.Go(func() {
		prompt := "您的市场订单额度即将用尽"
		content := "{{value}}，剩余额度：{{value}}，请及时购买新的套餐。"
		values := []any{prompt, logger.FormatQuota(int(remaining))}
		if err := NotifyUser(buyerId, userEmail, userSetting,
			dto.NewNotify(dto.NotifyTypeQuotaExceed, prompt, content, values)); err != nil {
			common.SysError("failed to send marketplace quota notify: " + err.Error())
		}
	})
}

// MarketplaceSettingsUpdate 是市场配置的可选更新字段；nil 表示保持不变。
type MarketplaceSettingsUpdate struct {
	Enabled                   *bool
	PurchasesEnabled          *bool
	FeeRate                   *float64
	PauseRefundAfterSeconds   *int64
	MaxListingsPerSeller      *int
	MaxPackageDurationSeconds *int64
	MaxPackageQuota           *int64
	MaxPackageTokens          *int64
	// MaxPackageRequestsPerMinute / MaxPackageMaxConcurrency 是 time 套餐的
	// 每订单限速与并发上限，必须为正。
	MaxPackageRequestsPerMinute *int
	MaxPackageMaxConcurrency    *int
	CustomEnabled               *bool
	CustomHoldSeconds           *int64
	CustomRequireReview         *bool
	CustomSellerRequireEmail    *bool
	CustomSellerMinAccountAge   *int64
	CustomProbeIntervalSeconds  *int64
	// CustomChannelUsageDeviationThreshold 是 custom 渠道本地计数与上游 usage 的
	// 偏差告警阈值，取值 [0,1]（C2）。
	CustomChannelUsageDeviationThreshold *float64
	CustomChannelQPSLimit                *int
	CustomChannelConcurrencyLimit        *int
	CustomChannelDailyRequestAlert       *int64
}

// UpdateMarketplaceSettings 校验并写入市场运营配置。
// 非法值直接拒绝：费率必须在 [0,1]，各类上限必须为正。
func UpdateMarketplaceSettings(update MarketplaceSettingsUpdate) error {
	settings := marketplace_setting.GetMarketplaceSetting()
	if update.FeeRate != nil {
		if *update.FeeRate < 0 || *update.FeeRate > 1 {
			return fmt.Errorf("平台费率必须在 0 到 1 之间")
		}
	}
	if update.MaxListingsPerSeller != nil && *update.MaxListingsPerSeller <= 0 {
		return fmt.Errorf("挂单数量上限必须大于 0")
	}
	if update.MaxPackageQuota != nil && *update.MaxPackageQuota <= 0 {
		return fmt.Errorf("套餐额度上限必须大于 0")
	}
	if update.MaxPackageDurationSeconds != nil && *update.MaxPackageDurationSeconds <= 0 {
		return fmt.Errorf("套餐有效期上限必须大于 0")
	}
	if update.MaxPackageTokens != nil && *update.MaxPackageTokens <= 0 {
		return fmt.Errorf("套餐 token 总量上限必须大于 0")
	}
	if update.MaxPackageRequestsPerMinute != nil && *update.MaxPackageRequestsPerMinute <= 0 {
		return fmt.Errorf("套餐每分钟请求上限必须大于 0")
	}
	if update.MaxPackageMaxConcurrency != nil && *update.MaxPackageMaxConcurrency <= 0 {
		return fmt.Errorf("套餐并发上限必须大于 0")
	}
	if update.PauseRefundAfterSeconds != nil && *update.PauseRefundAfterSeconds < 0 {
		return fmt.Errorf("自动退款阈值不能为负")
	}
	if update.CustomChannelUsageDeviationThreshold != nil &&
		(*update.CustomChannelUsageDeviationThreshold < 0 || *update.CustomChannelUsageDeviationThreshold > 1) {
		return fmt.Errorf("自定义渠道用量偏差阈值必须在 0 到 1 之间")
	}
	if update.CustomChannelQPSLimit != nil && *update.CustomChannelQPSLimit < 0 {
		return fmt.Errorf("自定义渠道 QPS 限制不能为负")
	}
	if update.CustomChannelConcurrencyLimit != nil && *update.CustomChannelConcurrencyLimit < 0 {
		return fmt.Errorf("自定义渠道并发限制不能为负")
	}
	if update.CustomChannelDailyRequestAlert != nil && *update.CustomChannelDailyRequestAlert < 0 {
		return fmt.Errorf("自定义渠道日请求量告警阈值不能为负")
	}

	if update.Enabled != nil {
		settings.Enabled = *update.Enabled
	}
	if update.PurchasesEnabled != nil {
		settings.PurchasesEnabled = *update.PurchasesEnabled
	}
	if update.FeeRate != nil {
		settings.FeeRate = *update.FeeRate
	}
	if update.PauseRefundAfterSeconds != nil {
		settings.PauseRefundAfterSeconds = *update.PauseRefundAfterSeconds
	}
	if update.MaxListingsPerSeller != nil {
		settings.MaxListingsPerSeller = *update.MaxListingsPerSeller
	}
	if update.MaxPackageDurationSeconds != nil {
		settings.MaxPackageDurationSeconds = *update.MaxPackageDurationSeconds
	}
	if update.MaxPackageQuota != nil {
		settings.MaxPackageQuota = *update.MaxPackageQuota
	}
	if update.MaxPackageTokens != nil {
		settings.MaxPackageTokens = *update.MaxPackageTokens
	}
	if update.MaxPackageRequestsPerMinute != nil {
		settings.MaxPackageRequestsPerMinute = *update.MaxPackageRequestsPerMinute
	}
	if update.MaxPackageMaxConcurrency != nil {
		settings.MaxPackageMaxConcurrency = *update.MaxPackageMaxConcurrency
	}
	if update.CustomEnabled != nil {
		settings.CustomEnabled = *update.CustomEnabled
	}
	if update.CustomHoldSeconds != nil {
		settings.CustomHoldSeconds = *update.CustomHoldSeconds
	}
	if update.CustomRequireReview != nil {
		settings.CustomRequireReview = *update.CustomRequireReview
	}
	if update.CustomSellerRequireEmail != nil {
		settings.CustomSellerRequireEmail = *update.CustomSellerRequireEmail
	}
	if update.CustomSellerMinAccountAge != nil {
		settings.CustomSellerMinAccountAge = *update.CustomSellerMinAccountAge
	}
	if update.CustomProbeIntervalSeconds != nil {
		settings.CustomProbeIntervalSeconds = *update.CustomProbeIntervalSeconds
	}
	if update.CustomChannelUsageDeviationThreshold != nil {
		settings.CustomChannelUsageDeviationThreshold = *update.CustomChannelUsageDeviationThreshold
	}
	if update.CustomChannelQPSLimit != nil {
		settings.CustomChannelQPSLimit = *update.CustomChannelQPSLimit
	}
	if update.CustomChannelConcurrencyLimit != nil {
		settings.CustomChannelConcurrencyLimit = *update.CustomChannelConcurrencyLimit
	}
	if update.CustomChannelDailyRequestAlert != nil {
		settings.CustomChannelDailyRequestAlert = *update.CustomChannelDailyRequestAlert
	}
	// 内存中的配置必须先落库，否则重启后所有改动都会丢失（早期版本就是
	// 只改了内存，运营者会发现开关在重启后自己关回去）。
	if err := saveMarketplaceSettings(); err != nil {
		return err
	}
	return nil
}

// saveMarketplaceSettings 把内存中的市场配置写回 options 表。
//
// 沿用 config.GlobalConfig 的键前缀约定（`marketplace_setting.<json_key>`），
// 但只挑出本模块的键，避免连带重写其他模块的配置。走 UpdateOptionsBulk
// 是为了让整批键在同一个事务里落库：要么全部写入，要么全部不写，不会出现
// 内存已改、库里只写了一半的状态。
func saveMarketplaceSettings() error {
	values := map[string]string{}
	if err := config.GlobalConfig.SaveToDB(func(key, value string) error {
		if strings.HasPrefix(key, "marketplace_setting.") {
			values[key] = value
		}
		return nil
	}); err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}
	return model.UpdateOptionsBulk(values)
}
