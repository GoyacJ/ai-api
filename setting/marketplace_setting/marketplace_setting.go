package marketplace_setting

import "github.com/QuantumNous/new-api/setting/config"

// MarketplaceSetting 是 Token 交易市场的运营配置。所有字段都可通过
// options 表中的 marketplace_setting.<json_key> 键覆盖。
type MarketplaceSetting struct {
	Enabled                    bool    `json:"enabled"`
	FeeRate                    float64 `json:"fee_rate"`
	AllowedChannelTypes        []int   `json:"allowed_channel_types"`
	PauseRefundAfterSeconds    int64   `json:"pause_refund_after_seconds"`
	MaxListingsPerSeller       int     `json:"max_listings_per_seller"`
	MaxPackageDurationSeconds  int64   `json:"max_package_duration_seconds"`
	MaxPackageQuota            int64   `json:"max_package_quota"`
	CustomEnabled              bool    `json:"custom_enabled"`
	CustomHoldSeconds          int64   `json:"custom_hold_seconds"`
	CustomRequireReview        bool    `json:"custom_require_review"`
	CustomSellerMinAccountAge  int64   `json:"custom_seller_min_account_age_seconds"`
	CustomProbeIntervalSeconds int64   `json:"custom_probe_interval_seconds"`
	// CustomChannelUsageDeviationThreshold 是 custom 渠道本地计数与上游 usage
	// 的相对偏差告警阈值（0 到 1，0 表示关闭告警）。custom 渠道始终按本地计数
	// 扣费，该阈值只影响是否记录告警日志（C2）。
	CustomChannelUsageDeviationThreshold float64 `json:"custom_channel_usage_deviation_threshold"`
	// CustomChannelQPSLimit / CustomChannelConcurrencyLimit / CustomChannelDailyRequestAlert
	// are per seller-channel abuse controls. Zero disables the corresponding control.
	CustomChannelQPSLimit          int   `json:"custom_channel_qps_limit"`
	CustomChannelConcurrencyLimit  int   `json:"custom_channel_concurrency_limit"`
	CustomChannelDailyRequestAlert int64 `json:"custom_channel_daily_request_alert"`
}

// 一期允许的官方渠道类型：OpenAI、Anthropic、Zhipu、Ali、Gemini、Moonshot、DeepSeek。
var defaultMarketplaceSetting = MarketplaceSetting{
	Enabled:                    false,
	FeeRate:                    0.1,
	AllowedChannelTypes:        []int{1, 14, 16, 17, 24, 25, 43},
	PauseRefundAfterSeconds:    86400,
	MaxListingsPerSeller:       10,
	MaxPackageDurationSeconds:  7776000,
	MaxPackageQuota:            500000000000,
	CustomEnabled:              false,
	CustomHoldSeconds:          604800,
	CustomRequireReview:        true,
	CustomSellerMinAccountAge:  604800,
	CustomProbeIntervalSeconds: 3600,
	// 本地计数与上游 usage 相差超过较大者的 50% 时告警。
	CustomChannelUsageDeviationThreshold: 0.5,
}

func init() {
	config.GlobalConfig.Register("marketplace_setting", &defaultMarketplaceSetting)
}

func GetMarketplaceSetting() *MarketplaceSetting {
	return &defaultMarketplaceSetting
}

// IsChannelTypeAllowed reports whether a channel type is in the official whitelist.
func IsChannelTypeAllowed(channelType int) bool {
	for _, allowed := range defaultMarketplaceSetting.AllowedChannelTypes {
		if allowed == channelType {
			return true
		}
	}
	return false
}
