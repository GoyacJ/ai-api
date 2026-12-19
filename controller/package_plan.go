package controller

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Package editors cannot submit ownership, lifecycle, provider-payment or group
// privileges. Arrays are encoded only after the strict request contract passes.
type channelPlanRequest struct {
	ExpectedVersion         int64                   `json:"expected_version"`
	ActivatePersonalPricing bool                    `json:"activate_personal_pricing"`
	ReplaceLegacySalePrice  bool                    `json:"replace_legacy_sale_price"`
	Title                   string                  `json:"title"`
	Subtitle                string                  `json:"description"`
	ChannelId               int                     `json:"channel_id"`
	Models                  []string                `json:"models"`
	ModelPrices             []planModelPriceRequest `json:"model_prices"`
	Mode                    string                  `json:"mode"`
	PriceAmount             float64                 `json:"price_amount"`
	Currency                string                  `json:"currency"`
	TotalAmount             int64                   `json:"total_amount"`
	ServiceStartTime        int64                   `json:"service_start_time"`
	ServiceEndTime          int64                   `json:"service_end_time"`
	Quantity                int                     `json:"quantity"`
	MaxRequestsPerMinute    int                     `json:"max_requests_per_minute"`
	MaxConcurrency          int                     `json:"max_concurrency"`
	BillingMultiplier       *float64                `json:"billing_multiplier"`
	MaxPurchasePerUser      int                     `json:"max_purchase_per_user"`
	SortOrder               int                     `json:"sort_order"`
	// CoverImage is a data:image/...;base64 URI. An explicit empty string
	// removes the current image; leaving the field out keeps it.
	CoverImage *string `json:"cover_image"`
}

type planModelPriceRequest struct {
	Model       string  `json:"model"`
	InputPrice  float64 `json:"input_price"`
	OutputPrice float64 `json:"output_price"`
}

// planEndpointsFor derives the sellable endpoint set from the personal channel
// instead of asking the seller to pick endpoints by hand.
//
// A quota package prices models per token, so only the channel's token-metered
// text endpoints are sold: deriving every candidate the channel could serve
// would publish image or audio endpoints the model price list cannot charge for.
// A time package includes model usage in its window, so every endpoint the
// channel can serve is sellable.
func planEndpointsFor(channel *model.Channel, mode string) ([]string, error) {
	switch mode {
	case model.SubscriptionPackageModeQuota:
		return service.MarketplaceTextEndpointCandidates(channel), nil
	case model.SubscriptionPackageModeTime:
		return service.MarketplaceEndpointEligibilityForChannel(channel, mode), nil
	default:
		return nil, common.NewMessage("Invalid parameters")
	}
}

// planCoverImage validates an uploaded display image; nil keeps the stored one.
func planCoverImage(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	return service.NormalizePackagePlanCoverImage(*raw)
}

var errPackagePlanVersion = errors.New("package plan version conflict")

func readPackageRequest(c *gin.Context, target any, allowed ...string) error {
	raw, err := c.GetRawData()
	if err != nil {
		return err
	}
	var fields map[string]any
	if err := common.Unmarshal(raw, &fields); err != nil {
		return common.NewMessage("Invalid parameters")
	}
	if fields == nil {
		return common.NewMessage("Invalid parameters")
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			// A field the server does not know is almost always a frontend/server
			// version mismatch, and "Invalid parameters" alone makes that impossible
			// to diagnose from a bug report. Name the field in the server log while
			// still keeping the client response generic.
			common.SysError(common.LogText("rejected package request: unsupported field %q", key))
			return common.NewMessage("Invalid parameters")
		}
	}
	return common.Unmarshal(raw, target)
}

func packagePlanError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		respondMarketplaceNotFound(c)
		return
	}
	if errors.Is(err, service.ErrPackageQuoteChanged) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Package quote changed or expired; request a new quote", "code": "quote_version_conflict"})
		return
	}
	if errors.Is(err, errPackagePlanVersion) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Invalid parameters", "code": "plan_version_conflict"})
		return
	}
	common.ApiError(c, err)
}

// attachPlanSoldCounts fills SoldCount from committed orders. Refunded and
// cancelled orders return their seat, matching the purchase-time quantity check.
func attachPlanSoldCounts(plans []model.SubscriptionPlan, items []publicPackagePlan) error {
	if len(plans) == 0 || len(plans) != len(items) {
		return nil
	}
	ids := make([]int, 0, len(plans))
	for _, plan := range plans {
		ids = append(ids, plan.Id)
	}
	var rows []struct {
		SubscriptionPlanId int
		Count              int64
	}
	if err := model.DB.Model(&model.MarketplaceOrder{}).
		Select("subscription_plan_id, count(*) as count").
		Where("subscription_plan_id IN ? AND status NOT IN ?", ids, []string{constant.MarketplaceOrderStatusRefunded, constant.MarketplaceOrderStatusCancelled}).
		Group("subscription_plan_id").Scan(&rows).Error; err != nil {
		return err
	}
	counts := make(map[int]int64, len(rows))
	for _, row := range rows {
		counts[row.SubscriptionPlanId] = row.Count
	}
	for i := range items {
		items[i].SoldCount = counts[plans[i].Id]
	}
	return nil
}

// GetPackagePlanCover serves a published plan's display image. Buyers need it
// without loading the base64 payload inside every plan list payload.
func GetPackagePlanCover(c *gin.Context) {
	servePackagePlanCover(c, false)
}

// GetPersonalPackagePlanCover serves the owner's own cover, including drafts.
func GetPersonalPackagePlanCover(c *gin.Context) {
	servePackagePlanCover(c, true)
}

