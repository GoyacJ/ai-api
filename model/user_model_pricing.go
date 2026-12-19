package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	sqlitedriver "github.com/glebarez/go-sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	sqlite3 "modernc.org/sqlite/lib"
)

// IdentityKey keeps the exact, case-sensitive model/provider identity portable
// across database collations and MySQL's older composite-index byte limits.
// Empty Pricing is a versioned tombstone, never a configured free price.
type UserModelPricing struct {
	ID          int    `json:"id" gorm:"primaryKey"`
	OwnerUserID int    `json:"owner_user_id" gorm:"not null;uniqueIndex:idx_user_model_pricing_identity,priority:1"`
	IdentityKey string `json:"-" gorm:"size:64;not null;uniqueIndex:idx_user_model_pricing_identity,priority:2"`
	ModelName   string `json:"model_name" gorm:"type:text;not null"`
	ProviderKey string `json:"provider_key" gorm:"size:128;not null"`
	Pricing     string `json:"-" gorm:"type:text;not null"`
	Version     int64  `json:"version,string" gorm:"not null"`
	CreatedAt   int64  `json:"created_at" gorm:"not null"`
	UpdatedAt   int64  `json:"updated_at" gorm:"not null"`
}

// UserModelPricingConfig is the complete portable purchase-snapshot payload.
// Configured preserves omission semantics; Effective and BillingDetails freeze
// all legacy defaults at save time. No field references a global Option.
type UserModelPricingConfig struct {
	SchemaVersion int           `json:"schema_version"`
	Configured    PricingValues `json:"configured"`
	ModelPricingDescription
}

type UserModelPricingChange struct {
	ModelName       string        `json:"model_name"`
	ProviderKey     string        `json:"provider_key"`
	ExpectedVersion string        `json:"expected_version"`
	Pricing         PricingValues `json:"pricing"`
	Reset           bool          `json:"reset,omitempty"`
}

type UserModelPricingEntry struct {
	ModelName   string `json:"model_name"`
	ProviderKey string `json:"provider_key"`
	Version     string `json:"version"`
	Exists      bool   `json:"exists"`
	UserModelPricingConfig
	UsageSchema map[string]jsplugin.UsageFieldSchema `json:"usage_schema,omitempty"`
	Stale       bool                                 `json:"stale,omitempty"`
}

type UserModelPricingSnapshot struct {
	Entries      []UserModelPricingEntry `json:"entries"`
	EmptyVersion string                  `json:"empty_version"`
}

type PlatformModelPricingTemplate struct {
	ModelName      string                               `json:"model_name"`
	ProviderKey    string                               `json:"provider_key"`
	SourceVersion  string                               `json:"source_version"`
	Pricing        PricingValues                        `json:"pricing"`
	Effective      PricingValues                        `json:"effective"`
	CacheWriteMode CacheWriteMode                       `json:"cache_write_mode"`
	BillingDetails LegacyBillingDetails                 `json:"billing_details"`
	UsageSchema    map[string]jsplugin.UsageFieldSchema `json:"usage_schema,omitempty"`
}

var ErrUserModelPricingConflict = errors.New("personal model pricing changed; reload before saving")

func userModelPricingIdentity(name, provider string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(name+"\x00"+provider)))
}

// DecodePricing must be used when freezing a purchase. Unknown or damaged
// snapshots fail closed rather than becoming a free or platform-priced model.
func (row UserModelPricing) DecodePricing() (*UserModelPricingConfig, error) {
	var config UserModelPricingConfig
	if row.Pricing == "" {
		return nil, gorm.ErrRecordNotFound
	}
	if err := common.UnmarshalJsonStr(row.Pricing, &config); err != nil {
		return nil, err
	}
	if config.SchemaVersion != 1 || config.Configured == nil || config.Effective == nil {
		return nil, errors.New("invalid personal model pricing snapshot")
	}
	return &config, nil
}

