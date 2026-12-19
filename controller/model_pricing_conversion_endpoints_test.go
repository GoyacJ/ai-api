package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func personalPricingRequest(t *testing.T, owner int, handler gin.HandlerFunc, method, path string, body any, output any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := common.Marshal(body)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(method, path, bytes.NewReader(encoded))
	context.Set("id", owner)
	context.Set("role", common.RoleRootUser)
	handler(context)
	if output != nil {
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), output), recorder.Body.String())
	}
	return recorder
}

func TestPersonalModelPricingDatabaseMatrix(t *testing.T) {
	previousQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuota })
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip("set " + dialect.env + " to run this database")
			}
			db := modelManagementDB(t, dialect.kind, os.Getenv(dialect.env))
			require.NoError(t, db.AutoMigrate(&model.UserModelPricing{}))
			for _, id := range []int{711, 712} {
				require.NoError(t, db.Create(&model.User{Id: id, Username: "personal-pricing-" + strconv.Itoa(id), AffCode: "personal-aff-" + strconv.Itoa(id), Password: "unused"}).Error)
			}
			require.NoError(t, db.Create(&model.Option{Key: "ModelPrice", Value: `{"same-model":99}`}).Error)
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"same-model":99}`))
			var response struct {
				Success bool
				Data    model.UserModelPricingSnapshot
			}
			change := func(name, version string, pricing model.PricingValues) model.UserModelPricingChange {
				return model.UserModelPricingChange{ModelName: name, ExpectedVersion: version, Pricing: pricing}
			}
			save := func(owner int, changes ...model.UserModelPricingChange) *httptest.ResponseRecorder {
				return personalPricingRequest(t, owner, UpdateUserModelPricingConfig, http.MethodPatch, "/api/user/model_pricing", map[string]any{"changes": changes}, &response)
			}
			require.Equal(t, http.StatusOK, save(711, change("same-model", "0", model.PricingValues{"ModelPrice": float64(0)})).Code)
			require.True(t, response.Success)
			require.Len(t, response.Data.Entries, 1)
			assert.True(t, response.Data.Entries[0].Exists)
			assert.Equal(t, float64(0), response.Data.Entries[0].Effective["ModelPrice"])
			assert.Equal(t, "1", response.Data.Entries[0].Version)
			require.Equal(t, http.StatusOK, save(712, change("same-model", "0", model.PricingValues{"ModelPrice": float64(3)})).Code)
			personalPricingRequest(t, 711, GetUserModelPricingConfig, http.MethodGet, "/api/user/model_pricing?model=same-model&model=missing", nil, &response)
			require.True(t, response.Success)
			require.Len(t, response.Data.Entries, 2)
			assert.Equal(t, float64(0), response.Data.Entries[0].Effective["ModelPrice"])
			assert.False(t, response.Data.Entries[1].Exists)
			assert.Equal(t, "0", response.Data.Entries[1].Version)
			assert.Equal(t, http.StatusConflict, save(711, change("same-model", "0", model.PricingValues{"ModelPrice": float64(7)}), change("new-model", "0", model.PricingValues{"ModelPrice": float64(2)})).Code)
			_, err := model.GetUserModelPricing(db, 711, "new-model", "")
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			assert.Equal(t, http.StatusBadRequest, save(711, change("empty", "0", model.PricingValues{})).Code)
			assert.Equal(t, http.StatusBadRequest, save(711, change("bad", "0", model.PricingValues{"ModelRatio": "not a number"})).Code)
			assert.Equal(t, http.StatusBadRequest, personalPricingRequest(t, 711, UpdateUserModelPricingConfig, http.MethodPatch, "/api/user/model_pricing", map[string]any{"owner_user_id": 712, "changes": []any{}}, nil).Code)
			assert.Equal(t, http.StatusBadRequest, personalPricingRequest(t, 711, GetUserModelPricingConfig, http.MethodGet, "/api/user/model_pricing?owner_user_id=712", nil, nil).Code)
			assert.Equal(t, http.StatusUnauthorized, personalPricingRequest(t, 0, GetUserModelPricingConfig, http.MethodGet, "/api/user/model_pricing", nil, nil).Code)
			// Tombstones prevent stale version zero from recreating a deleted row.
			require.Equal(t, http.StatusOK, save(711, model.UserModelPricingChange{ModelName: "same-model", ExpectedVersion: "1", Reset: true}).Code)
			assert.False(t, response.Data.Entries[0].Exists)
			assert.Equal(t, "2", response.Data.Entries[0].Version)
			assert.Equal(t, http.StatusConflict, save(711, change("same-model", "0", model.PricingValues{"ModelPrice": float64(8)})).Code)
			require.Equal(t, http.StatusOK, save(711, change("same-model", "2", model.PricingValues{"ModelRatio": float64(1), "CompletionRatio": float64(3), "CacheRatio": float64(0)})).Code)
			row, err := model.GetUserModelPricing(db, 711, "same-model", "")
			require.NoError(t, err)
			frozen, err := row.DecodePricing()
			require.NoError(t, err)
			assert.Equal(t, float64(0), frozen.Effective["CacheRatio"])
			require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"same-model":9}`))
			require.NoError(t, db.AutoMigrate(&model.UserModelPricing{}))
			require.NoError(t, db.AutoMigrate(&model.UserModelPricing{}))
			unchanged, err := model.GetUserModelPricing(db, 711, "same-model", "")
			require.NoError(t, err)
			assert.Equal(t, row.Pricing, unchanged.Pricing)
			assert.Error(t, db.Create(&model.UserModelPricing{OwnerUserID: 711, IdentityKey: row.IdentityKey, ModelName: "same-model", ProviderKey: "", Pricing: row.Pricing, Version: 1}).Error)
			// Database identity is case-sensitive even with MySQL's usual collation.
			require.Equal(t, http.StatusOK, save(711, change("Same-Model", "0", model.PricingValues{"ModelPrice": float64(2)})).Code)
			var options []model.Option
			require.NoError(t, db.Find(&options).Error)
			require.Len(t, options, 1)
			assert.Equal(t, `{"same-model":99}`, options[0].Value)
			// Both previews resolve the caller's explicit zero draft without
			// persisting it or consulting the conflicting platform price.
			var description struct {
				Success bool
				Data    model.UserModelPricingConfig
			}
			previewRequest := map[string]any{"model_name": "same-model", "provider_key": "", "pricing": model.PricingValues{"ModelPrice": float64(0)}}
			require.Equal(t, http.StatusOK, personalPricingRequest(t, 711, PreviewUserModelPricing, http.MethodPost, "/api/user/model_pricing/preview", previewRequest, &description).Code)
			require.True(t, description.Success)
			assert.Equal(t, float64(0), description.Data.Effective["ModelPrice"])
			var conversion struct {
				Success bool
				Data    model.ModelPricingConversion
			}
			require.Equal(t, http.StatusOK, personalPricingRequest(t, 711, PreviewUserModelPricingConversion, http.MethodPost, "/api/user/model_pricing/convert", previewRequest, &conversion).Code)
			require.True(t, conversion.Success)
			assert.Equal(t, `tier("request", fixed(0))`, conversion.Data.Expression)
			assert.Equal(t, "", conversion.Data.UnsupportedReason)
			var afterOptions []model.Option
			require.NoError(t, db.Find(&afterOptions).Error)
			assert.Equal(t, options, afterOptions)
			afterPreview, err := model.GetUserModelPricing(db, 711, "same-model", "")
			require.NoError(t, err)
			assert.Equal(t, unchanged.Pricing, afterPreview.Pricing)
			assert.Equal(t, unchanged.Version, afterPreview.Version)
			otherOwner, err := model.GetUserModelPricing(db, 712, "same-model", "")
			require.NoError(t, err)
			otherConfig, err := otherOwner.DecodePricing()
			require.NoError(t, err)
			assert.Equal(t, float64(3), otherConfig.Effective["ModelPrice"])
			assert.EqualValues(t, 1, otherOwner.Version)
			// Invalid rows discovered after a valid mutation must roll back the
			// entire batch, including row creation and the existing version.
			assert.Equal(t, http.StatusBadRequest, save(711,
				change("same-model", "3", model.PricingValues{"ModelPrice": float64(8)}),
				change("rollback-invalid", "0", model.PricingValues{"ModelPrice": float64(2), "billing_setting.billing_mode": "unsupported"}),
			).Code)
			var rollbackRows []model.UserModelPricing
			require.NoError(t, db.Where("owner_user_id = ? AND model_name = ?", 711, "rollback-invalid").Find(&rollbackRows).Error)
			assert.Empty(t, rollbackRows)
			afterRollback, err := model.GetUserModelPricing(db, 711, "same-model", "")
			require.NoError(t, err)
			assert.Equal(t, unchanged.Pricing, afterRollback.Pricing)
			assert.Equal(t, unchanged.Version, afterRollback.Version)
			// Force both SQLite transactions to read the same version before
			// either upgrades its read snapshot to a writer. SQLite cannot lock
			// the owner with FOR UPDATE; the losing upgrade must still be a CAS
			// conflict, not an unclassified database failure.
			if dialect.kind == "sqlite" {
				var readers sync.WaitGroup
				readers.Add(2)
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register("personal_pricing_snapshot_barrier", func(tx *gorm.DB) {
					if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "UserModelPricing" {
						readers.Done()
						readers.Wait()
					}
				}))
				t.Cleanup(func() { require.NoError(t, db.Callback().Update().Remove("personal_pricing_snapshot_barrier")) })
			}
			// CAS must accept exactly one of two simultaneous writers.
			results := make(chan error, 2)
			var writers sync.WaitGroup
			for _, price := range []float64{4, 5} {
				writers.Go(func() {
					results <- model.UpdateUserModelPricing(711, []model.UserModelPricingChange{change("same-model", "3", model.PricingValues{"ModelPrice": price})})
				})
			}
			writers.Wait()
			close(results)
			successes := 0
			for err := range results {
				if err == nil {
					successes++
				} else {
					assert.ErrorIs(t, err, model.ErrUserModelPricingConflict)
				}
			}
			assert.Equal(t, 1, successes)
			winning, err := model.GetUserModelPricing(db, 711, "same-model", "")
			require.NoError(t, err)
			assert.EqualValues(t, 4, winning.Version)
			winningConfig, err := winning.DecodePricing()
			require.NoError(t, err)
			assert.Contains(t, []float64{4, 5}, winningConfig.Effective["ModelPrice"])

			// A seller can copy one global template only for a model offered by
			// their own active personal channel; the result is a complete draft
			// snapshot and the GET itself does not save it.
			modelPriceJSON := `{"same-model":99,"template-model":0.04}`
			require.NoError(t, db.Model(&model.Option{}).Where(clause.Eq{Column: "key", Value: "ModelPrice"}).Update("value", modelPriceJSON).Error)
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(modelPriceJSON))
			templateOwner := model.User{Id: 713, Username: "platform-template-owner", AffCode: "platform-template-aff", Password: "unused"}
			require.NoError(t, db.Create(&templateOwner).Error)
			channel := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "personal-template-channel", Key: "private-channel-key", Models: "template-model", Group: "default", Status: common.ChannelStatusEnabled, OwnerUserId: templateOwner.Id, ResourceScope: model.ChannelResourceScopePersonal}
			require.NoError(t, db.Create(&channel).Error)
			var templateResponse struct {
				Success bool
				Data    model.PlatformModelPricingTemplate
			}
			path := "/api/user/model_pricing/platform-template?model_name=template-model"
			templateRecorder := personalPricingRequest(t, templateOwner.Id, GetPlatformModelPricingTemplate, http.MethodGet, path, nil, &templateResponse)
			require.Equal(t, http.StatusOK, templateRecorder.Code, templateRecorder.Body.String())
			require.True(t, templateResponse.Success)
			assert.Equal(t, "template-model", templateResponse.Data.ModelName)
			assert.Equal(t, float64(0.04), templateResponse.Data.Pricing["ModelPrice"])
			assert.Equal(t, float64(0.04), templateResponse.Data.Effective["ModelPrice"])
			assert.NotEmpty(t, templateResponse.Data.SourceVersion)
			assert.NotContains(t, templateRecorder.Body.String(), "options")
			assert.NotContains(t, templateRecorder.Body.String(), channel.Key)
			_, err = model.GetUserModelPricing(db, templateOwner.Id, "template-model", "")
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			assert.Equal(t, http.StatusBadRequest, personalPricingRequest(t, 711, GetPlatformModelPricingTemplate, http.MethodGet, path, nil, nil).Code)
			assert.Equal(t, http.StatusBadRequest, personalPricingRequest(t, templateOwner.Id, GetPlatformModelPricingTemplate, http.MethodGet, path+"&owner_user_id=711", nil, nil).Code)
			updatedModelPriceJSON := `{"same-model":99,"template-model":0.09}`
			require.NoError(t, db.Model(&model.Option{}).Where(clause.Eq{Column: "key", Value: "ModelPrice"}).Update("value", updatedModelPriceJSON).Error)
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(updatedModelPriceJSON))
			require.Equal(t, http.StatusOK, save(templateOwner.Id, change("template-model", "0", templateResponse.Data.Pricing)).Code)
			copied, err := model.GetUserModelPricing(db, templateOwner.Id, "template-model", "")
			require.NoError(t, err)
			copiedPricing, err := copied.DecodePricing()
			require.NoError(t, err)
			assert.Equal(t, float64(0.04), copiedPricing.Effective["ModelPrice"], "saving the reviewed template must not read a newer platform price")
		})
	}
}