func servePackagePlanCover(c *gin.Context, ownerOnly bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondMarketplaceNotFound(c)
		return
	}
	var plan model.SubscriptionPlan
	if err := model.DB.Select("id", "owner_user_id", "service_scope", "publication_status", "cover_image").
		Where("id = ?", id).First(&plan).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	if plan.ServiceScope != model.SubscriptionServiceChannel {
		respondMarketplaceNotFound(c)
		return
	}
	owned := c.GetInt("id") > 0 && plan.OwnerUserId == c.GetInt("id")
	if ownerOnly && !owned || !ownerOnly && plan.PublicationStatus != model.PlanPublicationPublished {
		respondMarketplaceNotFound(c)
		return
	}
	mediaType, payload, ok := strings.Cut(strings.TrimPrefix(string(plan.CoverImage), "data:"), ";base64,")
	if !ok || payload == "" {
		respondMarketplaceNotFound(c)
		return
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(decoded) == 0 {
		respondMarketplaceNotFound(c)
		return
	}
	// A published cover is public content; the owner's draft copy must not be
	// stored by shared proxies.
	if ownerOnly {
		c.Header("Cache-Control", "private, max-age=60")
	} else {
		c.Header("Cache-Control", "public, max-age=300")
	}
	c.Data(http.StatusOK, mediaType, decoded)
}

func ownedChannelPlans(c *gin.Context) *gorm.DB {
	return model.DB.Model(&model.SubscriptionPlan{}).Where("owner_user_id = ? AND service_scope = ?", c.GetInt("id"), model.SubscriptionServiceChannel)
}

