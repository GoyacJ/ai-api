package controller

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const channelOwnerContextKey = "channel_management_owner"

func channelOwnerID(c *gin.Context) int { return c.GetInt(channelOwnerContextKey) }

func canManageChannel(c *gin.Context, permission authz.Permission) bool {
	return c.GetBool("channel_management_personal") || authz.Can(c.GetInt("id"), c.GetInt("role"), permission)
}

// OwnedChannelAccess derives ownership from the authenticated user. Every ID in
// a batch is checked before its handler can mutate anything.
func OwnedChannelAccess(c *gin.Context) {
	c.Set("channel_management_personal", true)
	ChannelOwnerAccess(c)
}

// ChannelOwnerAccess also applies to administrators: role permissions do not
// confer ownership of another user's private configuration or credentials.
func ChannelOwnerAccess(c *gin.Context) {
	owner := c.GetInt("id")
	if owner <= 0 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	if c.GetBool("channel_management_personal") && strings.TrimSpace(c.Query("group")) != "" {
		common.ApiErrorT(c, "Invalid parameters")
		c.Abort()
		return
	}
	ids := make([]int, 0)
	if raw := c.Param("id"); raw != "" {
		id, err := strconv.Atoi(raw)
		if err != nil || id <= 0 {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "message": "Channel does not exist"})
			return
		}
		ids = append(ids, id)
	}
	if c.Request.Body != nil && c.Request.Method != http.MethodGet {
		body, err := c.GetRawData()
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			c.Abort()
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		if len(body) > 0 {
			var target struct {
				ID        int   `json:"id"`
				ChannelID int   `json:"channel_id"`
				IDs       []int `json:"ids"`
			}
			if common.Unmarshal(body, &target) != nil {
				common.ApiErrorT(c, "Invalid parameters")
				c.Abort()
				return
			}
			if target.ID != 0 {
				ids = append(ids, target.ID)
			}
			if target.ChannelID != 0 {
				ids = append(ids, target.ChannelID)
			}
			ids = append(ids, target.IDs...)
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) > 0 {
		var count int64
		query := model.DB.Model(&model.Channel{}).Where("owner_user_id = ? AND id IN ?", owner, ids)
		if c.GetBool("channel_management_personal") {
			query = model.ApplyChannelResourceScopeFilter(query, model.ChannelResourceScopePersonal)
		}
		if err := query.Count(&count).Error; err != nil {
			common.ApiError(c, err)
			c.Abort()
			return
		}
		if count != int64(len(ids)) {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "message": "Channel does not exist"})
			return
		}
	}
	c.Set(channelOwnerContextKey, owner)
	c.Next()
}

func normalizeOwnedChannel(c *gin.Context, channel *model.Channel, original *model.Channel) error {
	owner := channelOwnerID(c)
	if owner == 0 {
		return nil
	}
	if original != nil {
		channel.ResourceScope = original.EffectiveResourceScope()
		channel.OwnerUserId = original.OwnerUserId
	} else {
		channel.OwnerUserId = owner
		channel.ResourceScope = model.ChannelResourceScopePlatform
		if c.GetBool("channel_management_personal") {
			channel.ResourceScope = model.ChannelResourceScopePersonal
		}
	}
	if !channel.IsPersonal() {
		if original == nil {
			channel.TrustLevel = constant.ChannelTrustLevelPlatform
			channel.MarketplaceListingId = 0
		}
		return nil
	}
	if original != nil {
		if channel.Type == 0 {
			channel.Type = original.Type
		}
		if channel.BaseURL == nil {
			channel.BaseURL = original.BaseURL
		}
		// Historical groups are authorization data, not editable personal input.
		if channel.Group != "" && channel.Group != original.Group {
			return common.NewMessage("Invalid parameters")
		}
		channel.Group = original.Group
	} else if strings.TrimSpace(channel.Group) != "" {
		return common.NewMessage("Invalid parameters")
	}
	channel.TrustLevel = constant.ChannelTrustLevelCustom
	baseURL := channel.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(channel.Type)
	}
	if baseURL != "" {
		if err := service.ValidateOwnedChannelBaseURL(baseURL); err != nil {
			return err
		}
		channel.BaseURL = &baseURL
	}
	if channel.Setting == nil && original != nil {
		channel.Setting = original.Setting
	}
	if _, err := service.GetOwnedChannelHTTPClient(channel.GetSetting()); err != nil {
		return err
	}
	if baseURL != "" && baseURL == constant.GetChannelBaseURL(channel.Type) && channel.GetSetting().Proxy == "" && !channel.GetSetting().TLSInsecureSkipVerify {
		channel.TrustLevel = constant.ChannelTrustLevelOfficial
	}

	return nil
}

