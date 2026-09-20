package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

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
	}
}