func GetPersonalPackagePlans(c *gin.Context) {
	page := common.GetPageQuery(c)
	query := ownedChannelPlans(c)
	if state := c.Query("publication_status"); state != "" {
		query = query.Where("publication_status = ?", state)
	}
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	rows := make([]model.SubscriptionPlan, 0)
	if err := query.Order("sort_order DESC, id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&rows).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	items := make([]personalPackagePlan, 0, len(rows))
	for _, row := range rows {
		item, err := personalPackagePlanFrom(row)
		if err != nil {
			packagePlanError(c, err)
			return
		}
		items = append(items, item)
	}
	publicItems := make([]publicPackagePlan, 0, len(items))
	for _, item := range items {
		publicItems = append(publicItems, item.publicPackagePlan)
	}
	if err := attachPlanSoldCounts(rows, publicItems); err != nil {
		packagePlanError(c, err)
		return
	}
	for i := range items {
		items[i].publicPackagePlan = publicItems[i]
	}
	page.SetItems(items)
	page.SetTotal(int(total))
	common.ApiSuccess(c, page)
}

func GetPersonalPackagePlan(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondMarketplaceNotFound(c)
		return
	}
	var plan model.SubscriptionPlan
	if err := ownedChannelPlans(c).Where("id = ?", id).First(&plan).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	result, err := personalPackagePlanFrom(plan)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func SavePersonalPackagePlan(c *gin.Context) {
	var request channelPlanRequest
	if err := readPackageRequest(c, &request, "expected_version", "activate_personal_pricing", "replace_legacy_sale_price", "title", "description", "channel_id", "models", "model_prices", "mode", "price_amount", "currency", "total_amount", "service_start_time", "service_end_time", "quantity", "max_requests_per_minute", "max_concurrency", "billing_multiplier", "max_purchase_per_user", "sort_order", "cover_image"); err != nil {
		packagePlanError(c, err)
		return
	}
	request.Title = strings.TrimSpace(request.Title)
	if request.Title == "" || len(request.Title) > 128 || len(request.Subtitle) > 255 || request.MaxPurchasePerUser < 0 {
		packagePlanError(c, common.NewMessage("Invalid parameters"))
		return
	}
	if len(request.Models) == 0 || len(request.Models) > 100 {
		packagePlanError(c, common.NewMessage("Invalid parameters"))
		return
	}
	seen := make(map[string]bool, len(request.Models))
	for _, value := range request.Models {
		if value == "" || value != strings.TrimSpace(value) || len(value) > 255 || seen[value] {
			packagePlanError(c, common.NewMessage("Invalid parameters"))
			return
		}
		seen[value] = true
	}
	modelsJSON, err := common.Marshal(request.Models)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	modelPrices := make([]model.MarketplaceModelPrice, 0, len(request.ModelPrices))
	for _, price := range request.ModelPrices {
		modelPrices = append(modelPrices, model.MarketplaceModelPrice{Model: price.Model, InputPrice: price.InputPrice, OutputPrice: price.OutputPrice})
	}
	modelPricesJSON, err := common.Marshal(modelPrices)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	coverImage, err := planCoverImage(request.CoverImage)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	channel, err := model.GetChannelById(request.ChannelId, false)
	if err != nil || !channel.IsPersonal() || channel.OwnerUserId != c.GetInt("id") {
		packagePlanError(c, common.NewMessage("Channel is unavailable"))
		return
	}
	// Endpoints are no longer chosen by the seller: the personal channel defines
	// what it can serve, and the server derives the sellable set from it.
	endpoints, err := planEndpointsFor(channel, request.Mode)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	if len(endpoints) == 0 {
		packagePlanError(c, common.NewMessage("This channel has no sellable endpoint for the selected package type"))
		return
	}
	endpointsJSON, err := common.Marshal(endpoints)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	multiplier := 1.0
	if request.BillingMultiplier != nil {
		multiplier = *request.BillingMultiplier
	}
	currency := request.Currency
	if currency == "" {
		currency = "USD"
	}
	plan := model.SubscriptionPlan{OwnerUserId: c.GetInt("id"), ServiceScope: model.SubscriptionServiceChannel, ChannelId: request.ChannelId, PublicationStatus: model.PlanPublicationDraft, FulfillmentStatus: model.PlanFulfillmentActive, Version: 1, ReviewStatus: service.PackageReviewNone, Title: request.Title, Subtitle: request.Subtitle, Models: string(modelsJSON), ModelPrices: string(modelPricesJSON), Endpoints: string(endpointsJSON), Mode: request.Mode, PriceAmount: request.PriceAmount, Currency: currency, TotalAmount: request.TotalAmount, ServiceStartTime: request.ServiceStartTime, ServiceEndTime: request.ServiceEndTime, Quantity: request.Quantity, DurationUnit: model.SubscriptionDurationCustom, DurationValue: 1, MaxRequestsPerMinute: request.MaxRequestsPerMinute, MaxConcurrency: request.MaxConcurrency, BillingMultiplier: multiplier, MaxPurchasePerUser: request.MaxPurchasePerUser, SortOrder: request.SortOrder, CoverImage: model.LongText(coverImage), QuotaResetPeriod: model.SubscriptionResetNever, AllowWalletOverflow: common.GetPointer(false), AllowBalancePay: common.GetPointer(true), Enabled: true}
	id := 0
	if raw := c.Param("id"); raw != "" {
		id, err = strconv.Atoi(raw)
		if err != nil || id <= 0 {
			respondMarketplaceNotFound(c)
			return
		}
	}
	if id == 0 && request.ExpectedVersion != 0 {
		packagePlanError(c, errPackagePlanVersion)
		return
	}
	if id == 0 && (request.ActivatePersonalPricing || request.ReplaceLegacySalePrice) {
		packagePlanError(c, common.NewMessage("Invalid parameters"))
		return
	}
	if err := service.ValidateChannelPlan(&plan, false); err != nil {
		packagePlanError(c, err)
		return
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		participant, err := model.LockPackageParticipant(tx, c.GetInt("id"))
		if err != nil {
			return err
		}
		if participant.Status != common.UserStatusEnabled {
			return gorm.ErrRecordNotFound
		}
		if id == 0 {
			if _, err := model.LockPackageChannel(tx, plan.ChannelId); err != nil {
				return err
			}
			if err := service.ValidateChannelPlanInTx(tx, &plan, false); err != nil {
				return err
			}
			if err := tx.Create(&plan).Error; err != nil {
				return err
			}
			return model.ReplaceSubscriptionPlanModels(tx, plan.Id, request.Models)
		}
		original, err := model.LockSubscriptionPlan(tx, id)
		if err != nil {
			return err
		}
		if original.OwnerUserId != c.GetInt("id") || original.ServiceScope != model.SubscriptionServiceChannel {
			return gorm.ErrRecordNotFound
		}
		if original.Version != request.ExpectedVersion {
			return errPackagePlanVersion
		}
		if request.ActivatePersonalPricing && original.LegacyPricing == "" || request.ReplaceLegacySalePrice && original.LegacyPriceQuota == nil {
			return common.NewMessage("Invalid parameters")
		}
		if original.PublicationStatus == model.PlanPublicationArchived || original.FulfillmentStatus != model.PlanFulfillmentActive {
			return common.NewMessage("Invalid parameters")
		}
		if original.ChannelId != plan.ChannelId || original.Mode != plan.Mode {
			var count int64
			orders := tx.Model(&model.MarketplaceOrder{}).Where("subscription_plan_id = ?", id)
			// A binding can never change once it has appeared in an order, including
			// historical terminal orders. A different channel needs a new package.
			if original.ChannelId == plan.ChannelId {
				orders = orders.Where("status NOT IN ? OR reserved_tokens > 0", []string{constant.MarketplaceOrderStatusExpired, constant.MarketplaceOrderStatusExhausted, constant.MarketplaceOrderStatusRefunded, constant.MarketplaceOrderStatusCancelled})
			}
			if err := orders.Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return common.NewMessage("Invalid parameters")
			}
		}

		if _, err := model.LockPackageChannel(tx, plan.ChannelId); err != nil {
			return err
		}
		if err := service.ValidateChannelPlanInTx(tx, &plan, false); err != nil {
			return err
		}
		if request.CoverImage == nil {
			// Editing other fields must not silently delete the display image.
			plan.CoverImage = original.CoverImage
		}
		plan.LegacyPricing = original.LegacyPricing
		plan.LegacyPriceQuota = original.LegacyPriceQuota
		if request.ActivatePersonalPricing {
			plan.LegacyPricing = ""
		}
		if request.ReplaceLegacySalePrice {
			plan.LegacyPriceQuota = nil
			if _, err := model.SubscriptionPriceToWalletQuota(plan.PriceAmount); err != nil {
				return err
			}
		}
		if original.PublicationStatus == model.PlanPublicationPublished || request.ActivatePersonalPricing {
			if err := service.ValidateChannelPlanInTx(tx, &plan, true); err != nil {
				return err
			}
		}
		plan.Id = id
		plan.Version = original.Version + 1
		plan.PublicationStatus = original.PublicationStatus
		// New capabilities have not passed publication probes. Price/metadata
		// edits can remain published; changed delivery promises must be tested.
		if original.PublicationStatus == model.PlanPublicationPublished && (original.ChannelId != plan.ChannelId || original.Models != plan.Models || original.ModelPrices != plan.ModelPrices || original.Endpoints != plan.Endpoints || original.Mode != plan.Mode) {
			plan.PublicationStatus = model.PlanPublicationUnpublished
		}
		plan.FulfillmentStatus = original.FulfillmentStatus
		plan.FulfillmentSuspensionReason = original.FulfillmentSuspensionReason
		plan.ReviewStatus = original.ReviewStatus
		plan.ReviewFingerprint = original.ReviewFingerprint
		plan.CreatedAt = original.CreatedAt
		updates := map[string]any{"publication_status": plan.PublicationStatus, "title": plan.Title, "subtitle": plan.Subtitle, "channel_id": plan.ChannelId, "models": plan.Models, "model_prices": plan.ModelPrices, "endpoints": plan.Endpoints, "mode": plan.Mode, "price_amount": plan.PriceAmount, "currency": plan.Currency, "total_amount": plan.TotalAmount, "total_tokens": plan.TotalTokens, "custom_seconds": plan.CustomSeconds, "service_start_time": plan.ServiceStartTime, "service_end_time": plan.ServiceEndTime, "quantity": plan.Quantity, "max_requests_per_minute": plan.MaxRequestsPerMinute, "max_concurrency": plan.MaxConcurrency, "billing_multiplier": plan.BillingMultiplier, "max_purchase_per_user": plan.MaxPurchasePerUser, "sort_order": plan.SortOrder, "cover_image": plan.CoverImage, "legacy_pricing": plan.LegacyPricing, "legacy_price_quota": plan.LegacyPriceQuota, "version": plan.Version, "updated_at": common.GetTimestamp()}
		result := tx.Model(&model.SubscriptionPlan{}).Where("id = ? AND owner_user_id = ? AND version = ?", id, plan.OwnerUserId, request.ExpectedVersion).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errPackagePlanVersion
		}
		return model.ReplaceSubscriptionPlanModels(tx, plan.Id, request.Models)
	})
	if err != nil {
		packagePlanError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(plan.Id)
	recordManageAudit(c, "package.plan.save", map[string]any{"id": plan.Id, "version": plan.Version})
	result, err := personalPackagePlanFrom(plan)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func ChangePersonalPackagePublication(c *gin.Context) {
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
	state := model.PlanPublicationUnpublished
	if strings.HasSuffix(c.FullPath(), "/publish") {
		state = model.PlanPublicationPublished
	}
	if strings.HasSuffix(c.FullPath(), "/archive") || c.Request.Method == http.MethodDelete {
		state = model.PlanPublicationArchived
	}
	var testedFingerprint [32]byte
	if state == model.PlanPublicationPublished {
		var preview model.SubscriptionPlan
		if err := ownedChannelPlans(c).Where("id = ?", id).First(&preview).Error; err != nil {
			packagePlanError(c, err)
			return
		}
		if preview.Version != request.ExpectedVersion {
			packagePlanError(c, errPackagePlanVersion)
			return
		}
		if err := service.ValidateChannelPlan(&preview, true); err != nil {
			packagePlanError(c, err)
			return
		}
		channel, err := model.GetChannelById(preview.ChannelId, true)
		if err != nil {
			packagePlanError(c, err)
			return
		}
		testedFingerprint, err = packageChannelFingerprint(channel)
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
				probe := testChannel(c.Request.Context(), channel, c.GetInt("id"), name, endpointType, false)
				if probe.localErr != nil || probe.newAPIError != nil {
					packagePlanError(c, common.NewMessage("Operation failed"))
					return
				}
			}
		}
	}
	var result *model.SubscriptionPlan
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		participant, err := model.LockPackageParticipant(tx, c.GetInt("id"))
		if err != nil {
			return err
		}
		if participant.Status != common.UserStatusEnabled {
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
		if plan.PublicationStatus == model.PlanPublicationArchived && state != model.PlanPublicationArchived {
			return common.NewMessage("Invalid parameters")
		}
		if state == model.PlanPublicationPublished {
			channel, err := model.LockPackageChannel(tx, plan.ChannelId)
			if err != nil {
				return err
			}
			fingerprint, err := packageChannelFingerprint(channel)
			if err != nil {
				return err
			}
			if fingerprint != testedFingerprint || channel.OwnerUserId != plan.OwnerUserId || !channel.IsPersonal() || channel.Status != common.ChannelStatusEnabled {
				return errPackagePlanVersion
			}
			if err := service.ValidateChannelPlanInTx(tx, plan, true); err != nil {
				return err
			}
			if plan.FulfillmentStatus != model.PlanFulfillmentActive {
				return common.NewMessage("Invalid parameters")
			}
		}
		update := tx.Model(&model.SubscriptionPlan{}).Where("id = ? AND owner_user_id = ? AND version = ?", id, plan.OwnerUserId, request.ExpectedVersion).Updates(map[string]any{"publication_status": state, "version": plan.Version + 1, "updated_at": common.GetTimestamp()})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errPackagePlanVersion
		}
		plan.PublicationStatus = state
		plan.Version++
		result = plan
		return nil
	})
	if err != nil {
		packagePlanError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(id)
	recordManageAudit(c, "package.plan.publication", map[string]any{"id": id, "state": state})
	response, err := personalPackagePlanFrom(*result)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	common.ApiSuccess(c, response)
}

