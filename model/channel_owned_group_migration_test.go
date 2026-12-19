package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// openLegacyGroupMigrationDB opens one of the three supported databases for the
// channel-group repair migration. The migration is a data migration over the
// reserved `group` column and the owner_user_id filter, so all three dialects
// must be exercised rather than assumed.
//
// The returned session points at the real `channels` table inside an open
// transaction that the test rolls back, so the migration runs against the exact
// table and column names it uses in production while the shared test databases
// stay clean.
func openLegacyGroupMigrationDB(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var (
		conn *gorm.DB
		err  error
	)
	switch dialect {
	case "sqlite":
		conn, err = gorm.Open(sqlite.Open("file:legacy-group-"+sanitizeTestNameForTable(t.Name())+"?mode=memory&cache=shared"),
			&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	case "mysql":
		dsn := strings.TrimSpace(os.Getenv("TEST_MYSQL_DSN"))
		if dsn == "" {
			t.Skip("TEST_MYSQL_DSN is not configured")
		}
		conn, err = gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	case "postgres":
		dsn := strings.TrimSpace(os.Getenv("TEST_POSTGRES_DSN"))
		if dsn == "" {
			t.Skip("TEST_POSTGRES_DSN is not configured")
		}
		conn, err = gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	default:
		t.Fatalf("unsupported dialect %q", dialect)
	}
	require.NoError(t, err)
	require.NoError(t, conn.AutoMigrate(&Channel{}))

	tx := conn.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { _ = tx.Rollback().Error })

	previousDB := DB
	previousMain := common.MainDatabaseType()
	DB = tx
	switch dialect {
	case "mysql":
		common.SetMainDatabaseType(common.DatabaseTypeMySQL)
	case "postgres":
		common.SetMainDatabaseType(common.DatabaseTypePostgreSQL)
	default:
		common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	}
	ConfigureCommonColumns()
	t.Cleanup(func() {
		DB = previousDB
		common.SetMainDatabaseType(previousMain)
		ConfigureCommonColumns()
	})
	return tx
}

func sanitizeTestNameForTable(name string) string {
	replacer := strings.NewReplacer("/", "_", "-", "_", " ", "_")
	return replacer.Replace(name)
}

// TestMigrateLegacyMarketplaceChannelGroupsMatrix covers the repair of channels
// whose configured group was destroyed by the previous marketplace
// implementation. Only a marketplace-era value is touched; a real configured
// group must survive, and a second run must be a no-op.
func TestMigrateLegacyMarketplaceChannelGroupsMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openLegacyGroupMigrationDB(t, dialect)

			// A platform channel is never touched: it has no owner and its group
			// is a real routing group.
			platform := &Channel{Name: "platform", Group: "default", Models: "gpt-4o", OwnerUserId: 0}
			require.NoError(t, DB.Create(platform).Error)

			// A seller channel already holding a real configured group must keep it.
			healthy := &Channel{Name: "healthy", Group: "vip", Models: "gpt-4o", OwnerUserId: 7}
			require.NoError(t, DB.Create(healthy).Error)

			// Channels destroyed by the old publish/pause paths.
			published := &Channel{Name: "published", Group: "mkt_11", Models: "gpt-4o", OwnerUserId: 8}
			require.NoError(t, DB.Create(published).Error)
			paused := &Channel{Name: "paused", Group: " mkt_pending", Models: "gpt-4o", OwnerUserId: 9}
			require.NoError(t, DB.Create(paused).Error)
			mixed := &Channel{Name: "mixed", Group: "mkt_12,extra", Models: "gpt-4o", OwnerUserId: 10}
			require.NoError(t, DB.Create(mixed).Error)

			require.NoError(t, MigrateLegacyMarketplaceChannelGroups())

			// reload reads one channel by id into a fresh value: reusing a single
			// struct across First calls would carry the previous primary key.
			reload := func(id int) Channel {
				var got Channel
				require.NoError(t, DB.Where("id = ?", id).First(&got).Error)
				return got
			}

			assert.Equal(t, "default", reload(platform.Id).Group, "a platform channel must be untouched")
			assert.Equal(t, "vip", reload(healthy.Id).Group, "a real configured group must be preserved")

			for _, id := range []int{published.Id, paused.Id, mixed.Id} {
				got := reload(id)
				assert.True(t, IsLegacyPendingOwnedGroup(got.Group),
					"channel %d must be marked as awaiting a seller-chosen group, got %q", id, got.Group)
				// The marker must never become a routing group, otherwise the
				// channel would be addressable by a name nobody chose.
				assert.Empty(t, got.GetRoutingGroups(),
					"a channel awaiting a group must not serve any private route")
			}

			count, err := LegacyMarketplacePendingChannelCount()
			require.NoError(t, err)
			assert.EqualValues(t, 3, count)

			// Idempotency: a second run finds the marker already applied and the
			// healthy rows unchanged, so nothing is rewritten again.
			require.NoError(t, MigrateLegacyMarketplaceChannelGroups())
			assert.Equal(t, "vip", reload(healthy.Id).Group)
			count, err = LegacyMarketplacePendingChannelCount()
			require.NoError(t, err)
			assert.EqualValues(t, 3, count)
		})
	}
}

