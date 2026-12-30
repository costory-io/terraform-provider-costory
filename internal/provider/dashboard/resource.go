package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/access"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

// answerKey is the private state key that holds the last answer of the API, with
// its widgets in the order of the state.
const answerKey = "api_definition"

var accessObject = access.Object{Kind: costoryapi.AccessResourceDashboard, Noun: "dashboard"}

var (
	_ resource.Resource                   = &dashboardResource{}
	_ resource.ResourceWithConfigure      = &dashboardResource{}
	_ resource.ResourceWithImportState    = &dashboardResource{}
	_ resource.ResourceWithValidateConfig = &dashboardResource{}
)

type dashboardResource struct {
	client *costoryapi.Client
}

// NewResource returns the costory_dashboard resource.
func NewResource() resource.Resource {
	return &dashboardResource{}
}

func (r *dashboardResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_dashboard"
}

func (r *dashboardResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *dashboardResource) configured(diags *diag.Diagnostics) bool {
	if r.client == nil {
		diags.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return false
	}
	return true
}

type privateState interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

type savedPrivateState interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

// savedAnswer returns nil when there is no answer yet, as for an import.
func savedAnswer(ctx context.Context, private savedPrivateState) (*costoryapi.DashboardDefinition, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, answerKey)
	if raw == nil || diags.HasError() {
		return nil, diags
	}
	var saved costoryapi.DashboardDefinition
	if err := json.Unmarshal(raw, &saved); err != nil {
		diags.AddError("Unable to read the saved dashboard", err.Error())
		return nil, diags
	}
	return &saved, diags
}

func saveAnswer(ctx context.Context, private privateState, definition costoryapi.DashboardDefinition) diag.Diagnostics {
	raw, err := json.Marshal(definition)
	if err != nil {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Unable to save the dashboard", err.Error())}
	}
	return private.SetKey(ctx, answerKey, raw)
}

// checkWritten makes sure that the answer to a write has the widgets sent, which
// come back in the order of the request.
func checkWritten(sent costoryapi.DashboardDefinition, dashboard *costoryapi.Dashboard) diag.Diagnostics {
	if len(dashboard.Widgets) == len(sent.Widgets) {
		return nil
	}
	return diag.Diagnostics{diag.NewErrorDiagnostic("Unexpected Costory API response",
		fmt.Sprintf("Sent %d widgets, and %d came back.", len(sent.Widgets), len(dashboard.Widgets)))}
}

func stringSet(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	values := []string{}
	if set.IsNull() {
		return values, nil
	}
	diags := set.ElementsAs(ctx, &values, false)
	return values, diags
}

