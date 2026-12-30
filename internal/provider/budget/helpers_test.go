package budget

import (
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/access"
)

// Test helpers for budget access tests.

// withAccess returns a copy of model with access set.
// An empty organization is left out; nil teams are too.
func withAccess(model budgetResourceModel, organization string, teams map[string]string) budgetResourceModel {
	org, teamsValue := types.StringNull(), types.MapNull(types.StringType)
	if organization != "" {
		org = types.StringValue(organization)
	}
	if teams != nil {
		teamsValue, _ = stringMapValue(teams)
	}
	model.Access = types.ObjectValueMust(access.AttrTypes,
		map[string]attr.Value{"organization": org, "teams": teamsValue})
	return model
}

// plainBudget returns a minimal budget resource model with one version.
func plainBudget() budgetResourceModel {
	return budgetResourceModel{
		Name:           types.StringValue("Test Budget"),
		GroupBy:        types.StringValue("budget_line"),
		StartMonth:     types.StringValue("2027-01"),
		Currency:       types.StringValue("USD"),
		CostType:       types.StringValue("cost"),
		ExcludedValues: types.SetNull(types.StringType),
		TagIDs:         types.SetNull(types.StringType),
		Access:         types.ObjectNull(access.AttrTypes),
		Versions: types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
			"Initial": types.ObjectValueMust(budgetVersionAttrTypes, map[string]attr.Value{
				"status": types.StringValue("VALIDATED"),
				"filter": types.StringNull(),
				"lines": types.MapValueMust(budgetLineObjectType, map[string]attr.Value{
					"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(100)),
				}),
			}),
		}),
	}
}