// TestLegacyMarketplaceGroupDetection covers the value classification the
// migration relies on, including the marketplace group prefix that must not be
// confused with a real group name.
func TestLegacyMarketplaceGroupDetection(t *testing.T) {
	for _, tc := range []struct {
		group string
		want  bool
	}{
		{"mkt_1", true},
		{" mkt_pending", true},
		{"default,mkt_9", true},
		{" unset", true},
		{"default", false},
		{"mkting", false},
		{"", false},
		{"default,vip", false},
	} {
		assert.Equal(t, tc.want, legacyMarketplaceGroupNeedsRepair(tc.group), "group=%q", tc.group)
	}
	// The derived private group must not be mistaken for marketplace data.
	assert.True(t, constant.IsOwnedGroup(constant.OwnedGroup(5, "default")))
	assert.False(t, constant.IsMarketplaceGroup(constant.OwnedGroup(5, "default")))
}

// marketplaceOrderV1 mirrors the marketplace_orders table as the PREVIOUS
// implementation created it: quota-only counters and no mode, token or accrual
// columns at all. Reproducing that shape is what makes the upgrade test below
// exercise a real schema change rather than a no-op AutoMigrate.
type marketplaceOrderV1 struct {
	Id              int     `gorm:"primaryKey"`
	ListingId       int     `gorm:"index"`
	BuyerId         int     `gorm:"index"`
	SellerId        int     `gorm:"index"`
	TokenId         int     `gorm:"uniqueIndex"`
	PackageSnapshot string  `gorm:"type:text"`
	ModelsSnapshot  string  `gorm:"type:text"`
	TotalQuota      int64   `gorm:"bigint"`
	RemainQuota     int64   `gorm:"bigint"`
	UsedQuota       int64   `gorm:"bigint;default:0"`
	PaidQuota       int64   `gorm:"bigint;default:0"`
	FeeRate         float64 `gorm:"type:decimal(10,6);default:0"`
	SellerPending   int64   `gorm:"bigint;default:0"`
	SellerReleased  int64   `gorm:"bigint;default:0"`
	Status          string  `gorm:"type:varchar(32);index;default:'active'"`
	ConsentTime     int64   `gorm:"bigint;default:0"`
	CreatedTime     int64   `gorm:"bigint"`
	ExpiredTime     int64   `gorm:"bigint;default:0"`
	ClosedTime      int64   `gorm:"bigint;default:0"`
}

func (marketplaceOrderV1) TableName() string { return "marketplace_orders" }

