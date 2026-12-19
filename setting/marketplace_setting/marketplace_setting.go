package marketplace_setting

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

// MarketplaceSetting 是 Token 交易市场的运营配置。所有字段都可通过
// options 表中的 marketplace_setting.<json_key> 键覆盖。
type MarketplaceSetting struct {
	Enabled                   bool    `json:"enabled"`
	PurchasesEnabled          bool    `json:"purchases_enabled"`
	FeeRate                   float64 `json:"fee_rate"`
	PauseRefundAfterSeconds   int64   `json:"pause_refund_after_seconds"`
	MaxListingsPerSeller      int     `json:"max_listings_per_seller"`
	MaxPackageDurationSeconds int64   `json:"max_package_duration_seconds"`
	MaxPackageQuota           int64   `json:"max_package_quota"`
	// MaxPackageTokens 限制历史挂单市场 tokens 套餐的总 token；个人套餐已不再
	// 提供 tokens 模式，该上限只服务于存量挂单。
	MaxPackageTokens int64 `json:"max_package_tokens"`
	// MaxPackageRequestsPerMinute / MaxPackageMaxConcurrency 是套餐每订单限速与
	// 并发上限的平台边界；套餐取值超过边界即拒绝发布。
	MaxPackageRequestsPerMinute int   `json:"max_package_requests_per_minute"`
	MaxPackageMaxConcurrency    int   `json:"max_package_max_concurrency"`
	CustomEnabled               bool  `json:"custom_enabled"`
	CustomHoldSeconds           int64 `json:"custom_hold_seconds"`
	CustomRequireReview         bool  `json:"custom_require_review"`
	// CustomSellerRequireEmail requires a bound email before a seller may sell a
	// custom upstream package. The email is the only channel an operator has to
	// reach a seller during a dispute, so it defaults on; switching it off lets
	// sellers without an email list custom upstream packages.
	CustomSellerRequireEmail   bool  `json:"custom_seller_require_email"`
	CustomSellerMinAccountAge  int64 `json:"custom_seller_min_account_age_seconds"`
	CustomProbeIntervalSeconds int64 `json:"custom_probe_interval_seconds"`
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

var defaultMarketplaceSetting = MarketplaceSetting{
	Enabled:                     false,
	PurchasesEnabled:            true,
	FeeRate:                     0.1,
	PauseRefundAfterSeconds:     86400,
	MaxListingsPerSeller:        10,
	MaxPackageDurationSeconds:   7776000,
	MaxPackageQuota:             500000000000,
	MaxPackageTokens:            10_000_000_000,
	MaxPackageRequestsPerMinute: 6000,
	MaxPackageMaxConcurrency:    1000,
	CustomEnabled:               false,
	CustomHoldSeconds:           604800,
	CustomRequireReview:         true,
	CustomSellerRequireEmail:    true,
	CustomSellerMinAccountAge:   604800,
	CustomProbeIntervalSeconds:  3600,
	// 本地计数与上游 usage 相差超过较大者的 50% 时告警。
	CustomChannelUsageDeviationThreshold: 0.5,
}

func init() {
	config.GlobalConfig.Register("marketplace_setting", &defaultMarketplaceSetting)
}

func GetMarketplaceSetting() *MarketplaceSetting {
	return &defaultMarketplaceSetting
}

// marketplaceBoundedOptions describes every marketplace option the settings
// page can write: its smallest allowed value and whether it may be fractional.
//
// The operations page saves through the generic `/api/option/` endpoint, which
// would otherwise accept any string for these keys and leave the live setting
// silently wrong (a negative fee rate would be persisted, a NaN would poison
// every order). Admin API updates were already validated, so this keeps both
// write paths equally strict.
var marketplaceBoundedOptions = map[string]struct {
	min      float64
	fraction bool
}{
	"marketplace_setting.fee_rate":                                 {min: 0, fraction: true},
	"marketplace_setting.pause_refund_after_seconds":               {min: 0},
	"marketplace_setting.max_listings_per_seller":                  {min: 1},
	"marketplace_setting.max_package_duration_seconds":             {min: 1},
	"marketplace_setting.max_package_quota":                        {min: 1},
	"marketplace_setting.max_package_tokens":                       {min: 1},
	"marketplace_setting.max_package_requests_per_minute":          {min: 1},
	"marketplace_setting.max_package_max_concurrency":              {min: 1},
	"marketplace_setting.custom_hold_seconds":                      {min: 0},
	"marketplace_setting.custom_seller_min_account_age_seconds":    {min: 0},
	"marketplace_setting.custom_probe_interval_seconds":            {min: 0},
	"marketplace_setting.custom_channel_usage_deviation_threshold": {min: 0, fraction: true},
	"marketplace_setting.custom_channel_qps_limit":                 {min: 0},
	"marketplace_setting.custom_channel_concurrency_limit":         {min: 0},
	"marketplace_setting.custom_channel_daily_request_alert":       {min: 0},
}

// marketplaceBooleanOptions are the switch settings the operations page writes.
// The config loader silently keeps the previous value when ParseBool fails, so
// an unvalidated write would leave the database disagreeing with the running
// process until the next restart.
var marketplaceBooleanOptions = []string{
	"marketplace_setting.enabled",
	"marketplace_setting.purchases_enabled",
	"marketplace_setting.custom_enabled",
	"marketplace_setting.custom_require_review",
	"marketplace_setting.custom_seller_require_email",
}

// ValidateMarketplaceOption rejects an option write that would put a marketplace
// setting outside the range the runtime can honour.
func ValidateMarketplaceOption(key, value string) error {
	if slices.Contains(marketplaceBooleanOptions, key) {
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("%s must be true or false", key)
		}
		return nil
	}
	bounds, ok := marketplaceBoundedOptions[key]
	if !ok {
		return nil
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return fmt.Errorf("%s must be a finite number", key)
	}
	if number < bounds.min {
		return fmt.Errorf("%s must be at least %g", key, bounds.min)
	}
	// The two ratio settings drive fees and deviation checks, so an out-of-range
	// value there would change money-relevant behaviour rather than just a cap.
	if strings.HasSuffix(key, "_rate") || strings.HasSuffix(key, "_threshold") {
		if number > 1 {
			return fmt.Errorf("%s must be between 0 and 1", key)
		}
	}
	if !bounds.fraction && number != math.Trunc(number) {
		return fmt.Errorf("%s must be a whole number", key)
	}
	return nil
}
