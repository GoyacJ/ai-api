package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticSSRFResolver map[string][]net.IPAddr

func (r staticSSRFResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, fmt.Errorf("unexpected lookup for %s", host)
}

func staticProtection(protection *common.SSRFProtection) func() (*common.SSRFProtection, bool, error) {
	return func() (*common.SSRFProtection, bool, error) {
		return protection, true, nil
	}
}

func testConn(t *testing.T) net.Conn {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		clientConn.Close()
		serverConn.Close()
	})
	return clientConn
}

func configureSSRFTestFetchSetting(t *testing.T) {
	t.Helper()
	fetchSetting := system_setting.GetFetchSetting()
	original := *fetchSetting
	t.Cleanup(func() {
		*fetchSetting = original
	})

	fetchSetting.EnableSSRFProtection = true
	fetchSetting.AllowPrivateIp = false
	fetchSetting.DomainFilterMode = false
	fetchSetting.IpFilterMode = false
	fetchSetting.DomainList = nil
	fetchSetting.IpList = nil
	fetchSetting.AllowedPorts = []string{"80", "443"}
	fetchSetting.ApplyIPFilterForDomain = true
}

func mustParseURL(t *testing.T, rawURL string) *url.URL {
	t.Helper()
	parsedURL, err := url.Parse(rawURL)
	require.NoError(t, err)
	return parsedURL
}

func TestProtectedFetchDialerRejectsPrivateReboundAddress(t *testing.T) {
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {{IP: net.ParseIP("127.0.0.1")}},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			t.Fatalf("dialContext should not be called for blocked address %s", address)
			return nil, nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:80")

	require.Error(t, err)
	require.Nil(t, conn)
	require.Contains(t, err.Error(), "private IP address not allowed")
}

func TestProtectedFetchDialerRejectsMixedResolvedIPs(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {
				{IP: net.ParseIP("10.0.0.1")},
				{IP: net.ParseIP("8.8.8.8")},
			},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:443")
	require.Error(t, err)
	require.Nil(t, conn)

	require.Empty(t, dialed)
	require.Contains(t, err.Error(), "private IP address not allowed")
}

func TestProtectedFetchDialerDialsWhenAllResolvedIPsAllowed(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"safe.example": {
				{IP: net.ParseIP("8.8.8.8")},
				{IP: net.ParseIP("1.1.1.1")},
			},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:443")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"8.8.8.8:443"}, dialed)
}

func TestProtectedFetchDialerAllowsPrivateIPWhenWhitelisted(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{
			"internal.example": {{IP: net.ParseIP("10.1.2.3")}},
		},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         true,
			DomainFilterMode:       false,
			IpFilterMode:           true,
			IpList:                 []string{"10.0.0.0/8"},
			ApplyIPFilterForDomain: true,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "internal.example:80")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"10.1.2.3:80"}, dialed)
}

func TestProtectedFetchDialerSkipsResolvedIPCheckWhenDisabled(t *testing.T) {
	var dialed []string
	dialer := &protectedFetchDialer{
		resolver: staticSSRFResolver{},
		dialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return testConn(t), nil
		},
		getProtection: staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: false,
		}),
	}

	conn, err := dialer.DialContext(context.Background(), "tcp", "safe.example:80")
	require.NoError(t, err)
	require.NotNil(t, conn)

	require.Equal(t, []string{"safe.example:80"}, dialed)
}

func TestGetSSRFProtectedHTTPClientFallsBackToDefaultClientWhenProtectionDisabled(t *testing.T) {
	fetchSetting := system_setting.GetFetchSetting()
	originalFetchSetting := *fetchSetting
	originalHTTPClient := httpClient
	originalProtectedClient := ssrfProtectedHTTPClient
	t.Cleanup(func() {
		*fetchSetting = originalFetchSetting
		httpClient = originalHTTPClient
		ssrfProtectedHTTPClient = originalProtectedClient
	})

	fetchSetting.EnableSSRFProtection = false
	expected := &http.Client{}
	httpClient = expected
	ssrfProtectedHTTPClient = &http.Client{}

	require.Same(t, expected, GetSSRFProtectedHTTPClient())
}

