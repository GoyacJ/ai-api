package channel

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRelayOutboundClientPrefersMarketplaceHardeningOverOwnership covers the
// precedence rule that keeps buyer traffic on the hardened client. A marketplace
// custom channel is owned by its seller, so checking ownership first would give
// the buyer's request the self-use client and drop the redirect-free,
// private-address-denying marketplace transport.
func TestRelayOutboundClientPrefersMarketplaceHardeningOverOwnership(t *testing.T) {
	ownedCustom := &relaycommon.RelayInfo{
		MarketplaceOrderId: 4242,
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelOwnerUserID: 77,
			ChannelTrustLevel:  constant.ChannelTrustLevelCustom,
			ChannelSetting:     dto.ChannelSettings{},
		},
	}
	marketplaceClient, err := relayOutboundClient(ownedCustom)
	require.NoError(t, err)
	require.NotNil(t, marketplaceClient)
	// The hardened marketplace client is a distinct, shared instance with the
	// marketplace redirect policy. Comparing against the self-use client for the
	// same channel is the observable difference: borrowing the self-use client
	// would silently drop the marketplace hardening.
	require.NotNil(t, marketplaceClient.CheckRedirect)
	require.ErrorIs(t, marketplaceClient.CheckRedirect(&http.Request{}, nil), http.ErrUseLastResponse)

	// The same channel, reached as self-use (no order), must NOT use that client.
	selfOwned := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelOwnerUserID: 77,
			ChannelTrustLevel:  constant.ChannelTrustLevelCustom,
			ChannelSetting:     dto.ChannelSettings{},
		},
	}
	selfClient, err := relayOutboundClient(selfOwned)
	require.NoError(t, err)
	require.NotNil(t, selfClient)
	assert.NotSame(t, marketplaceClient, selfClient,
		"self-use must not share the marketplace client instance")

	// A nil info must not panic and must yield a usable client.
	fallback, err := relayOutboundClient(nil)
	require.NoError(t, err)
	require.NotNil(t, fallback)
}
