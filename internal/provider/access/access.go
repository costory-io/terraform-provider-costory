// Package access holds the `access` attribute shared by the resources that
// manage who can use an object.
package access

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

// ADMIN is "Can manage" in the app. An organization cannot have it.
var (
	organizationRoles = []string{"READER", "EDITOR"}
	teamRoles         = []string{"READER", "EDITOR", "ADMIN"}
)

// AttrTypes are the attribute types of `access`.
var AttrTypes = map[string]attr.Type{
	"organization": types.StringType,
	"teams":        types.MapType{ElemType: types.StringType},
}

type accessModel struct {
	Organization types.String `tfsdk:"organization"`
	Teams        types.Map    `tfsdk:"teams"`
}

// Object is a kind of object whose access Terraform can manage.
type Object struct {
	// Kind is the kind of the object in the /access routes.
	Kind string
	// Noun names the object in messages, for example "budget".
	Noun string
}

// Roles are the roles Terraform manages on an object. People who have
// access individually are not part of it.
type Roles struct {
	Organization string
	Teams        map[string]string
}

// Attribute returns the `access` attribute. details completes its description
// and ends with a space when set.
func (o Object) Attribute(details string) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional: true,
		MarkdownDescription: "Who can access the " + o.Noun + ". " + details + "Requires a full-access API key. " +
			"Teams and the organization lose access when they are not listed. People who have access individually keep it and are not shown. " +
			"A new " + o.Noun + " is open to the organization as Editor until Terraform sets `access`, right after creating it. " +
			"When never set, Terraform leaves the permissions alone. Removing it after it was set also leaves them as they are.",
		Attributes: map[string]schema.Attribute{
			"organization": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Role of everyone in the organization. One of: `READER`, `EDITOR`. Omit it to give the organization no access.",
				Validators:          []validator.String{roleValidator{roles: organizationRoles}},
			},
			"teams": schema.MapAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "Role of each team, keyed by team ID. One of: `READER`, `EDITOR`, `ADMIN` (\"Can manage\" in the Costory UI).",
				Validators:          []validator.Map{roleValidator{roles: teamRoles}},
			},
		},
	}
}

// Extract returns nil when access is not managed.
func Extract(ctx context.Context, value types.Object) (*Roles, diag.Diagnostics) {
	if value.IsNull() || value.IsUnknown() {
		return nil, nil
	}
	var model accessModel
	diags := value.As(ctx, &model, basetypes.ObjectAsOptions{})
	roles := &Roles{Organization: model.Organization.ValueString(), Teams: map[string]string{}}
	if !model.Teams.IsNull() && !diags.HasError() {
		diags.Append(model.Teams.ElementsAs(ctx, &roles.Teams, false)...)
	}
	return roles, diags
}

// Value builds the state value. No team is written the way the prior
// value wrote it: {} stays {}, unset stays unset.
func Value(ctx context.Context, server costoryapi.ObjectAccess, prior types.Object) (types.Object, diag.Diagnostics) {
	model := accessModel{Teams: types.MapNull(types.StringType)}
	if server.OrganizationRole != "" {
		model.Organization = types.StringValue(server.OrganizationRole)
	}
	keepEmpty := false
	if !prior.IsNull() && !prior.IsUnknown() {
		teams, ok := prior.Attributes()["teams"].(types.Map)
		keepEmpty = ok && !teams.IsNull()
	}
	if len(server.TeamRoles) > 0 || keepEmpty {
		teams, diags := types.MapValueFrom(ctx, types.StringType, server.TeamRoles)
		if diags.HasError() {
			return prior, diags
		}
		model.Teams = teams
	}
	return types.ObjectValueFrom(ctx, AttrTypes, model)
}

// mergeGrants replaces the team and organization grants with the wanted roles
// and keeps every other grant.
func mergeGrants(current []costoryapi.AccessGrant, want Roles) []costoryapi.AccessGrant {
	merged := []costoryapi.AccessGrant{}
	for _, grant := range current {
		if grant.PrincipalType != costoryapi.AccessPrincipalTeam && grant.PrincipalType != costoryapi.AccessPrincipalOrganization {
			merged = append(merged, grant)
		}
	}
	for _, teamID := range slices.Sorted(maps.Keys(want.Teams)) {
		merged = append(merged, costoryapi.AccessGrant{
			PrincipalType: costoryapi.AccessPrincipalTeam, TeamID: teamID, Role: want.Teams[teamID],
		})
	}
	if want.Organization != "" {
		merged = append(merged, costoryapi.AccessGrant{
			PrincipalType: costoryapi.AccessPrincipalOrganization, Role: want.Organization,
		})
	}
	return merged
}