// GetUserModelPricing is transaction-aware for quote/purchase CAS checks. A
// provider miss may explicitly fall back to the owner's generic row, never to
// another owner or platform prices. The returned row identifies that source.
func GetUserModelPricing(tx *gorm.DB, owner int, name, provider string) (*UserModelPricing, error) {
	if owner <= 0 {
		return nil, errors.New("invalid pricing owner")
	}
	if tx == nil {
		tx = DB
	}
	for _, key := range slices.Compact([]string{provider, ""}) {
		var row UserModelPricing
		err := tx.Where("owner_user_id = ? AND identity_key = ?", owner, userModelPricingIdentity(name, key)).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && row.Pricing == "" {
			continue
		}
		if err != nil {
			return nil, err
		}
		if row.ModelName != name || row.ProviderKey != key || row.IdentityKey != userModelPricingIdentity(row.ModelName, row.ProviderKey) {
			return nil, errors.New("invalid personal model pricing snapshot")
		}
		config, err := row.DecodePricing()
		if err != nil {
			return nil, err
		}
		if provider != "" {
			if expression, ok := config.Effective["billing_setting.billing_expr"].(string); ok && config.Effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
				generation := jsplugin.DefaultRegistry.Generation()
				if plugin, ok := generation.Get(provider); ok {
					declared := name
					if !slices.Contains(plugin.Meta.Models, name) {
						channels, err := userPricingChannels(tx, owner)
						if err != nil {
							return nil, err
						}
						if target, ok := userPricingProviderAliasResolver(channels, provider)(generation, name); ok && target.PluginKey == provider {
							declared = target.Declared
						} else {
							return nil, errors.New("personal provider pricing is unavailable")
						}
					}
					schema, _ := plugin.Meta.UsageForModel(declared)
					if !billing_setting.TaskExprCompatible(expression, schema) {
						return nil, errors.New("personal provider pricing is incompatible with its usage schema")
					}
				} else if key != "" {
					return nil, errors.New("personal provider pricing is unavailable")
				}
			}
		}
		return &row, nil
	}
	return nil, gorm.ErrRecordNotFound
}

// Personal aliases use only the owner's channels. As in the global resolver,
// ambiguous targets in one plugin use its default profile, and cross-plugin
// aliases are unresolved. Mapping traversal and canonicalization are shared.
func userPricingAliasResolver(channels []Channel) func(*jsplugin.RoutingGeneration, string) (TaskAliasTarget, bool) {
	return userPricingProviderAliasResolver(channels, "")
}

func userPricingProviderAliasResolver(channels []Channel, provider string) func(*jsplugin.RoutingGeneration, string) (TaskAliasTarget, bool) {
	return func(g *jsplugin.RoutingGeneration, name string) (TaskAliasTarget, bool) {
		if _, declared := g.CanonicalModel(name); declared {
			return TaskAliasTarget{}, false
		}
		targets := map[string]map[string]bool{}
		for _, channel := range channels {
			if channel.Status != common.ChannelStatusEnabled {
				continue
			}
			var mapping map[string]string
			if common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping) != nil {
				continue
			}
			for _, alias := range channel.GetModels() {
				if jsplugin.ASCIIFold(alias) != jsplugin.ASCIIFold(name) || mapping[alias] == "" {
					continue
				}
				tail, cyclic := followChannelModelMapping(mapping, alias)
				if cyclic {
					continue
				}
				declared, ok := g.CanonicalModel(tail)
				if !ok {
					continue
				}
				setting := channel.GetSetting()
				for _, plugin := range g.PluginsByModel(declared) {
					if provider != "" && provider != plugin.Meta.Key {
						continue
					}
					if channel.Type == constant.ChannelTypeNewAPI && setting.TaskPluginKey != plugin.Meta.Key && !slices.Contains(setting.TaskExtendPluginKeys, plugin.Meta.Key) {
						continue
					}
					if channel.Type == constant.ChannelTypeTaskPlugin && setting.TaskPluginKey != "" && setting.TaskPluginKey != plugin.Meta.Key {
						continue
					}
					if channel.Type != constant.ChannelTypeNewAPI && channel.Type != constant.ChannelTypeTaskPlugin {
						continue
					}
					if targets[plugin.Meta.Key] == nil {
						targets[plugin.Meta.Key] = map[string]bool{}
					}
					targets[plugin.Meta.Key][declared] = true
				}
			}
		}
		if len(targets) != 1 {
			return TaskAliasTarget{}, false
		}
		for key, names := range targets {
			target := TaskAliasTarget{Alias: name, PluginKey: key}
			if len(names) == 1 {
				for declared := range names {
					target.Declared = declared
				}
			}
			return target, true
		}
		return TaskAliasTarget{}, false
	}
}