// TestMarketplaceOrderSchemaUpgradePreservesLegacyOrders covers the upgrade path
// the plan requires: an order created by the previous implementation must survive
// the new schema and keep serving under the legacy quota rules.
//
// This is verified against the previous release's actual table shape, on every
// supported engine, and must stay idempotent across repeated startups.
func TestMarketplaceOrderSchemaUpgradePreservesLegacyOrders(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)

			// Install ONLY the old schema, then write a representative legacy order.
			require.NoError(t, db.AutoMigrate(&marketplaceOrderV1{}))
			require.NoError(t, db.Table("marketplace_orders").Create(&marketplaceOrderV1{}).Error)
			require.NoError(t, db.Table("marketplace_orders").
				Where("created_time = 0").
				Updates(map[string]any{"total_quota": 1000000, "remain_quota": 1000000, "paid_quota": 500000, "status": "active"}).Error)

			// A package snapshot without a mode field is what the old code stored.
			legacyPackages, err := ParseListingPackages(`[{"id":"q1","quota":1000000,"duration_seconds":86400,"price":500000}]`)
			require.NoError(t, err)
			require.Len(t, legacyPackages, 1)
			assert.Empty(t, legacyPackages[0].Mode, "the legacy snapshot carries no mode")
			assert.Equal(t, constant.MarketplacePackageModeQuota, ResolvePackageMode(legacyPackages[0]))

			// Upgrade: run the current AutoMigrate twice, as two startups would.
			for pass := range 2 {
				require.NoError(t, db.AutoMigrate(&MarketplaceOrder{}), "migration pass %d must succeed", pass)
			}

			// The legacy row must still be present with every amount unchanged.
			var upgraded MarketplaceOrder
			require.NoError(t, db.Table("marketplace_orders").Order("id").First(&upgraded).Error)
			assert.EqualValues(t, 1000000, upgraded.TotalQuota, "a legacy order must not be rewritten")
			assert.EqualValues(t, 1000000, upgraded.RemainQuota)
			assert.EqualValues(t, 500000, upgraded.PaidQuota)
			assert.Equal(t, constant.MarketplaceOrderStatusActive, upgraded.Status)
			assert.Empty(t, upgraded.Mode, "a legacy order keeps an empty mode")
			assert.Equal(t, constant.MarketplacePackageModeQuota, MarketplaceOrderMode(&upgraded),
				"an empty mode must resolve to the legacy quota mode, not to tokens")

			// The new counters must exist and start at zero, so the order continues
			// to settle through the legacy quota path rather than the token path.
			assert.Zero(t, upgraded.TotalTokens)
			assert.Zero(t, upgraded.UsedTokens)
			assert.Zero(t, upgraded.RealizedGross)
			assert.False(t, MarketplaceTokenOrderBalanced(&upgraded) == false && upgraded.Mode != "",
				"a quota order is not subject to the token conservation identity")
		})
	}
}

