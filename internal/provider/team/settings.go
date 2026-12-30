package team

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

const (
	defaultCostType = "cost"

	destinationSlack = "SLACK"
	destinationTeams = "TEAMS"
	destinationEmail = "EMAIL"

	// serverScopesKey is the private state key that holds serverScopes.
	serverScopesKey = "server_scopes"
)

// serverScopes is what the API last returned for the team's scopes. The API
// stores a rule tree and rebuilds the CEL from it, so its text can differ from
// the configuration (quotes, line breaks) while the filter is the same.
type serverScopes struct {
	Names []string `json:"names"`
	// Cel is the filter of the only scope, empty when there are several.
	Cel string `json:"cel"`
}

type privateStateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateStateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func serverScopesFrom(team *costoryapi.Team) serverScopes {
	scopes := serverScopes{Names: make([]string, 0, len(team.Scopes))}
	for _, scope := range team.Scopes {
		scopes.Names = append(scopes.Names, scope.Name)
	}
	if len(team.Scopes) == 1 {
		scopes.Cel = team.Scopes[0].FilterCel
	}
	return scopes
}

func readServerScopes(ctx context.Context, private privateStateReader) (serverScopes, diag.Diagnostics) {
	var scopes serverScopes
	raw, diags := private.GetKey(ctx, serverScopesKey)
	if diags.HasError() || len(raw) == 0 {
		return scopes, diags
	}
	if err := json.Unmarshal(raw, &scopes); err != nil {
		diags.AddError("Unable to read the saved team scopes", err.Error())
	}
	return scopes, diags
}

func (s serverScopes) save(ctx context.Context, private privateStateWriter) diag.Diagnostics {
	raw, err := json.Marshal(s)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Unable to save the team scopes", err.Error())
		return diags
	}
	return private.SetKey(ctx, serverScopesKey, raw)
}

func (s serverScopes) several() bool {
	return len(s.Names) > 1
}

func scopeIDFrom(team *costoryapi.Team) types.String {
	if len(team.Scopes) != 1 {
		return types.StringNull()
	}
	return types.StringValue(team.Scopes[0].ID)
}

type destinationModel struct {
	SlackChannelID types.String `tfsdk:"slack_channel_id"`
	TeamsChannelID types.String `tfsdk:"teams_channel_id"`
	Emails         types.Set    `tfsdk:"emails"`
	AllTeamMembers types.Bool   `tfsdk:"all_team_members"`
}

var destinationAttrTypes = map[string]attr.Type{
	"slack_channel_id": types.StringType,
	"teams_channel_id": types.StringType,
	"emails":           types.SetType{ElemType: types.StringType},
	"all_team_members": types.BoolType,
}

func destinationSchema() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional: true,
		MarkdownDescription: "Where reports addressed to this team are sent. Set exactly one of its attributes. " +
			"When never set, Terraform leaves it alone. Removing it after it was set turns the destination off.",
		Attributes: map[string]schema.Attribute{
			"slack_channel_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Slack channel ID. Costory does not check the channel until it sends a report.",
			},
			"teams_channel_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Microsoft Teams channel ID. Costory does not check the channel until it sends a report.",
			},
			"emails": schema.SetAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "Email addresses.",
			},
			"all_team_members": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Set to `true` to email everyone in the team when the report is sent. This includes the user behind the API key, who owns every team it creates.",
			},
		},
	}
}

// destinationWrite is the API form of a destination. The zero value turns it off.
type destinationWrite struct {
	enabled bool
	kind    *string
	value   *string
}

func destinationToAPI(ctx context.Context, destination types.Object) (destinationWrite, diag.Diagnostics) {
	if destination.IsNull() {
		return destinationWrite{}, nil
	}
	var model destinationModel
	diags := destination.As(ctx, &model, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return destinationWrite{}, diags
	}

	var kind, value string
	switch {
	case !model.SlackChannelID.IsNull():
		kind, value = destinationSlack, model.SlackChannelID.ValueString()
	case !model.TeamsChannelID.IsNull():
		kind, value = destinationTeams, model.TeamsChannelID.ValueString()
	case !model.Emails.IsNull():
		var emails []string
		diags.Append(model.Emails.ElementsAs(ctx, &emails, false)...)
		sort.Strings(emails)
		kind, value = destinationEmail, strings.Join(emails, ",")
	default:
		kind, value = destinationEmail, costoryapi.TeamAllMembersDestination
	}
	return destinationWrite{enabled: true, kind: &kind, value: &value}, diags
}

func destinationFromAPI(ctx context.Context, team *costoryapi.Team) (types.Object, diag.Diagnostics) {
	if !team.DestinationEnabled || team.Destination == "" {
		return types.ObjectNull(destinationAttrTypes), nil
	}

	model := destinationModel{Emails: types.SetNull(types.StringType)}
	switch {
	case team.DestinationType == destinationSlack:
		model.SlackChannelID = types.StringValue(team.Destination)
	case team.DestinationType == destinationTeams:
		model.TeamsChannelID = types.StringValue(team.Destination)
	case team.Destination == costoryapi.TeamAllMembersDestination:
		model.AllTeamMembers = types.BoolValue(true)
	default:
		seen := map[string]bool{}
		emails := []attr.Value{}
		for _, part := range strings.Split(team.Destination, ",") {
			email := strings.TrimSpace(part)
			if email == "" || seen[email] {
				continue
			}
			seen[email] = true
			emails = append(emails, types.StringValue(email))
		}
		model.Emails = types.SetValueMust(types.StringType, emails)
	}
	return types.ObjectValueFrom(ctx, destinationAttrTypes, model)
}