func userPricingChannels(tx *gorm.DB, owner int) ([]Channel, error) {
	var channels []Channel
	err := ApplyChannelResourceScopeFilter(tx.Model(&Channel{}), ChannelResourceScopePersonal).Select("id", "type", "status", "models", "model_mapping", "setting").Where("owner_user_id = ?", owner).Find(&channels).Error
	return channels, err
}

func resolveUserPricingConfig(name string, draft PricingValues) (*UserModelPricingConfig, error) {
	if draft == nil {
		return nil, errors.New("pricing draft is required")
	}
	configured := maps.Clone(draft)
	// Validate scalar types before legacy metadata performs decimal arithmetic.
	for key, value := range configured {
		if !IsModelPricingOption(key) {
			return nil, fmt.Errorf("unsupported pricing field: %s", key)
		}
		if key == "billing_setting.billing_mode" || key == "billing_setting.billing_expr" || key == billing_setting.PluginBillingExprOption {
			continue
		}
		number, ok := value.(float64)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
			return nil, fmt.Errorf("%s must be a finite, non-negative number", key)
		}
	}
	if _, exists := configured[billing_setting.PluginBillingExprOption]; exists {
		return nil, errors.New("use provider_key for personal provider pricing")
	}
	if configured["billing_setting.billing_mode"] == nil {
		if _, expression := configured["billing_setting.billing_expr"]; expression {
			configured["billing_setting.billing_mode"] = billing_setting.BillingModeTieredExpr
		} else {
			configured["billing_setting.billing_mode"] = billing_setting.BillingModeRatio
		}
	}
	effective := maps.Clone(configured)
	if effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
		if expression, ok := effective["billing_setting.billing_expr"].(string); !ok || strings.TrimSpace(expression) == "" {
			return nil, errors.New("billing expression is required")
		}
	} else if _, fixed := effective["ModelPrice"]; !fixed {
		if _, priced := effective["ModelRatio"]; !priced {
			return nil, errors.New("personal model pricing requires an explicit price")
		}
		var completion *float64
		if value, ok := configured["CompletionRatio"].(float64); ok {
			completion = &value
		}
		effective["CompletionRatio"] = ratio_setting.ResolveCompletionRatio(name, completion).Ratio
		for key, fallback := range map[string]float64{"CacheRatio": ratio_setting.DefaultCacheRatio, "CreateCacheRatio": ratio_setting.DefaultCreateCacheRatio, "ImageRatio": ratio_setting.DefaultImageRatio} {
			if _, exists := effective[key]; !exists {
				effective[key] = fallback
			}
		}
	}
	return &UserModelPricingConfig{SchemaVersion: 1, Configured: configured, ModelPricingDescription: ModelPricingDescription{Effective: effective, CacheWriteMode: ResolveCacheWriteMode(name, configured), BillingDetails: ResolveLegacyBillingDetails(name, effective, configured)}}, nil
}

