package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOwnedRouteScopeSurvivesTheRedisTokenCache covers the token cache path: the
// Redis hash must carry route_scope and owned_group, otherwise a self-use token
// read from cache would look like a platform token and be routed to the platform
// pool — or be rejected for naming a group the cache lost.
func TestOwnedRouteScopeSurvivesTheRedisTokenCache(t *testing.T) {
	require.NoError(t, i18n.Init())
	buyer := setupMarketplaceTokenAuthTest(t)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	_ = buyer

	// Redis in-process, so the token cache is live.
	redisServer := miniredis.RunT(t)
	redisClient := redis.NewClient(&redis.Options{Addr: redisServer.Addr()})
	require.NoError(t, redisClient.Ping(context.Background()).Err())
	previousEnabled, previousClient := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, redisClient
	t.Cleanup(func() {
		_ = redisClient.Close()
		common.RedisEnabled, common.RDB = previousEnabled, previousClient
	})

	seller := seedRoutingUser(t, "cache-seller", "RCACHESELLER")
	seedRoutingChannel(t, "cache-owned", "default", seller.Id, 0)
	seedRoutingChannel(t, "cache-platform", "default", 0, 0)
	token := seedRoutingToken(t, seller.Id, "rediscope", "", string(model.RouteScopeOwned), "default", 0)

	// Warm the cache from the database, then read it back through Redis only.
	fromDB, err := model.GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	require.Equal(t, string(model.RouteScopeOwned), fromDB.RouteScope)
	cached, err := model.GetTokenByKey(token.Key, false)
	require.NoError(t, err, "the token must be served from the Redis hash")
	assert.Equal(t, string(model.RouteScopeOwned), cached.RouteScope,
		"the cached hash must carry route_scope, or a self-use token would look like a platform token")
	assert.Equal(t, "default", cached.OwnedGroup,
		"the cached hash must carry owned_group, or the private group cannot be derived")

	// And the selection really resolves to the owner's private pool.
	engine := gin.New()
	var selected int
	engine.POST("/v1/chat/completions", TokenAuth(), func(c *gin.Context) {
		ch, _, selErr := service.SelectChannelForRequest(c, "gpt-4o", &service.RetryParam{
			Ctx: c, ModelName: "gpt-4o",
			TokenGroup:  common.GetContextKeyString(c, constant.ContextKeyUsingGroup),
			RequestPath: c.Request.URL.Path, Retry: common.GetPointer(0),
		})
		if selErr == nil && ch != nil {
			selected = ch.Id
		}
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer "+token.Key)
	engine.ServeHTTP(httptest.NewRecorder(), req)
	assert.NotZero(t, selected, "a cached self-use token must still route to its owner's channel")
}
