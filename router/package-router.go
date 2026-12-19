package router

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerPackageRoutes(apiRouter *gin.RouterGroup) {
	governance := apiRouter.Group("/marketplace/admin/plans", middleware.MarketplaceEnabled(), middleware.AdminAuth())
	handlePermissionRoute(governance, http.MethodGet, "", authz.MarketplaceRead, controller.GetAdminPackagePlans)
	for _, action := range []string{"approve", "reject", "ban", "resume"} {
		handlePermissionRoute(governance, http.MethodPost, "/:id/"+action, authz.MarketplaceOperate, middleware.UserCriticalRateLimit("package-governance"), controller.GovernPackagePlan)
	}
	public := apiRouter.Group("/marketplace/plans", middleware.MarketplaceEnabled())
	public.GET("", controller.GetPublicPackagePlans)
	public.GET("/:id", controller.GetPublicPackagePlan)
	public.GET("/:id/cover", controller.GetPackagePlanCover)
	public.POST("/:id/quote", middleware.UserAuth(), middleware.DisableCache(), controller.QuotePackagePlan)
	middleware.DeclareAccessTokenScopeRoute(http.MethodPost, joinPaths(public.BasePath(), "/:id/quote"), "marketplace_self:read")
	personal := apiRouter.Group("/user", middleware.UserAuth(), middleware.DisableCache())
	for _, route := range []struct {
		method, path, scope string
		handler             gin.HandlerFunc
	}{
		{http.MethodGet, "/plans", "marketplace_self:read", controller.GetPersonalPackagePlans},
		{http.MethodGet, "/plans/:id", "marketplace_self:read", controller.GetPersonalPackagePlan},
		{http.MethodGet, "/plans/:id/cover", "marketplace_self:read", controller.GetPersonalPackagePlanCover},
		{http.MethodPost, "/plans", "marketplace_self:write", controller.SavePersonalPackagePlan},
		{http.MethodPut, "/plans/:id", "marketplace_self:write", controller.SavePersonalPackagePlan},
		{http.MethodPost, "/plans/:id/submit_review", "marketplace_self:write", controller.SubmitPersonalPackageReview},
		{http.MethodPost, "/plans/:id/publish", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodPost, "/plans/:id/unpublish", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodPost, "/plans/:id/stop", "marketplace_self:write", controller.ChangePersonalPackageFulfillment},
		{http.MethodPost, "/plans/:id/resume", "marketplace_self:write", controller.ChangePersonalPackageFulfillment},
		{http.MethodPost, "/plans/:id/archive", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodDelete, "/plans/:id", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodGet, "/entitlements", "wallet:read", controller.GetUnifiedEntitlements},
		{http.MethodGet, "/subscription/plans", "marketplace_self:read", controller.GetPersonalPackagePlans},
		{http.MethodGet, "/subscription/plans/:id", "marketplace_self:read", controller.GetPersonalPackagePlan},
		{http.MethodPost, "/subscription/plans", "marketplace_self:write", controller.SavePersonalPackagePlan},
		{http.MethodPut, "/subscription/plans/:id", "marketplace_self:write", controller.SavePersonalPackagePlan},
		{http.MethodPost, "/subscription/plans/:id/publish", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodPost, "/subscription/plans/:id/unpublish", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodPost, "/subscription/plans/:id/archive", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodDelete, "/subscription/plans/:id", "marketplace_self:write", controller.ChangePersonalPackagePublication},
		{http.MethodPost, "/marketplace/purchases", "marketplace_self:write", controller.PurchasePackagePlan},
		{http.MethodGet, "/subscriptions", "wallet:read", controller.GetUnifiedEntitlements},
		{http.MethodGet, "/marketplace/entitlements", "marketplace_self:read", controller.GetUnifiedEntitlements},
		{http.MethodGet, "/subscription/orders", "wallet:read", controller.GetUnifiedPackageOrders},
	} {
		middleware.DeclareAccessTokenScopeRoute(route.method, joinPaths(personal.BasePath(), route.path), route.scope)
		handlers := []gin.HandlerFunc{}
		if route.method != http.MethodGet {
			handlers = append(handlers, middleware.UserCriticalRateLimit("package-management"))
		}
		if route.path == "/marketplace/purchases" || strings.HasSuffix(route.path, "/:id/publish") {
			handlers = append(handlers, middleware.MarketplaceEnabled())
		}
		personal.Handle(route.method, route.path, append(handlers, route.handler)...)
	}
}