func validateUserPricing(name, provider string, config *UserModelPricingConfig, previous PricingValues, variants map[string]any, resolveAlias func(*jsplugin.RoutingGeneration, string) (TaskAliasTarget, bool)) error {
	if name == "" || strings.TrimSpace(name) != name || len(name) > 512 || strings.ContainsRune(name, '\x00') || strings.TrimSpace(provider) != provider || len(provider) > 128 || strings.ContainsRune(provider, '\x00') {
		return errors.New("invalid personal pricing model or provider")
	}
	values := maps.Clone(config.Configured)
	if provider == "" {
		if len(variants) > 0 {
			values[billing_setting.PluginBillingExprOption] = variants
			previous = maps.Clone(previous)
			previous[billing_setting.PluginBillingExprOption] = variants
		}
		return validateModelPricingWithAlias(name, values, previous, resolveAlias)
	}
	if values["billing_setting.billing_mode"] != billing_setting.BillingModeTieredExpr {
		return errors.New("provider pricing requires a task billing expression")
	}
	expression, _ := values["billing_setting.billing_expr"].(string)
	generation := jsplugin.DefaultRegistry.Generation()
	plugin, exists := generation.Get(provider)
	declared := name
	bound := exists && slices.ContainsFunc(generation.PluginsByModel(name), func(p *jsplugin.LoadedPlugin) bool { return p.Meta.Key == provider })
	if !bound {
		if target, ok := resolveAlias(generation, name); ok && target.PluginKey == provider {
			declared, bound = target.Declared, exists
		}
	}
	if !bound {
		if previous["billing_setting.billing_expr"] == expression {
			return nil
		}
		return fmt.Errorf("model %s: plugin %s does not declare this model", name, provider)
	}
	// Validate ordinary configuration without applying another provider's schema.
	delete(values, "billing_setting.billing_expr")
	values["billing_setting.billing_mode"] = billing_setting.BillingModeRatio
	if err := validateModelPricingWithAlias(name, values, PricingValues{}, resolveAlias); err != nil {
		return err
	}
	if previous["billing_setting.billing_expr"] == expression && !generation.SharedModel(declared) {
		return nil
	}
	schema, _ := plugin.Meta.UsageForModel(declared)
	if err := billing_setting.SmokeTestTaskExpr(expression, schema); err != nil {
		return fmt.Errorf("model %s: plugin %s: %w", name, provider, err)
	}
	return nil
}