func TestPersonalModelPricingConversionAndProviderSchemas(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	require.NoError(t, db.AutoMigrate(&model.UserModelPricing{}))
	require.NoError(t, db.Create(&model.User{Id: 721, Username: "pricing-schema-owner", AffCode: "pricing-schema-aff", Password: "unused"}).Error)
	previousQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuota })
	preview, err := model.PreviewUserModelPricingConversion(721, "personal-text", "", model.PricingValues{"ModelRatio": float64(1), "CompletionRatio": float64(3), "CacheRatio": float64(0)})
	require.NoError(t, err)
	assert.Equal(t, `tier("base", p * 2 + c * 6 + cr * 0)`, preview.Expression)
	fixed, err := model.PreviewUserModelPricingConversion(721, "personal-fixed", "", model.PricingValues{"ModelPrice": float64(0)})
	require.NoError(t, err)
	assert.Equal(t, `tier("request", fixed(0))`, fixed.Expression)
	result, _, err := billingexpr.RunExpr(preview.Expression, billingexpr.TokenParams{P: 100, C: 10, CR: 20})
	require.NoError(t, err)
	assert.Equal(t, float64(260), result)
	for _, spec := range []struct{ key, field string }{{"personal-seconds", "seconds"}, {"personal-credits", "credits"}} {
		source := `export const meta={apiVersion:1,key:"` + spec.key + `",name:"Pricing",version:"1.0.0",author:{name:"test"},models:["personal-shared"],fetchMode:"per_task",usageSchema:{` + spec.field + `:{type:"number",unit:"count"}}};export function buildSubmitRequest(){return {}};export function parseSubmitResponse(){return {}};export function buildQueryRequest(){return {}};export function parseTaskResult(){return {}};`
		_, err := jsplugin.DefaultRegistry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
		t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister(spec.key) })
	}
	changes := []model.UserModelPricingChange{{ModelName: "personal-shared", ProviderKey: "personal-seconds", ExpectedVersion: "0", Pricing: model.PricingValues{"billing_setting.billing_expr": `u("seconds") * 0.4`}}, {ModelName: "personal-shared", ProviderKey: "personal-credits", ExpectedVersion: "0", Pricing: model.PricingValues{"billing_setting.billing_expr": `u("credits") * 0.1`}}}
	require.NoError(t, model.UpdateUserModelPricing(721, changes))
	_, err = model.PreviewUserModelPricing(721, "personal-shared", "personal-seconds", model.PricingValues{"billing_setting.billing_expr": `u("credits")`})
	require.ErrorContains(t, err, "not declared")
	mapping := `{"private-alias":"personal-shared"}`
	require.NoError(t, db.Create(&model.Channel{OwnerUserId: 722, Name: "other-owner", Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, Models: "private-alias", ModelMapping: &mapping}).Error)
	_, err = model.PreviewUserModelPricing(721, "private-alias", "", model.PricingValues{"billing_setting.billing_expr": `u("seconds")`})
	require.Error(t, err, "another owner's alias cannot give this owner a task schema")
}

