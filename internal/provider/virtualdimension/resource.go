package virtualdimension

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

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
	_ resource.Resource                = &dimensionResource{}
	_ resource.ResourceWithConfigure   = &dimensionResource{}
	_ resource.ResourceWithImportState = &dimensionResource{}
	_ resource.ResourceWithModifyPlan  = &dimensionResource{}
)

// Terraform destroys the instances of one resource at the same time. A
// dimension that another one uses is retried while that other one is deleted.
var (
	deleteRetryFor   = 30 * time.Second
	deleteRetryEvery = time.Second
)

// usedOnlyByDimensions is how the API starts the list of users when it only
// holds virtual dimensions.
const usedOnlyByDimensions = "It is used by virtual dimension(s):"

type dimensionResource struct {
	client *costoryapi.Client
}

type dimensionModel struct {
	ID             types.String `tfsdk:"id"`
	Content        types.String `tfsdk:"content"`
	TagIDs         types.Set    `tfsdk:"tag_ids"`
	Column         types.String `tfsdk:"column"`
	ContentSHA256  types.String `tfsdk:"content_sha256"`
	DefinitionHash types.String `tfsdk:"definition_hash"`
}

// NewResource returns the costory_virtual_dimension resource.
func NewResource() resource.Resource {
	return &dimensionResource{}
}

func (r *dimensionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_virtual_dimension"
}

func (r *dimensionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages one Costory virtual dimension from a YAML file. " +
			"Applying saves the file as a draft; `costory_virtual_dimensions_publish` makes the drafts live. " +
			"The plan checks the file, so a mistake shows before anything is saved. " +
			"Destroying it deletes the dimension, and is refused while something else uses it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "ID of the virtual dimension.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"content": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The virtual dimension as YAML, usually `file(\"${path.module}/dimensions/product.yaml\")`. " +
					"The plan shows the changed lines. See the format below.",
			},
			"tag_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: "IDs of the tags on the virtual dimension. They apply at once, without a publish. " +
					"When never set, Terraform leaves the tags alone. Removing it after it was set removes the tags.",
			},
			"column": schema.StringAttribute{
				Computed: true,
				MarkdownDescription: "Column of the virtual dimension, for example `virtual_product`. It is made from the `name` of the file at creation and never changes afterwards, so a new name breaks nothing. Known during the plan. " +
					"In other resources use `columns` of `costory_virtual_dimensions_publish` instead, so that the dimension is published first.",
			},
			"content_sha256": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "SHA-256 of `content`, empty when the dimension in Costory differs from it. Pass it to `costory_virtual_dimensions_publish`.",
			},
			"definition_hash": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Hash that Costory gives to the definition. It does not change with comments or spacing.",
			},
		},
	}
}

func (r *dimensionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req, resp)
}

func clientFrom(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *costoryapi.Client {
	if req.ProviderData == nil {
		return nil
	}
	client, ok := req.ProviderData.(*costoryapi.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected resource configure type",
			fmt.Sprintf("Expected *costoryapi.Client, got: %T. This is always a provider implementation bug.", req.ProviderData),
		)
	}
	return client
}

