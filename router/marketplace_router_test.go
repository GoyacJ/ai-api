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
	{http.MethodGet, "/api/marketplace/seller/channels"},
	{http.MethodPost, "/api/marketplace/seller/channels"},
	{http.MethodPut, "/api/marketplace/seller/channels/1"},
	{http.MethodDelete, "/api/marketplace/seller/channels/1"},
	{http.MethodPost, "/api/marketplace/seller/channels/1/test"},
	{http.MethodGet, "/api/marketplace/seller/listings"},
	{http.MethodPost, "/api/marketplace/seller/listings"},
	{http.MethodPut, "/api/marketplace/seller/listings/1"},
	{http.MethodPost, "/api/marketplace/seller/listings/1/publish"},
	{http.MethodPost, "/api/marketplace/seller/listings/1/pause"},
	{http.MethodDelete, "/api/marketplace/seller/listings/1"},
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
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/marketplace/seller/channels", nil))
	require.NotEqual(t, http.StatusNotFound, recorder.Code, "an enabled marketplace must expose its routes")
	assert.NotEqual(t, http.StatusOK, recorder.Code, "unauthenticated access must be rejected")
}