func GetUserModelPricingSnapshot(owner int, names []string) (*UserModelPricingSnapshot, error) {
	if owner <= 0 {
		return nil, errors.New("invalid pricing owner")
	}
	var rows []UserModelPricing
	query := DB.Where("owner_user_id = ?", owner)
	if len(names) > 0 {
		query = query.Where("model_name IN ?", names)
	}
	if err := query.Order("model_name, provider_key").Find(&rows).Error; err != nil {
		return nil, err
	}
	channels, err := userPricingChannels(DB, owner)
	if err != nil {
		return nil, err
	}
	resolveAlias := userPricingAliasResolver(channels)
	generation := jsplugin.DefaultRegistry.Generation()
	result := &UserModelPricingSnapshot{Entries: []UserModelPricingEntry{}, EmptyVersion: "0"}
	seen := map[string]bool{}
	for _, row := range rows {
		// Filter exact names in Go as SQL collations may be case-insensitive.
		if len(names) > 0 && !slices.Contains(names, row.ModelName) {
			continue
		}
		entry := UserModelPricingEntry{ModelName: row.ModelName, ProviderKey: row.ProviderKey, Version: strconv.FormatInt(row.Version, 10), Exists: row.Pricing != "", UserModelPricingConfig: UserModelPricingConfig{SchemaVersion: 1, Configured: PricingValues{}}}
		if entry.Exists {
			config, err := row.DecodePricing()
			if err != nil {
				return nil, err
			}
			entry.UserModelPricingConfig = *config
		}
		declared := row.ModelName
		provider := row.ProviderKey
		if provider == "" {
			if plugin, ok := generation.GetByModel(declared); ok {
				provider = plugin.Meta.Key
			}
		}
		if target, ok := userPricingProviderAliasResolver(channels, provider)(generation, declared); ok && (provider == "" || provider == target.PluginKey) {
			declared = target.Declared
			provider = target.PluginKey
		}
		if plugin, ok := generation.Get(provider); ok {
			entry.UsageSchema, _ = plugin.Meta.UsageForModel(declared)
			entry.Stale = row.ProviderKey != "" && !slices.Contains(plugin.Meta.Models, declared) && declared != ""
		} else {
			entry.Stale = row.ProviderKey != ""
		}
		result.Entries = append(result.Entries, entry)
		if row.ProviderKey == "" {
			seen[row.ModelName] = true
		}
	}
	for _, name := range names {
		if !seen[name] {
			entry := UserModelPricingEntry{ModelName: name, Version: "0", UserModelPricingConfig: UserModelPricingConfig{SchemaVersion: 1, Configured: PricingValues{}}}
			if plugin, ok := generation.GetByModel(name); ok {
				entry.UsageSchema, _ = plugin.Meta.UsageForModel(name)
			} else if target, ok := resolveAlias(generation, name); ok {
				if plugin, ok := generation.Get(target.PluginKey); ok {
					entry.UsageSchema, _ = plugin.Meta.UsageForModel(target.Declared)
				}
			}
			result.Entries = append(result.Entries, entry)
			seen[name] = true
		}
		plugins := generation.PluginsByModel(name)
		if len(plugins) == 0 {
			for _, candidate := range generation.Plugins() {
				if target, ok := userPricingProviderAliasResolver(channels, candidate.Meta.Key)(generation, name); ok {
					if plugin, ok := generation.Get(target.PluginKey); ok {
						plugins = append(plugins, plugin)
					}
				}
			}
		}
		for _, plugin := range plugins {
			if slices.ContainsFunc(result.Entries, func(entry UserModelPricingEntry) bool {
				return entry.ModelName == name && entry.ProviderKey == plugin.Meta.Key
			}) {
				continue
			}
			declared := name
			if target, ok := userPricingProviderAliasResolver(channels, plugin.Meta.Key)(generation, name); ok {
				declared = target.Declared
			}
			schema, _ := plugin.Meta.UsageForModel(declared)
			result.Entries = append(result.Entries, UserModelPricingEntry{ModelName: name, ProviderKey: plugin.Meta.Key, Version: "0", UsageSchema: schema, UserModelPricingConfig: UserModelPricingConfig{SchemaVersion: 1, Configured: PricingValues{}}})
		}
	}
	return result, nil
}

