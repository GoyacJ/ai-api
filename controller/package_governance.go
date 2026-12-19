package controller

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Submitting for review deliberately exposes only the package's sales promise.
// All network probes finish before the owner/plan/channel transaction starts.
func SubmitPersonalPackageReview(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondMarketplaceNotFound(c)
		return
	}
	var request struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if err := readPackageRequest(c, &request, "expected_version"); err != nil {
		packagePlanError(c, err)
		return
	}
	var preview model.SubscriptionPlan
	if err := ownedChannelPlans(c).Where("id = ?", id).First(&preview).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	if preview.Version != request.ExpectedVersion {
		packagePlanError(c, errPackagePlanVersion)
		return
	}
	if preview.PublicationStatus == model.PlanPublicationArchived || preview.FulfillmentStatus == model.PlanFulfillmentBanned {
		packagePlanError(c, common.NewMessage("Invalid parameters"))
		return
	}
	if err := service.ValidateChannelPlan(&preview, false); err != nil {
		packagePlanError(c, err)
		return
	}
	channel, err := model.GetChannelById(preview.ChannelId, true)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	tested, err := packageChannelFingerprint(channel)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	var models, endpoints []string
	if err := common.UnmarshalJsonStr(preview.Models, &models); err != nil {
		packagePlanError(c, err)
		return
	}
	if err := common.UnmarshalJsonStr(preview.Endpoints, &endpoints); err != nil {
		packagePlanError(c, err)
		return
	}
	for _, endpoint := range endpoints {
		endpointType := service.MarketplaceProbeEndpointType(endpoint)
		if endpointType == "" {
			packagePlanError(c, common.NewMessage("Invalid parameters"))
			return
		}
		for _, name := range models {
			result := testChannel(c.Request.Context(), channel, c.GetInt("id"), name, endpointType, false)
			if result.localErr != nil || result.newAPIError != nil {
				packagePlanError(c, common.NewMessage("Operation failed"))
				return
			}
		}
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		user, err := model.LockPackageParticipant(tx, c.GetInt("id"))
		if err != nil {
			return err
		}
		if user.Status != common.UserStatusEnabled {
			return gorm.ErrRecordNotFound
		}
		plan, err := model.LockSubscriptionPlan(tx, id)
		if err != nil {
			return err
		}
		if plan.OwnerUserId != c.GetInt("id") || plan.ServiceScope != model.SubscriptionServiceChannel {
			return gorm.ErrRecordNotFound
		}
		if plan.Version != request.ExpectedVersion {
			return errPackagePlanVersion
		}
		channel, err := model.LockPackageChannel(tx, plan.ChannelId)
		if err != nil {
			return err
		}
		current, err := packageChannelFingerprint(channel)
		if err != nil {
			return err
		}
		if current != tested {
			return errPackagePlanVersion
		}
		if err := service.ValidateChannelPlanInTx(tx, plan, false); err != nil {
			return err
		}
		fingerprint, err := service.PackagePlanReviewFingerprint(plan, channel)
		if err != nil {
			return err
		}
		result := tx.Model(&model.SubscriptionPlan{}).Where("id = ? AND owner_user_id = ? AND version = ?", id, plan.OwnerUserId, request.ExpectedVersion).Updates(map[string]any{"review_status": service.PackageReviewPending, "review_fingerprint": fingerprint, "version": request.ExpectedVersion + 1})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errPackagePlanVersion
		}
		return nil
	})
	if err != nil {
		packagePlanError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(id)
	recordManageAudit(c, "package.plan.submit_review", map[string]any{"id": id})
	common.ApiSuccess(c, gin.H{"id": id, "review_status": service.PackageReviewPending, "version": request.ExpectedVersion + 1})
}

func GetAdminPackagePlans(c *gin.Context) {
	query := model.DB.Model(&model.SubscriptionPlan{}).Where("service_scope = ? AND (publication_status IN ? OR review_status IN ?)", model.SubscriptionServiceChannel, []string{model.PlanPublicationPublished, model.PlanPublicationUnpublished, model.PlanPublicationArchived}, []string{service.PackageReviewPending, service.PackageReviewApproved, service.PackageReviewRejected})
	if status := c.Query("review_status"); status != "" {
		query = query.Where("review_status = ?", status)
	}
	page := common.GetPageQuery(c)
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	var plans []model.SubscriptionPlan
	// The admin listing never loads credentials, channel settings or price rules.
	if err := query.Order("id DESC").Limit(page.GetPageSize()).Offset(page.GetStartIdx()).Find(&plans).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	type governancePlan struct {
		publicPackagePlan
		PublicationStatus string `json:"publication_status"`
		FulfillmentStatus string `json:"fulfillment_status"`
		ReviewStatus      string `json:"review_status"`
	}
	rows := make([]governancePlan, 0, len(plans))
	for _, plan := range plans {
		public, err := publicPackagePlanFrom(plan)
		if err != nil {
			packagePlanError(c, err)
			return
		}
		rows = append(rows, governancePlan{public, plan.PublicationStatus, plan.FulfillmentStatus, plan.ReviewStatus})
	}
	page.SetItems(rows)
	page.SetTotal(int(total))
	common.ApiSuccess(c, page)
}

func GovernPackagePlan(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondMarketplaceNotFound(c)
		return
	}
	var request struct {
		ExpectedVersion int64 `json:"expected_version"`
	}
	if err := readPackageRequest(c, &request, "expected_version"); err != nil {
		packagePlanError(c, err)
		return
	}
	action := c.Param("action")
	if action == "" {
		_, action, _ = strings.Cut(c.FullPath()[strings.LastIndex(c.FullPath(), "/"):], "/")
	}
	switch action {
	case "approve":
		err = service.GovernPackagePlanReview(id, request.ExpectedVersion, true)
	case "reject":
		err = service.GovernPackagePlanReview(id, request.ExpectedVersion, false)
	case "ban":
		err = service.GovernPackagePlanFulfillment(id, request.ExpectedVersion, true)
	case "resume":
		err = service.GovernPackagePlanFulfillment(id, request.ExpectedVersion, false)
	default:
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if err != nil {
		packagePlanError(c, err)
		return
	}
	recordManageAudit(c, "package.plan.governance", map[string]any{"id": id, "action": action})
	common.ApiSuccess(c, gin.H{"id": id, "version": request.ExpectedVersion + 1})
}