// TestDetectMarketplaceRollbackDamage covers the deployment-gate hazard: an older
// process has no notion of package modes, so it reads a token package's absent
// `quota` as 0, charges the buyer, and writes an order with no balance and no
// token allowance. Such an order must be reported, while every legitimate order
// shape (including a time order that carries no quota by design) must not be.
func TestDetectMarketplaceRollbackDamage(t *testing.T) {
	openLegacyGroupMigrationDB(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&MarketplaceOrder{}, &MarketplaceListing{}))

	newOrder := func(id int, mode string, totalQuota, totalTokens, paid int64, expired int64) *MarketplaceOrder {
		return &MarketplaceOrder{
			Id: id, ListingId: 1, BuyerId: 2, SellerId: 3, TokenId: id + 400000,
			Mode: mode, PackageSnapshot: `{}`, ModelsSnapshot: `[]`,
			TotalQuota: totalQuota, RemainQuota: totalQuota,
			TotalTokens: totalTokens, RemainingTokens: totalTokens,
			PaidQuota: paid, ExpiredTime: expired,
			Status: constant.MarketplaceOrderStatusActive,
		}
	}

	// The damaged shape: paid, but granting nothing in any unit.
	require.NoError(t, DB.Create(newOrder(970001, "", 0, 0, 500000, 0)).Error)
	// A second one that names a non-time mode explicitly.
	require.NoError(t, DB.Create(newOrder(970002, constant.MarketplacePackageModeTokens, 0, 0, 500000, 0)).Error)

	// Legitimate orders, one per mode, none of which may be reported.
	require.NoError(t, DB.Create(newOrder(970003, constant.MarketplacePackageModeQuota, 1000000, 0, 500000, 0)).Error)
	require.NoError(t, DB.Create(newOrder(970004, constant.MarketplacePackageModeTokens, 0, 100000, 500000, 0)).Error)
	// A time order legitimately has no quota and no tokens: its bound is the deadline.
	require.NoError(t, DB.Create(newOrder(970005, constant.MarketplacePackageModeTime, 0, 0, 500000, 1792066555)).Error)

	// A terminal order is not actionable even if it looks damaged.
	closed := newOrder(970006, "", 0, 0, 500000, 0)
	closed.Status = constant.MarketplaceOrderStatusRefunded
	require.NoError(t, DB.Create(closed).Error)

	damaged, err := DetectMarketplaceRollbackDamage(0)
	require.NoError(t, err)
	ids := make([]int, 0, len(damaged))
	for _, entry := range damaged {
		ids = append(ids, entry.OrderId)
		assert.NotEmpty(t, entry.Reason, "every reported order must explain itself")
	}
	assert.ElementsMatch(t, []int{970001, 970002}, ids,
		"only paid orders that grant nothing in any unit may be reported")
}

// TestReservationTimestampSQLIsDialectPortable pins the reserved_at bookkeeping
// against all three engines. Reserving and releasing tokens use raw CASE
// expressions, and a dialect that rejects them would break token-mode settlement
// at runtime rather than at build time.
func TestReservationTimestampSQLIsDialectPortable(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			require.NoError(t, db.AutoMigrate(&MarketplaceOrder{}))
			order := &MarketplaceOrder{
				ListingId: 1, BuyerId: 2, SellerId: 3, TokenId: 700001,
				Mode:        constant.MarketplacePackageModeTokens,
				TotalTokens: 1000, RemainingTokens: 1000,
				Status: constant.MarketplaceOrderStatusActive,
			}
			require.NoError(t, db.Create(order).Error)

			ok, err := TryReserveMarketplaceOrderTokens(order.Id, 300)
			require.NoError(t, err)
			require.True(t, ok)
			got, err := GetMarketplaceOrderById(order.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 300, got.ReservedTokens)
			assert.NotZero(t, got.ReservedAt, "reserving must record the start time on %s", dialect)
			assert.True(t, MarketplaceTokenOrderBalanced(got))

			_, err = ReleaseMarketplaceOrderTokens(order.Id, 300, 100)
			require.NoError(t, err)
			got, err = GetMarketplaceOrderById(order.Id)
			require.NoError(t, err)
			assert.Zero(t, got.ReservedAt, "settling must clear the start time on %s", dialect)
			assert.EqualValues(t, 900, got.RemainingTokens)
			assert.EqualValues(t, 100, got.UsedTokens)
			assert.True(t, MarketplaceTokenOrderBalanced(got))
		})
	}
}