// Exclude test timestamps/accounting from this fingerprint: probes update those
// fields. Every configuration field that can alter routing or credentials stays.
func packageChannelFingerprint(channel *model.Channel) ([32]byte, error) {
	snapshot := *channel
	snapshot.TestTime = 0
	snapshot.ResponseTime = 0
	snapshot.Balance = 0
	snapshot.BalanceUpdatedTime = 0
	snapshot.UsedQuota = 0
	snapshot.ChannelInfo.MultiKeyPollingIndex = 0
	snapshot.MarketplaceListingId = 0
	snapshot.Keys = nil
	raw, err := common.Marshal(snapshot)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

// Public DTO deliberately excludes credentials, upstream configuration, legacy
// snapshots and all platform payment/group privileges.
type publicPackagePlan struct {
	Id                   int                     `json:"id"`
	SellerId             int                     `json:"seller_id"`
	SellerName           string                  `json:"seller_name"`
	Title                string                  `json:"title"`
	Subtitle             string                  `json:"description"`
	RiskLabel            string                  `json:"risk_label"`
	PricingSource        string                  `json:"pricing_source"`
	SalePriceSource      string                  `json:"sale_price_source"`
	Version              int64                   `json:"version"`
	PriceAmount          float64                 `json:"price_amount"`
	Currency             string                  `json:"currency"`
	Mode                 string                  `json:"mode"`
	Models               []string                `json:"models"`
	Endpoints            []string                `json:"endpoints"`
	TotalAmount          int64                   `json:"total_amount"`
	TotalTokens          int64                   `json:"total_tokens"`
	DurationSeconds      int64                   `json:"custom_seconds"`
	MaxRequestsPerMinute int                     `json:"max_requests_per_minute"`
	MaxConcurrency       int                     `json:"max_concurrency"`
	BillingMultiplier    float64                 `json:"billing_multiplier"`
	ModelPrices          []planModelPriceRequest `json:"model_prices"`
	ServiceStartTime     int64                   `json:"service_start_time"`
	ServiceEndTime       int64                   `json:"service_end_time"`
	Quantity             int                     `json:"quantity"`
	SoldCount            int64                   `json:"sold_count"`
	HasCover             bool                    `json:"has_cover"`
}
type personalPackagePlan struct {
	publicPackagePlan
	ChannelId                   int    `json:"channel_id"`
	PublicationStatus           string `json:"publication_status"`
	FulfillmentStatus           string `json:"fulfillment_status"`
	FulfillmentSuspensionReason string `json:"fulfillment_suspension_reason"`
	CanResume                   bool   `json:"can_resume"`
	ReviewStatus                string `json:"review_status"`
	SortOrder                   int    `json:"sort_order"`
	MaxPurchasePerUser          int    `json:"max_purchase_per_user"`
}

func personalPackagePlanFrom(plan model.SubscriptionPlan) (personalPackagePlan, error) {
	public, err := publicPackagePlanFrom(plan)
	return personalPackagePlan{publicPackagePlan: public, ChannelId: plan.ChannelId, PublicationStatus: plan.PublicationStatus, FulfillmentStatus: plan.FulfillmentStatus, FulfillmentSuspensionReason: plan.FulfillmentSuspensionReason, CanResume: plan.FulfillmentStatus == model.PlanFulfillmentSuspended && (plan.FulfillmentSuspensionReason == "seller" || plan.FulfillmentSuspensionReason == ""), SortOrder: plan.SortOrder, MaxPurchasePerUser: plan.MaxPurchasePerUser, ReviewStatus: plan.ReviewStatus}, err
}

func publicPackagePlanWithMetadata(plan model.SubscriptionPlan, trustLevel int, sellerName string) (publicPackagePlan, error) {
	riskLabel := "custom_upstream_risk"
	pricingSource := "plan_model_prices"
	if plan.LegacyPricing != "" {
		pricingSource = "legacy_model_rates"
	}
	salePriceSource := "plan_price"
	if plan.LegacyPriceQuota != nil {
		salePriceSource = "legacy_wallet_quota"
	}
	if trustLevel == constant.ChannelTrustLevelOfficial {
		riskLabel = "official_upstream"
	}
	result := publicPackagePlan{RiskLabel: riskLabel, PricingSource: pricingSource, SalePriceSource: salePriceSource, Id: plan.Id, SellerId: plan.OwnerUserId, SellerName: sellerName, Title: plan.Title, Subtitle: plan.Subtitle, Version: plan.Version, PriceAmount: plan.PriceAmount, Currency: plan.Currency, Mode: plan.Mode, TotalAmount: plan.TotalAmount, TotalTokens: plan.TotalTokens, DurationSeconds: plan.CustomSeconds, MaxRequestsPerMinute: plan.MaxRequestsPerMinute, MaxConcurrency: plan.MaxConcurrency, BillingMultiplier: plan.BillingMultiplier, ServiceStartTime: plan.ServiceStartTime, ServiceEndTime: plan.ServiceEndTime, Quantity: plan.Quantity, HasCover: plan.CoverImage != ""}
	if err := common.UnmarshalJsonStr(plan.Models, &result.Models); err != nil {
		return result, err
	}
	if err := common.UnmarshalJsonStr(plan.Endpoints, &result.Endpoints); err != nil {
		return result, err
	}
	prices, err := model.ParsePlanModelPrices(plan.ModelPrices)
	if err != nil {
		return result, err
	}
	for _, price := range prices {
		result.ModelPrices = append(result.ModelPrices, planModelPriceRequest{Model: price.Model, InputPrice: price.InputPrice, OutputPrice: price.OutputPrice})
	}
	return result, nil
}

func publicPackagePlanFrom(plan model.SubscriptionPlan) (publicPackagePlan, error) {
	var channel model.Channel
	if err := model.DB.Select("id", "trust_level").First(&channel, "id = ?", plan.ChannelId).Error; err != nil {
		return publicPackagePlan{}, err
	}
	var seller model.User
	if err := model.DB.Select("id", "display_name").First(&seller, "id = ?", plan.OwnerUserId).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return publicPackagePlan{}, err
	}
	return publicPackagePlanWithMetadata(plan, channel.TrustLevel, seller.DisplayName)
}

