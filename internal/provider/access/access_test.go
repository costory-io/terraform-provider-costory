package access

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestAccessRoleValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for role, valid := range map[string]struct{ organization, team bool }{
		"READER": {true, true}, "EDITOR": {true, true}, "ADMIN": {false, true}, "reader": {}, "": {},
	} {
		var orgResp validator.StringResponse
		roleValidator{roles: organizationRoles}.ValidateString(ctx, validator.StringRequest{
			Path: path.Root("access"), ConfigValue: types.StringValue(role),
		}, &orgResp)
		if orgResp.Diagnostics.HasError() == valid.organization {
			t.Errorf("organization role %q: %v", role, orgResp.Diagnostics)
		}
		var teamResp validator.MapResponse
		roleValidator{roles: teamRoles}.ValidateMap(ctx, validator.MapRequest{
			Path:        path.Root("access"),
			ConfigValue: types.MapValueMust(types.StringType, map[string]attr.Value{"team-a": types.StringValue(role)}),
		}, &teamResp)
		if teamResp.Diagnostics.HasError() == valid.team {
			t.Errorf("team role %q: %v", role, teamResp.Diagnostics)
		}
	}
}

// TestRoleValidationTableDriven provides comprehensive table-driven tests for role validation.
func TestRoleValidationTableDriven(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tests := []struct {
		name      string
		role      string
		validOrg  bool
		validTeam bool
	}{
		// Valid organization roles
		{"READER org", "READER", true, true},
		{"EDITOR org", "EDITOR", true, true},
		// Valid team roles (including ADMIN)
		{"ADMIN team", "ADMIN", false, true},
		// Invalid roles (wrong case)
		{"lowercase reader", "reader", false, false},
		{"lowercase editor", "editor", false, false},
		{"lowercase admin", "admin", false, false},
		// Invalid roles (typo)
		{"READR typo", "READR", false, false},
		{"EDITORR typo", "EDITORR", false, false},
		{"ADMINN typo", "ADMINN", false, false},
		// Empty string
		{"empty string", "", false, false},
		// Whitespace
		{"whitespace", " ", false, false},
		// Numbers
		{"number", "123", false, false},
		// Special characters
		{"special char", "READER!", false, false},
		{"special char 2", "EDITOR@test", false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Test organization role validation
			var orgResp validator.StringResponse
			roleValidator{roles: organizationRoles}.ValidateString(ctx, validator.StringRequest{
				Path:        path.Root("access").AtName("organization"),
				ConfigValue: types.StringValue(tt.role),
			}, &orgResp)
			if orgResp.Diagnostics.HasError() != !tt.validOrg {
				t.Errorf("organization role %q: expected error=%v, got error=%v, diagnostics=%v",
					tt.role, !tt.validOrg, orgResp.Diagnostics.HasError(), orgResp.Diagnostics)
			}

			// Test team role validation
			var teamResp validator.MapResponse
			roleValidator{roles: teamRoles}.ValidateMap(ctx, validator.MapRequest{
				Path:        path.Root("access").AtName("teams"),
				ConfigValue: types.MapValueMust(types.StringType, map[string]attr.Value{"team-a": types.StringValue(tt.role)}),
			}, &teamResp)
			if teamResp.Diagnostics.HasError() != !tt.validTeam {
				t.Errorf("team role %q: expected error=%v, got error=%v, diagnostics=%v",
					tt.role, !tt.validTeam, teamResp.Diagnostics.HasError(), teamResp.Diagnostics)
			}
		})
	}
}
