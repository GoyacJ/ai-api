package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"

	"github.com/gin-gonic/gin"
)

// registerMarketplaceRoutes wires the token marketplace endpoints. Every route
// passes through middleware.MarketplaceEnabled, which returns 404 while the
// marketplace is disabled, so a disabled marketplace is indistinguishable from
// one whose routes do not exist (D10).
func registerMarketplaceRoutes(apiRouter *gin.RouterGroup) {
	marketplaceRoute := apiRouter.Group("/marketplace")
	marketplaceRoute.Use(middleware.MarketplaceEnabled())

	sellerRoute := marketplaceRoute.Group("/seller")
	sellerRoute.Use(middleware.UserAuth())
	{
		sellerRoute.GET("/channels", controller.GetMarketplaceSellerChannels)
		sellerRoute.POST("/channels", controller.AddMarketplaceSellerChannel)
		sellerRoute.PUT("/channels/:id", controller.UpdateMarketplaceSellerChannel)
		sellerRoute.DELETE("/channels/:id", controller.DeleteMarketplaceSellerChannel)
		sellerRoute.POST("/channels/:id/test",
			middleware.UserCriticalRateLimit("marketplace-channel-test"),
			controller.TestMarketplaceSellerChannel,
		)

		sellerRoute.GET("/listings", controller.GetMarketplaceSellerListings)
		sellerRoute.POST("/listings", controller.CreateMarketplaceSellerListing)
		sellerRoute.GET("/listings/:id", controller.GetMarketplaceSellerListing)
		sellerRoute.PUT("/listings/:id", controller.UpdateMarketplaceSellerListing)
		sellerRoute.POST("/listings/:id/publish", controller.PublishMarketplaceSellerListing)
		sellerRoute.POST("/listings/:id/pause", controller.PauseMarketplaceSellerListing)
		sellerRoute.DELETE("/listings/:id", controller.DeleteMarketplaceSellerListing)
	}
}
