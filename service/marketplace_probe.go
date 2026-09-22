package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/marketplace_setting"
)

// MarketplaceProbeFunc 对一张 custom 挂单的渠道发起一次固定探针请求，返回
// (是否成功, 失败原因)。由 main 注入，用于打破 service → controller 的导入环。
//
// 未注入时探针任务整体跳过：缺少探针能力不应导致 custom 挂单被误判为不可用。
var MarketplaceProbeFunc func(ctx context.Context, channel *model.Channel, modelName string) (bool, string)

const (
	marketplaceProbeBatch         = 20
	marketplaceStatsRefreshBatch  = 200
	marketplaceProbeErrorMaxRunes = 256
)

// probeDueMarketplaceListings 对到期的 custom 挂单各发一次探针请求（C3）。
//
// 每个挂单按探针间隔到期，一次只测一个模型并按顺序轮转，因此一个挂单的探针
// 频率恒等于 custom_probe_interval_seconds，与模型数量无关。连续失败达到
// MarketplaceProbeFailureLimit 次即把挂单置为 paused，交给一期的暂停超时自动
// 退款链路保护已购买家。
func probeDueMarketplaceListings(now int64) int {
	if MarketplaceProbeFunc == nil {
		return 0
	}
	settings := marketplace_setting.GetMarketplaceSetting()
	if !settings.CustomEnabled || settings.CustomProbeIntervalSeconds <= 0 {
		return 0
	}
	var listings []model.MarketplaceListing
	if err := model.DB.
		Where("status = ? AND upstream_mode = ?",
			constant.MarketplaceListingStatusActive, constant.MarketplaceUpstreamModeCustom).
		Order("id ASC").Limit(marketplaceProbeBatch).Find(&listings).Error; err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("failed to query marketplace probe listings: %v", err))
		return 0
	}
	probed := 0
	for i := range listings {
		listing := &listings[i]
		stats := model.ParseListingStats(listing.Stats)
		if stats.LastProbeTime > 0 && now-stats.LastProbeTime < settings.CustomProbeIntervalSeconds {
			continue
		}
		modelName, ok := nextMarketplaceProbeModel(listing, stats)
		if !ok {
			continue
		}
		channel, err := model.GetChannelById(listing.ChannelId, true)
		if err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to load marketplace probe channel %d: %v", listing.ChannelId, err))
			continue
		}
		success, message := MarketplaceProbeFunc(context.Background(), channel, modelName)
		if err := recordMarketplaceProbeResult(listing, stats, now, modelName, success, message); err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to record marketplace probe for listing %d: %v", listing.Id, err))
			continue
		}
		probed++
	}
	return probed
}

// nextMarketplaceProbeModel 选出本次要探测的模型：按历史探针次数在模型列表上轮转。
func nextMarketplaceProbeModel(listing *model.MarketplaceListing, stats model.MarketplaceListingStats) (string, bool) {
	prices, err := model.ParseListingModels(listing.Models)
	if err != nil || len(prices) == 0 {
		return "", false
	}
	models := make([]string, 0, len(prices))
	for _, price := range prices {
		if price.Model != "" && !slices.Contains(models, price.Model) {
			models = append(models, price.Model)
		}
	}
	if len(models) == 0 {
		return "", false
	}
	index := (stats.ProbeSuccessTotal + stats.ProbeFailureTotal) % int64(len(models))
	return models[index], true
}