func TestProtectedFetchRoundTripperUsesConfiguredProxy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	proxyURL := mustParseURL(t, "http://127.0.0.1:3128")
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("stop after proxy dial")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return proxyURL, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Equal(t, []string{"127.0.0.1:3128"}, dialed)
}

func TestProtectedFetchRoundTripperRejectsPrivateTargetBeforeProxy(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	proxyURL := mustParseURL(t, "http://127.0.0.1:3128")
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("proxy should not be dialed")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return proxyURL, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://localhost/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "private IP address not allowed")
	require.Empty(t, dialed)
}

func TestProtectedFetchRoundTripperNoProxyUsesProtectedDialer(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	var dialed []string
	client := newProtectedFetchHTTPClientWithProxy(
		staticSSRFResolver{},
		func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			return nil, errors.New("unexpected direct dial")
		},
		staticProtection(&common.SSRFProtection{
			AllowPrivateIp:         false,
			DomainFilterMode:       false,
			IpFilterMode:           false,
			ApplyIPFilterForDomain: true,
		}),
		func(req *http.Request) (*url.URL, error) {
			return nil, nil
		},
	)
	req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/resource", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.Error(t, err)
	require.Nil(t, resp)
	require.Contains(t, err.Error(), "private IP address not allowed")
	require.Empty(t, dialed)
}

func TestProtectedFetchRoundTripperReusesTransportPerProxy(t *testing.T) {
	client := newProtectedFetchHTTPClientWithDialer(nil, nil, nil)
	roundTripper, ok := client.Transport.(*ssrfProtectedRoundTripper)
	require.True(t, ok)

	direct := roundTripper.transportFor(nil)
	directAgain := roundTripper.transportFor(nil)
	proxied := roundTripper.transportFor(mustParseURL(t, "http://127.0.0.1:3128"))

	require.Same(t, direct, directAgain)
	require.NotSame(t, direct, proxied)
	require.True(t, direct.ForceAttemptHTTP2)
	require.False(t, direct.DisableKeepAlives)
}

// ---------------------------------------------------------------------------
// Marketplace custom upstream base_url validation (C1)
// ---------------------------------------------------------------------------

func TestValidateMarketplaceCustomBaseURLRejectsUnsafeTargets(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	// The marketplace custom policy must hold even when the operator disabled
	// SSRF protection or allowed private addresses globally: the base_url is
	// arbitrary third-party input.
	fetchSetting := system_setting.GetFetchSetting()
	fetchSetting.EnableSSRFProtection = false
	fetchSetting.AllowPrivateIp = true
	fetchSetting.DomainFilterMode = false
	fetchSetting.IpFilterMode = false

	for _, tc := range []struct {
		name string
		url  string
	}{
		{"loopback ipv4", "https://127.0.0.1/v1"},
		{"private 10/8", "https://10.0.0.5/v1"},
		{"private 192.168/16", "https://192.168.1.10/v1"},
		{"private 172.16/12", "https://172.20.0.1/v1"},
		{"link local metadata", "https://169.254.169.254/latest/meta-data"},
		{"loopback ipv6", "https://[::1]/v1"},
		{"unique local ipv6", "https://[fd00::1]/v1"},
		{"plain http", "http://api.example.com/v1"},
		{"non 443 port", "https://api.example.com:8443/v1"},
		{"credentials in url", "https://user:pass@api.example.com/v1"},
		{"query string", "https://api.example.com/v1?token=abc"},
		{"empty", "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, ValidateMarketplaceCustomBaseURL(tc.url))
		})
	}
}

func TestValidateMarketplaceCustomBaseURLAcceptsPublicHTTPS(t *testing.T) {
	configureSSRFTestFetchSetting(t)

	// Public IP literals need no DNS lookup and must pass.
	assert.NoError(t, ValidateMarketplaceCustomBaseURL("https://93.184.216.34/v1"))
	assert.NoError(t, ValidateMarketplaceCustomBaseURL("https://93.184.216.34:443/v1"))
	assert.NoError(t, ValidateMarketplaceCustomBaseURL("https://[2606:2800:220:1:248:1893:25c8:1946]/v1"))
}

func TestValidateMarketplaceCustomBaseURLRejectsDomainResolvingToPrivateIP(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	// A hostname whose DNS answer is a private address must be rejected, so the
	// validation cannot be bypassed with a public-looking name.
	assert.Error(t, ValidateMarketplaceCustomBaseURL("https://localhost/v1"))
}