func (r *dashboardResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tagIDs, diags := stringSet(ctx, plan.TagIDs)
	resp.Diagnostics.Append(diags...)
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	definition, err := plan.definition(nil)
	if err != nil {
		resp.Diagnostics.AddError("Invalid dashboard", err.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// A new dashboard is open to the organization until its access is set, so a
	// key that cannot set it must not create the dashboard.
	if planAccess != nil {
		if err := accessObject.Check(ctx, r.client); err != nil {
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	created, err := r.client.CreateDashboard(ctx, definition, tagIDs)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create dashboard", err.Error())
		return
	}

	// Saved before the access, so that a failure there does not lose the
	// dashboard.
	state := plan
	state.ID = types.StringValue(created.ID)
	state.Access = types.ObjectNull(access.AttrTypes)
	resp.Diagnostics.Append(checkWritten(definition, created)...)
	resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, created.DashboardDefinition)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() || planAccess == nil {
		return
	}
	if err := accessObject.Set(ctx, r.client, created.ID, *planAccess); err != nil {
		accessObject.AddError(&resp.Diagnostics, err)
		return
	}
	state.Access = plan.Access
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *dashboardResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	saved, diags := savedAnswer(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	dashboard, err := r.client.GetDashboard(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read dashboard", err.Error())
		return
	}

	// ImportState only sets the ID.
	isImport := state.Name.IsNull()
	reportUnsupported(dashboard, isImport, &resp.Diagnostics)

	now, diags := decodeAnswer(ctx, dashboard.DashboardDefinition)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	var before *answer
	if saved != nil {
		before, diags = decodeAnswer(ctx, *saved)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	next, ids, diags := state.refresh(before, now)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Tags and access stay unmanaged until the configuration sets them. An
	// import loads them so the first plan shows them.
	if !state.TagIDs.IsNull() || (isImport && len(dashboard.TagIDs) > 0) {
		next.TagIDs, diags = types.SetValueFrom(ctx, types.StringType, dashboard.TagIDs)
		resp.Diagnostics.Append(diags...)
	}
	if dashboard.Access != nil && (isImport || !state.Access.IsNull()) {
		next.Access, diags = access.Value(ctx, *dashboard.Access, state.Access)
		resp.Diagnostics.Append(diags...)
	}
	dashboard.Widgets = widgetattr.InOrder(dashboard.Widgets, ids)
	resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, dashboard.DashboardDefinition)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// reportUnsupported names what the next apply would remove from the dashboard.
// An import stops there, before anything can be lost.
func reportUnsupported(dashboard *costoryapi.Dashboard, isImport bool, diags *diag.Diagnostics) {
	if len(dashboard.Unsupported) == 0 {
		return
	}
	lines := make([]string, len(dashboard.Unsupported))
	for i, widget := range dashboard.Unsupported {
		lines[i] = fmt.Sprintf("- widget %q: %s", widget.Title, strings.Join(widget.Settings, "; "))
	}
	list := strings.Join(lines, "\n")
	if isImport {
		diags.AddError("Dashboard not supported by Terraform",
			"This dashboard has settings that Terraform cannot manage, and an apply would remove them:\n"+list+
				"\nRemove or change them in the app to import the dashboard, or keep managing it there.")
		return
	}
	diags.AddWarning("Settings not managed by Terraform",
		"These settings were added in the app. Terraform cannot manage them, and the next update of the dashboard removes them:\n"+list)
}

func (r *dashboardResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var plan, state model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tagIDs, diags := stringSet(ctx, plan.TagIDs)
	resp.Diagnostics.Append(diags...)
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	saved, diags := savedAnswer(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	var ids []string
	if saved != nil {
		ids = matchWidgets(plan.widgets(), state.widgets(), widgetattr.IDs(saved.Widgets))
	}
	definition, err := plan.definition(ids)
	if err != nil {
		resp.Diagnostics.AddError("Invalid dashboard", err.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}
	accessChanged := planAccess != nil && !plan.Access.Equal(state.Access)
	if accessChanged {
		if err := accessObject.Check(ctx, r.client); err != nil {
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	// The state follows each write, so that a failure keeps what was done.
	id := state.ID.ValueString()
	next := plan
	next.ID, next.TagIDs, next.Access = state.ID, state.TagIDs, state.Access
	if !plan.sameDefinition(state) {
		updated, err := r.client.UpdateDashboard(ctx, id, definition)
		if err != nil {
			resp.Diagnostics.AddError("Unable to update dashboard", err.Error())
			return
		}
		resp.Diagnostics.Append(checkWritten(definition, updated)...)
		resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, updated.DashboardDefinition)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if !plan.TagIDs.Equal(state.TagIDs) {
		if err := r.client.SetDashboardTags(ctx, id, tagIDs); err != nil {
			resp.Diagnostics.AddError("Unable to update the tags of the dashboard", err.Error())
			return
		}
		next.TagIDs = plan.TagIDs
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
	}
	if accessChanged {
		if err := accessObject.Set(ctx, r.client, id, *planAccess); err != nil {
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}
	next.Access = plan.Access
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

func (r *dashboardResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteDashboard(ctx, state.ID.ValueString()); err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError("Unable to delete dashboard", err.Error())
	}
}

func (r *dashboardResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