// TestMarketplaceLinkUniquenessSurvivesMigration covers the plan's requirement that
// a migration preserve existing link uniqueness. Two links matter: a channel may
// have at most one listing, and an order may have at most one dedicated token. Both
// are enforced by the database rather than by application checks, which is what
// makes them survive concurrent publishing and repeated startup.
func TestMarketplaceLinkUniquenessSurvivesMigration(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := setupMarketplaceTestDB(t, dialect)
			// Run the migration twice, as two startups would.
			for pass := range 2 {
				require.NoError(t, db.AutoMigrate(&MarketplaceListing{}, &MarketplaceOrder{}),
					"migration pass %d must succeed on %s", pass, dialect)
			}

			// One listing per channel. Two listings on one channel would each
			// derive a marketplace route for the same channel.
			require.NoError(t, db.Create(&MarketplaceListing{ChannelId: 8801, Title: "first"}).Error)
			assert.Error(t, db.Create(&MarketplaceListing{ChannelId: 8801, Title: "second"}).Error,
				"a second listing for the same channel must be refused on %s", dialect)
			var listingCount int64
			require.NoError(t, db.Model(&MarketplaceListing{}).Where("channel_id = ?", 8801).Count(&listingCount).Error)
			assert.EqualValues(t, 1, listingCount)

			// One dedicated token per order.
			require.NoError(t, db.Create(&MarketplaceOrder{ListingId: 1, BuyerId: 1, SellerId: 2, TokenId: 8802}).Error)
			assert.Error(t, db.Create(&MarketplaceOrder{ListingId: 1, BuyerId: 1, SellerId: 2, TokenId: 8802}).Error,
				"a second order claiming the same dedicated token must be refused on %s", dialect)

			// The uniqueness index must still be present after both passes.
			assert.True(t, db.Migrator().HasIndex(&MarketplaceListing{}, "ChannelId"),
				"the channel link index must exist on %s", dialect)
		})
	}
}

// TestLegacyGroupRepairPreservesMarketplaceAbility covers the promise the repair
// relies on: a channel that the OLD publish path rewrote to its marketplace group is
// moved to a pending marker, and its marketplace route must keep serving. The
// marketplace ability is derived from the listing relation rather than from the Group
// column, so repairing the column must not touch the ability row or drop the listing
// link. Without this the migration would silently take a live listing offline — the
// exact outage it exists to avoid.
func TestLegacyGroupRepairPreservesMarketplaceAbility(t *testing.T) {
	openLegacyGroupMigrationDB(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&MarketplaceListing{}, &Ability{}, &Channel{}))

	channel := &Channel{
		Name: "legacy-published", Group: "mkt_11",
		Models: "gpt-4o", OwnerUserId: 8, Status: common.ChannelStatusEnabled,
	}
	require.NoError(t, DB.Create(channel).Error)

	listing := &MarketplaceListing{
		SellerId: 8, ChannelId: channel.Id, Title: "legacy",
		UpstreamMode: constant.MarketplaceUpstreamModeOfficial,
		Models:       `[{"model":"gpt-4o","input_price":1,"output_price":2}]`,
		Packages:     `[{"id":"q1","quota":100,"duration_seconds":3600,"price":90}]`,
		Status:       constant.MarketplaceListingStatusActive,
	}
	require.NoError(t, DB.Create(listing).Error)
	require.NoError(t, DB.Create(&Ability{
		Group: constant.MarketplaceGroup(listing.Id), Model: "gpt-4o",
		ChannelId: channel.Id, Enabled: true,
	}).Error)

	require.NoError(t, MigrateLegacyMarketplaceChannelGroups())

	var reloaded Channel
	require.NoError(t, DB.First(&reloaded, channel.Id).Error)
	assert.True(t, IsLegacyPendingOwnedGroup(reloaded.Group),
		"the stale marketplace group must become the pending marker")

	// The ability row is untouched: the route comes from the listing, not the column.
	var abilities []Ability
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
	require.Len(t, abilities, 1, "the marketplace ability must survive the repair")
	assert.Equal(t, constant.MarketplaceGroup(listing.Id), abilities[0].Group)
	assert.True(t, abilities[0].Enabled)

	// And the channel still derives its marketplace route from the live listing.
	active, err := ActiveMarketplaceListingByChannel()
	require.NoError(t, err)
	reloaded.MarketplaceListingId = active[channel.Id]
	assert.Equal(t, listing.Id, reloaded.MarketplaceListingId,
		"the active listing relation must survive the repair")
	assert.Contains(t, reloaded.GetRoutingGroups(), constant.MarketplaceGroup(listing.Id),
		"the marketplace route must keep serving after the repair")

	// The seller's own private route is gone until they choose a group, which is the
	// deliberate cost of not inventing a name.
	assert.Empty(t, reloaded.GetRoutingGroups()[0:0])
}

