package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SubscriptionPlanModel is a query index only. SubscriptionPlan.Models remains
// the authoritative entitlement and pricing configuration.
type SubscriptionPlanModel struct {
	PlanId    int    `gorm:"primaryKey;autoIncrement:false;index:idx_subscription_plan_model_lookup,priority:2"`
	ModelKey  string `gorm:"type:char(64);primaryKey;index:idx_subscription_plan_model_lookup,priority:1"`
	ModelName string `gorm:"type:varchar(512);not null"`
}

func SubscriptionPlanModelKey(name string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
}

// ReplaceSubscriptionPlanModels updates the searchable projection in the same
// transaction as the canonical plan model list.
func ReplaceSubscriptionPlanModels(tx *gorm.DB, planID int, names []string) error {
	if tx == nil || planID <= 0 || len(names) == 0 {
		return errors.New("invalid package model index")
	}
	rows := make([]SubscriptionPlanModel, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || strings.TrimSpace(name) != name || strings.ContainsRune(name, '\x00') || len(name) > 512 || seen[name] {
			return errors.New("invalid or duplicate package model")
		}
		seen[name] = true
		rows = append(rows, SubscriptionPlanModel{PlanId: planID, ModelKey: SubscriptionPlanModelKey(name), ModelName: name})
	}
	if err := tx.Where("plan_id = ?", planID).Delete(&SubscriptionPlanModel{}).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

type SubscriptionPlanModelMigrationIssue struct {
	PlanID int
	Reason string
}

type SubscriptionPlanModelMigrationReport struct {
	IndexedPlans int
	Issues       []SubscriptionPlanModelMigrationIssue
}

// MigrateSubscriptionPlanModelIndex backfills the derived model index in
// bounded primary-key batches. Invalid published packages are unpublished and
// excluded from the index instead of silently disappearing from filtered pages.
func MigrateSubscriptionPlanModelIndex(db *gorm.DB) (*SubscriptionPlanModelMigrationReport, error) {
	if db == nil {
		return nil, errors.New("database is nil")
	}
	if err := db.AutoMigrate(&SubscriptionPlanModel{}); err != nil {
		return nil, err
	}
	report := &SubscriptionPlanModelMigrationReport{}
	lastID := 0
	for {
		var plans []SubscriptionPlan
		if err := db.Select("id", "models").Where("service_scope = ? AND id > ?", SubscriptionServiceChannel, lastID).
			Order("id ASC").Limit(500).Find(&plans).Error; err != nil {
			return report, err
		}
		if len(plans) == 0 {
			return report, nil
		}
		for i := range plans {
			planID := plans[i].Id
			lastID = planID
			err := db.Transaction(func(tx *gorm.DB) error {
				plan, err := LockSubscriptionPlan(tx, planID)
				if err != nil {
					return err
				}
				var names []string
				invalid := strings.TrimSpace(plan.Models) == "" || common.UnmarshalJsonStr(plan.Models, &names) != nil || len(names) == 0
				seen := make(map[string]bool, len(names))
				for _, name := range names {
					if name == "" || strings.TrimSpace(name) != name || strings.ContainsRune(name, '\x00') || len(name) > 512 || seen[name] {
						invalid = true
						break
					}
					seen[name] = true
				}
				if invalid {
					report.Issues = append(report.Issues, SubscriptionPlanModelMigrationIssue{PlanID: plan.Id, Reason: "corrupt or empty model list"})
					if err := tx.Where("plan_id = ?", plan.Id).Delete(&SubscriptionPlanModel{}).Error; err != nil {
						return err
					}
					if plan.PublicationStatus == PlanPublicationPublished {
						return tx.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).
							Updates(map[string]any{"publication_status": PlanPublicationUnpublished, "enabled": false}).Error
					}
					return nil
				}
				if err := ReplaceSubscriptionPlanModels(tx, plan.Id, names); err != nil {
					return err
				}
				report.IndexedPlans++
				return nil
			})
			if err != nil {
				return report, err
			}
		}
	}
}
