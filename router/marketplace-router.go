package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"net/http"

	"github.com/gin-gonic/gin"
)

// registerMarketplaceRoutes wires the token marketplace endpoints (plan §6).
// Every route passes through middleware.MarketplaceEnabled, which returns 404
// while the marketplace is disabled, so a disabled marketplace is
// indistinguishable from one whose routes do not exist (D10).
//
// Public listings live under /api/marketplace/listings; the buyer and seller
// self-service endpoints live under /api/user/marketplace; administrator
// endpoints live under /api/marketplace/admin.
func registerMarketplaceRoutes(apiRouter *gin.RouterGroup) {
	publicRoute := apiRouter.Group("/marketplace")
	publicRoute.Use(middleware.MarketplaceEnabled())
	{
		publicRoute.GET("/listings", controller.GetPublicMarketplaceListings)
		publicRoute.GET("/listings/:id", controller.GetPublicMarketplaceListing)
	}

	selfRoute := apiRouter.Group("/user/marketplace")
	selfRoute.Use(middleware.MarketplaceEnabled(), middleware.UserAuth())
	{
		// 卖家渠道
		// 可售端点清单：发布/购买页面据此展示每个套餐模式能卖什么、为什么不能卖。
		selfRoute.GET("/endpoints", controller.GetMarketplaceSellableEndpoints)
		selfRoute.GET("/channels", controller.GetMarketplaceSellerChannels)
		selfRoute.POST("/channels", controller.AddMarketplaceSellerChannel)
		selfRoute.PUT("/channels/:id", controller.UpdateMarketplaceSellerChannel)
		selfRoute.DELETE("/channels/:id", controller.DeleteMarketplaceSellerChannel)
		selfRoute.POST("/channels/:id/test",
			middleware.UserCriticalRateLimit("marketplace-channel-test"),
			controller.TestMarketplaceSellerChannel,
		)
		selfRoute.POST("/channels/:id/fetch_models",
			middleware.UserCriticalRateLimit("marketplace-channel-fetch-models"),
			controller.FetchMarketplaceSellerChannelModels,
		)
		selfRoute.POST("/channels/fetch_models",
			middleware.UserCriticalRateLimit("marketplace-channel-fetch-models"),
			controller.FetchMarketplaceSellerChannelDraftModels,
		)

		// 卖家挂单
		selfRoute.GET("/listings", controller.GetMarketplaceSellerListings)
		selfRoute.POST("/listings", retiredMarketplaceWrite)
		selfRoute.GET("/listings/:id", controller.GetMarketplaceSellerListing)
		selfRoute.PUT("/listings/:id", retiredMarketplaceWrite)
		selfRoute.POST("/listings/:id/publish", retiredMarketplaceWrite)
		selfRoute.POST("/listings/:id/pause", controller.PauseMarketplaceSellerListing)
		selfRoute.DELETE("/listings/:id", controller.DeleteMarketplaceSellerListing)

		// 买家订单
		selfRoute.GET("/orders", controller.GetMarketplaceBuyerOrders)
		selfRoute.POST("/orders", retiredMarketplaceWrite)
		selfRoute.GET("/orders/:id", controller.GetMarketplaceBuyerOrder)
		selfRoute.POST("/orders/:id/refund", controller.RequestMarketplaceOrderRefund)
		selfRoute.POST("/orders/:id/dispute", controller.CreateMarketplaceOrderDispute)

		// 卖家账本与提现
		selfRoute.GET("/ledger", controller.GetMarketplaceSellerLedger)
		selfRoute.GET("/ledger/summary", controller.GetMarketplaceSellerLedgerSummary)
		selfRoute.POST("/withdraw",
			middleware.UserCriticalRateLimit("marketplace-withdraw"),
			controller.WithdrawMarketplaceBalance,
		)
	}

	// 管理员：authz 资源 marketplace。
	//
	// settings 是唯一不被 MarketplaceEnabled() 拦截的管理员接口：它是打开开关的
	// 唯一入口，若也被 404 挡住，运营者就永远无法启用市场（默认 false）。
	// 它仍然要求管理员身份。
	adminSettingsRoute := apiRouter.Group("/marketplace/admin")
	adminSettingsRoute.Use(middleware.AdminAuth())
	{
		handlePermissionRoute(adminSettingsRoute, http.MethodGet, "/settings", authz.MarketplaceRead, controller.GetAdminMarketplaceSettings)
		handlePermissionRoute(adminSettingsRoute, http.MethodPut, "/settings", authz.MarketplaceWrite, controller.UpdateAdminMarketplaceSettings)
	}

	// 其余管理员接口在关闭时一律 404。MarketplaceEnabled 放在 AdminAuth 之前，
	// 与其他市场路由一致：关闭状态下未认证请求也得到 404 而不是 401，
	// 不暴露这些路由是否存在。
	adminRoute := apiRouter.Group("/marketplace/admin")
	adminRoute.Use(middleware.MarketplaceEnabled(), middleware.AdminAuth())
	{
		handlePermissionRoute(adminRoute, http.MethodGet, "/listings", authz.MarketplaceRead, controller.GetAdminMarketplaceListings)
		handlePermissionRoute(adminRoute, http.MethodPost, "/listings/:id/approve", authz.MarketplaceOperate, controller.ApproveMarketplaceListing)
		handlePermissionRoute(adminRoute, http.MethodPost, "/listings/:id/ban", authz.MarketplaceOperate, controller.BanMarketplaceListing)
		handlePermissionRoute(adminRoute, http.MethodGet, "/orders", authz.MarketplaceRead, controller.GetAdminMarketplaceOrders)
		handlePermissionRoute(adminRoute, http.MethodPost, "/orders/:id/refund", authz.MarketplaceOperate, controller.AdminRefundMarketplaceOrder)
		handlePermissionRoute(adminRoute, http.MethodGet, "/disputes", authz.MarketplaceRead, controller.GetAdminMarketplaceDisputes)
		handlePermissionRoute(adminRoute, http.MethodPost, "/disputes/:id/resolve", authz.MarketplaceOperate, controller.ResolveMarketplaceDispute)
	}
}

// Legacy reads, pause/refund/dispute and settlement stay available. New sales
// cannot create another mutable listing/package representation.
func retiredMarketplaceWrite(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusGone, gin.H{"success": false, "code": "marketplace_write_retired", "message": "Use package plans for new marketplace purchases and listings"})
}
