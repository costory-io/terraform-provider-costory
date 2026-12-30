package enrichment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

var refreshWindows = []string{"current_month", "last_3_months", "history", "skip"}

var (
	_ resource.Resource               = &publishResource{}
	_ resource.ResourceWithConfigure  = &publishResource{}
	_ resource.ResourceWithModifyPlan = &publishResource{}
)

const publishID = "enrichments"

type publishResource struct {
	client *costoryapi.Client
}

type publishResourceModel struct {
	ID              types.String `tfsdk:"id"`
	Enrichments     types.Map    `tfsdk:"enrichments"`
	Columns         types.Map    `tfsdk:"columns"`
	RefreshWindow   types.String `tfsdk:"refresh_window"`
	PublishedHashes types.Map    `tfsdk:"published_hashes"`
}

// NewPublishResource returns the resource that publishes enrichment drafts.
func NewPublishResource() resource.Resource {
	return &publishResource{}
}

func (r *publishResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = fmt.Sprintf("%s_enrichments_publish", req.ProviderTypeName)
}

func (r *publishResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Publishes the enrichment drafts written by `costory_enrichment`: Costory compiles the live set with these drafts applied, makes it live in one transaction, and starts the billing update. " +
			"A set that does not compile is refused with the pipeline's error and nothing changes. " +
			"Use one per organization. Destroying it publishes nothing; the enrichments stay live.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Always `enrichments`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"enrichments": schema.MapAttribute{
				Required:    true,
				ElementType: types.StringType,
				MarkdownDescription: "Enrichment name to `content_sha256`, usually `{ for e in costory_enrichment.all : e.name => e.content_sha256 }`. " +
					"Any change publishes the enrichments that changed. A name that leaves the map is removed before publishing, so its removal goes out in the same apply. " +
					"An enrichment changed or removed outside Terraform is published again. Other drafts are left alone.",
			},
			"columns": schema.MapAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: "The columns that the enrichments fill, usually `merge([for e in costory_enrichment.all : e.columns]...)`. " +
					"Use them from here in dashboards, alerts, budgets and team scopes, for example `costory_enrichments_publish.this.columns.owner_org`: " +
					"Terraform then publishes the enrichments first. A change here publishes nothing.",
			},
			"refresh_window": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "How far back the billing update goes. Pick the smallest window that covers the months you need to rewrite: each value except `skip` spends a shared quota with virtual dimension publishes (per organization per 30 days: 10 `current_month`, 5 `last_3_months`, 3 `history`). " +
					"`current_month` (from the 1st of the month of today minus 15 days) is the default when omitted, and the usual choice. " +
					"`last_3_months`: from the 1st of the month two months ago. " +
					"`history`: last 3 months now, older history tomorrow morning; over budget returns 400 `HISTORY_REFRESH_LIMIT` and publishes nothing. " +
					"`skip`: save the files and start no refresh. " +
					"It applies to the next publish: changing it alone recomputes nothing.",
				Validators: []validator.String{refreshWindowValidator{}},
			},
			"published_hashes": schema.MapAttribute{
				Computed:            true,
				ElementType:         types.StringType,
				MarkdownDescription: "Enrichment name to the hash of the document that is live since the last publish. Terraform uses it to find changes made outside Terraform.",
			},
		},
	}
}

func (r *publishResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *publishResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, state publishResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	// A state written before published_hashes existed has none. Planning them
	// makes the next apply publish what waits and record the hashes.
	hashes := types.MapUnknown(types.StringType)
	if !state.PublishedHashes.IsNull() && plan.Enrichments.Equal(state.Enrichments) {
		hashes = state.PublishedHashes
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("published_hashes"), hashes)...)
}

