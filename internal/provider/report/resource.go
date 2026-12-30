package report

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

var accessObject = access.Object{Kind: costoryapi.AccessResourceReport, Noun: "report"}

var (
	_ resource.Resource                   = &reportResource{}
	_ resource.ResourceWithConfigure      = &reportResource{}
	_ resource.ResourceWithImportState    = &reportResource{}
	_ resource.ResourceWithValidateConfig = &reportResource{}
)

type reportResource struct {
	client *costoryapi.Client
}

// NewResource returns the costory_report resource.
func NewResource() resource.Resource {
	return &reportResource{}
}

func (r *reportResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_report"
}

func (r *reportResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *reportResource) configured(diags *diag.Diagnostics) bool {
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
func savedAnswer(ctx context.Context, private savedPrivateState) (*costoryapi.ReportDefinition, diag.Diagnostics) {
	raw, diags := private.GetKey(ctx, answerKey)
	if raw == nil || diags.HasError() {
		return nil, diags
	}
	var saved costoryapi.ReportDefinition
	if err := json.Unmarshal(raw, &saved); err != nil {
		diags.AddError("Unable to read the saved report", err.Error())
		return nil, diags
	}
	return &saved, diags
}

func saveAnswer(ctx context.Context, private privateState, definition costoryapi.ReportDefinition) diag.Diagnostics {
	raw, err := json.Marshal(definition)
	if err != nil {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Unable to save the report", err.Error())}
	}
	return private.SetKey(ctx, answerKey, raw)
}

// checkWritten makes sure that the answer to a write has the widgets sent, which
// come back in the order of the request.
func checkWritten(sent costoryapi.ReportDefinition, report *costoryapi.Report) diag.Diagnostics {
	if len(report.Widgets) == len(sent.Widgets) {
		return nil
	}
	return diag.Diagnostics{diag.NewErrorDiagnostic("Unexpected Costory API response",
		fmt.Sprintf("Sent %d widgets, and %d came back.", len(sent.Widgets), len(report.Widgets)))}
}

// tagIDs returns the tags to send: nil leaves them alone. Tags removed from the
// configuration are removed from the report.
func tagIDs(plan, state types.Set) []string {
	if plan.IsNull() && state.IsNull() {
		return nil
	}
	return strs(plan)
}

func (r *reportResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	definition, err := plan.definition()
	if err != nil {
		resp.Diagnostics.AddError("Invalid report", err.Error())
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// A new report is open to the organization until its access is set, so a
	// key that cannot set it must not create the report.
	if planAccess != nil {
		if err := accessObject.Check(ctx, r.client); err != nil {
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	created, err := r.client.CreateReport(ctx, definition, tagIDs(plan.TagIDs, types.SetNull(types.StringType)))
	if err != nil {
		resp.Diagnostics.AddError("Unable to create report", err.Error())
		return
	}

	// Saved before the access, so that a failure there does not lose the
	// report.
	state := plan
	state.ID = types.StringValue(created.ID)
	state.Access = types.ObjectNull(access.AttrTypes)
	resp.Diagnostics.Append(checkWritten(definition, created)...)
	resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, created.ReportDefinition)...)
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

func (r *reportResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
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

	report, err := r.client.GetReport(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read report", err.Error())
		return
	}

	// ImportState only sets the ID.
	isImport := state.Name.IsNull()
	reportUnsupported(report, isImport, &resp.Diagnostics)

	now, diags := decodeAnswer(ctx, report.ReportDefinition)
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

	next, diags := state.refresh(ctx, before, now)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Tags and access stay unmanaged until the configuration sets them. An
	// import loads them so the first plan shows them.
	if !state.TagIDs.IsNull() || (isImport && len(report.TagIDs) > 0) {
		next.TagIDs, diags = types.SetValueFrom(ctx, types.StringType, report.TagIDs)
		resp.Diagnostics.Append(diags...)
	}
	if report.Access != nil && (isImport || !state.Access.IsNull()) {
		next.Access, diags = access.Value(ctx, *report.Access, state.Access)
		resp.Diagnostics.Append(diags...)
	}
	resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, report.ReportDefinition)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// reportUnsupported names what the next apply would remove from the report. An
// import stops there, before anything can be lost.
func reportUnsupported(report *costoryapi.Report, isImport bool, diags *diag.Diagnostics) {
	if len(report.Unsupported) == 0 {
		return
	}
	lines := make([]string, len(report.Unsupported))
	for i, element := range report.Unsupported {
		lines[i] = fmt.Sprintf("- %s: %s", element.Location, strings.Join(element.Settings, "; "))
	}
	list := strings.Join(lines, "\n")
	if isImport {
		diags.AddError("Report not supported by Terraform",
			"This report has settings that Terraform cannot manage, and an apply would remove them:\n"+list+
				"\nRemove or change them in the app to import the report, or keep managing it there.")
		return
	}
	diags.AddWarning("Settings not managed by Terraform",
		"These settings were changed in the app. Terraform cannot manage them, and the next update of the report removes them:\n"+list)
}

func (r *reportResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var plan, state model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	definition, err := plan.definition()
	if err != nil {
		resp.Diagnostics.AddError("Invalid report", err.Error())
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
		updated, err := r.client.UpdateReport(ctx, id, definition, tagIDs(plan.TagIDs, state.TagIDs))
		if err != nil {
			resp.Diagnostics.AddError("Unable to update report", err.Error())
			return
		}
		resp.Diagnostics.Append(checkWritten(definition, updated)...)
		resp.Diagnostics.Append(saveAnswer(ctx, resp.Private, updated.ReportDefinition)...)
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

func (r *reportResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !r.configured(&resp.Diagnostics) {
		return
	}
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.ArchiveReport(ctx, state.ID.ValueString()); err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError("Unable to archive report", err.Error())
	}
}

func (r *reportResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