// GetPlatformModelPricingTemplate returns one reviewed, editable snapshot from
// the platform price table after proving that the selected model and provider
// are available through the caller's own personal channels.
func GetPlatformModelPricingTemplate(owner int, name, provider string) (*PlatformModelPricingTemplate, error) {
	if owner <= 0 || name == "" || strings.TrimSpace(name) != name || len(name) > 512 || strings.ContainsRune(name, '\x00') || strings.TrimSpace(provider) != provider || len(provider) > 128 || strings.ContainsRune(provider, '\x00') {
		return nil, errors.New("invalid model pricing template request")
	}
	channels, err := userPricingChannels(DB, owner)
	if err != nil {
		return nil, err
	}
	generation := jsplugin.DefaultRegistry.Generation()
	modelAvailable, providerAvailable := false, provider == ""
	var usageSchema map[string]jsplugin.UsageFieldSchema
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled || !slices.Contains(channel.GetModels(), name) {
			continue
		}
		modelAvailable = true
		if provider == "" {
			continue
		}
		setting := channel.GetSetting()
		providers := setting.TaskPluginBindings()
		if channelPlugin, ok := generation.GetByChannelType(channel.Type); ok && channelPlugin != nil {
			providers = append(providers, channelPlugin.Meta.Key)
		}
		if !slices.Contains(providers, provider) {
			continue
		}
		plugin, exists := generation.Get(provider)
		if !exists || plugin == nil {
			continue
		}
		var mapping map[string]string
		if err := common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping); err != nil && channel.GetModelMapping() != "" {
			continue
		}
		upstream := name
		seen := map[string]bool{}
		for mapping[upstream] != "" && mapping[upstream] != upstream {
			if seen[upstream] {
				upstream = ""
				break
			}
			seen[upstream] = true
			upstream = mapping[upstream]
		}
		for _, candidate := range []string{name, upstream} {
			if candidate == "" {
				continue
			}
			declared, ok := generation.CanonicalModel(candidate)
			if !ok || !slices.Contains(plugin.Meta.Models, declared) {
				continue
			}
			providerAvailable = true
			usageSchema, _ = plugin.Meta.UsageForModel(declared)
			break
		}
	}
	if !modelAvailable {
		return nil, errors.New("model is not available through the caller's personal channels")
	}
	if !providerAvailable {
		return nil, errors.New("provider is not available through the caller's personal channels")
	}

	platform, err := GetModelPricingSnapshot([]string{name})
	if err != nil {
		return nil, err
	}
	var entry *ModelPricingEntry
	for i := range platform.Entries {
		if platform.Entries[i].ModelName == name {
			entry = &platform.Entries[i]
			break
		}
	}
	if entry == nil {
		return nil, errors.New("platform model price is unavailable")
	}
	draft := PricingValues{}
	if provider == "" {
		draft = maps.Clone(entry.Effective)
		delete(draft, billing_setting.PluginBillingExprOption)
		_, fixed := draft["ModelPrice"]
		_, ratio := draft["ModelRatio"]
		_, expression := draft["billing_setting.billing_expr"]
		if !fixed && !ratio && !expression {
			return nil, errors.New("platform model price is not configured")
		}
	} else {
		var expression string
		for _, variant := range entry.PluginVariants {
			if variant.PluginKey == provider && variant.Compatible {
				expression = variant.Effective
				break
			}
		}
		if expression == "" && entry.Effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
			expression, _ = entry.Effective["billing_setting.billing_expr"].(string)
		}
		if expression == "" || !billing_setting.TaskExprCompatible(expression, usageSchema) {
			return nil, errors.New("platform provider price is missing or incompatible")
		}
		draft = PricingValues{"billing_setting.billing_mode": billing_setting.BillingModeTieredExpr, "billing_setting.billing_expr": expression}
	}
	preview, err := PreviewUserModelPricing(owner, name, provider, draft)
	if err != nil {
		return nil, err
	}
	return &PlatformModelPricingTemplate{
		ModelName: name, ProviderKey: provider, SourceVersion: ModelPricingVersion(draft),
		Pricing: maps.Clone(preview.Configured), Effective: maps.Clone(preview.Effective),
		CacheWriteMode: preview.CacheWriteMode, BillingDetails: preview.BillingDetails,
		UsageSchema: usageSchema,
	}, nil
}

