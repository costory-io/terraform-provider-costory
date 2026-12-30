package virtualdimension

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

var (
	_ resource.Resource               = &publishResource{}
	_ resource.ResourceWithConfigure  = &publishResource{}
	_ resource.ResourceWithModifyPlan = &publishResource{}
)

const publishID = "virtual_dimensions"

type publishResource struct {
	client *costoryapi.Client
}

type publishModel struct {
	ID                types.String `tfsdk:"id"`
	VirtualDimensions types.Map    `tfsdk:"virtual_dimensions"`
	RefreshWindow     types.String `tfsdk:"refresh_window"`
	Columns           types.Map    `tfsdk:"columns"`
	PublishedHashes   types.Map    `tfsdk:"published_hashes"`
}

// NewPublishResource returns the costory_virtual_dimensions_publish resource.
func NewPublishResource() resource.Resource {
	return &publishResource{}
}

func (r *publishResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_virtual_dimensions_publish"
}

func (r *publishResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Publishes the drafts saved by `costory_virtual_dimension` and starts one refresh. " +
			"A draft that is not valid stays a draft and fails the apply; the valid ones are live, and the next apply publishes the rest. " +
			"The apply does not wait for the refresh: until it ends, a query on a new dimension answers that it is not ready yet. " +
			"Only the dimensions in the map are published. A draft written in the app is left alone. " +
			"Use one per organization. Destroying it publishes nothing; the dimensions stay live.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `virtual_dimensions`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"virtual_dimensions": schema.MapAttribute{
				Required:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Column to `content_sha256`, usually `{ for d in costory_virtual_dimension.all : d.column => d.content_sha256 }`. " +
					"Any change publishes. A column that leaves the map is no longer published by this resource.",
			},
			"refresh_window": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "How far back the refresh goes: `current_month` (default), `last_3_months`, `history` or `skip`. " +
					"It applies to the next publish: changing it alone recomputes nothing. See the refresh window below.",
				Validators: []validator.String{validate.OneOf("current_month", "last_3_months", "history", "skip")},
			},
			"columns": schema.MapAttribute{
				Computed:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Each published column mapped to itself. Use it in dashboards, alerts, budgets and team scopes, for example `costory_virtual_dimensions_publish.all.columns.virtual_product`: " +
					"Terraform then publishes the dimension first. Known during the plan.",
			},
			"published_hashes": schema.MapAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Column to the hash of the definition that is live since the last publish. Terraform uses it to find edits made in the app.",
			},
		},
	}
}

func (r *publishResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req, resp)
}

func (r *publishResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, state publishModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Columns = types.MapUnknown(types.StringType)
	if !plan.VirtualDimensions.IsUnknown() {
		// The keys are known even when a value is not.
		columns := map[string]attr.Value{}
		for column := range plan.VirtualDimensions.Elements() {
			columns[column] = types.StringValue(column)
		}
		plan.Columns = types.MapValueMust(types.StringType, columns)
	}
	plan.PublishedHashes = types.MapUnknown(types.StringType)
	if plan.VirtualDimensions.Equal(state.VirtualDimensions) {
		plan.PublishedHashes = state.PublishedHashes
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *publishResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var plan publishModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.publish(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *publishResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state publishModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// A new refresh_window alone waits for the next publish.
	if !plan.VirtualDimensions.Equal(state.VirtualDimensions) {
		r.publish(ctx, &plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// publish names the drafts to publish. When some of them stay drafts it is an
// error and the state does not change, so the next apply names them all again.
// Those that are live by then need nothing.
func (r *publishResource) publish(ctx context.Context, plan *publishModel, diags *diag.Diagnostics) {
	request := costoryapi.VirtualDimensionPublishRequest{RefreshWindow: plan.RefreshWindow.ValueString()}
	diags.Append(plan.VirtualDimensions.ElementsAs(ctx, &request.Dimensions, false)...)
	if diags.HasError() {
		return
	}

	result, err := r.client.PublishVirtualDimensions(ctx, request)
	if err != nil {
		addError("Unable to publish the virtual dimensions", err, diags.AddError)
		return
	}
	addPublishWarnings(result, diags)
	for _, unpublished := range result.Unpublished {
		diags.AddError("Virtual dimension not published",
			fmt.Sprintf("%s: %s", unpublished.Column, strings.Join(unpublished.Errors, "\n")))
	}
	if diags.HasError() {
		return
	}

	hashes := map[string]attr.Value{}
	for column, hash := range result.DefinitionHashes {
		hashes[column] = types.StringValue(hash)
	}
	plan.ID = types.StringValue(publishID)
	plan.PublishedHashes = types.MapValueMust(types.StringType, hashes)
}

func addPublishWarnings(result costoryapi.VirtualDimensionPublishResult, diags *diag.Diagnostics) {
	if len(result.Skipped) > 0 {
		diags.AddWarning("Virtual dimensions not published",
			fmt.Sprintf("These virtual dimensions have a draft written in the app, which Terraform leaves alone: %s. Publish or discard the draft in the app.",
				strings.Join(result.Skipped, ", ")))
	}
	refresh := result.Refresh
	if refresh == nil {
		return
	}
	if refresh.Window == nil {
		reason := refresh.NotStartedReason
		if reason == "" {
			reason = fmt.Sprintf("refresh_window is %q.", refresh.Requested)
		}
		diags.AddWarning("Refresh not started",
			"The virtual dimensions are published, but no refresh started: "+reason+
				"\nThe next billing import computes them. Until then a query on a new dimension fails because it is not ready, and an edited dimension keeps its previous numbers.")
		return
	}
	if refresh.DowngradedFrom != "" {
		diags.AddWarning("Shorter refresh",
			fmt.Sprintf("The quota for %s is used up, so the refresh covers %s only.", refresh.DowngradedFrom, *refresh.Window))
	}
}

// Read empties the entry of each dimension that is not live as Terraform
// published it, so that the next apply publishes it again. The dimension
// resource cannot show that here: its content_sha256 is the same again by the
// time this resource is planned. A pending draft changes nothing live, so it
// is not a difference.
func (r *publishResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var state publishModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var published map[string]string
	resp.Diagnostics.Append(state.PublishedHashes.ElementsAs(ctx, &published, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	all, err := r.client.ListVirtualDimensions(ctx)
	if err != nil {
		addError("Unable to read the virtual dimensions", err, resp.Diagnostics.AddError)
		return
	}
	live := map[string]string{}
	for _, dimension := range all {
		live[dimension.Column] = ""
		if dimension.Live != nil {
			live[dimension.Column] = dimension.Live.DefinitionHash
		}
	}
	entries := state.VirtualDimensions.Elements()
	for column := range entries {
		if hash, exists := live[column]; !exists || hash != published[column] {
			entries[column] = types.StringValue("")
		}
	}
	state.VirtualDimensions = types.MapValueMust(types.StringType, entries)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Delete publishes nothing: the dimensions stay live.
func (r *publishResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}
