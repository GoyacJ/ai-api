package marketplace_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateMarketplaceOption protects the generic option write path used by
// the operations page. Without it, `/api/option/` would persist any string for
// these keys and the live setting would silently diverge from what the runtime
// can honour (a negative fee rate, a fractional cap, a NaN threshold).
func TestValidateMarketplaceOption(t *testing.T) {
	for _, tc := range []struct {
		name    string
		key     string
		value   string
		wantErr bool
	}{
		{name: "fee rate at zero", key: "marketplace_setting.fee_rate", value: "0"},
		{name: "fee rate at one", key: "marketplace_setting.fee_rate", value: "1"},
		{name: "fee rate above one", key: "marketplace_setting.fee_rate", value: "1.5", wantErr: true},
		{name: "fee rate negative", key: "marketplace_setting.fee_rate", value: "-0.1", wantErr: true},
		{name: "fee rate not a number", key: "marketplace_setting.fee_rate", value: "abc", wantErr: true},
		{name: "listings must stay positive", key: "marketplace_setting.max_listings_per_seller", value: "0", wantErr: true},
		{name: "fractional listing cap", key: "marketplace_setting.max_listings_per_seller", value: "2.5", wantErr: true},
		{name: "zero disables a custom limit", key: "marketplace_setting.custom_channel_qps_limit", value: "0"},
		{name: "negative custom limit", key: "marketplace_setting.custom_channel_qps_limit", value: "-1", wantErr: true},
		{name: "deviation threshold bounds", key: "marketplace_setting.custom_channel_usage_deviation_threshold", value: "0.5"},
		{name: "deviation threshold above one", key: "marketplace_setting.custom_channel_usage_deviation_threshold", value: "2", wantErr: true},
		{name: "integer option rejects a fraction", key: "marketplace_setting.max_package_max_concurrency", value: "1.5", wantErr: true},
		{name: "switch accepts true", key: "marketplace_setting.custom_seller_require_email", value: "true"},
		{name: "switch accepts false", key: "marketplace_setting.custom_seller_require_email", value: "false"},
		{name: "switch rejects other text", key: "marketplace_setting.custom_seller_require_email", value: "yes", wantErr: true},
		{name: "switch rejects an empty value", key: "marketplace_setting.enabled", value: "", wantErr: true},
		{name: "unrelated option is untouched", key: "quota_setting.trust_quota_usd", value: "abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMarketplaceOption(tc.key, tc.value)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			assert.NoError(t, err)
		})
	}
}