func publicPackagePlansFrom(plans []model.SubscriptionPlan) ([]publicPackagePlan, error) {
	channelIDs := make([]int, 0, len(plans))
	sellerIDs := make([]int, 0, len(plans))
	for _, plan := range plans {
		channelIDs = append(channelIDs, plan.ChannelId)
		sellerIDs = append(sellerIDs, plan.OwnerUserId)
	}
	slices.Sort(channelIDs)
	channelIDs = slices.Compact(channelIDs)
	slices.Sort(sellerIDs)
	sellerIDs = slices.Compact(sellerIDs)
	channels := make([]model.Channel, 0, len(channelIDs))
	if len(channelIDs) > 0 {
		if err := model.DB.Select("id", "trust_level").Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
			return nil, err
		}
	}
	channelByID := make(map[int]model.Channel, len(channels))
	for _, channel := range channels {
		channelByID[channel.Id] = channel
	}
	sellers := make([]model.User, 0, len(sellerIDs))
	if len(sellerIDs) > 0 {
		if err := model.DB.Select("id", "display_name").Where("id IN ?", sellerIDs).Find(&sellers).Error; err != nil {
			return nil, err
		}
	}
	sellerNameByID := make(map[int]string, len(sellers))
	for _, seller := range sellers {
		sellerNameByID[seller.Id] = seller.DisplayName
	}
	items := make([]publicPackagePlan, 0, len(plans))
	for _, plan := range plans {
		item, err := publicPackagePlanWithMetadata(plan, channelByID[plan.ChannelId].TrustLevel, sellerNameByID[plan.OwnerUserId])
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := attachPlanSoldCounts(plans, items); err != nil {
		return nil, err
	}
	return items, nil
}
func publicPackagePlansQuery() *gorm.DB {
	return model.DB.Model(&model.SubscriptionPlan{}).Where("service_scope = ? AND publication_status = ? AND fulfillment_status = ?", model.SubscriptionServiceChannel, model.PlanPublicationPublished, model.PlanFulfillmentActive)
}
func GetPublicPackagePlans(c *gin.Context) {
	page := common.GetPageQuery(c)
	query := publicPackagePlansQuery()
	modelFilter := strings.TrimSpace(c.Query("model"))
	if len(modelFilter) > 512 {
		packagePlanError(c, common.NewMessage("Invalid parameters"))
		return
	}
	if modelFilter != "" {
		modelKey := model.SubscriptionPlanModelKey(modelFilter)
		query = query.Where("EXISTS (SELECT 1 FROM subscription_plan_models WHERE subscription_plan_models.plan_id = subscription_plans.id AND subscription_plan_models.model_key = ?)", modelKey)
	}
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		query = query.Where("title LIKE ?", "%"+keyword+"%")
	}
	sortColumn := "id"
	switch c.Query("sort_by") {
	case "price", "price_amount":
		sortColumn = "price_amount"
	case "sort_order":
		sortColumn = "sort_order"
	}
	direction := "DESC"
	if c.Query("sort_order") == "asc" {
		direction = "ASC"
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	var plans []model.SubscriptionPlan
	if err := query.Order(sortColumn + " " + direction + ", id DESC").Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Find(&plans).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	items, err := publicPackagePlansFrom(plans)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	page.SetItems(items)
	page.SetTotal(int(total))
	common.ApiSuccess(c, page)
}

