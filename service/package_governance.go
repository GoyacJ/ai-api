package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const (
	PackageReviewNone     = "none"
	PackageReviewPending  = "pending"
	PackageReviewApproved = "approved"
	PackageReviewRejected = "rejected"
)

// PackagePlanReviewFingerprint binds approval to the delivery configuration, not
// its price. Price changes affect only fresh quotes and never revoke approval.
func PackagePlanReviewFingerprint(plan *model.SubscriptionPlan, channel *model.Channel) (string, error) {
	if plan == nil || channel == nil || channel.Id != plan.ChannelId || channel.OwnerUserId != plan.OwnerUserId || !channel.IsPersonal() {
		return "", common.NewMessage("Invalid parameters")
	}
	contract := struct {
		OwnerId        int
		ChannelId      int
		Type           int
		Scope          string
		TrustLevel     int
		Models         string
		Endpoints      string
		Mode           string
		ModelPrices    string
		ChannelModels  string
		BaseURL        string
		Organization   *string
		ModelMapping   *string
		HeaderOverride *string
		ParamOverride  *string
		Settings       *string
		OtherSettings  string
		Other          string
	}{plan.OwnerUserId, channel.Id, channel.Type, channel.EffectiveResourceScope(), channel.TrustLevel, plan.Models, plan.Endpoints, plan.Mode, plan.ModelPrices, channel.Models, channel.GetBaseURL(), channel.OpenAIOrganization, channel.ModelMapping, channel.HeaderOverride, channel.ParamOverride, channel.Setting, channel.OtherSettings, channel.Other}
	raw, err := common.Marshal(contract)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}
func PackagePlanReviewApproved(plan *model.SubscriptionPlan, channel *model.Channel) bool {
	if plan == nil || plan.ReviewStatus != PackageReviewApproved || plan.ReviewFingerprint == "" {
		return false
	}
	fingerprint, err := PackagePlanReviewFingerprint(plan, channel)
	return err == nil && fingerprint == plan.ReviewFingerprint
}

// GovernPackagePlanReview only acts on a submitted public sales promise. This is
// not permission to read a seller's keys/settings or edit their private package.
func GovernPackagePlanReview(planID int, expectedVersion int64, approve bool) error {
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		plan, err := model.LockSubscriptionPlan(tx, planID)
		if err != nil {
			return err
		}
		if plan.ServiceScope != model.SubscriptionServiceChannel || plan.ReviewStatus != PackageReviewPending {
			return gorm.ErrRecordNotFound
		}
		if plan.Version != expectedVersion {
			return common.NewMessage("Invalid parameters")
		}
		channel, err := model.LockPackageChannel(tx, plan.ChannelId)
		if err != nil {
			return err
		}
		fingerprint, err := PackagePlanReviewFingerprint(plan, channel)
		if err != nil {
			return err
		}
		if fingerprint != plan.ReviewFingerprint {
			return common.NewMessage("Invalid parameters")
		}
		status := PackageReviewRejected
		if approve {
			status = PackageReviewApproved
		}
		result := tx.Model(&model.SubscriptionPlan{}).Where("id = ? AND version = ? AND review_status = ?", planID, expectedVersion, PackageReviewPending).Updates(map[string]any{"review_status": status, "version": expectedVersion + 1})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("package review changed concurrently")
		}
		return nil
	})
	if err == nil {
		model.InvalidateSubscriptionPlanCache(planID)
	}
	return err
}

func GovernPackagePlanFulfillment(planID int, expectedVersion int64, ban bool) error {
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		plan, err := model.LockSubscriptionPlan(tx, planID)
		if err != nil {
			return err
		}
		if plan.ServiceScope != model.SubscriptionServiceChannel || (plan.PublicationStatus == model.PlanPublicationDraft && (plan.ReviewStatus == "" || plan.ReviewStatus == PackageReviewNone)) {
			return gorm.ErrRecordNotFound
		}
		if plan.Version != expectedVersion {
			return common.NewMessage("Invalid parameters")
		}
		if _, err := model.LockPackageChannel(tx, plan.ChannelId); err != nil {
			return err
		}
		status := model.PlanFulfillmentBanned
		reason := "operator"
		if !ban {
			status = model.PlanFulfillmentActive
			reason = ""
		}
		if err := TransitionPackagePlanFulfillmentInTx(tx, plan, status, reason, common.GetTimestamp()); err != nil {
			return err
		}
		return tx.Model(&model.SubscriptionPlan{}).Where("id = ? AND version = ?", planID, expectedVersion).Update("version", expectedVersion+1).Error
	})
	if err == nil {
		invalidatePackagePlanOrders(planID)
	}
	return err
}

// Package plan display images are uploaded as data URIs from the browser. Only
// raster formats the console can render safely are accepted; SVG is rejected
// because it can carry scripts, and the plan list renders covers to every buyer.
const maxPackagePlanCoverBytes = 2 << 20

// NormalizePackagePlanCoverImage validates a cover data URI and returns it in a
// canonical form. An empty value removes the cover.
func NormalizePackagePlanCoverImage(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	mediaType, payload, ok := strings.Cut(strings.TrimPrefix(value, "data:"), ";base64,")
	if !ok || !strings.HasPrefix(value, "data:") {
		return "", common.NewMessage("Invalid image")
	}
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return "", common.NewMessage("Unsupported image format")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil || len(decoded) == 0 {
		return "", common.NewMessage("Invalid image")
	}
	if len(decoded) > maxPackagePlanCoverBytes {
		return "", common.NewMessage("Image must not exceed 2 MB")
	}
	if !coverMagicMatches(mediaType, decoded) {
		return "", common.NewMessage("Invalid image")
	}
	return value, nil
}

func coverMagicMatches(mediaType string, data []byte) bool {
	switch mediaType {
	case "image/png":
		return bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n"))
	case "image/jpeg":
		return bytes.HasPrefix(data, []byte("\xff\xd8\xff"))
	case "image/gif":
		return bytes.HasPrefix(data, []byte("GIF8"))
	case "image/webp":
		return len(data) >= 12 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP"))
	default:
		return false
	}
}
