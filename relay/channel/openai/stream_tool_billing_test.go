package openai

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestObserveStreamChoicesDedupesFunctionCallNames(t *testing.T) {
	info := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	seen := make(map[string]struct{})
	var names []string

	chunks := []string{
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c2","type":"function","function":{"name":"get_time","arguments":""}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{}"}}]}}]}`,
	}
	for _, chunk := range chunks {
		observeStreamChoices(info, chunk, seen, &names)
	}

	require.Len(t, names, 2)
	assert.Equal(t, []string{"get_weather", "get_time"}, names)
	assert.Empty(t, info.StreamStatus.ResponseOutcome(), "tool call deltas carry no finish reason")

	observeStreamChoices(info, `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, seen, &names)
	assert.Equal(t, "completed", info.StreamStatus.ResponseOutcome())
	assert.False(t, info.PerformanceBusinessRejection)

	filtered := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	observeStreamChoices(filtered, `{"choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`, map[string]struct{}{}, &names)
	assert.True(t, filtered.PerformanceBusinessRejection)
}

// A rejected incremental reservation must close both sockets and stop the
// response before another upstream message can be delivered to the client.
type rejectedRealtimeReservation struct{ calls int }

func (billing *rejectedRealtimeReservation) Reserve(int) error {
	billing.calls++
	return errors.New("frozen order balance exhausted")
}
func (*rejectedRealtimeReservation) Settle(int) error         { return nil }
func (*rejectedRealtimeReservation) Refund(*gin.Context)      {}
func (*rejectedRealtimeReservation) NeedsRefund() bool        { return false }
func (*rejectedRealtimeReservation) GetPreConsumedQuota() int { return 0 }

func TestRealtimeReservationFailureStopsBothSockets(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ratio     float64
		wantCalls int
		wantError string
	}{
		{"insufficient order balance", 1, 1, "balance exhausted"},
		{"overflow rejects before funding", 1e20, 0, "exceeds quota limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sockets := make(chan *websocket.Conn, 2)
			upgrader := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				socket, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				sockets <- socket
			}))
			t.Cleanup(server.Close)
			url := "ws" + strings.TrimPrefix(server.URL, "http")
			client, _, err := websocket.DefaultDialer.Dial(url, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			relayClient := <-sockets
			t.Cleanup(func() { _ = relayClient.Close() })
			relayTarget, _, err := websocket.DefaultDialer.Dial(url, nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = relayTarget.Close() })
			upstream := <-sockets
			t.Cleanup(func() { _ = upstream.Close() })
			billing := &rejectedRealtimeReservation{}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("GET", "/v1/realtime", nil)
			info := &relaycommon.RelayInfo{ClientWs: relayClient, TargetWs: relayTarget, MarketplaceSnapshotVersion: 1, MarketplaceMode: constant.MarketplacePackageModeQuota, MarketplaceQuotaPerUnit: 500000, Billing: billing, PriceData: hosttypes.PriceData{ModelRatio: tc.ratio, CompletionRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}}
			type result struct {
				err    error
				tokens int
			}
			completed := make(chan result, 1)
			go func() {
				apiErr, usage := OpenaiRealtimeHandler(ctx, info)
				var err error
				if apiErr != nil {
					err = apiErr
				}
				completed <- result{err: err, tokens: usage.TotalTokens}
			}()
			require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"usage":{"total_tokens":10,"input_tokens":10,"output_tokens":0,"input_token_details":{"text_tokens":10},"output_token_details":{"text_tokens":0}}}}`)))
			select {
			case finished := <-completed:
				require.ErrorContains(t, finished.err, tc.wantError)
				assert.Equal(t, 10, finished.tokens, "served usage remains available for settlement even when reservation fails")
			case <-time.After(5 * time.Second):
				t.Fatal("reservation failure did not terminate realtime relay")
			}
			assert.Equal(t, tc.wantCalls, billing.calls)
			require.NoError(t, client.SetReadDeadline(time.Now().Add(time.Second)))
			_, _, err = client.ReadMessage()
			require.Error(t, err)
			var networkErr interface{ Timeout() bool }
			assert.False(t, errors.As(err, &networkErr) && networkErr.Timeout(), "client socket must close, not merely stop producing frames")
			require.NoError(t, upstream.SetReadDeadline(time.Now().Add(time.Second)))
			_, _, err = upstream.ReadMessage()
			require.Error(t, err)
			assert.False(t, errors.As(err, &networkErr) && networkErr.Timeout(), "upstream socket must close after funding failure")
		})
	}
}