func GetPublicPackagePlan(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondMarketplaceNotFound(c)
		return
	}
	var plan model.SubscriptionPlan
	if err := publicPackagePlansQuery().Where("id = ?", id).First(&plan).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	result, err := publicPackagePlanFrom(plan)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
func QuotePackagePlan(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		respondMarketplaceNotFound(c)
		return
	}
	quote, err := service.QuoteChannelPlan(c.GetInt("id"), id)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	common.ApiSuccess(c, quote)
}
func PurchasePackagePlan(c *gin.Context) {
	var request service.PackagePurchaseRequest
	if err := readPackageRequest(c, &request, "plan_id", "quote_version", "idempotency_key", "consent"); err != nil {
		packagePlanError(c, err)
		return
	}
	order, err := service.PurchaseChannelPlan(c.GetInt("id"), request)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	var token model.Token
	if err := model.DB.Select("id", "user_id", "key", "name", "marketplace_order_id").Where("id = ? AND user_id = ? AND marketplace_order_id = ?", order.TokenId, c.GetInt("id"), order.Id).First(&token).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	// Both fresh purchases and idempotent replays return only owned, masked
	// display metadata. Full credentials stay behind the dedicated key-read API.
	response, err := buildMarketplaceOrderResponse(order, "", &token)
	if err != nil {
		packagePlanError(c, err)
		return
	}
	common.ApiSuccess(c, struct {
		marketplaceOrderResponse
		SubscriptionPlanId int `json:"subscription_plan_id"`
		ChannelId          int `json:"channel_id"`
	}{response, order.SubscriptionPlanId, order.ChannelId})
}

// Entitlement identity includes its source, so overlapping table IDs cannot
// silently select a different funding source. No credentials are returned here.
type unifiedEntitlementRow struct {
	Source          string `gorm:"column:source"`
	SourceID        int    `gorm:"column:source_id"`
	PlanID          int    `gorm:"column:subscription_plan_id"`
	ChannelID       int    `gorm:"column:channel_id"`
	Status          string `gorm:"column:status"`
	Mode            string `gorm:"column:mode"`
	TotalQuota      int64  `gorm:"column:total_quota"`
	UsedQuota       int64  `gorm:"column:used_quota"`
	RemainQuota     int64  `gorm:"column:remain_quota"`
	TotalTokens     int64  `gorm:"column:total_tokens"`
	RemainingTokens int64  `gorm:"column:remaining_tokens"`
	ReservedTokens  int64  `gorm:"column:reserved_tokens"`
	UsedTokens      int64  `gorm:"column:used_tokens"`
	ExpiredTime     int64  `gorm:"column:expired_time"`
	CreatedTime     int64  `gorm:"column:created_time"`
}

type unifiedPackageOrderRow struct {
	Source      string  `gorm:"column:source"`
	SourceID    int     `gorm:"column:source_id"`
	PlanID      int     `gorm:"column:subscription_plan_id"`
	ChannelID   int     `gorm:"column:channel_id"`
	Status      string  `gorm:"column:status"`
	CreatedAt   int64   `gorm:"column:created_at"`
	PriceAmount float64 `gorm:"column:price_amount"`
	Currency    string  `gorm:"column:currency"`
	PaidQuota   int64   `gorm:"column:paid_quota"`
	Mode        string  `gorm:"column:mode"`
}