func (r *dimensionResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, state dimensionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	exists := !req.State.Raw.IsNull()
	if exists {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	plan.Column = types.StringUnknown()
	if exists {
		plan.Column = state.Column
	}
	if plan.Content.IsUnknown() {
		plan.ContentSHA256 = types.StringUnknown()
		plan.DefinitionHash = types.StringUnknown()
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
		return
	}

	invalid := func(summary, detail string) {
		resp.Diagnostics.AddAttributeError(path.Root("content"), summary, detail)
	}
	document, name, err := parseContent(plan.Content.ValueString())
	if err != nil {
		invalid("Invalid virtual dimension", err.Error())
		return
	}
	if !exists {
		column, err := columnForName(name)
		if err != nil {
			invalid("Invalid virtual dimension", err.Error())
			return
		}
		plan.Column = types.StringValue(column)
	}
	plan.ContentSHA256 = types.StringValue(hashContent(plan.Content.ValueString()))
	plan.DefinitionHash = types.StringUnknown()
	contentChanged := !plan.ContentSHA256.Equal(state.ContentSHA256)
	if !contentChanged {
		plan.DefinitionHash = state.DefinitionHash
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)

	// With nothing to save there is nothing to check. A draft that a colleague
	// started in the app must not fail the plan then.
	if r.client == nil || (!contentChanged && plan.TagIDs.Equal(state.TagIDs)) {
		return
	}
	unknownColumns, err := r.client.ValidateVirtualDimension(ctx, state.Column.ValueString(), document)
	if errors.Is(err, costoryapi.ErrVirtualDimensionsUnsupported) {
		return // The apply reports it, so a plan can run before the API is released.
	}
	if err != nil {
		addError("Invalid virtual dimension", err, invalid)
		return
	}
	if len(unknownColumns) > 0 {
		resp.Diagnostics.AddAttributeWarning(path.Root("content"), "Unknown columns",
			fmt.Sprintf("%s uses columns that do not exist yet: %s. The publish refuses them, unless the same change creates them.",
				plan.Column.ValueString(), strings.Join(unknownColumns, ", ")))
	}
}

func (r *dimensionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var plan dimensionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	write, diags := plan.write(ctx, types.SetNull(types.StringType))
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	created, err := r.client.CreateVirtualDimension(ctx, write)
	if err != nil {
		addError("Unable to create the virtual dimension", err, resp.Diagnostics.AddError)
		return
	}
	plan.saved(created, write)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *dimensionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var plan, state dimensionModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	write, diags := plan.write(ctx, state.TagIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	updated, err := r.client.UpdateVirtualDimension(ctx, state.Column.ValueString(), write)
	if err != nil {
		addError("Unable to save the virtual dimension", err, resp.Diagnostics.AddError)
		return
	}
	plan.saved(updated, write)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// write builds the request. Tags are left out when Terraform never managed
// them, and emptied when they leave the configuration.
func (m dimensionModel) write(ctx context.Context, stateTags types.Set) (costoryapi.VirtualDimensionWrite, diag.Diagnostics) {
	var diags diag.Diagnostics
	document, _, err := parseContent(m.Content.ValueString())
	if err != nil {
		diags.AddAttributeError(path.Root("content"), "Invalid virtual dimension", err.Error())
	}
	write := costoryapi.VirtualDimensionWrite{Document: document, ContentSHA256: hashContent(m.Content.ValueString())}
	if !m.TagIDs.IsNull() || !stateTags.IsNull() {
		ids := []string{}
		if !m.TagIDs.IsNull() {
			diags.Append(m.TagIDs.ElementsAs(ctx, &ids, false)...)
		}
		write.TagIDs = &ids
	}
	return write, diags
}

func (m *dimensionModel) saved(dimension costoryapi.VirtualDimension, write costoryapi.VirtualDimensionWrite) {
	m.ID = types.StringValue(dimension.ID)
	m.Column = types.StringValue(dimension.Column)
	m.ContentSHA256 = types.StringValue(write.ContentSHA256)
	// A change of tags alone keeps the planned hash.
	if m.DefinitionHash.IsUnknown() {
		m.DefinitionHash = types.StringValue(dimension.DefinitionHash)
	}
}

func (r *dimensionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var state dimensionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// ImportState only sets the ID.
	isImport := state.Content.IsNull()
	key := state.Column.ValueString()
	if isImport {
		key = state.ID.ValueString()
	}

	current, err := r.read(ctx, key, isImport)
	if errors.Is(err, costoryapi.ErrNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addError("Unable to read the virtual dimension", err, resp.Diagnostics.AddError)
		return
	}

	if isImport {
		state.Content = types.StringValue(current.YAML)
		state.ContentSHA256 = types.StringValue(hashContent(current.YAML))
		state.DefinitionHash = types.StringValue(currentHash(current))
	} else {
		sha := hashContent(state.Content.ValueString())
		if !inSync(current, state.DefinitionHash.ValueString(), sha) {
			sha = ""
		}
		state.ContentSHA256 = types.StringValue(sha)
	}
	state.ID = types.StringValue(current.ID)
	state.Column = types.StringValue(current.Column)
	// Tags stay unmanaged until the configuration sets them. An import loads
	// them so the first plan shows them.
	if !state.TagIDs.IsNull() || (isImport && len(current.TagIDs) > 0) {
		tags, diags := types.SetValueFrom(ctx, types.StringType, append([]string{}, current.TagIDs...))
		resp.Diagnostics.Append(diags...)
		state.TagIDs = tags
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// read gets one dimension. An edit in the app can give it rules that YAML cannot
// express. The list still returns it, so the next apply can put the file back.
func (r *dimensionResource) read(ctx context.Context, key string, isImport bool) (costoryapi.VirtualDimension, error) {
	current, err := r.client.GetVirtualDimension(ctx, key)
	var statusErr *costoryapi.StatusError
	if isImport || !errors.As(err, &statusErr) || statusErr.Code != costoryapi.VirtualDimensionNotExportable {
		return current, err
	}
	all, err := r.client.ListVirtualDimensions(ctx)
	if err != nil {
		return current, err
	}
	index := slices.IndexFunc(all, func(dimension costoryapi.VirtualDimension) bool { return dimension.Column == key })
	if index < 0 {
		return current, costoryapi.ErrNotFound
	}
	return all[index], nil
}

// inSync tells whether Costory holds the file: it is live, or it is the draft
// that waits for a publish. A draft that another state wrote is a difference:
// the publish refuses it until this file replaces it.
func inSync(current costoryapi.VirtualDimension, definitionHash, sha string) bool {
	if draft := current.Draft; draft != nil && draft.ContentSHA256 != nil {
		return *draft.ContentSHA256 == sha
	}
	return current.Live != nil && current.Live.DefinitionHash == definitionHash
}

func currentHash(current costoryapi.VirtualDimension) string {
	switch {
	case current.Live != nil:
		return current.Live.DefinitionHash
	case current.Draft != nil:
		return current.Draft.DefinitionHash
	}
	return ""
}

func (r *dimensionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !configured(r.client, &resp.Diagnostics) {
		return
	}
	var state dimensionModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	giveUp := time.Now().Add(deleteRetryFor)
	for {
		err := r.client.DeleteVirtualDimension(ctx, state.Column.ValueString())
		if err == nil || errors.Is(err, costoryapi.ErrNotFound) {
			return
		}
		if !usedByDimensions(err) || time.Now().After(giveUp) {
			addError("Unable to delete the virtual dimension", err, func(summary, detail string) {
				if usedByDimensions(err) {
					detail += " A change that stops using it counts once it is published: apply that change first, then delete this dimension."
				}
				resp.Diagnostics.AddError(summary, detail)
			})
			return
		}
		select {
		case <-ctx.Done():
			resp.Diagnostics.AddError("Unable to delete the virtual dimension", ctx.Err().Error())
			return
		case <-time.After(deleteRetryEvery):
		}
	}
}

// usedByDimensions tells whether only virtual dimensions block the deletion.
func usedByDimensions(err error) bool {
	var statusErr *costoryapi.StatusError
	return errors.As(err, &statusErr) && statusErr.Code == costoryapi.VirtualDimensionInUse &&
		strings.Contains(err.Error(), usedOnlyByDimensions)
}

func (r *dimensionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
