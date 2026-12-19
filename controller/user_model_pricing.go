package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// Personal pricing deliberately has no owner parameter. Authentication supplies
// the only owner identity, including when the caller is an administrator.
func userModelPricingOwner(c *gin.Context) int {
	owner := c.GetInt("id")
	if owner <= 0 {
		common.ApiErrorStatus(c, http.StatusUnauthorized, common.NewMessage("Authentication required"))
		return 0
	}
	if c.Query("owner_user_id") != "" || c.Query("owner") != "" || c.Query("user_id") != "" {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Personal pricing does not accept an owner"))
		return 0
	}
	return owner
}

func userModelPricingError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrUserModelPricingConflict) {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Personal model pricing changed; reload before saving"))
		return
	}
	common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Personal model pricing request failed: {{.Reason}}", map[string]any{"Reason": err.Error()}))
}

func GetUserModelPricingConfig(c *gin.Context) {
	owner := userModelPricingOwner(c)
	if owner == 0 {
		return
	}
	snapshot, err := model.GetUserModelPricingSnapshot(owner, c.QueryArray("model"))
	if err != nil {
		userModelPricingError(c, err)
		return
	}
	common.ApiSuccess(c, snapshot)
}

func GetPlatformModelPricingTemplate(c *gin.Context) {
	owner := userModelPricingOwner(c)
	if owner == 0 {
		return
	}
	template, err := model.GetPlatformModelPricingTemplate(owner, c.Query("model_name"), c.Query("provider_key"))
	if err != nil {
		userModelPricingError(c, err)
		return
	}
	common.ApiSuccess(c, template)
}

// decodeUserModelPricingRequest rejects unknown identity/management fields at
// every request-envelope level instead of silently accepting a foreign owner.
func decodeUserModelPricingRequest(c *gin.Context, target any, batch bool) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	var body map[string]any
	if err := common.DecodeJson(c.Request.Body, &body); err != nil || body == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return false
	}
	allowed := map[string]bool{"model_name": true, "provider_key": true, "pricing": true}
	if batch {
		allowed = map[string]bool{"changes": true}
	}
	for key := range body {
		if !allowed[key] {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return false
		}
	}
	if batch {
		changes, ok := body["changes"].([]any)
		if !ok {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
			return false
		}
		for _, raw := range changes {
			change, ok := raw.(map[string]any)
			if !ok {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return false
			}
			for key := range change {
				switch key {
				case "model_name", "provider_key", "pricing", "expected_version", "reset":
				default:
					common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
					return false
				}
			}
		}
	}
	encoded, err := common.Marshal(body)
	if err != nil || common.Unmarshal(encoded, target) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return false
	}
	return true
}

func UpdateUserModelPricingConfig(c *gin.Context) {
	owner := userModelPricingOwner(c)
	if owner == 0 {
		return
	}
	var request struct {
		Changes []model.UserModelPricingChange `json:"changes"`
	}
	if !decodeUserModelPricingRequest(c, &request, true) {
		return
	}
	if err := model.UpdateUserModelPricing(owner, request.Changes); err != nil {
		userModelPricingError(c, err)
		return
	}
	names := make([]string, 0, len(request.Changes))
	for _, change := range request.Changes {
		names = append(names, change.ModelName)
	}
	recordManageAudit(c, "user.model_pricing.update", map[string]any{"owner_user_id": owner, "models": names})
	snapshot, err := model.GetUserModelPricingSnapshot(owner, names)
	if err != nil {
		userModelPricingError(c, err)
		return
	}
	common.ApiSuccess(c, snapshot)
}

type userModelPricingPreviewRequest struct {
	ModelName   string              `json:"model_name"`
	ProviderKey string              `json:"provider_key"`
	Pricing     model.PricingValues `json:"pricing"`
}

func PreviewUserModelPricing(c *gin.Context) {
	owner := userModelPricingOwner(c)
	if owner == 0 {
		return
	}
	var request userModelPricingPreviewRequest
	if !decodeUserModelPricingRequest(c, &request, false) {
		return
	}
	preview, err := model.PreviewUserModelPricing(owner, request.ModelName, request.ProviderKey, request.Pricing)
	if err != nil {
		userModelPricingError(c, err)
		return
	}
	common.ApiSuccess(c, preview)
}

func PreviewUserModelPricingConversion(c *gin.Context) {
	owner := userModelPricingOwner(c)
	if owner == 0 {
		return
	}
	var request userModelPricingPreviewRequest
	if !decodeUserModelPricingRequest(c, &request, false) {
		return
	}
	preview, err := model.PreviewUserModelPricingConversion(owner, request.ModelName, request.ProviderKey, request.Pricing)
	if err != nil {
		userModelPricingError(c, err)
		return
	}
	common.ApiSuccess(c, preview)
}