func ownedChannelsQuery(c *gin.Context) *gorm.DB {
	query := model.DB.Model(&model.Channel{}).Where("owner_user_id = ?", channelOwnerID(c))
	if c.GetBool("channel_management_personal") {
		query = model.ApplyChannelResourceScopeFilter(query, model.ChannelResourceScopePersonal)
	}
	return query
}

func GetOwnedChannels(c *gin.Context) {
	query := ownedChannelsQuery(c)
	status := parseStatusFilter(c.Query("status"))
	query = applyChannelStatusFilter(query, status)
	group := c.Query("group")
	if group != "" {
		query = model.ApplyChannelGroupFilter(query, group)
	}
	if keyword := strings.TrimSpace(c.Query("keyword")); keyword != "" {
		query = query.Where(clause.Or(
			clause.Eq{Column: "id", Value: common.String2Int(keyword)},
			clause.Like{Column: "name", Value: "%" + keyword + "%"},
			clause.Eq{Column: "key", Value: keyword},
			clause.Like{Column: "base_url", Value: "%" + keyword + "%"},
			clause.Like{Column: "tag", Value: "%" + keyword + "%"},
		))
	}
	if name := c.Query("model"); name != "" {
		query = query.Where(clause.Like{Column: "models", Value: "%" + name + "%"})
	}
	var counts []struct {
		Type  int
		Count int64
	}
	if err := query.Session(&gorm.Session{}).Select("type, count(*) as count").Group("type").Scan(&counts).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	typeCounts := make(map[int]int64, len(counts))
	for _, count := range counts {
		typeCounts[count.Type] = count.Count
	}
	if raw := c.Query("type"); raw != "" {
		kind, err := strconv.Atoi(raw)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		query = query.Where("type = ?", kind)
	}
	page := common.GetPageQuery(c)
	var total int64
	if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	idSort, _ := strconv.ParseBool(c.Query("id_sort"))
	order := model.NewChannelSortOptions(c.Query("sort_by"), c.Query("sort_order"), idSort)
	var channels []*model.Channel
	tagMode, _ := strconv.ParseBool(c.Query("tag_mode"))
	if tagMode {
		tags, err := model.GetPaginatedChannelTags(query.Session(&gorm.Session{}), page.GetStartIdx(), page.GetPageSize())
		if err != nil {
			common.ApiError(c, err)
			return
		}
		total, err = model.CountChannelTags(query.Session(&gorm.Session{}))
		if err != nil {
			common.ApiError(c, err)
			return
		}
		query = query.Where("tag IN ?", tags)
	} else {
		query = query.Limit(page.GetPageSize()).Offset(page.GetStartIdx())
	}
	if err := order.Apply(query).Omit("key").Find(&channels).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if channels == nil {
		channels = make([]*model.Channel, 0)
	}
	for _, channel := range channels {
		clearChannelInfo(channel)
	}
	common.ApiSuccess(c, gin.H{"items": channels, "total": total, "page": page.GetPage(), "page_size": page.GetPageSize(), "type_counts": typeCounts})
}