func (r *publishResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}
	var plan publishResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.publish(ctx, &plan, publishResourceModel{}, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read empties the entry of each enrichment that is not live as Terraform
// published it, so that the next apply publishes it again. The enrichment
// resource cannot show that here: its content_sha256 is the same again by the
// time this resource is planned. A pending draft changes nothing live, so it is
// not a difference.
func (r *publishResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}
	var state publishResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	// Without hashes there is nothing to compare: the plan asks for them.
	if resp.Diagnostics.HasError() || state.PublishedHashes.IsNull() {
		return
	}
	var published map[string]string
	resp.Diagnostics.Append(state.PublishedHashes.ElementsAs(ctx, &published, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	entries := state.Enrichments.Elements()
	for name := range entries {
		hash, err := r.liveHash(ctx, name)
		if err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
			resp.Diagnostics.AddError("Unable to read enrichment "+name, err.Error())
			return
		}
		if err != nil || hash != published[name] {
			entries[name] = types.StringValue("")
		}
	}
	state.Enrichments = types.MapValueMust(types.StringType, entries)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// liveHash hashes the live document as the API returns it, so the way a file is
// written makes no difference.
func (r *publishResource) liveHash(ctx context.Context, name string) (string, error) {
	document, err := r.client.GetEnrichment(ctx, name)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(comparableDocument(document))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func (r *publishResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}
	var plan, state publishResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Known hashes mean that only columns or refresh_window changed.
	if plan.PublishedHashes.IsUnknown() {
		r.publish(ctx, &plan, state, &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *publishResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

// publish drafts the removal of names that left the map, then publishes the
// removals and the enrichments that need it, and records what is live.
// Terraform updates this resource before it destroys the enrichments it no
// longer references, so their own Delete would come after the publish.
//
// A colleague may have a draft on an enrichment of the map. It must not go live,
// and must never be recorded as the version of Terraform: a later restore would
// then stop at the draft. So what this apply saved decides:
//   - saved: the draft is the file. Publish it and record it.
//   - not saved, after an upgrade: the enrichment resource found the file live.
//     Record it, publish nothing.
//   - not saved, but the entry changed: the draft may come from an earlier apply
//     or another provider configuration, or be someone else's. Publish it. If a
//     draft went live, leave the hash out, so the next plan checks it.
func (r *publishResource) publish(ctx context.Context, plan *publishResourceModel, state publishResourceModel, diagnostics *diag.Diagnostics) {
	before, after, hashes := map[string]string{}, map[string]string{}, map[string]string{}
	diagnostics.Append(plan.Enrichments.ElementsAs(ctx, &after, false)...)
	if !state.Enrichments.IsNull() {
		diagnostics.Append(state.Enrichments.ElementsAs(ctx, &before, false)...)
	}
	if !state.PublishedHashes.IsNull() {
		diagnostics.Append(state.PublishedHashes.ElementsAs(ctx, &hashes, false)...)
	}
	if diagnostics.HasError() {
		return
	}
	upgraded := !state.Enrichments.IsNull() && state.PublishedHashes.IsNull()
	unsaved := map[string]bool{}
	var publish, record []string
	for _, name := range slices.Sorted(maps.Keys(after)) {
		previous, known := before[name]
		saved := r.client.EnrichmentSaved(name)
		changed := !known || previous != after[name]
		if saved || changed {
			publish = append(publish, name)
			unsaved[name] = !saved
		}
		if saved || changed || upgraded {
			record = append(record, name)
		}
	}
	removed := removedNames(before, after)
	var live []string // what the publish changed
	if names := slices.Concat(publish, removed); len(names) > 0 {
		result := r.publishNames(ctx, names, removed, plan.RefreshWindow.ValueString(), diagnostics)
		if diagnostics.HasError() {
			return
		}
		if result != nil {
			live = slices.Concat(result.Changes.Added, result.Changes.Changed, result.Changes.Removed)
		}
	}

	for _, name := range removed {
		delete(hashes, name)
	}
	for _, name := range record {
		delete(hashes, name)
		if unsaved[name] && slices.Contains(live, name) {
			continue
		}
		hash, err := r.liveHash(ctx, name)
		if err != nil {
			// The publish is done, so this is not an error. Without a hash, the
			// next plan shows the enrichment again.
			diagnostics.AddWarning(
				"Unable to read enrichment "+name+" after the publish",
				"The next apply checks it again. "+err.Error(),
			)
			continue
		}
		hashes[name] = hash
	}
	values := map[string]attr.Value{}
	for name, hash := range hashes {
		values[name] = types.StringValue(hash)
	}
	plan.ID = types.StringValue(publishID)
	plan.PublishedHashes = types.MapValueMust(types.StringType, values)
}

func (r *publishResource) publishNames(ctx context.Context, names, removed []string, refreshWindow string, diagnostics *diag.Diagnostics) *costoryapi.EnrichmentPublishResult {
	for _, name := range removed {
		if err := r.client.DeleteEnrichment(ctx, name); err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
			diagnostics.AddError("Unable to remove enrichment "+name, err.Error())
			return nil
		}
	}
	result, err := r.client.PublishEnrichments(ctx, refreshWindow, names)
	if err != nil {
		addPublishError(diagnostics, err)
		return nil
	}
	if result == nil || result.WorkflowStarted || result.WorkflowError == "" {
		return result
	}
	diagnostics.AddWarning(
		"Billing update not started",
		fmt.Sprintf("The enrichments are live (%s); the next billing run applies them. %s", changeSummary(result.Changes), result.WorkflowError),
	)
	return result
}

func removedNames(before, after map[string]string) []string {
	var removed []string
	for name := range before {
		if _, ok := after[name]; !ok {
			removed = append(removed, name)
		}
	}
	sort.Strings(removed)
	return removed
}

func changeSummary(changes costoryapi.EnrichmentChanges) string {
	parts := []string{}
	for _, part := range []struct {
		sign  string
		names []string
	}{{"+", changes.Added}, {"~", changes.Changed}, {"-", changes.Removed}} {
		for _, name := range part.names {
			parts = append(parts, part.sign+name)
		}
	}
	return strings.Join(parts, " ")
}

func addPublishError(diagnostics *diag.Diagnostics, err error) {
	var statusErr *costoryapi.StatusError
	if errors.As(err, &statusErr) && len(statusErr.Errors) > 0 {
		title := "Unable to publish enrichments"
		if statusErr.Status == http.StatusConflict {
			title = "Enrichment drafts changed while publishing"
		} else if statusErr.Status == http.StatusBadRequest {
			title = "Enrichments do not compile"
			for _, message := range statusErr.Errors {
				if strings.Contains(message, "HISTORY_REFRESH_LIMIT") {
					title = "Unable to publish enrichments"
					break
				}
			}
		}
		for _, message := range statusErr.Errors {
			diagnostics.AddError(title, message)
		}
		return
	}
	diagnostics.AddError("Unable to publish enrichments", err.Error())
}

type refreshWindowValidator struct{}

func (refreshWindowValidator) Description(context.Context) string {
	return "one of: " + strings.Join(refreshWindows, ", ")
}

func (v refreshWindowValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (refreshWindowValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	for _, allowed := range refreshWindows {
		if value == allowed {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(
		req.Path,
		"Invalid refresh_window",
		fmt.Sprintf("refresh_window must be one of: %s. Got %q.", strings.Join(refreshWindows, ", "), value),
	)
}