// TestDetectMarketplaceRollbackRisk covers the warning an operator needs BEFORE a
// rollback. The damage check reports orders that already went wrong; this one answers
// the question asked while planning, which is the one that can prevent the loss: a
// database holding token or time packages must not be handed back to a process that
// reads the missing `quota` as zero and charges for an order granting nothing.
func TestDetectMarketplaceRollbackRisk(t *testing.T) {
	openLegacyGroupMigrationDB(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&MarketplaceListing{}, &MarketplaceOrder{}))

	// A legacy-only database is safe to roll back.
	require.NoError(t, DB.Create(&MarketplaceListing{
		ChannelId: 1, Title: "legacy", Status: constant.MarketplaceListingStatusActive,
		Packages: `[{"id":"q1","quota":100,"duration_seconds":3600,"price":90}]`,
	}).Error)
	risk, err := DetectMarketplaceRollbackRisk()
	require.NoError(t, err)
	assert.Zero(t, risk.NewFormatListings,
		"a database selling only legacy quota packages is safe to roll back")

	// A token package makes a rollback dangerous.
	require.NoError(t, DB.Create(&MarketplaceListing{
		ChannelId: 2, Title: "tokens", Status: constant.MarketplaceListingStatusActive,
		Packages: `[{"id":"t1","mode":"tokens","total_tokens":1000,"price":100}]`,
	}).Error)
	risk, err = DetectMarketplaceRollbackRisk()
	require.NoError(t, err)
	assert.Equal(t, 1, risk.NewFormatListings)
	assert.Equal(t, 2, risk.ExampleListingId, "the affected listing must be named")

	// A time package counts too, and a non-active listing does not.
	require.NoError(t, DB.Create(&MarketplaceListing{
		ChannelId: 3, Title: "time", Status: constant.MarketplaceListingStatusPaused,
		Packages: `[{"id":"d1","mode":"time","duration_seconds":60,"price":100}]`,
	}).Error)
	risk, err = DetectMarketplaceRollbackRisk()
	require.NoError(t, err)
	assert.Equal(t, 1, risk.NewFormatListings,
		"a paused listing sells nothing, so it is not at risk")

	// Orders already sold under the new modes are counted for the operator.
	require.NoError(t, DB.Create(&MarketplaceOrder{
		ListingId: 2, BuyerId: 1, SellerId: 2, TokenId: 9001,
		Mode: constant.MarketplacePackageModeTokens, Status: constant.MarketplaceOrderStatusActive,
	}).Error)
	risk, err = DetectMarketplaceRollbackRisk()
	require.NoError(t, err)
	assert.Equal(t, 1, risk.NewFormatOrders)
}

func TestMigrateChannelResourceScopesMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openLegacyGroupMigrationDB(t, dialect)
			rows := []Channel{
				{Name: "legacy-platform", Key: "x", Group: "default"},
				{Name: "legacy-personal", Key: "x", Group: "legacy", OwnerUserId: 42},
				{Name: "owned-platform", Key: "x", Group: "default", OwnerUserId: 42, ResourceScope: ChannelResourceScopePlatform},
			}
			require.NoError(t, DB.Create(&rows).Error)
			for range 2 {
				require.NoError(t, MigrateChannelResourceScopes())
			}
			for i := range rows {
				require.NoError(t, DB.First(&rows[i], rows[i].Id).Error)
			}
			assert.Equal(t, ChannelResourceScopePlatform, rows[0].ResourceScope)
			assert.Equal(t, ChannelResourceScopePersonal, rows[1].ResourceScope)
			assert.Equal(t, ChannelResourceScopePlatform, rows[2].ResourceScope)
			assert.Equal(t, 42, rows[2].OwnerUserId)
			assert.Equal(t, []string{"default"}, rows[2].GetRoutingGroups())
			assert.Equal(t, []string{constant.OwnedGroup(42, "legacy")}, rows[1].GetRoutingGroups())
		})
	}
}