// OwnedChannelBulkAction reuses per-channel operations without ever dispatching
// the platform-wide tasks or tag queries to another user's channels.
func OwnedChannelBulkAction(c *gin.Context) {
	query := ownedChannelsQuery(c)
	var tag ChannelTag
	if strings.Contains(c.FullPath(), "/tag") {
		if c.Request.Method == http.MethodGet {
			tag.Tag = c.Query("tag")
		} else if err := c.ShouldBindJSON(&tag); err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		if tag.Tag == "" {
			common.ApiErrorT(c, "Tag cannot be empty")
			return
		}
		query = query.Where("tag = ?", tag.Tag)
	}
	if strings.HasSuffix(c.FullPath(), "/upstream_updates/detect_all") {
		query = query.Where("status = ?", common.ChannelStatusEnabled)
	}
	if strings.HasSuffix(c.FullPath(), "/disabled") && c.Request.Method == http.MethodDelete {
		query = query.Where("status <> ?", common.ChannelStatusEnabled)
	}
	var channels []*model.Channel
	if err := query.Find(&channels).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	path := c.FullPath()
	if strings.HasSuffix(path, "/test") {
		selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeScheduledAll)
		summary := performChannelTests(c.Request.Context(), selected, channelOwnerID(c), true, operation_setting.GetMonitorSetting().ChannelTestConcurrency, nil)
		model.InitChannelCache()
		recordManageAudit(c, "channel.owner_batch", map[string]any{"operation": path, "count": summary.Tested, "failed": summary.Failed})
		c.JSON(http.StatusOK, gin.H{"success": summary.Failed == 0, "message": "", "data": summary})
		return
	}
	if strings.HasSuffix(path, "/groups") {
		groups := []string{}
		for group := range ratio_setting.GetGroupRatioCopy() {
			if !c.GetBool("channel_management_personal") && !constant.IsMarketplaceGroup(group) && !slices.Contains(groups, group) {
				groups = append(groups, group)
			}
		}
		for _, channel := range channels {
			for _, group := range channel.GetGroups() {
				if !slices.Contains(groups, group) {
					groups = append(groups, group)
				}
			}
		}
		common.ApiSuccess(c, groups)
		return
	}
	if strings.HasSuffix(path, "/tag/models") {
		longest := ""
		count := 0
		for _, channel := range channels {
			if n := len(channel.GetModels()); n > count {
				count, longest = n, channel.Models
			}
		}
		common.ApiSuccess(c, longest)
		return
	}
	if strings.HasSuffix(path, "/models_enabled") {
		models := make([]string, 0)
		for _, channel := range channels {
			if strings.HasSuffix(path, "/models_enabled") && channel.Status != common.ChannelStatusEnabled {
				continue
			}
			models = append(models, channel.GetModels()...)
		}
		slices.Sort(models)
		common.ApiSuccess(c, slices.Compact(models))
		return
	}
	if strings.HasSuffix(path, "/disabled") && c.Request.Method == http.MethodDelete {
		ids := channelIDsFromChannels(channels)
		for _, channel := range channels {
			unfinished, err := model.ChannelHasUnfinishedEntitlements(nil, channel.Id)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			if unfinished {
				common.ApiErrorT(c, "Channel is associated with a marketplace listing")
				return
			}
			var count int64
			if err := model.DB.Model(&model.MarketplaceListing{}).Where("channel_id = ?", channel.Id).Count(&count).Error; err != nil {
				common.ApiError(c, err)
				return
			}
			if count != 0 {
				common.ApiErrorT(c, "Channel is associated with a marketplace listing")
				return
			}
		}
		if len(ids) == 0 {
			common.ApiSuccess(c, 0)
			return
		}
		count, err := model.BatchDeleteChannels(ids)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		model.InitChannelCache()
		closeActiveChannelWebSockets(ids)
		common.ApiSuccess(c, count)
		return
	}
	for _, field := range []struct {
		value   *string
		message string
	}{{tag.ParamOverride, "Parameter override must be valid JSON format"}, {tag.HeaderOverride, "Header override must be valid JSON format"}} {
		if field.value != nil {
			trimmed := strings.TrimSpace(*field.value)
			if trimmed != "" && !json.Valid([]byte(trimmed)) {
				common.ApiErrorT(c, field.message)
				return
			}
			*field.value = trimmed
		}
	}
	if strings.HasSuffix(path, "/tag") && (tag.ParamOverride != nil || tag.HeaderOverride != nil) && !canManageChannel(c, authz.ChannelSensitiveWrite) {
		common.ApiErrorT(c, "Unauthorized, insufficient privileges")
		return
	}
	if tag.Groups != nil && strings.TrimSpace(*tag.Groups) != "" {
		for _, channel := range channels {
			if channel.IsPersonal() {
				common.ApiErrorT(c, "Invalid parameters")
				return
			}
		}
	}
	if strings.HasSuffix(path, "/tag") {
		slices.SortFunc(channels, func(a, b *model.Channel) int { return a.Id - b.Id })
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			// Lock the complete batch before checking or applying any mutation.
			// Purchases serialize on these same channels, so a newly sold
			// promise cannot slip between the precheck and a later batch item.
			originals := make([]*model.Channel, 0, len(channels))
			for _, selected := range channels {
				current, err := model.LockPackageChannel(tx, selected.Id)
				if err != nil {
					return err
				}
				if current.OwnerUserId != channelOwnerID(c) || (c.GetBool("channel_management_personal") && !current.IsPersonal()) {
					return gorm.ErrRecordNotFound
				}
				originals = append(originals, current)
			}
			for _, original := range originals {
				candidate := *original
				fields := map[string]any{}
				if tag.NewTag != nil {
					candidate.Tag = tag.NewTag
				}
				if tag.Priority != nil {
					candidate.Priority = tag.Priority
				}
				if tag.Weight != nil {
					candidate.Weight = tag.Weight
				}
				if tag.Models != nil {
					candidate.Models = *tag.Models
					fields["models"] = *tag.Models
				}
				if tag.ModelMapping != nil {
					candidate.ModelMapping = tag.ModelMapping
					fields["model_mapping"] = *tag.ModelMapping
				}
				if tag.ParamOverride != nil {
					candidate.ParamOverride = tag.ParamOverride
					fields["param_override"] = *tag.ParamOverride
				}
				if tag.HeaderOverride != nil {
					candidate.HeaderOverride = tag.HeaderOverride
					fields["header_override"] = *tag.HeaderOverride
				}
				if tag.Groups != nil {
					candidate.Group = *tag.Groups
				}
				if err := normalizeOwnedChannel(c, &candidate, original); err != nil {
					return err
				}
				if err := validateChannel(&candidate, false); err != nil {
					return err
				}
				if err := updateMarketplaceChannelInTx(tx, &PatchChannel{Channel: candidate}, original, fields); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			common.ApiError(c, err)
			return
		}
		model.InitChannelCache()
		if tag.Models != nil {
			for _, channel := range channels {
				if listing, err := model.GetMarketplaceListingByChannelId(channel.Id); err == nil && listing != nil {
					service.InvalidateMarketplaceListingFulfillmentCaches(listing.Id)
				}
			}
		}
		recordManageAudit(c, "channel.owner_batch", map[string]any{"operation": path, "count": len(channels), "failed": 0})
		common.ApiSuccess(c, gin.H{"success": len(channels), "fails": 0})
		return
	}

	processed, failed := 0, 0
	for _, channel := range channels {
		var err error
		switch {
		case strings.HasSuffix(path, "/upstream_updates/detect_all"):
			settings := channel.GetOtherSettings()
			_, _, err = checkAndPersistChannelUpstreamModelUpdates(channel, &settings, true, false)
		case strings.HasSuffix(path, "/fix"):
			err = channel.UpdateAbilities(nil)

		case strings.HasSuffix(path, "/update_balance"):
			if channel.ChannelInfo.IsMultiKey || channel.Status != common.ChannelStatusEnabled {
				continue
			}
			var result channelBalanceResult
			result, err = updateChannelBalance(channel)
			if err == nil && result.RawResponse == "" && result.Balance <= 0 {
				service.DisableChannel(*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, "", channel.GetAutoBan()), "Insufficient balance")
			}
		case strings.HasSuffix(path, "/tag/disabled"), strings.HasSuffix(path, "/tag/enabled"):
			status := common.ChannelStatusEnabled
			if strings.HasSuffix(path, "/disabled") {
				status = common.ChannelStatusManuallyDisabled
			}
			if !model.UpdateChannelStatus(channel.Id, "", status, "owner tag operation") {
				failed++
				continue
			}
			if status != common.ChannelStatusEnabled {
				service.MarketplaceDisableListing(channel.Id, "owner tag disable")
			}

		default:
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		if err != nil {
			failed++
		} else {
			processed++
		}
	}
	model.InitChannelCache()
	if strings.HasSuffix(path, "/disabled") {
		closeActiveChannelWebSockets(channelIDsFromChannels(channels))
	}
	recordManageAudit(c, "channel.owner_batch", map[string]any{"operation": path, "count": processed, "failed": failed})
	message := ""
	if failed > 0 {
		message = "Operation failed"
	}
	c.JSON(http.StatusOK, gin.H{"success": failed == 0, "message": message, "data": gin.H{"success": processed, "fails": failed}})
}