func GetUnifiedEntitlements(c *gin.Context) {
	userID := c.GetInt("id")
	page := common.GetPageQuery(c)
	// The fixed UNION ALL projection pushes ownership, filtering, stable ordering
	// and pagination into the database. Secrets and order snapshots are loaded
	// only for the marketplace rows that survive this page.
	query := model.DB.Table(`(
		SELECT 'platform' AS source, id AS source_id, plan_id AS subscription_plan_id, 0 AS channel_id,
			status, 'quota' AS mode, amount_total AS total_quota, amount_used AS used_quota,
			CASE WHEN amount_total > amount_used THEN amount_total - amount_used ELSE 0 END AS remain_quota,
			0 AS total_tokens, 0 AS remaining_tokens, 0 AS reserved_tokens, 0 AS used_tokens,
			end_time AS expired_time, created_at AS created_time
		FROM user_subscriptions WHERE user_id = ?
		UNION ALL
		SELECT 'channel' AS source, id AS source_id, subscription_plan_id, channel_id,
			status, mode, total_quota, used_quota, remain_quota,
			total_tokens, remaining_tokens, reserved_tokens, used_tokens,
			expired_time, created_time
		FROM marketplace_orders WHERE buyer_id = ?
	) AS unified_entitlements`, userID, userID)
	if status := c.Query("status"); status != "" {
		query = query.Where("status = ?", status)
	}
	if source := c.Query("source"); source != "" {
		query = query.Where("source = ?", source)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	var rows []unifiedEntitlementRow
	if err := query.Select("*").Order("created_time DESC, source ASC, source_id DESC").
		Offset(page.GetStartIdx()).Limit(page.GetPageSize()).Scan(&rows).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	type entitlement struct {
		Source           string `json:"source"`
		Id               int    `json:"source_id"`
		PlanId           int    `json:"subscription_plan_id"`
		Title            string `json:"title"`
		DurationSeconds  int64  `json:"duration_seconds"`
		RemainingSeconds int64  `json:"remaining_seconds"`
		ChannelId        int    `json:"channel_id"`
		Status           string `json:"status"`
		Mode             string `json:"mode"`
		TotalQuota       int64  `json:"total_quota"`
		UsedQuota        int64  `json:"used_quota"`
		RemainQuota      int64  `json:"remain_quota"`
		TotalTokens      int64  `json:"total_tokens"`
		RemainingTokens  int64  `json:"remaining_tokens"`
		ReservedTokens   int64  `json:"reserved_tokens"`
		UsedTokens       int64  `json:"used_tokens"`
		ExpiredTime      int64  `json:"expired_time"`
		CreatedTime      int64  `json:"created_time"`
		TokenId          int    `json:"token_id"`
		TokenKeyMasked   string `json:"token_key_masked"`
		TokenName        string `json:"token_name"`
	}
	items := make([]entitlement, 0, len(rows))
	marketplaceIDs := make([]int, 0, len(rows))
	planIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.Source == "platform" {
			planIDs = append(planIDs, row.PlanID)
		} else {
			marketplaceIDs = append(marketplaceIDs, row.SourceID)
		}
	}
	var plans []model.SubscriptionPlan
	if len(planIDs) > 0 {
		if err := model.DB.Select("id", "title").Where("id IN ?", planIDs).Find(&plans).Error; err != nil {
			packagePlanError(c, err)
			return
		}
	}
	titles := make(map[int]string, len(plans))
	for _, plan := range plans {
		titles[plan.Id] = plan.Title
	}
	var orders []model.MarketplaceOrder
	if len(marketplaceIDs) > 0 {
		if err := model.DB.Select("id", "subscription_plan_id", "channel_id", "package_snapshot", "mode", "total_quota", "used_quota", "remain_quota", "total_tokens", "remaining_tokens", "reserved_tokens", "used_tokens", "expired_time", "created_time", "token_id").
			Where("buyer_id = ? AND id IN ?", userID, marketplaceIDs).Find(&orders).Error; err != nil {
			packagePlanError(c, err)
			return
		}
	}
	orderByID := make(map[int]model.MarketplaceOrder, len(orders))
	for _, order := range orders {
		orderByID[order.Id] = order
	}
	orderIDs := make([]int, 0, len(orders))
	for _, order := range orders {
		orderIDs = append(orderIDs, order.Id)
	}
	var tokens []model.Token
	if len(orderIDs) > 0 {
		if err := model.DB.Select("id", "user_id", "key", "name", "marketplace_order_id").Where("user_id = ? AND marketplace_order_id IN ?", userID, orderIDs).Find(&tokens).Error; err != nil {
			packagePlanError(c, err)
			return
		}
	}
	tokenByOrder := make(map[int]model.Token, len(tokens))
	for _, token := range tokens {
		tokenByOrder[token.MarketplaceOrderId] = token
	}
	for _, row := range rows {
		if row.Source == "platform" {
			items = append(items, entitlement{Source: row.Source, Id: row.SourceID, PlanId: row.PlanID, Title: titles[row.PlanID], Status: row.Status, Mode: constant.MarketplacePackageModeQuota, TotalQuota: row.TotalQuota, UsedQuota: row.UsedQuota, RemainQuota: row.RemainQuota, ExpiredTime: row.ExpiredTime, CreatedTime: row.CreatedTime})
			continue
		}
		order, ok := orderByID[row.SourceID]
		if !ok {
			continue
		}
		order.Status = row.Status
		order.Mode = row.Mode
		var snapshot struct {
			Title string `json:"title"`
		}
		if err := common.UnmarshalJsonStr(order.PackageSnapshot, &snapshot); err != nil {
			packagePlanError(c, err)
			return
		}
		duration, remainingSeconds := int64(0), int64(0)
		if model.ResolveMarketplaceOrderMode(&order) == constant.MarketplacePackageModeTime {
			duration = model.MarketplaceOrderDurationSeconds(&order)
			remainingSeconds = model.MarketplaceTimeOrderRemainingSeconds(&order, common.GetTimestamp())
		}
		token := tokenByOrder[order.Id]
		if token.Id != order.TokenId {
			token = model.Token{}
		}
		items = append(items, entitlement{TokenId: token.Id, TokenKeyMasked: token.GetMaskedKey(), TokenName: token.Name, Title: snapshot.Title, DurationSeconds: duration, RemainingSeconds: remainingSeconds, Source: "channel", Id: order.Id, PlanId: order.SubscriptionPlanId, ChannelId: order.ChannelId, Status: order.Status, Mode: model.ResolveMarketplaceOrderMode(&order), TotalQuota: order.TotalQuota, UsedQuota: order.UsedQuota, RemainQuota: order.RemainQuota, TotalTokens: order.TotalTokens, RemainingTokens: order.RemainingTokens, ReservedTokens: order.ReservedTokens, UsedTokens: order.UsedTokens, ExpiredTime: order.ExpiredTime, CreatedTime: order.CreatedTime})
	}
	page.SetTotal(int(total))
	page.SetItems(items)
	common.ApiSuccess(c, page)
}