// refreshSettings loads the scope, destination and default cost type from the
// API. One that the configuration never set stays null, so that upgrading the
// provider does not plan to clear what was set in the app.
func (m *teamResourceModel) refreshSettings(ctx context.Context, team *costoryapi.Team, prior serverScopes, isImport bool) diag.Diagnostics {
	var diags diag.Diagnostics

	// With several scopes there is no single filter to compare with: the prior
	// value stays, and ModifyPlan reports the problem.
	current := serverScopesFrom(team)
	if !current.several() && (isImport || !m.Scope.IsNull()) {
		switch {
		case current.Cel == "":
			m.Scope = types.StringNull()
		case m.Scope.IsNull() || current.Cel != prior.Cel:
			m.Scope = types.StringValue(current.Cel)
		}
	}

	if isImport || !m.Destination.IsNull() {
		destination, destinationDiags := destinationFromAPI(ctx, team)
		diags.Append(destinationDiags...)
		m.Destination = destination
	}

	// On import, the default is left out: it is what a configuration without
	// the attribute means.
	if !m.DefaultCostType.IsNull() || (isImport && team.DefaultCostMetric != defaultCostType) {
		m.DefaultCostType = types.StringValue(team.DefaultCostMetric)
	}

	return diags
}

func (r *teamResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config teamResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if isBlank(config.Scope) {
		resp.Diagnostics.AddAttributeError(path.Root("scope"), "Empty team scope", "scope must not be blank. Remove it to leave the team without a filter.")
	}
	if costType := config.DefaultCostType; !costType.IsNull() && !costType.IsUnknown() && !validate.IsCostType(costType.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("default_cost_type"), "Invalid default_cost_type",
			fmt.Sprintf("default_cost_type %q is not a supported Costory cost metric.", costType.ValueString()))
	}
	if !config.Destination.IsNull() && !config.Destination.IsUnknown() {
		resp.Diagnostics.Append(validateDestination(ctx, config.Destination)...)
	}
}

func validateDestination(ctx context.Context, destination types.Object) diag.Diagnostics {
	var model destinationModel
	diags := destination.As(ctx, &model, basetypes.ObjectAsOptions{})
	if diags.HasError() {
		return diags
	}
	root := path.Root("destination")

	set, unknown := 0, false
	for _, value := range []attr.Value{model.SlackChannelID, model.TeamsChannelID, model.Emails, model.AllTeamMembers} {
		switch {
		case value.IsUnknown():
			unknown = true
		case !value.IsNull():
			set++
		}
	}
	if set > 1 || (set == 0 && !unknown) {
		diags.AddAttributeError(root, "Invalid team destination",
			"Set exactly one of slack_channel_id, teams_channel_id, emails or all_team_members. Remove destination to turn it off.")
		return diags
	}

	if isBlank(model.SlackChannelID) {
		diags.AddAttributeError(root.AtName("slack_channel_id"), "Empty Slack channel ID", "slack_channel_id must not be blank.")
	}
	if isBlank(model.TeamsChannelID) {
		diags.AddAttributeError(root.AtName("teams_channel_id"), "Empty Teams channel ID", "teams_channel_id must not be blank.")
	}
	if all := model.AllTeamMembers; !all.IsNull() && !all.IsUnknown() && !all.ValueBool() {
		diags.AddAttributeError(root.AtName("all_team_members"), "Invalid all_team_members",
			"all_team_members can only be true. Remove destination to turn it off.")
	}
	if !model.Emails.IsNull() && !model.Emails.IsUnknown() {
		if len(model.Emails.Elements()) == 0 {
			diags.AddAttributeError(root.AtName("emails"), "Missing destination emails", "emails must contain at least one address.")
		}
		for _, element := range model.Emails.Elements() {
			email, ok := element.(types.String)
			if !ok || email.IsUnknown() {
				continue
			}
			// The API stores the addresses as one comma-separated text.
			if !validate.IsEmail(email.ValueString()) || strings.Contains(email.ValueString(), ",") {
				diags.AddAttributeError(root.AtName("emails"), "Invalid destination email",
					fmt.Sprintf("emails contains an invalid email address: %q.", email.ValueString()))
			}
		}
	}
	return diags
}

func isBlank(value types.String) bool {
	return !value.IsNull() && !value.IsUnknown() && strings.TrimSpace(value.ValueString()) == ""
}

func (r *teamResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var planned, prior types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("scope"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("scope"), &prior)...)
	scopes, diags := readServerScopes(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	switch {
	case !planned.IsNull() && scopes.several():
		resp.Diagnostics.AddAttributeError(path.Root("scope"), "Team has several scopes",
			fmt.Sprintf("This team has %d scopes in Costory: %s. scope can only manage a team with one. "+
				"Delete the others in Costory, or remove scope from the configuration to keep managing them there.",
				len(scopes.Names), strings.Join(scopes.Names, ", ")))
	case planned.IsNull() && !prior.IsNull() && !scopes.several():
		resp.Diagnostics.AddAttributeWarning(path.Root("scope"), "Team scope will be emptied",
			"Dashboards, reports and alerts that use this team's scope will show all costs.")
	}
}
