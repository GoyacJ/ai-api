package service

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// MarketplaceCustomBaseURLPort is the only port a marketplace custom upstream
// may use. The seller picks this address, so the allowed surface stays as small
// as possible: https on 443 only (C1).
const MarketplaceCustomBaseURLPort = 443

// marketplaceCustomProtection builds the SSRF policy for marketplace custom
// upstreams. It deliberately ignores the operator's `allow_private_ip` switch
// and the global SSRF enable flag: a seller-provided base_url is arbitrary
// third-party input, so private, loopback, link-local and reserved targets are
// always rejected and DNS results are always re-validated before dialing.
//
// The operator's domain/IP filter lists and modes still apply, so an operator
// who maintains an allow-list keeps enforcing it here too.
func marketplaceCustomProtection() (*common.SSRFProtection, bool, error) {
	fetchSetting := system_setting.GetFetchSetting()
	domainFilterMode := false
	ipFilterMode := false
	var domainList, ipList []string
	if fetchSetting != nil {
		domainFilterMode = fetchSetting.DomainFilterMode
		ipFilterMode = fetchSetting.IpFilterMode
		domainList = fetchSetting.DomainList
		ipList = fetchSetting.IpList
	}
	protection, err := common.NewSSRFProtectionFromFetchSetting(
		false,
		domainFilterMode,
		ipFilterMode,
		domainList,
		ipList,
		[]string{strconv.Itoa(MarketplaceCustomBaseURLPort)},
		true,
	)
	if err != nil {
		return nil, true, err
	}
	return protection, true, nil
}

// ValidateMarketplaceCustomBaseURL validates a seller-provided base_url before
// it is stored on a marketplace custom channel (C1): https only, port 443 only,
// no credentials/query/fragment, and no private, reserved, loopback or
// link-local target after DNS resolution.
func ValidateMarketplaceCustomBaseURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return errors.New("base_url 不能为空")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return errors.New("base_url 不是合法的 URL")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("base_url 必须使用 https")
	}
	if parsed.Hostname() == "" {
		return errors.New("base_url 缺少主机名")
	}
	if parsed.User != nil {
		return errors.New("base_url 不允许包含用户信息")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("base_url 不允许包含查询串或片段")
	}
	if port := parsed.Port(); port != "" && port != strconv.Itoa(MarketplaceCustomBaseURLPort) {
		return errors.New("base_url 只允许使用 443 端口")
	}
	protection, _, err := marketplaceCustomProtection()
	if err != nil {
		return err
	}
	return protection.ValidateURL(trimmed)
}