func UpdateUserModelPricing(owner int, changes []UserModelPricingChange) error {
	if owner <= 0 {
		return errors.New("invalid pricing owner")
	}
	if len(changes) == 0 || len(changes) > 200 {
		return errors.New("select between 1 and 200 personal pricing changes")
	}
	changes = slices.Clone(changes)
	slices.SortFunc(changes, func(a, b UserModelPricingChange) int {
		return strings.Compare(userModelPricingIdentity(a.ModelName, a.ProviderKey), userModelPricingIdentity(b.ModelName, b.ProviderKey))
	})
	seen := map[string]bool{}
	for _, change := range changes {
		if change.ModelName == "" || strings.TrimSpace(change.ModelName) != change.ModelName || len(change.ModelName) > 512 || strings.ContainsRune(change.ModelName, '\x00') || strings.TrimSpace(change.ProviderKey) != change.ProviderKey || len(change.ProviderKey) > 128 || strings.ContainsRune(change.ProviderKey, '\x00') {
			return errors.New("invalid personal pricing model or provider")
		}
		key := userModelPricingIdentity(change.ModelName, change.ProviderKey)
		if seen[key] {
			return errors.New("duplicate model pricing change")
		}
		seen[key] = true
		version, err := strconv.ParseInt(change.ExpectedVersion, 10, 64)
		if err != nil || version < 0 || version == int64(^uint64(0)>>1) {
			return ErrUserModelPricingConflict
		}
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// An owner row serializes first insert, deletes and cross-row schema
		// validation across instances, including initially absent price records.
		var user User
		if err := lockForUpdate(tx).Select("id").First(&user, owner).Error; err != nil {
			return err
		}
		var rows []UserModelPricing
		if err := lockForUpdate(tx).Where("owner_user_id = ?", owner).Find(&rows).Error; err != nil {
			return err
		}
		current := map[string]UserModelPricing{}
		configs := map[string]*UserModelPricingConfig{}
		for _, row := range rows {
			current[row.IdentityKey] = row
			if row.Pricing != "" {
				config, err := row.DecodePricing()
				if err != nil {
					return err
				}
				configs[row.IdentityKey] = config
			}
		}
		for _, change := range changes {
			key := userModelPricingIdentity(change.ModelName, change.ProviderKey)
			row := current[key]
			if strconv.FormatInt(row.Version, 10) != change.ExpectedVersion {
				return ErrUserModelPricingConflict
			}
			if change.Reset {
				delete(configs, key)
				continue
			}
			config, err := resolveUserPricingConfig(change.ModelName, change.Pricing)
			if err != nil {
				return err
			}
			configs[key] = config
		}
		channels, err := userPricingChannels(tx, owner)
		if err != nil {
			return err
		}
		resolveAlias := userPricingAliasResolver(channels)
		// Removing a provider override must also validate the inherited generic
		// rule against the newly exposed provider schema in the same transaction.
		for _, row := range rows {
			if row.ProviderKey != "" || configs[row.IdentityKey] == nil {
				continue
			}
			if !slices.ContainsFunc(changes, func(change UserModelPricingChange) bool {
				return change.ModelName == row.ModelName && change.ProviderKey != ""
			}) {
				continue
			}
			variants := map[string]any{}
			for _, candidate := range rows {
				if candidate.ModelName == row.ModelName && candidate.ProviderKey != "" {
					if config := configs[candidate.IdentityKey]; config != nil {
						variants[candidate.ProviderKey] = config.Configured["billing_setting.billing_expr"]
					}
				}
			}
			for _, candidate := range changes {
				if candidate.ModelName == row.ModelName && candidate.ProviderKey != "" && !candidate.Reset {
					variants[candidate.ProviderKey] = configs[userModelPricingIdentity(candidate.ModelName, candidate.ProviderKey)].Configured["billing_setting.billing_expr"]
				}
			}
			previous, err := row.DecodePricing()
			if err != nil {
				return err
			}
			if err := validateUserPricing(row.ModelName, "", configs[row.IdentityKey], previous.Configured, variants, resolveAlias); err != nil {
				return err
			}
		}
		for _, change := range changes {
			key := userModelPricingIdentity(change.ModelName, change.ProviderKey)
			row := current[key]
			previous := PricingValues{}
			if row.Pricing != "" {
				config, err := row.DecodePricing()
				if err != nil {
					return err
				}
				previous = config.Configured
			}
			encoded := ""
			if !change.Reset {
				variants := map[string]any{}
				for _, candidate := range rows {
					if candidate.ModelName == change.ModelName && candidate.ProviderKey != "" {
						if config := configs[candidate.IdentityKey]; config != nil {
							variants[candidate.ProviderKey] = config.Configured["billing_setting.billing_expr"]
						}
					}
				}
				for _, candidate := range changes {
					if candidate.ModelName == change.ModelName && candidate.ProviderKey != "" && !candidate.Reset {
						variants[candidate.ProviderKey] = configs[userModelPricingIdentity(candidate.ModelName, candidate.ProviderKey)].Configured["billing_setting.billing_expr"]
					}
				}
				if err := validateUserPricing(change.ModelName, change.ProviderKey, configs[key], previous, variants, userPricingProviderAliasResolver(channels, change.ProviderKey)); err != nil {
					return err
				}
				data, err := common.Marshal(configs[key])
				if err != nil {
					return err
				}
				encoded = string(data)
			}
			now := time.Now().Unix()
			if row.ID == 0 {
				row = UserModelPricing{OwnerUserID: owner, IdentityKey: key, ModelName: change.ModelName, ProviderKey: change.ProviderKey, Pricing: encoded, Version: 1, CreatedAt: now, UpdatedAt: now}
				result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrUserModelPricingConflict
				}
			} else {
				result := tx.Model(&UserModelPricing{}).Where("id = ? AND owner_user_id = ? AND version = ?", row.ID, owner, row.Version).Updates(map[string]any{"pricing": encoded, "version": row.Version + 1, "updated_at": now})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrUserModelPricingConflict
				}
			}
		}
		return nil
	})
	// A deferred SQLite transaction may lose the read-snapshot-to-writer
	// upgrade instead of observing a changed version. Classify only the real
	// driver's contention codes, after Transaction has rolled back the batch.
	// Do not hide I/O, constraint, context or errors from other dialects.
	if err != nil && DB.Dialector.Name() == "sqlite" {
		var sqliteErr *sqlitedriver.Error
		if errors.As(err, &sqliteErr) {
			primaryCode := sqliteErr.Code() & 0xff
			if primaryCode == sqlite3.SQLITE_BUSY || primaryCode == sqlite3.SQLITE_LOCKED {
				return ErrUserModelPricingConflict
			}
		}
	}
	return err
}

