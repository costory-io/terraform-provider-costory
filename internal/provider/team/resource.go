package team

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

var (
	_ resource.Resource                   = &teamResource{}
	_ resource.ResourceWithConfigure      = &teamResource{}
	_ resource.ResourceWithImportState    = &teamResource{}
	_ resource.ResourceWithModifyPlan     = &teamResource{}
	_ resource.ResourceWithValidateConfig = &teamResource{}
)

type teamResource struct {
	client *costoryapi.Client
}

type teamResourceModel struct {
	ID              types.String `tfsdk:"id"`
	Name            types.String `tfsdk:"name"`
	Description     types.String `tfsdk:"description"`
	Visibility      types.String `tfsdk:"visibility"`
	Scope           types.String `tfsdk:"scope"`
	ScopeID         types.String `tfsdk:"scope_id"`
	Destination     types.Object `tfsdk:"destination"`
	DefaultCostType types.String `tfsdk:"default_cost_type"`
	CreatedAt       types.String `tfsdk:"created_at"`
	UpdatedAt       types.String `tfsdk:"updated_at"`
}

// NewResource returns the team resource.
func NewResource() resource.Resource {
	return &teamResource{}
}

func (r *teamResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = fmt.Sprintf("%s_team", req.ProviderTypeName)
}

func (r *teamResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Costory team.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Team ID returned by Costory.",
				// Without this, any team change plans to replace its members.
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Team display name.",
			},
			"description": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Optional team description.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"visibility": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Team visibility. One of: `PRIVATE`, `PUBLIC`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"scope": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "The team's cost filter, as a CEL expression, for example `cos_team == 'platform'`. " +
					"When never set, Terraform leaves the team's scopes alone. Removing it after it was set empties the filter but keeps the scope: dashboards and reports that use it then show all costs. " +
					"Not available on a team with several scopes.",
			},
			"scope_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "ID of the team's scope. Null when the team has no scope or several.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"destination": destinationSchema(),
			"default_cost_type": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Cost metric that team members see first (`cost`, `effective_cost`, `list_cost`, `contracted_cost`, `unblended_cost`, `net_unblended_cost`, `amortized_cost`, `net_amortized_cost`, `cost_without_promotions`). " +
					"When never set, Terraform leaves it alone. Removing it after it was set goes back to `cost`.",
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Team creation timestamp.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Team last update timestamp.",
			},
		},
	}
}

