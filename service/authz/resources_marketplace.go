package authz

const (
	ResourceMarketplace = "marketplace"

	MarketplaceActionRead    = ActionRead
	MarketplaceActionOperate = ActionOperate
	MarketplaceActionWrite   = ActionWrite
)

var (
	MarketplaceRead    = Permission{Resource: ResourceMarketplace, Action: ActionRead}
	MarketplaceOperate = Permission{Resource: ResourceMarketplace, Action: ActionOperate}
	MarketplaceWrite   = Permission{Resource: ResourceMarketplace, Action: ActionWrite}
)

func init() {
	RegisterResource(ResourceDefinition{
		Resource: ResourceMarketplace,
		LabelKey: "Marketplace Management",
		Actions: []ActionDefinition{
			{
				Action:         ActionRead,
				LabelKey:       "Read marketplace listings and orders",
				DescriptionKey: "View marketplace listings, orders and seller balances.",
				DefaultRoles:   []string{BuiltInRoleAdmin},
			},
			{
				Action:         ActionOperate,
				LabelKey:       "Operate marketplace listings",
				DescriptionKey: "Approve, ban and force-refund marketplace listings and orders.",
				DefaultRoles:   []string{BuiltInRoleAdmin},
			},
			{
				Action:         ActionWrite,
				LabelKey:       "Edit marketplace settings",
				DescriptionKey: "Change the marketplace switch, fee rate and package limits.",
				DefaultRoles:   []string{BuiltInRoleAdmin},
			},
		},
	})
}
