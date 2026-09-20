package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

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
		selfRoute.GET("/channels", controller.GetMarketplaceSellerChannels)
		selfRoute.POST("/channels", controller.AddMarketplaceSellerChannel)
		selfRoute.PUT("/channels/:id", controller.UpdateMarketplaceSellerChannel)
		selfRoute.DELETE("/channels/:id", controller.DeleteMarketplaceSellerChannel)
		selfRoute.POST("/channels/:id/test",
			middleware.UserCriticalRateLimit("marketplace-channel-test"),
			controller.TestMarketplaceSellerChannel,
		)

		// 卖家挂单
		selfRoute.GET("/listings", controller.GetMarketplaceSellerListings)
		selfRoute.POST("/listings", controller.CreateMarketplaceSellerListing)
		selfRoute.GET("/listings/:id", controller.GetMarketplaceSellerListing)
		selfRoute.PUT("/listings/:id", controller.UpdateMarketplaceSellerListing)
		selfRoute.POST("/listings/:id/publish", controller.PublishMarketplaceSellerListing)
		selfRoute.POST("/listings/:id/pause", controller.PauseMarketplaceSellerListing)
		selfRoute.DELETE("/listings/:id", controller.DeleteMarketplaceSellerListing)

		// 买家订单
		selfRoute.GET("/orders", controller.GetMarketplaceBuyerOrders)
		selfRoute.POST("/orders", controller.PurchaseMarketplaceOrder)
		selfRoute.GET("/orders/:id", controller.GetMarketplaceBuyerOrder)
		selfRoute.POST("/orders/:id/refund", controller.RequestMarketplaceOrderRefund)

		// 卖家账本与提现
		selfRoute.GET("/ledger", controller.GetMarketplaceSellerLedger)
		selfRoute.GET("/ledger/summary", controller.GetMarketplaceSellerLedgerSummary)
		selfRoute.POST("/withdraw",
			middleware.UserCriticalRateLimit("marketplace-withdraw"),
			controller.WithdrawMarketplaceBalance,
		)
	}

	// 管理员：authz 资源 marketplace
	adminRoute := apiRouter.Group("/marketplace/admin")
	adminRoute.Use(middleware.MarketplaceEnabled(), middleware.AdminAuth())
	{
		adminRoute.GET("/listings", middleware.RequirePermission(authz.MarketplaceRead), controller.GetAdminMarketplaceListings)
		adminRoute.POST("/listings/:id/ban", middleware.RequirePermission(authz.MarketplaceOperate), controller.BanMarketplaceListing)
		adminRoute.GET("/orders", middleware.RequirePermission(authz.MarketplaceRead), controller.GetAdminMarketplaceOrders)
		adminRoute.POST("/orders/:id/refund", middleware.RequirePermission(authz.MarketplaceOperate), controller.AdminRefundMarketplaceOrder)
		adminRoute.GET("/settings", middleware.RequirePermission(authz.MarketplaceRead), controller.GetAdminMarketplaceSettings)
		adminRoute.PUT("/settings", middleware.RequirePermission(authz.MarketplaceWrite), controller.UpdateAdminMarketplaceSettings)
	}
}