// recordMarketplaceProbeResult 回写一次探针结果；连续失败达到上限时下架挂单。
func recordMarketplaceProbeResult(
	listing *model.MarketplaceListing,
	stats model.MarketplaceListingStats,
	now int64,
	modelName string,
	success bool,
	message string,
) error {
	stats.LastProbeTime = now
	stats.LastProbeModel = modelName
	if success {
		stats.ProbeSuccessTotal++
		stats.ProbeConsecutiveFailures = 0
		stats.LastProbeError = ""
	} else {
		stats.ProbeFailureTotal++
		stats.ProbeConsecutiveFailures++
		stats.LastProbeError = truncateMarketplaceProbeError(message)
	}
	if total := stats.ProbeSuccessTotal + stats.ProbeFailureTotal; total > 0 {
		stats.ProbeSuccessRate = float64(stats.ProbeSuccessTotal) / float64(total)
	}
	encoded, err := model.MarshalListingStats(stats)
	if err != nil {
		return err
	}
	if err := model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listing.Id).
		Updates(map[string]any{
			"stats":        encoded,
			"updated_time": now,
		}).Error; err != nil {
		return err
	}
	if success || stats.ProbeConsecutiveFailures < constant.MarketplaceProbeFailureLimit {
		return nil
	}
	channel, err := model.GetChannelById(listing.ChannelId, false)
	if err != nil {
		return err
	}
	if err := DeactivateMarketplaceListing(listing, channel, constant.MarketplaceListingStatusPaused); err != nil {
		return err
	}
	notifyMarketplaceSellerListingPaused(listing,
		fmt.Sprintf("探针连续 %d 次失败（模型 %s）：%s",
			stats.ProbeConsecutiveFailures, modelName, stats.LastProbeError))
	return nil
}

// truncateMarketplaceProbeError 限制上游错误长度，避免把整段响应写进 stats。
func truncateMarketplaceProbeError(message string) string {
	runes := []rune(message)
	if len(runes) <= marketplaceProbeErrorMaxRunes {
		return message
	}
	return string(runes[:marketplaceProbeErrorMaxRunes])
}

// refreshMarketplaceListingStats 回写挂单信誉：完成订单数、退款数、未结束订单数
// 与退款率（C3）。探针字段由 probeDueMarketplaceListings 维护，这里只读不改。
//
// 信誉只是展示与排序依据，不参与计费；因此单次聚合失败只记录日志，不影响
// 挂单本身的服务能力。
func refreshMarketplaceListingStats() int {
	var listings []model.MarketplaceListing
	if err := model.DB.Select("id", "stats").Order("id ASC").
		Limit(marketplaceStatsRefreshBatch).Find(&listings).Error; err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("failed to query marketplace listings for stats: %v", err))
		return 0
	}
	if len(listings) == 0 {
		return 0
	}

	var counts []struct {
		ListingId int
		Status    string
		Total     int64
	}
	if err := model.DB.Model(&model.MarketplaceOrder{}).
		Select("listing_id, status, count(*) as total").
		Group("listing_id, status").Scan(&counts).Error; err != nil {
		logger.LogWarn(context.Background(), fmt.Sprintf("failed to aggregate marketplace order stats: %v", err))
		return 0
	}
	byListing := make(map[int]map[string]int64, len(listings))
	for _, row := range counts {
		if byListing[row.ListingId] == nil {
			byListing[row.ListingId] = map[string]int64{}
		}
		byListing[row.ListingId][row.Status] = row.Total
	}

	updated := 0
	for i := range listings {
		stats := model.ParseListingStats(listings[i].Stats)
		statusCounts := byListing[listings[i].Id]
		completed := statusCounts[constant.MarketplaceOrderStatusExhausted] +
			statusCounts[constant.MarketplaceOrderStatusExpired]
		refunded := statusCounts[constant.MarketplaceOrderStatusRefunded]
		stats.CompletedOrders = completed
		stats.RefundedOrders = refunded
		stats.OutstandingOrders = statusCounts[constant.MarketplaceOrderStatusActive]
		if settled := completed + refunded; settled > 0 {
			stats.RefundRate = float64(refunded) / float64(settled)
		} else {
			stats.RefundRate = 0
		}
		encoded, err := model.MarshalListingStats(stats)
		if err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to marshal marketplace stats for listing %d: %v", listings[i].Id, err))
			continue
		}
		if encoded == listings[i].Stats {
			continue
		}
		if err := model.DB.Model(&model.MarketplaceListing{}).Where("id = ?", listings[i].Id).
			Update("stats", encoded).Error; err != nil {
			logger.LogWarn(context.Background(),
				fmt.Sprintf("failed to refresh marketplace stats for listing %d: %v", listings[i].Id, err))
			continue
		}
		updated++
	}
	return updated
}