// GetUnifiedPackageOrders returns payment/order facts, not a reconstructed
// entitlement ledger. Provider payloads and reusable credentials are omitted.
func GetUnifiedPackageOrders(c *gin.Context) {
	userID := c.GetInt("id")
	page := common.GetPageQuery(c)
	pageSize := max(1, page.GetPageSize())
	pageStart := max(0, page.GetStartIdx())
	// Query a fixed projection so pagination and filtering happen before either
	// source is materialized. Provider payloads and unrelated order columns never
	// enter the response path.
	query := model.DB.Table(`(
		SELECT 'platform' AS source, id AS source_id, plan_id AS subscription_plan_id, 0 AS channel_id,
			status, create_time AS created_at, money AS price_amount, 'USD' AS currency,
			0 AS paid_quota, 'quota' AS mode
		FROM subscription_orders WHERE user_id = ?
		UNION ALL
		SELECT 'channel' AS source, id AS source_id, subscription_plan_id, channel_id,
			status, created_time AS created_at, 0 AS price_amount, 'USD' AS currency,
			paid_quota, mode
		FROM marketplace_orders WHERE buyer_id = ?
	) AS unified_package_orders`, userID, userID)
	if status := c.Query("status"); status != "" {
		query = query.Where("status = ?", status)
	}
	if source := c.Query("source"); source != "" {
		query = query.Where("source = ?", source)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	var rows []unifiedPackageOrderRow
	if err := query.Select("*").Order("created_at DESC, source ASC, source_id DESC").Offset(pageStart).Limit(pageSize).Scan(&rows).Error; err != nil {
		packagePlanError(c, err)
		return
	}
	type orderView struct {
		Source             string                    `json:"source"`
		SourceId           int                       `json:"source_id"`
		SubscriptionPlanId int                       `json:"subscription_plan_id"`
		ChannelId          int                       `json:"channel_id"`
		Title              string                    `json:"title"`
		Status             string                    `json:"status"`
		CreatedAt          int64                     `json:"created_at"`
		PriceAmount        float64                   `json:"price_amount"`
		Currency           string                    `json:"currency"`
		PaidQuota          int64                     `json:"paid_quota"`
		Mode               string                    `json:"mode"`
		Marketplace        *marketplaceOrderResponse `json:"order,omitempty"`
	}
	items := make([]orderView, 0, len(rows))
	planIDs := make([]int, 0, len(rows))
	marketplaceIDs := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.Source == "platform" {
			planIDs = append(planIDs, row.PlanID)
		} else {
			marketplaceIDs = append(marketplaceIDs, row.SourceID)
		}
	}
	var plans []model.SubscriptionPlan
	if len(planIDs) > 0 {
		if err := model.DB.Select("id", "title").Where("id IN ?", planIDs).Find(&plans).Error; err != nil {
			packagePlanError(c, err)
			return
		}
	}
	titles := make(map[int]string, len(plans))
	for _, plan := range plans {
		titles[plan.Id] = plan.Title
	}
	var channelOrders []model.MarketplaceOrder
	if len(marketplaceIDs) > 0 {
		if err := model.DB.Select("id", "subscription_plan_id", "channel_id", "listing_id", "buyer_id", "seller_id", "token_id", "package_snapshot", "models_snapshot", "snapshot_version", "mode", "total_quota", "remain_quota", "used_quota", "total_tokens", "remaining_tokens", "used_tokens", "reserved_tokens", "reserved_at", "served_seconds", "paid_quota", "realized_gross", "status", "created_time", "expired_time", "closed_time", "max_requests_per_minute", "max_concurrency").
			Where("buyer_id = ? AND id IN ?", userID, marketplaceIDs).Find(&channelOrders).Error; err != nil {
			packagePlanError(c, err)
			return
		}
	}
	channelByID := make(map[int]model.MarketplaceOrder, len(channelOrders))
	for _, order := range channelOrders {
		channelByID[order.Id] = order
	}
	for _, row := range rows {
		if row.Source == "platform" {
			items = append(items, orderView{Source: row.Source, SourceId: row.SourceID, SubscriptionPlanId: row.PlanID, Title: titles[row.PlanID], Status: row.Status, CreatedAt: row.CreatedAt, PriceAmount: row.PriceAmount, Currency: row.Currency, Mode: constant.MarketplacePackageModeQuota})
			continue
		}
		order, ok := channelByID[row.SourceID]
		if !ok {
			continue
		}
		order.Status = row.Status
		var snapshot struct {
			Title string `json:"title"`
		}
		if err := common.UnmarshalJsonStr(order.PackageSnapshot, &snapshot); err != nil {
			packagePlanError(c, err)
			return
		}
		response, err := buildMarketplaceOrderResponse(&order, snapshot.Title, nil)
		if err != nil {
			packagePlanError(c, err)
			return
		}
		items = append(items, orderView{Source: "channel", SourceId: order.Id, SubscriptionPlanId: order.SubscriptionPlanId, ChannelId: order.ChannelId, Title: snapshot.Title, Status: order.Status, CreatedAt: order.CreatedTime, PaidQuota: order.PaidQuota, Mode: response.Mode, Marketplace: &response})
	}
	page.SetItems(items)
	page.SetTotal(int(total))
	common.ApiSuccess(c, page)
}

// ChangePersonalPackageFulfillment is separate from unpublishing: existing
// entitlements stop/resume explicitly and time accounting observes the boundary.
func ChangePersonalPackageFulfillment(c *gin.Context) {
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
	status := model.PlanFulfillmentSuspended
	if strings.HasSuffix(c.FullPath(), "/resume") {
		status = model.PlanFulfillmentActive
	}
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		participant, err := model.LockPackageParticipant(tx, c.GetInt("id"))
		if err != nil {
			return err
		}
		if participant.Status != common.UserStatusEnabled {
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
		if plan.FulfillmentStatus == model.PlanFulfillmentBanned {
			return common.NewMessage("Invalid parameters")
		}
		if _, err := model.LockPackageChannel(tx, plan.ChannelId); err != nil {
			return err
		}
		reason := "seller"
		if plan.FulfillmentStatus != model.PlanFulfillmentActive && plan.FulfillmentSuspensionReason != "seller" && plan.FulfillmentSuspensionReason != "" {
			return common.NewMessage("Unauthorized, insufficient privileges")
		}
		if err := service.TransitionPackagePlanFulfillmentInTx(tx, plan, status, reason, common.GetTimestamp()); err != nil {
			return err
		}
		update := tx.Model(&model.SubscriptionPlan{}).Where("id = ? AND owner_user_id = ? AND version = ?", id, plan.OwnerUserId, request.ExpectedVersion).Update("version", plan.Version+1)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errPackagePlanVersion
		}
		return nil
	})
	if err != nil {
		packagePlanError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(id)
	recordManageAudit(c, "package.plan.fulfillment", map[string]any{"id": id, "status": status})
	common.ApiSuccess(c, gin.H{"id": id, "fulfillment_status": status, "version": request.ExpectedVersion + 1})
}