func PreviewUserModelPricing(owner int, name, provider string, draft PricingValues) (*UserModelPricingConfig, error) {
	if owner <= 0 {
		return nil, errors.New("invalid pricing owner")
	}
	config, err := resolveUserPricingConfig(name, draft)
	if err != nil {
		return nil, err
	}
	channels, err := userPricingChannels(DB, owner)
	if err != nil {
		return nil, err
	}
	previous := PricingValues{}
	var row UserModelPricing
	err = DB.Where("owner_user_id = ? AND identity_key = ?", owner, userModelPricingIdentity(name, provider)).First(&row).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil && row.Pricing != "" {
		saved, err := row.DecodePricing()
		if err != nil {
			return nil, err
		}
		previous = saved.Configured
	}
	variants := map[string]any{}
	if provider == "" {
		var rows []UserModelPricing
		if err := DB.Where("owner_user_id = ? AND model_name = ? AND provider_key <> ?", owner, name, "").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.ModelName != name || row.Pricing == "" {
				continue
			}
			saved, err := row.DecodePricing()
			if err != nil {
				return nil, err
			}
			variants[row.ProviderKey] = saved.Configured["billing_setting.billing_expr"]
		}
	}
	if err := validateUserPricing(name, provider, config, previous, variants, userPricingProviderAliasResolver(channels, provider)); err != nil {
		return nil, err
	}
	return config, nil
}

func PreviewUserModelPricingConversion(owner int, name, provider string, draft PricingValues) (*ModelPricingConversion, error) {
	config, err := PreviewUserModelPricing(owner, name, provider, draft)
	if err != nil {
		return nil, err
	}
	if config.Effective["billing_setting.billing_mode"] == billing_setting.BillingModeTieredExpr {
		return &ModelPricingConversion{UnsupportedReason: "This model already uses an expression."}, nil
	}
	channels, err := userPricingChannels(DB, owner)
	if err != nil {
		return nil, err
	}
	return previewResolvedModelPricingConversion(name, config.Configured, config.Effective, ApplyChannelResourceScopeFilter(DB.Model(&Channel{}), ChannelResourceScopePersonal).Where("owner_user_id = ?", owner), userPricingAliasResolver(channels))
}
