package costalert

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
)

// answerKey is the private state key that holds the last answer of the API.
const answerKey = "api_definition"

var accessObject = access.Object{Kind: costoryapi.AccessResourceCostAlert, Noun: "alert"}

var (
	_ resource.Resource                   = &costAlertResource{}
	_ resource.ResourceWithConfigure      = &costAlertResource{}
	_ resource.ResourceWithImportState    = &costAlertResource{}
	_ resource.ResourceWithModifyPlan     = &costAlertResource{}
	_ resource.ResourceWithValidateConfig = &costAlertResource{}
)

type costAlertResource struct {
	client *costoryapi.Client
}

// NewResource returns the costory_cost_alert resource.
func NewResource() resource.Resource {
	return &costAlertResource{}
}

func (r *costAlertResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_cost_alert"
}

func (r *costAlertResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *costAlertResource) configured(diags *diag.Diagnostics) bool {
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
func savedAnswer(ctx context.Context, private savedPrivateState) (*model, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, answerKey)
	if raw == nil || diags.HasError() {
		return nil, diags
	}
	var saved costoryapi.CostAlertDefinition
	if err := json.Unmarshal(raw, &saved); err != nil {
		diags.AddError("Unable to read the saved cost alert", err.Error())
		return nil, diags
	}
	decoded, decodeDiags := decodeAnswer(ctx, saved)
	diags.Append(decodeDiags...)
	return &decoded, diags
}

func saveAnswer(ctx context.Context, private privateState, definition costoryapi.CostAlertDefinition) diag.Diagnostics {
	raw, err := json.Marshal(definition)
	if err != nil {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Unable to save the cost alert", err.Error())}
	}
	return private.SetKey(ctx, answerKey, raw)
}

// tagIDs returns the tags to send: nil leaves them alone, which is the case when
// Terraform never set them.
func tagIDs(ctx context.Context, plan, state types.Set) (*[]string, diag.Diagnostics) {
	if plan.IsNull() && state.IsNull() {
		return nil, nil
	}
	ids := []string{}
	if plan.IsNull() {
		return &ids, nil
	}
	diags := plan.ElementsAs(ctx, &ids, false)
	return &ids, diags
}

func (r *costAlertResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tags, diags := tagIDs(ctx, plan.TagIDs, types.SetNull(types.StringType))
	resp.Diagnostics.Append(diags...)
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	definition, err := plan.definition()
	if err != nil {
		resp.Diagnostics.AddError("Invalid cost alert", err.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// A new alert is open to the organization until its access is set, so a key
	// that cannot set it must not create the alert.
	if planAccess != nil {
		if err := accessObject.Check(ctx, r.client); err != nil {
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	created, err := r.client.CreateCostAlert(ctx, definition, tags)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create cost alert", err.Error())
		return
	}

	// Saved before the access, so that a failure there does not lose the alert.
	state := plan
	state.ID = types.StringValue(created.ID)
	state.Access = types.ObjectNull(access.AttrTypes)
	resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, created.CostAlertDefinition)...)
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

func (r *costAlertResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	before, diags := savedAnswer(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	alert, err := r.client.GetCostAlert(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read cost alert", err.Error())
		return
	}

	// ImportState only sets the ID.
	isImport := state.Name.IsNull()
	reportUnsupported(alert, isImport, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	now, diags := decodeAnswer(ctx, alert.CostAlertDefinition)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	next := state.refresh(before, now)

	// Tags and access stay unmanaged until the configuration sets them. An
	// import loads them so the first plan shows them.
	if !state.TagIDs.IsNull() || (isImport && len(alert.TagIDs) > 0) {
		next.TagIDs, diags = types.SetValueFrom(ctx, types.StringType, alert.TagIDs)
		resp.Diagnostics.Append(diags...)
	}
	if alert.Access != nil && (isImport || !state.Access.IsNull()) {
		next.Access, diags = access.Value(ctx, *alert.Access, state.Access)
		resp.Diagnostics.Append(diags...)
	}
	resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, alert.CostAlertDefinition)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// reportUnsupported names what the next apply would remove from the alert. An
// import stops there, before anything can be lost.
func reportUnsupported(alert *costoryapi.CostAlert, isImport bool, diags *diag.Diagnostics) {
	if len(alert.Unsupported) == 0 {
		return
	}
	list := "- " + strings.Join(alert.Unsupported, "\n- ")
	if isImport {
		diags.AddError("Cost alert not supported by Terraform",
			"This alert has settings that Terraform cannot manage, and an apply would remove them:\n"+list+
				"\nRemove or change them in the app to import the alert, or keep managing it there.")
		return
	}
	diags.AddWarning("Settings not managed by Terraform",
		"Terraform cannot manage these settings of the alert, and the next update removes them:\n"+list)
}

func (r *costAlertResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var plan, state model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tags, diags := tagIDs(ctx, plan.TagIDs, state.TagIDs)
	resp.Diagnostics.Append(diags...)
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	definition, err := plan.definition()
	if err != nil {
		resp.Diagnostics.AddError("Invalid cost alert", err.Error())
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
	next.ID, next.Access = state.ID, state.Access
	if !plan.sameContent(state) {
		updated, err := r.client.UpdateCostAlert(ctx, id, definition, tags)
		if err != nil {
			resp.Diagnostics.AddError("Unable to update cost alert", err.Error())
			return
		}
		resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, updated.CostAlertDefinition)...)
		resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
		if resp.Diagnostics.HasError() {
			return
		}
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

func (r *costAlertResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.ArchiveCostAlert(ctx, state.ID.ValueString()); err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError("Unable to archive cost alert", err.Error())
	}
}

func (r *costAlertResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