func TestMarketplaceCustomChannelClientUsesProtectedTransportAndRejectsRedirects(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	client := newMarketplaceCustomChannelHTTPClient()

	_, ok := client.Transport.(*ssrfProtectedRoundTripper)
	require.True(t, ok, "custom upstream traffic must use the SSRF-protected transport")
	require.NotNil(t, client.CheckRedirect)
	require.ErrorIs(t, client.CheckRedirect(&http.Request{}, nil), http.ErrUseLastResponse)
}

func TestMarketplaceCustomChannelClientStaysProtectedWhenSSRFProtectionDisabled(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	fetchSetting := system_setting.GetFetchSetting()
	fetchSetting.EnableSSRFProtection = false

	client := newMarketplaceCustomChannelHTTPClient()
	_, ok := client.Transport.(*ssrfProtectedRoundTripper)
	require.True(t, ok, "the marketplace custom client must not fall back to the unprotected client")
}

// A custom upstream that redirects must not be followed: the seller controls
// the base_url, so following a redirect would turn the SSRF check into a
// single-hop check that any public host could bounce past.
func TestMarketplaceCustomChannelClientBlocksRedirectToPrivateTarget(t *testing.T) {
	configureSSRFTestFetchSetting(t)

	var privateHits int
	private := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		privateHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer private.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, private.URL, http.StatusFound)
	}))
	defer redirector.Close()

	// The redirect target is a loopback httptest server; drive the redirect
	// policy directly so the assertion does not depend on DNS or on the
	// loopback address being reachable.
	client := newMarketplaceCustomChannelHTTPClient()
	require.NotNil(t, client.CheckRedirect)
	err := client.CheckRedirect(&http.Request{}, nil)
	require.ErrorIs(t, err, http.ErrUseLastResponse)

	// And the protected transport refuses the loopback redirect target outright.
	req, reqErr := http.NewRequest(http.MethodGet, private.URL, nil)
	require.NoError(t, reqErr)
	resp, doErr := client.Do(req)
	require.Error(t, doErr)
	require.Nil(t, resp)
	assert.Zero(t, privateHits, "a private redirect target must never be reached")
}

func TestOwnedChannelTransportKeepsProtectionAndAdvancedOptions(t *testing.T) {
	configureSSRFTestFetchSetting(t)
	setting := system_setting.GetFetchSetting()
	setting.EnableSSRFProtection = false
	setting.AllowPrivateIp = true
	require.NoError(t, ValidateOwnedChannelBaseURL("https://93.184.216.34:8443/v1"))
	for _, address := range []string{"http://127.0.0.1:11434", "http://169.254.169.254", "http://[::1]:8080", "http://10.0.0.1", "file:///etc/passwd"} {
		t.Run(address, func(t *testing.T) { require.Error(t, ValidateOwnedChannelBaseURL(address)) })
	}
	_, err := GetOwnedChannelHTTPClient(dto.ChannelSettings{Proxy: "http://127.0.0.1:8080"})
	require.Error(t, err)
	client, err := GetOwnedChannelHTTPClient(dto.ChannelSettings{HTTPProtocol: dto.HTTPProtocolHTTP1, TLSInsecureSkipVerify: true})
	require.NoError(t, err)
	protected := client.Transport.(*ownedChannelRoundTripper)
	transport := protected.transport.(*http.Transport)
	assert.False(t, transport.ForceAttemptHTTP2)
	require.NotNil(t, transport.TLSClientConfig)
	assert.True(t, transport.TLSClientConfig.InsecureSkipVerify)
	request, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:1", nil)
	require.NoError(t, err)
	_, err = client.Do(request)
	require.ErrorContains(t, err, "private IP address not allowed")
	dialer := &protectedFetchDialer{resolver: staticSSRFResolver{"safe.example": {{IP: net.ParseIP("10.0.0.1")}}}, getProtection: ownedChannelProtection, dialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("private rebound address reached the dialer")
		return nil, nil
	}}
	_, err = dialer.DialContext(context.Background(), "tcp", "safe.example:8443")
	require.ErrorContains(t, err, "private IP address not allowed")
}
