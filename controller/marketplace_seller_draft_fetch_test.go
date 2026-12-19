package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMarketplaceSellerDraftModelDiscoveryValidatesAndFetches(t *testing.T) {
	userId := setupMarketplaceSellerTest(t)
	withMarketplaceCustomEnabled(t, true)

	ctx, recorder := marketplaceRequestContext(http.MethodPost,
		"/api/user/marketplace/channels/fetch_models",
		`{"type":1,"key":"sk-draft-secret","upstream_mode":"custom","base_url":"http://127.0.0.1:4321"}`, userId)
	FetchMarketplaceSellerChannelDraftModels(ctx)

	success, message := decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "loopback custom upstream must be refused")
	assert.NotEmpty(t, message)
	assert.NotContains(t, recorder.Body.String(), "sk-draft-secret")

	ctx, recorder = marketplaceRequestContext(http.MethodPost,
		"/api/user/marketplace/channels/fetch_models",
		`{"type":1,"key":"sk-draft-secret","upstream_mode":"official","base_url":"https://attacker.example"}`, userId)
	FetchMarketplaceSellerChannelDraftModels(ctx)
	success, message = decodeMarketplaceResponse(t, recorder)
	assert.False(t, success, "official mode must reject a seller-provided base URL")
	assert.NotEmpty(t, message)
	assert.NotContains(t, recorder.Body.String(), "sk-draft-secret")

	// Validation failures occur before persistence; draft probes never create rows.
	var count int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Count(&count).Error)
	assert.Zero(t, count)
}