func (r *teamResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*costoryapi.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected resource configure type",
			fmt.Sprintf("Expected *costoryapi.Client, got: %T. This is always a provider implementation bug.", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *teamResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var plan teamResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createRequest, diags := plan.toCreateRequest(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreateTeam(ctx, createRequest)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to create team",
			err.Error(),
		)
		return
	}

	plan.mergeAPIResponse(created)
	resp.Diagnostics.Append(serverScopesFrom(created).save(ctx, resp.Private)...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var state teamResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current, err := r.client.GetTeam(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}

		resp.Diagnostics.AddError(
			"Unable to read team",
			err.Error(),
		)
		return
	}

	prior, diags := readServerScopes(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	// An import only knows the ID: load what is set, so the first plan shows it.
	isImport := state.Name.IsNull()
	resp.Diagnostics.Append(state.refreshSettings(ctx, current, prior, isImport)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.ScopeID = scopeIDFrom(current)
	state.mergeAPIResponse(current)
	resp.Diagnostics.Append(serverScopesFrom(current).save(ctx, resp.Private)...)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *teamResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var plan teamResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state teamResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	scopes, diags := readServerScopes(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	updateRequest, diags := plan.toUpdateRequest(ctx, state, scopes)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.client.UpdateTeam(ctx, state.ID.ValueString(), updateRequest)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to update team",
			err.Error(),
		)
		return
	}

	plan.mergeAPIResponse(updated)
	saved := serverScopesFrom(updated)
	if updateRequest.Scope == nil {
		// Not written here: a filter changed in the app since the last refresh
		// must still show in the next plan.
		saved.Cel = scopes.Cel
	}
	resp.Diagnostics.Append(saved.save(ctx, resp.Private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError(
			"Unconfigured Costory client",
			"The provider did not configure the Costory API client for the resource.",
		)
		return
	}

	var state teamResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteTeam(ctx, state.ID.ValueString())
	if err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError(
			"Unable to delete team",
			err.Error(),
		)
		return
	}
}

func (r *teamResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m teamResourceModel) toCreateRequest(ctx context.Context) (costoryapi.TeamCreateRequest, diag.Diagnostics) {
	req := costoryapi.TeamCreateRequest{
		Name: m.Name.ValueString(),
	}

	if value := stringValueFromAttr(m.Description); value != nil {
		req.Description = value
	}

	if value := stringValueFromAttr(m.Visibility); value != nil {
		req.Visibility = value
	}

	req.Scope = stringValueFromAttr(m.Scope)
	req.DefaultCostMetric = stringValueFromAttr(m.DefaultCostType)

	var diags diag.Diagnostics
	if !m.Destination.IsNull() {
		var destination destinationWrite
		destination, diags = destinationToAPI(ctx, m.Destination)
		req.DestinationEnabled = &destination.enabled
		req.DestinationType = destination.kind
		req.Destination = destination.value
	}

	return req, diags
}

// toUpdateRequest leaves out every setting that Terraform does not manage, and
// clears the ones removed from the configuration.
func (m teamResourceModel) toUpdateRequest(ctx context.Context, state teamResourceModel, scopes serverScopes) (costoryapi.TeamUpdateRequest, diag.Diagnostics) {
	req := costoryapi.TeamUpdateRequest{
		Name: stringValueFromAttr(m.Name),
	}

	req.Description = stringValueFromPlanOrState(m.Description, state.Description)
	req.Visibility = stringValueFromPlanOrState(m.Visibility, state.Visibility)

	// The API refuses to write the scope of a team with several. Removing
	// `scope` then only stops managing it.
	if !m.Scope.Equal(state.Scope) && (!m.Scope.IsNull() || !scopes.several()) {
		cel := m.Scope.ValueString()
		req.Scope = &cel
	}

	if !m.DefaultCostType.Equal(state.DefaultCostType) {
		costType := defaultCostType
		if !m.DefaultCostType.IsNull() {
			costType = m.DefaultCostType.ValueString()
		}
		req.DefaultCostMetric = &costType
	}

	var diags diag.Diagnostics
	if !m.Destination.Equal(state.Destination) {
		var destination destinationWrite
		destination, diags = destinationToAPI(ctx, m.Destination)
		req.DestinationEnabled = &destination.enabled
		req.DestinationType = destination.kind
		req.Destination = destination.value
	}

	return req, diags
}

func stringValueFromPlanOrState(plan types.String, state types.String) *string {
	if value := stringValueFromAttr(plan); value != nil {
		return value
	}

	return stringValueFromAttr(state)
}

func stringValueFromAttr(value types.String) *string {
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	val := value.ValueString()
	return &val
}

func (m *teamResourceModel) mergeAPIResponse(apiResponse *costoryapi.Team) {
	if apiResponse == nil {
		return
	}

	if apiResponse.ID != "" {
		m.ID = types.StringValue(apiResponse.ID)
	}

	// A known planned value must not change during the apply. A later refresh
	// corrects it.
	if m.ScopeID.IsUnknown() {
		m.ScopeID = scopeIDFrom(apiResponse)
	}
	m.Name = types.StringValue(apiResponse.Name)
	m.Description = types.StringValue(apiResponse.Description)
	m.Visibility = types.StringValue(apiResponse.Visibility)
	m.CreatedAt = types.StringValue(apiResponse.CreatedAt)
	m.UpdatedAt = types.StringValue(apiResponse.UpdatedAt)
}
