package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// marketplaceRoutePaths are the endpoints the marketplace registers. While the
// marketplace is disabled every one of them must look like a missing route.
var marketplaceRoutePaths = []struct {
	method string
	path   string
}{
	{http.MethodGet, "/api/user/marketplace/channels"},
	{http.MethodPost, "/api/user/marketplace/channels"},
	{http.MethodPut, "/api/user/marketplace/channels/1"},
	{http.MethodDelete, "/api/user/marketplace/channels/1"},
	{http.MethodPost, "/api/user/marketplace/channels/1/test"},
	{http.MethodPost, "/api/user/marketplace/channels/1/fetch_models"},
	{http.MethodPost, "/api/user/marketplace/channels/fetch_models"},
	{http.MethodGet, "/api/user/marketplace/listings"},
	{http.MethodPost, "/api/user/marketplace/listings"},
	{http.MethodPut, "/api/user/marketplace/listings/1"},
	{http.MethodPost, "/api/user/marketplace/listings/1/publish"},
	{http.MethodPost, "/api/user/marketplace/listings/1/pause"},
	{http.MethodDelete, "/api/user/marketplace/listings/1"},
	{http.MethodGet, "/api/marketplace/listings"},
	{http.MethodGet, "/api/marketplace/listings/1"},
	{http.MethodGet, "/api/user/marketplace/orders"},
	{http.MethodPost, "/api/user/marketplace/orders"},
	{http.MethodGet, "/api/user/marketplace/orders/1"},
	{http.MethodPost, "/api/user/marketplace/orders/1/refund"},
	{http.MethodPost, "/api/user/marketplace/orders/1/dispute"},
	{http.MethodGet, "/api/user/marketplace/ledger"},
	{http.MethodGet, "/api/user/marketplace/ledger/summary"},
	{http.MethodPost, "/api/user/marketplace/withdraw"},
	{http.MethodGet, "/api/marketplace/admin/listings"},
	{http.MethodPost, "/api/marketplace/admin/listings/1/ban"},
	{http.MethodPost, "/api/marketplace/admin/listings/1/approve"},
	{http.MethodGet, "/api/marketplace/admin/orders"},
	{http.MethodPost, "/api/marketplace/admin/orders/1/refund"},
	{http.MethodGet, "/api/marketplace/admin/disputes"},
	{http.MethodPost, "/api/marketplace/admin/disputes/1/resolve"},
}

// marketplaceSettingsPaths are the one deliberate exception to the disable
// switch: the settings endpoint is the only way to switch the marketplace on, so
// it must stay routed (and admin-guarded) while the marketplace is off.
// Gating it behind its own switch would make the feature impossible to enable.
var marketplaceSettingsPaths = []struct {
	method string
	path   string
}{
	{http.MethodGet, "/api/marketplace/admin/settings"},
	{http.MethodPut, "/api/marketplace/admin/settings"},
}

func TestMarketplaceRoutesDisabledReturn404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setting := marketplace_setting.GetMarketplaceSetting()
	previous := setting.Enabled
	setting.Enabled = false
	t.Cleanup(func() { setting.Enabled = previous })

	engine := gin.New()
	registerMarketplaceRoutes(engine.Group("/api"))

	for _, route := range marketplaceRoutePaths {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(route.method, route.path, nil))
			assert.Equal(t, http.StatusNotFound, recorder.Code,
				"a disabled marketplace must be indistinguishable from missing routes")
		})
	}

	// The settings endpoint stays routed while disabled, but must still demand an
	// admin session: an unauthenticated request is rejected, not 404.
	for _, route := range marketplaceSettingsPaths {
		t.Run("settings stay reachable: "+route.method+" "+route.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequest(route.method, route.path, nil))
			assert.NotEqual(t, http.StatusNotFound, recorder.Code,
				"the settings endpoint must stay reachable so the operator can enable the marketplace")
			assert.NotEqual(t, http.StatusOK, recorder.Code,
				"an unauthenticated caller must not read or write marketplace settings")
		})
	}
}

func TestMarketplaceRoutesEnabledRequireAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	setting := marketplace_setting.GetMarketplaceSetting()
	previous := setting.Enabled
	setting.Enabled = true
	t.Cleanup(func() { setting.Enabled = previous })

	engine := gin.New()
	registerMarketplaceRoutes(engine.Group("/api"))

	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/user/marketplace/channels", nil))
	require.NotEqual(t, http.StatusNotFound, recorder.Code, "an enabled marketplace must expose its routes")
	assert.NotEqual(t, http.StatusOK, recorder.Code, "unauthenticated access must be rejected")
}
