package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/setting/marketplace_setting"

	"github.com/gin-gonic/gin"
)

// MarketplaceEnabled 在市场运营开关关闭时让所有市场路由返回 404，
// 使关闭状态下的行为与路由不存在一致（D10）。
func MarketplaceEnabled() func(c *gin.Context) {
	return func(c *gin.Context) {
		if !marketplace_setting.GetMarketplaceSetting().Enabled {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}
		c.Next()
	}
}