// Model metadata may declare endpoints either as a type array or as a path map.
// Conversion must understand both; reading only the map form made every model
// with array-form metadata look like a broken routing configuration.
func TestModelPricingConversionAcceptsDeclaredEndpointArray(t *testing.T) {
	db := modelManagementDB(t, "sqlite", "")
	previousQuota := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuota })

	for _, tc := range []struct {
		name        string
		endpoints   string
		draft       model.PricingValues
		wantImageCt bool
	}{
		{"array-endpoints-image", `["image-generation","openai"]`,
			model.PricingValues{"ModelRatio": 1.7875, "CompletionRatio": 6, "ImageRatio": 1.6}, false},
		{"array-endpoints-image-fixed", `["image-generation","openai"]`,
			model.PricingValues{"ModelPrice": 1}, true},
		{"array-endpoints-gemini", `["gemini","openai"]`,
			model.PricingValues{"ModelRatio": 0.10725, "CompletionRatio": 100}, false},
		{"array-endpoints-gemini-cache", `["gemini","openai"]`,
			model.PricingValues{"ModelRatio": 0.715, "CompletionRatio": 60, "CacheRatio": 0.1}, false},
		{"array-endpoints-openai-response", `["openai","openai-response","openai-response-compact","gemini"]`,
			model.PricingValues{"ModelRatio": 0.17875, "CompletionRatio": 120}, false},
		{"map-endpoints-image", `{"image-generation": {"path": "/v1/images/generations", "method": "POST"}}`,
			model.PricingValues{"ModelPrice": 1}, true},
		// Endpoint names must be trimmed before the switch matches them: a
		// padded name would otherwise match nothing and silently downgrade a
		// fixed-price image model to per-request billing.
		{"array-endpoints-image-padded", `[" image-generation ","openai"]`,
			model.PricingValues{"ModelPrice": 1}, true},
		{"map-endpoints-image-padded", `{"image-generation ": {"path": "/v1/images/generations", "method": "POST"}}`,
			model.PricingValues{"ModelPrice": 1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Create(&model.Model{
				ModelName: tc.name, Endpoints: tc.endpoints, Status: 1, NameRule: model.NameRuleExact,
			}).Error)
			var response struct {
				Success bool
				Data    model.ModelPricingConversion
			}
			modelManagementRequest(t, PreviewModelPricingConversion, http.MethodPost,
				"/api/option/model_pricing/convert",
				map[string]any{"model_name": tc.name, "pricing": tc.draft}, &response)
			require.True(t, response.Success)
			t.Logf("PROBE %-34s expression=%q unsupported=%q image_count=%v",
				tc.name, response.Data.Expression, response.Data.UnsupportedReason,
				response.Data.BillingDetails.ImageCount)
			require.Empty(t, response.Data.UnsupportedReason)
			require.NotEmpty(t, response.Data.Expression)
			// Declared endpoint types must actually reach the endpoint switch;
			// an array of names read as array indices would silently skip it.
			assert.Equal(t, tc.wantImageCt, response.Data.BillingDetails.ImageCount,
				"declared image-generation endpoint must drive image-count billing")
		})
	}
}