func allowOwnedChannelDeletion(c *gin.Context) bool {
	if channelOwnerID(c) == 0 {
		return true
	}
	ids := make([]int, 0)
	if raw := c.Param("id"); raw != "" {
		id, _ := strconv.Atoi(raw)
		ids = append(ids, id)
	} else {
		body, err := c.GetRawData()
		if err != nil {
			common.ApiError(c, err)
			return false
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		var request ChannelBatch
		if common.Unmarshal(body, &request) != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return false
		}
		ids = request.Ids
	}
	for _, id := range ids {
		unfinished, err := model.ChannelHasUnfinishedEntitlements(nil, id)
		if err != nil {
			common.ApiError(c, err)
			return false
		}
		if unfinished {
			common.ApiErrorT(c, "Channel is associated with a marketplace listing")
			return false
		}
	}
	var count int64
	if err := model.DB.Model(&model.MarketplaceListing{}).Where("channel_id IN ?", ids).Count(&count).Error; err != nil {
		common.ApiError(c, err)
		return false
	}
	if count > 0 {
		common.ApiErrorT(c, "Channel is associated with a marketplace listing")
		return false
	}
	return true
}

// validateChannelEntitlementChanges permits key rotation, metadata changes and
// additive model support, but not replacing the service promised to a buyer.
func validateChannelEntitlementChanges(tx *gorm.DB, channel, original *model.Channel, fields map[string]any) error {
	unfinished, err := model.ChannelHasUnfinishedEntitlements(tx, original.Id)
	if err != nil || !unfinished {
		return err
	}
	if channel.OwnerUserId != original.OwnerUserId || channel.EffectiveResourceScope() != original.EffectiveResourceScope() || channel.TrustLevel != original.TrustLevel {
		return common.NewMessage("Invalid parameters")
	}
	if _, changed := fields["models"]; changed {
		for _, name := range original.GetModels() {
			if !slices.Contains(channel.GetModels(), name) {
				return common.NewMessage("Invalid parameters")
			}
		}
	}
	patch := &PatchChannel{Channel: *channel}
	// These fields can change protocol, endpoint semantics or model mapping.
	// Credentials are deliberately excluded: safe key rotation remains available.
	for _, field := range []string{"type", "base_url", "openai_organization", "model_mapping", "param_override", "header_override", "setting", "other", "settings"} {
		if _, changed := fields[field]; !changed {
			continue
		}
		different := false
		switch field {
		case "model_mapping":
			different = !equalStringPtr(channel.ModelMapping, original.ModelMapping)
		default:
			different = channelHasSensitiveChanges(patch, original, map[string]any{field: fields[field]})
		}
		if different {
			return common.NewMessage("Invalid parameters")
		}
	}
	return nil
}