func sameGrants(a, b []costoryapi.AccessGrant) bool {
	if len(a) != len(b) {
		return false
	}
	// Sort both slices and compare element by element for O(n log n) comparison.
	// This is more efficient than O(n²) for larger slices and handles all cases correctly.
	aSorted := make([]costoryapi.AccessGrant, len(a))
	bSorted := make([]costoryapi.AccessGrant, len(b))
	copy(aSorted, a)
	copy(bSorted, b)

	// Sort by all fields to ensure consistent ordering
	sort.Slice(aSorted, func(i, j int) bool {
		return grantLess(aSorted[i], aSorted[j])
	})
	sort.Slice(bSorted, func(i, j int) bool {
		return grantLess(bSorted[i], bSorted[j])
	})

	for i := range aSorted {
		if !grantsEqual(aSorted[i], bSorted[i]) {
			return false
		}
	}
	return true
}

// grantLess returns true if a should come before b in sorted order.
func grantLess(a, b costoryapi.AccessGrant) bool {
	if a.PrincipalType != b.PrincipalType {
		return a.PrincipalType < b.PrincipalType
	}
	if a.Role != b.Role {
		return a.Role < b.Role
	}
	if a.UserID != b.UserID {
		return a.UserID < b.UserID
	}
	return a.TeamID < b.TeamID
}

// grantsEqual returns true if two grants are equal.
func grantsEqual(a, b costoryapi.AccessGrant) bool {
	return a.PrincipalType == b.PrincipalType &&
		a.Role == b.Role &&
		a.UserID == b.UserID &&
		a.TeamID == b.TeamID
}

// Set applies the wanted roles. The API replaces the whole list, so
// the grants Terraform does not manage are read first and sent back.
func (o Object) Set(ctx context.Context, client *costoryapi.Client, id string, want Roles) error {
	current, err := client.GetAccessGrants(ctx, o.Kind, id)
	if err != nil {
		return err
	}
	next := mergeGrants(current, want)
	if sameGrants(current, next) {
		return nil
	}
	return client.SetAccessGrants(ctx, o.Kind, id, next)
}

// Check returns an error when the API key cannot manage permissions. A new
// object is open to the organization until its access is set, so call it before
// creating one.
func (o Object) Check(ctx context.Context, client *costoryapi.Client) error {
	return client.CheckAccessManagement(ctx, o.Kind)
}

// AddError reports a failed Check or Set.
func (o Object) AddError(diagnostics *diag.Diagnostics, err error) {
	detail := err.Error()
	if errors.Is(err, costoryapi.ErrAccessKeyNotAllowed) {
		detail = "This API key is limited by scopes, and limited keys cannot change permissions. " +
			"Use a full-access API key, or remove `access` and manage the permissions in the Costory UI."
	}
	diagnostics.AddAttributeError(path.Root("access"), "Unable to set who can access the "+o.Noun, detail)
}

// roleValidator checks a role, or every role of a map.
type roleValidator struct{ roles []string }

func (v roleValidator) Description(context.Context) string {
	return "role must be one of: " + strings.Join(v.roles, ", ")
}

func (v roleValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v roleValidator) check(ctx context.Context, at path.Path, role types.String, diagnostics *diag.Diagnostics) {
	if role.IsUnknown() {
		return
	}
	roleStr := role.ValueString()
	for _, r := range v.roles {
		if r == roleStr {
			return
		}
	}
	diagnostics.AddAttributeError(at, "Invalid role", fmt.Sprintf("%s, got %q.", v.Description(ctx), roleStr))
}

func (v roleValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !req.ConfigValue.IsNull() {
		v.check(ctx, req.Path, req.ConfigValue, &resp.Diagnostics)
	}
}

func (v roleValidator) ValidateMap(ctx context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	for key, value := range req.ConfigValue.Elements() {
		if role, ok := value.(types.String); ok {
			v.check(ctx, req.Path.AtMapKey(key), role, &resp.Diagnostics)
		}
	}
}
