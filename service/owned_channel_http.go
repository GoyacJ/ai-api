package service

import (
	"context"
	"github.com/gorilla/websocket"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// User-managed upstreams support the same protocols, ports, proxy and TLS
// options as administrator channels, with private network access denied.
//
// The private-address denial is deliberate and unconditional: a self-service
// channel is configured by an ordinary user, so it must never become a way to
// probe the gateway's own network or a cloud metadata endpoint. It is therefore
// NOT governed by the operator's `allow_private_ip` switch, which exists for
// administrator-managed channels whose destinations the operator has chosen.
// A self-hosted upstream on a private network is reached by an administrator
// channel, not by a user-owned one.
func ownedChannelProtection() (*common.SSRFProtection, bool, error) {
	settings := system_setting.GetFetchSetting()
	protection, err := common.NewSSRFProtectionFromFetchSetting(false, settings.DomainFilterMode, settings.IpFilterMode, settings.DomainList, settings.IpList, nil, true)
	return protection, true, err
}

func ValidateOwnedChannelBaseURL(rawURL string) error {
	rawURL = strings.Replace(rawURL, "wss://", "https://", 1)
	rawURL = strings.Replace(rawURL, "ws://", "http://", 1)
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return common.NewMessage("Invalid channel base URL")
	}
	protection, _, err := ownedChannelProtection()
	if err != nil {
		return err
	}
	return protection.ValidateURL(rawURL)
}

type ownedChannelRoundTripper struct{ transport http.RoundTripper }

func (t *ownedChannelRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := ValidateOwnedChannelBaseURL(request.URL.String()); err != nil {
		return nil, err
	}
	return t.transport.RoundTrip(request)
}

func (t *ownedChannelRoundTripper) CloseIdleConnections() {
	if closer, ok := t.transport.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func GetOwnedChannelHTTPClient(settings dto.ChannelSettings) (*http.Client, error) {
	proxyURL, err := NormalizeProxyURL(settings.Proxy)
	if err != nil {
		return nil, err
	}
	var parsed *url.URL
	if proxyURL != "" {
		parsed, err = url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		port := parsed.Port()
		if port == "" {
			port = "80"
			if parsed.Scheme == "https" {
				port = "443"
			}
		}
		if err := ValidateOwnedChannelBaseURL("http://" + net.JoinHostPort(parsed.Hostname(), port)); err != nil {
			return nil, err
		}
	}
	policy := NormalizeHTTPTransportPolicy(settings)
	cacheKey := "owned:" + proxyURL
	config := &proxyURLConfig{cacheKey: cacheKey, parsedURL: parsed}
	return proxyClients.getOrCreate(cacheKey, config, policy, func() (*http.Client, error) {
		client := newHTTPClientFromTransportFactory(policy, func() *http.Transport {
			transport := newRelayHTTPTransport()
			transport.DialContext = OwnedChannelDialContext
			transport.Proxy = nil
			if parsed != nil {
				transport.Proxy = http.ProxyURL(parsed)
			}
			if policy.TLSInsecureSkipVerify {
				transport.TLSClientConfig = common.InsecureTLSConfig.Clone()
			}
			return transport
		})
		client.Transport = &ownedChannelRoundTripper{transport: client.Transport}
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return client, nil
	})
}

func OwnedChannelDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	protected := &protectedFetchDialer{resolver: net.DefaultResolver, dialContext: dialer.DialContext, getProtection: ownedChannelProtection}
	return protected.DialContext(ctx, network, address)
}

// GetOwnedChannelWebSocketDialer applies the same destination and proxy policy
// as the HTTP transport, including validation at connection time.
func GetOwnedChannelWebSocketDialer(settings dto.ChannelSettings, address string) (*websocket.Dialer, error) {
	if err := ValidateOwnedChannelBaseURL(address); err != nil {
		return nil, err
	}
	if _, err := GetOwnedChannelHTTPClient(settings); err != nil {
		return nil, err
	}
	dialer := *websocket.DefaultDialer
	dialer.Proxy = nil
	dialer.NetDialContext = OwnedChannelDialContext
	if settings.Proxy != "" {
		proxy, _, err := common.ParseProxyURLRuntime(settings.Proxy)
		if err != nil {
			return nil, err
		}
		dialer.Proxy = http.ProxyURL(proxy)
	}
	if settings.TLSInsecureSkipVerify {
		dialer.TLSClientConfig = common.InsecureTLSConfig.Clone()
	}
	return &dialer, nil
}