func updateMarketplaceChannel(channel *PatchChannel, original *model.Channel, fields map[string]any) error {
	return model.DB.Transaction(func(tx *gorm.DB) error { return updateMarketplaceChannelInTx(tx, channel, original, fields) })
}

func updateMarketplaceChannelInTx(tx *gorm.DB, channel *PatchChannel, original *model.Channel, fields map[string]any) error {
	// Reload the persisted source: upstream synchronization may already have
	// changed the caller's in-memory channel before reaching this function.
	var listing model.MarketplaceListing
	err := tx.Where("channel_id = ? AND seller_id = ?", original.Id, original.OwnerUserId).First(&listing).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return err
	}
	hasListing := err == nil
	if hasListing {
		locked, err := model.LockMarketplaceListing(tx, listing.Id)
		if err != nil {
			return err
		}
		listing = *locked
	}
	if hasListing {
		if _, changed := fields["models"]; changed {
			if _, err := service.LockMarketplaceListingFulfillmentState(tx, listing.Id); err != nil {
				return err
			}
		}
	}
	persisted := &model.Channel{}
	lockedChannel, err := model.LockPackageChannel(tx, original.Id)
	if err != nil {
		return err
	}
	*persisted = *lockedChannel
	if err := validateChannelEntitlementChanges(tx, &channel.Channel, persisted, fields); err != nil {
		return err
	}
	if _, changed := fields["models"]; changed {
		if err := tx.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("models", channel.Models).Error; err != nil {
			return err
		}
	}
	if err := channel.Channel.Update(tx); err != nil {
		return err
	}
	if _, changed := fields["models"]; changed && hasListing {
		impact, err := syncMarketplaceListingModels(tx, &listing, &channel.Channel)
		if err != nil {
			return err
		}
		if impact != nil && impact.AutoPaused {
			return service.DeactivateMarketplaceListingInTx(tx, &listing, &channel.Channel, constant.MarketplaceListingStatusPaused)
		}
	}
	return nil
}
