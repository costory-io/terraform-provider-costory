package budget

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/access"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

const (
	maxBudgetLines      = 500
	budgetMonthsPerYear = 12
	minBudgetNameLen    = 3
)

var accessObject = access.Object{Kind: costoryapi.AccessResourceBudget, Noun: "budget"}

var (
	startMonthPattern = regexp.MustCompile(`^(\d{4})-(0[1-9]|1[0-2])$`)

	validBudgetCurrencies = map[string]bool{
		"USD": true,
		"EUR": true,
		"GBP": true,
		"CNY": true,
		"KRW": true,
	}
)

var (
	_ resource.Resource                   = &budgetResource{}
	_ resource.ResourceWithConfigure      = &budgetResource{}
	_ resource.ResourceWithImportState    = &budgetResource{}
	_ resource.ResourceWithValidateConfig = &budgetResource{}
	_ resource.ResourceWithModifyPlan     = &budgetResource{}
)

var budgetLineAttrTypes = map[string]attr.Type{
	"owner_email": types.StringType,
	"owner_id":    types.StringType,
	"monthly":     types.ListType{ElemType: types.Int64Type},
}

var budgetLineObjectType = types.ObjectType{AttrTypes: budgetLineAttrTypes}

var budgetVersionAttrTypes = map[string]attr.Type{
	"status": types.StringType,
	"filter": types.StringType,
	"lines":  types.MapType{ElemType: budgetLineObjectType},
}

var budgetVersionObjectType = types.ObjectType{AttrTypes: budgetVersionAttrTypes}

type budgetResource struct {
	client *costoryapi.Client
}

type budgetResourceModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	GroupBy        types.String `tfsdk:"group_by"`
	StartMonth     types.String `tfsdk:"start_month"`
	Currency       types.String `tfsdk:"currency"`
	CostType       types.String `tfsdk:"cost_type"`
	ExcludedValues types.Set    `tfsdk:"excluded_values"`
	TagIDs         types.Set    `tfsdk:"tag_ids"`
	Access         types.Object `tfsdk:"access"`
	Versions       types.Map    `tfsdk:"versions"`
	VersionIDs     types.Map    `tfsdk:"version_ids"`
}

type budgetVersionModel struct {
	Status types.String `tfsdk:"status"`
	Filter types.String `tfsdk:"filter"`
	Lines  types.Map    `tfsdk:"lines"`
}

type budgetLineModel struct {
	OwnerEmail types.String `tfsdk:"owner_email"`
	OwnerID    types.String `tfsdk:"owner_id"`
	Monthly    types.List   `tfsdk:"monthly"`
}

// NewResource returns the costory_budget resource.
func NewResource() resource.Resource {
	return &budgetResource{}
}

func (r *budgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = fmt.Sprintf("%s_budget", req.ProviderTypeName)
}

func (r *budgetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Costory budget family and its Terraform-tracked versions. " +
			"Versions created outside Terraform (for example in the Costory UI) are left untouched; " +
			"edits made in the UI to versions managed by Terraform are overwritten on the next apply.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Budget family ID (`parentBudgetId`).",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Display name of the budget (minimum 3 characters). Applied to every managed version.",
			},
			"group_by": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Split column used to break down budget lines (for example `budget_line`, `virtual_team`, or `cos_service_name`). Changing this replaces the budget.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"start_month": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "First month of the 12-month budget in `YYYY-MM` format (`01` to `12`). Changing this replaces the budget.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"currency": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("USD"),
				MarkdownDescription: "Budget currency (`USD`, `EUR`, `GBP`, `CNY`, `KRW`). Defaults to `USD`. Changing this replaces the budget.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"cost_type": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("cost"),
				MarkdownDescription: "Cost metric (`cost`, `effective_cost`, `list_cost`, `contracted_cost`, `unblended_cost`, `net_unblended_cost`, `amortized_cost`, `net_amortized_cost`, `cost_without_promotions`). Defaults to `cost`.",
			},
			"excluded_values": schema.SetAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				MarkdownDescription: "Split-column values excluded from the budget (for example `Unlabelled`). Applied to every managed version.",
			},
			"tag_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: "IDs of the tags on the budget. Applied to every version, including versions created outside Terraform. " +
					"When never set, Terraform leaves the budget's tags alone. Removing it after it was set removes the tags.",
			},
			"access": accessObject.Attribute("It covers every version. "),
			"versions": schema.MapNestedAttribute{
				Required:            true,
				MarkdownDescription: "Budget versions keyed by `versionName`. Must contain at least one entry. Renaming a key creates a new version (with new line IDs) and deletes the old one.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"status": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Version status. One of: `DRAFT`, `VALIDATED`.",
						},
						"filter": schema.StringAttribute{
							Optional: true,
							MarkdownDescription: "Cost filter as a CEL expression, for example `cos_provider == \"GCP\"`. Only matching costs count as actual spend. " +
								"Omit it to track all costs. Removing it removes the filter, including one set in the Costory UI.",
							Validators: []validator.String{validate.NotBlank()},
						},
						"lines": schema.MapNestedAttribute{
							Required:            true,
							MarkdownDescription: "Budget lines keyed by line value (the split-column value, sent as `value`). At most 500 entries per version.",
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"owner_email": schema.StringAttribute{
										Optional:            true,
										MarkdownDescription: "Line owner email (matched case-insensitively). Mutually exclusive with `owner_id`. Members resolve to a user; others are stored until they join.",
										Validators:          []validator.String{nonEmptyStringValidator{}},
									},
									"owner_id": schema.StringAttribute{
										Optional:            true,
										MarkdownDescription: "Organization member user ID. Mutually exclusive with `owner_email`.",
										Validators:          []validator.String{nonEmptyStringValidator{}},
									},
									"monthly": schema.ListAttribute{
										ElementType:         types.Int64Type,
										Required:            true,
										MarkdownDescription: "Exactly 12 monthly integer amounts starting at `start_month`.",
									},
								},
							},
						},
					},
				},
			},
			"version_ids": schema.MapAttribute{
				ElementType:         types.StringType,
				Computed:            true,
				MarkdownDescription: "Map from each managed version name to its Costory `versionId`.",
			},
		},
	}
}

func (r *budgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *budgetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config budgetResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.Name.IsNull() && !config.Name.IsUnknown() {
		if utf8.RuneCountInString(config.Name.ValueString()) < minBudgetNameLen {
			resp.Diagnostics.AddAttributeError(
				path.Root("name"),
				"Invalid budget name",
				fmt.Sprintf("name must be at least %d characters long.", minBudgetNameLen),
			)
		}
	}

	if !config.StartMonth.IsNull() && !config.StartMonth.IsUnknown() {
		if _, _, err := parseStartMonth(config.StartMonth.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(
				path.Root("start_month"),
				"Invalid start_month",
				err.Error(),
			)
		}
	}

	if !config.Currency.IsNull() && !config.Currency.IsUnknown() {
		currency := config.Currency.ValueString()
		if !validBudgetCurrencies[currency] {
			resp.Diagnostics.AddAttributeError(
				path.Root("currency"),
				"Invalid budget currency",
				fmt.Sprintf("currency must be one of USD, EUR, GBP, CNY, or KRW, got %q.", currency),
			)
		}
	}

	if !config.CostType.IsNull() && !config.CostType.IsUnknown() {
		costType := config.CostType.ValueString()
		if !validate.IsCostType(costType) {
			resp.Diagnostics.AddAttributeError(
				path.Root("cost_type"),
				"Invalid budget cost_type",
				fmt.Sprintf("cost_type %q is not a supported Costory cost metric.", costType),
			)
		}
	}

	if config.Versions.IsUnknown() {
		return
	}
	if config.Versions.IsNull() || len(config.Versions.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("versions"),
			"Missing budget versions",
			"versions must contain at least one entry.",
		)
		return
	}

	for versionKey, versionVal := range config.Versions.Elements() {
		versionObj, ok := versionVal.(types.Object)
		if !ok || versionObj.IsNull() || versionObj.IsUnknown() {
			continue
		}
		versionPath := path.Root("versions").AtMapKey(versionKey)
		attrs := versionObj.Attributes()

		if statusVal, ok := attrs["status"].(types.String); ok && !statusVal.IsNull() && !statusVal.IsUnknown() {
			status := statusVal.ValueString()
			if status != "DRAFT" && status != "VALIDATED" {
				resp.Diagnostics.AddAttributeError(
					versionPath.AtName("status"),
					"Invalid budget version status",
					fmt.Sprintf("status must be DRAFT or VALIDATED, got %q.", status),
				)
			}
		}

		linesVal, ok := attrs["lines"].(types.Map)
		if !ok || linesVal.IsNull() || linesVal.IsUnknown() {
			continue
		}
		if len(linesVal.Elements()) > maxBudgetLines {
			resp.Diagnostics.AddAttributeError(
				versionPath.AtName("lines"),
				"Too many budget lines",
				fmt.Sprintf("A budget version can contain at most %d lines, got %d.", maxBudgetLines, len(linesVal.Elements())),
			)
		}

		for lineKey, lineVal := range linesVal.Elements() {
			lineObj, ok := lineVal.(types.Object)
			if !ok || lineObj.IsNull() || lineObj.IsUnknown() {
				continue
			}
			linePath := versionPath.AtName("lines").AtMapKey(lineKey)
			lineAttrs := lineObj.Attributes()

			if monthlyVal, ok := lineAttrs["monthly"].(types.List); ok && !monthlyVal.IsNull() && !monthlyVal.IsUnknown() {
				if len(monthlyVal.Elements()) != budgetMonthsPerYear {
					resp.Diagnostics.AddAttributeError(
						linePath.AtName("monthly"),
						"Invalid monthly allocations",
						fmt.Sprintf("monthly must contain exactly %d integer amounts, got %d.", budgetMonthsPerYear, len(monthlyVal.Elements())),
					)
				}
			}

			ownerEmail, _ := lineAttrs["owner_email"].(types.String)
			ownerID, _ := lineAttrs["owner_id"].(types.String)
			hasEmail := !ownerEmail.IsNull() && !ownerEmail.IsUnknown() && ownerEmail.ValueString() != ""
			hasID := !ownerID.IsNull() && !ownerID.IsUnknown() && ownerID.ValueString() != ""
			if hasEmail && hasID {
				resp.Diagnostics.AddAttributeError(
					linePath.AtName("owner_email"),
					"Conflicting line owners",
					"Set at most one of owner_email or owner_id on a budget line, not both.",
				)
			}
		}
	}
}

func (r *budgetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Skip destroy, create, or replace plans.
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || len(resp.RequiresReplace) > 0 {
		return
	}

	var plan, state budgetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.ID.IsUnknown() ||
		!plan.GroupBy.Equal(state.GroupBy) ||
		!plan.StartMonth.Equal(state.StartMonth) ||
		!plan.Currency.Equal(state.Currency) {
		return
	}

	if plan.Versions.IsNull() || plan.Versions.IsUnknown() || state.VersionIDs.IsNull() || state.VersionIDs.IsUnknown() {
		return
	}

	stateVersionIDs := map[string]string{}
	resp.Diagnostics.Append(state.VersionIDs.ElementsAs(ctx, &stateVersionIDs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	planElements := plan.Versions.Elements()
	nextVersionIDs := make(map[string]attr.Value, len(planElements))
	for versionKey := range planElements {
		if id, ok := stateVersionIDs[versionKey]; ok && id != "" {
			nextVersionIDs[versionKey] = types.StringValue(id)
		} else {
			nextVersionIDs[versionKey] = types.StringUnknown()
		}
	}

	versionIDsMap, diags := types.MapValue(types.StringType, nextVersionIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	plan.VersionIDs = versionIDsMap
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
}

func (r *budgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var plan budgetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	year, month, err := parseStartMonth(plan.StartMonth.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("start_month"), "Invalid start_month", err.Error())
		return
	}

	excludedValues, diags := extractStringSet(ctx, plan.ExcludedValues)
	resp.Diagnostics.Append(diags...)
	tagIDs, diags := extractOptionalStringSet(ctx, plan.TagIDs)
	resp.Diagnostics.Append(diags...)
	planVersions, diags := extractBudgetVersions(ctx, plan.Versions)
	resp.Diagnostics.Append(diags...)
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A new budget is open to the organization until its access is set, so a
	// key that cannot set it must not create the budget.
	if planAccess != nil {
		if err := accessObject.Check(ctx, r.client); err != nil {
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	// Partial states leave access out until it is applied.
	partial := plan
	partial.Access = types.ObjectNull(access.AttrTypes)

	filters := versionFilters{}
	defer func() {
		if len(filters) > 0 {
			resp.Diagnostics.Append(filters.save(ctx, resp.Private)...)
		}
	}()

	versionNames := sortedMapKeys(planVersions)
	createdVersionIDs := make(map[string]string, len(versionNames))
	createdVersions := make(map[string]budgetVersionModel, len(versionNames))
	parentBudgetID := ""

	for _, versionName := range versionNames {
		lines, lineDiags := budgetLineInputsFromModel(ctx, planVersions[versionName].Lines)
		resp.Diagnostics.Append(lineDiags...)
		if resp.Diagnostics.HasError() {
			r.persistPartialState(ctx, partial, parentBudgetID, createdVersions, createdVersionIDs, &resp.State, &resp.Diagnostics)
			return
		}

		created, err := r.client.CreateBudgetVersion(ctx, costoryapi.BudgetVersionCreateRequest{
			ParentBudgetID: parentBudgetID,
			Name:           plan.Name.ValueString(),
			VersionName:    versionName,
			Status:         planVersions[versionName].Status.ValueString(),
			GroupBy:        plan.GroupBy.ValueString(),
			Year:           year,
			Month:          month,
			Currency:       plan.Currency.ValueString(),
			CostType:       plan.CostType.ValueString(),
			ExcludedValues: excludedValues,
			FilterCel:      planVersions[versionName].Filter.ValueString(),
			TagIDs:         tagIDs,
			Lines:          lines,
		})
		if err != nil {
			r.persistPartialState(ctx, partial, parentBudgetID, createdVersions, createdVersionIDs, &resp.State, &resp.Diagnostics)
			resp.Diagnostics.AddError("Unable to create budget version "+versionName, err.Error())
			return
		}

		if parentBudgetID == "" {
			parentBudgetID = created.ParentBudgetID
		}
		createdVersionIDs[versionName] = created.VersionID
		saved, ok := savedVersion(planVersions[versionName], created.FilterCel)
		createdVersions[versionName] = saved
		if !ok {
			r.persistPartialState(ctx, partial, parentBudgetID, createdVersions, createdVersionIDs, &resp.State, &resp.Diagnostics)
			addFilterNotSavedError(&resp.Diagnostics, versionName)
			return
		}
		filters.set(created.VersionID, created.FilterCel)
	}

	if planAccess != nil {
		if err := accessObject.Set(ctx, r.client, parentBudgetID, *planAccess); err != nil {
			r.persistPartialState(ctx, partial, parentBudgetID, createdVersions, createdVersionIDs, &resp.State, &resp.Diagnostics)
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	plan.ID = types.StringValue(parentBudgetID)
	versionIDsMap, diags := stringMapValue(createdVersionIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.VersionIDs = versionIDsMap
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *budgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var state budgetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	detail, err := r.client.GetBudget(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read budget", err.Error())
		return
	}

	stateVersionIDs := map[string]string{}
	if !state.VersionIDs.IsNull() && !state.VersionIDs.IsUnknown() {
		resp.Diagnostics.Append(state.VersionIDs.ElementsAs(ctx, &stateVersionIDs, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	priorVersions := map[string]budgetVersionModel{}
	if !state.Versions.IsNull() && !state.Versions.IsUnknown() {
		var diags diag.Diagnostics
		priorVersions, diags = extractBudgetVersions(ctx, state.Versions)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	priorTagIDs, diags := extractOptionalStringSet(ctx, state.TagIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	hasPriorTagIDs := priorTagIDs != nil

	priorExcluded := []string{}
	hasPriorExcluded := !state.ExcludedValues.IsNull() && !state.ExcludedValues.IsUnknown()
	if hasPriorExcluded {
		var diags diag.Diagnostics
		priorExcluded, diags = extractStringSet(ctx, state.ExcludedValues)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	priorFilters, diags := readVersionFilters(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	nextFilters := versionFilters{}

	byVersionID := make(map[string]costoryapi.BudgetVersionDetail, len(detail.Versions))
	for _, v := range detail.Versions {
		byVersionID[v.VersionID] = v
	}

	nextVersions := map[string]budgetVersionModel{}
	nextVersionIDs := map[string]string{}
	var managedInServerOrder []costoryapi.BudgetVersionDetail

	// ImportState only sets id and leaves version_ids null. Normal state always
	// stores a non-null map (even if empty when all managed versions were deleted
	// out-of-band), so checking IsNull() prevents a subsequent refresh from
	// misclassifying an emptied budget as an import and adopting UI-created versions.
	isImport := state.VersionIDs.IsNull()
	if !isImport {
		trackedIDs := make(map[string]bool, len(stateVersionIDs))
		for _, id := range stateVersionIDs {
			trackedIDs[id] = true
		}
		for _, v := range detail.Versions {
			if trackedIDs[v.VersionID] {
				managedInServerOrder = append(managedInServerOrder, v)
			}
		}

		for _, key := range sortedMapKeys(stateVersionIDs) {
			versionID := stateVersionIDs[key]
			serverVersion, ok := byVersionID[versionID]
			if !ok {
				// Deleted out-of-band: drop from state so Terraform plans recreating it.
				continue
			}

			var priorLines map[string]budgetLineModel
			if priorVersion, hasPrior := priorVersions[key]; hasPrior && !priorVersion.Lines.IsNull() && !priorVersion.Lines.IsUnknown() {
				var diags diag.Diagnostics
				priorLines, diags = extractBudgetLines(ctx, priorVersion.Lines)
				resp.Diagnostics.Append(diags...)
				if resp.Diagnostics.HasError() {
					return
				}
			}

			versionModel, diags := budgetVersionModelFromAPI(serverVersion, priorLines)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			versionModel.Filter = priorFilters.reconcile(versionID, serverVersion.FilterCel, priorVersions[key].Filter)
			nextFilters.set(versionID, serverVersion.FilterCel)
			nextVersions[key] = versionModel
			nextVersionIDs[key] = versionID
		}
	} else {
		managedInServerOrder = detail.Versions
		nameCounts := make(map[string]int, len(detail.Versions))
		for _, v := range detail.Versions {
			if v.VersionName != "" {
				nameCounts[v.VersionName]++
			}
		}

		for _, v := range detail.Versions {
			key := v.VersionName
			if key == "" || nameCounts[key] > 1 {
				key = v.VersionID
			}
			if _, exists := nextVersions[key]; exists {
				key = v.VersionID
			}

			versionModel, diags := budgetVersionModelFromAPI(v, nil)
			resp.Diagnostics.Append(diags...)
			if resp.Diagnostics.HasError() {
				return
			}
			nextFilters.set(v.VersionID, v.FilterCel)
			nextVersions[key] = versionModel
			nextVersionIDs[key] = v.VersionID
		}
	}

	newest := detail.Versions[0]
	if len(managedInServerOrder) > 0 {
		newest = managedInServerOrder[0]
	}

	effectiveName := newest.Name
	effectiveCostType := defaultIfEmpty(newest.CostType, "cost")
	effectiveExcluded := newest.ExcludedValues
	effectiveTagIDs := newest.TagIDs

	if !isImport && len(managedInServerOrder) > 1 {
		if !state.Name.IsNull() && !state.Name.IsUnknown() && effectiveName == state.Name.ValueString() {
			for _, older := range managedInServerOrder[1:] {
				if older.Name != state.Name.ValueString() {
					effectiveName = older.Name
					break
				}
			}
		}

		if !state.CostType.IsNull() && !state.CostType.IsUnknown() && effectiveCostType == state.CostType.ValueString() {
			for _, older := range managedInServerOrder[1:] {
				olderCostType := defaultIfEmpty(older.CostType, "cost")
				if olderCostType != state.CostType.ValueString() {
					effectiveCostType = olderCostType
					break
				}
			}
		}

		if hasPriorExcluded && stringSetsEqual(effectiveExcluded, priorExcluded) {
			for _, older := range managedInServerOrder[1:] {
				if !stringSetsEqual(older.ExcludedValues, priorExcluded) {
					effectiveExcluded = older.ExcludedValues
					break
				}
			}
		}
	}

	// Tags belong to the whole budget, so versions created outside Terraform
	// count too.
	if hasPriorTagIDs && stringSetsEqual(effectiveTagIDs, priorTagIDs) {
		for _, version := range detail.Versions {
			if !stringSetsEqual(version.TagIDs, priorTagIDs) {
				effectiveTagIDs = version.TagIDs
				break
			}
		}
	}

	// Tags stay unmanaged until the configuration sets them. An import loads
	// them so the first plan shows them.
	if hasPriorTagIDs || (isImport && len(effectiveTagIDs) > 0) {
		tagIDsSet, diags := stringSetValue(effectiveTagIDs)
		resp.Diagnostics.Append(diags...)
		state.TagIDs = tagIDsSet
	}

	// Access works the same way.
	if detail.Access != nil && (isImport || !state.Access.IsNull()) {
		accessState, diags := access.Value(ctx, *detail.Access, state.Access)
		resp.Diagnostics.Append(diags...)
		state.Access = accessState
	}

	if newest.ParentBudgetID != "" {
		state.ID = types.StringValue(newest.ParentBudgetID)
	}
	state.Name = types.StringValue(effectiveName)
	state.GroupBy = types.StringValue(newest.GroupBy)
	state.StartMonth = types.StringValue(formatStartMonth(newest.Year, newest.StartMonth))
	state.Currency = types.StringValue(defaultIfEmpty(newest.Currency, "USD"))
	state.CostType = types.StringValue(effectiveCostType)

	excludedSet, diags := stringSetValue(effectiveExcluded)
	resp.Diagnostics.Append(diags...)
	versionsMap, diags := budgetVersionsMapValue(nextVersions)
	resp.Diagnostics.Append(diags...)
	versionIDsMap, diags := stringMapValue(nextVersionIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	state.ExcludedValues = excludedSet
	state.Versions = versionsMap
	state.VersionIDs = versionIDsMap

	if len(nextFilters) > 0 || len(priorFilters) > 0 {
		resp.Diagnostics.Append(nextFilters.save(ctx, resp.Private)...)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *budgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var plan, state budgetResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	year, month, err := parseStartMonth(plan.StartMonth.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("start_month"), "Invalid start_month", err.Error())
		return
	}

	planExcluded, diags := extractStringSet(ctx, plan.ExcludedValues)
	resp.Diagnostics.Append(diags...)
	stateExcluded, diags := extractStringSet(ctx, state.ExcludedValues)
	resp.Diagnostics.Append(diags...)
	planVersions, diags := extractBudgetVersions(ctx, plan.Versions)
	resp.Diagnostics.Append(diags...)
	stateVersions, diags := extractBudgetVersions(ctx, state.Versions)
	resp.Diagnostics.Append(diags...)
	stateVersionIDs := map[string]string{}
	if !state.VersionIDs.IsNull() && !state.VersionIDs.IsUnknown() {
		resp.Diagnostics.Append(state.VersionIDs.ElementsAs(ctx, &stateVersionIDs, false)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	planTagIDs, diags := extractOptionalStringSet(ctx, plan.TagIDs)
	resp.Diagnostics.Append(diags...)
	stateTagIDs, diags := extractOptionalStringSet(ctx, state.TagIDs)
	resp.Diagnostics.Append(diags...)
	planAccess, diags := access.Extract(ctx, plan.Access)
	resp.Diagnostics.Append(diags...)
	filters, diags := readVersionFilters(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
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
	hadFilters := len(filters) > 0
	defer func() {
		if hadFilters || len(filters) > 0 {
			resp.Diagnostics.Append(filters.save(ctx, resp.Private)...)
		}
	}()

	topLevelChanged := !plan.Name.Equal(state.Name) ||
		!plan.CostType.Equal(state.CostType) ||
		!stringSetsEqual(planExcluded, stateExcluded)

	var added, updated, removed []string
	for name := range planVersions {
		if _, exists := stateVersionIDs[name]; exists {
			updated = append(updated, name)
		} else {
			added = append(added, name)
		}
	}
	for name := range stateVersionIDs {
		if _, exists := planVersions[name]; !exists {
			removed = append(removed, name)
		}
	}
	sort.Strings(added)
	sort.Strings(updated)
	sort.Strings(removed)

	currentVersionIDs := make(map[string]string, len(stateVersionIDs)+len(added))
	for k, v := range stateVersionIDs {
		currentVersionIDs[k] = v
	}
	currentVersions := make(map[string]budgetVersionModel, len(stateVersions)+len(added))
	for k, v := range stateVersions {
		currentVersions[k] = v
	}

	budgetID := state.ID.ValueString()

	// Execute in order: Added -> Updated -> Removed (D12).
	for _, name := range added {
		lines, lineDiags := budgetLineInputsFromModel(ctx, planVersions[name].Lines)
		resp.Diagnostics.Append(lineDiags...)
		if resp.Diagnostics.HasError() {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			return
		}

		created, err := r.client.CreateBudgetVersion(ctx, costoryapi.BudgetVersionCreateRequest{
			ParentBudgetID: budgetID,
			Name:           plan.Name.ValueString(),
			VersionName:    name,
			Status:         planVersions[name].Status.ValueString(),
			GroupBy:        plan.GroupBy.ValueString(),
			Year:           year,
			Month:          month,
			Currency:       plan.Currency.ValueString(),
			CostType:       plan.CostType.ValueString(),
			ExcludedValues: planExcluded,
			FilterCel:      planVersions[name].Filter.ValueString(),
			TagIDs:         planTagIDs,
			Lines:          lines,
		})
		if err != nil {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			resp.Diagnostics.AddError("Unable to create budget version "+name, err.Error())
			return
		}
		currentVersionIDs[name] = created.VersionID
		saved, ok := savedVersion(planVersions[name], created.FilterCel)
		currentVersions[name] = saved
		if !ok {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			addFilterNotSavedError(&resp.Diagnostics, name)
			return
		}
		filters.set(created.VersionID, created.FilterCel)
	}

	for _, name := range updated {
		versionChanged := topLevelChanged
		if !versionChanged {
			prev, hasPrev := stateVersions[name]
			if !hasPrev || !budgetVersionsEqual(planVersions[name], prev) {
				versionChanged = true
			}
		}
		if !versionChanged {
			continue
		}

		lines, lineDiags := budgetLineInputsFromModel(ctx, planVersions[name].Lines)
		resp.Diagnostics.Append(lineDiags...)
		if resp.Diagnostics.HasError() {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			return
		}

		written, err := r.client.UpdateBudgetVersion(ctx, budgetID, currentVersionIDs[name], costoryapi.BudgetVersionUpdateRequest{
			Name:           plan.Name.ValueString(),
			VersionName:    name,
			Status:         planVersions[name].Status.ValueString(),
			GroupBy:        plan.GroupBy.ValueString(),
			CostType:       plan.CostType.ValueString(),
			ExcludedValues: planExcluded,
			FilterCel:      planVersions[name].Filter.ValueString(),
			Lines:          lines,
		})
		if err != nil {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			resp.Diagnostics.AddError("Unable to update budget version "+name, err.Error())
			return
		}
		saved, ok := savedVersion(planVersions[name], written.FilterCel)
		currentVersions[name] = saved
		if !ok {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			addFilterNotSavedError(&resp.Diagnostics, name)
			return
		}
		filters.set(currentVersionIDs[name], written.FilterCel)
	}

	for _, name := range removed {
		err := r.client.DeleteBudgetVersion(ctx, budgetID, currentVersionIDs[name])
		if err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			resp.Diagnostics.AddError("Unable to delete budget version "+name, err.Error())
			return
		}
		filters.set(currentVersionIDs[name], nil)
		delete(currentVersionIDs, name)
		delete(currentVersions, name)
	}

	// Going from unset to an empty set also writes: the budget may have tags
	// that Terraform did not track until now.
	if !plan.TagIDs.Equal(state.TagIDs) && (planTagIDs != nil || len(stateTagIDs) > 0) {
		if err := r.client.SetBudgetTags(ctx, budgetID, planTagIDs); err != nil {
			r.persistPartialState(ctx, state, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			resp.Diagnostics.AddError("Unable to update the budget tags", err.Error())
			return
		}
	}

	if accessChanged {
		if err := accessObject.Set(ctx, r.client, budgetID, *planAccess); err != nil {
			partial := plan
			partial.Access = state.Access
			r.persistPartialState(ctx, partial, budgetID, currentVersions, currentVersionIDs, &resp.State, &resp.Diagnostics)
			accessObject.AddError(&resp.Diagnostics, err)
			return
		}
	}

	plan.ID = state.ID
	versionIDsMap, diags := stringMapValue(currentVersionIDs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.VersionIDs = versionIDsMap
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *budgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var state budgetResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteBudget(ctx, state.ID.ValueString())
	if err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError("Unable to delete budget", err.Error())
	}
}

func (r *budgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *budgetResource) persistPartialState(
	ctx context.Context,
	base budgetResourceModel,
	budgetID string,
	versions map[string]budgetVersionModel,
	versionIDs map[string]string,
	stateSetter interface {
		Set(context.Context, any) diag.Diagnostics
	},
	diagnostics *diag.Diagnostics,
) {
	if budgetID == "" || len(versionIDs) == 0 {
		return
	}
	versionsMap, versionsDiags := budgetVersionsMapValue(versions)
	diagnostics.Append(versionsDiags...)
	versionIDsMap, idsDiags := stringMapValue(versionIDs)
	diagnostics.Append(idsDiags...)
	if versionsDiags.HasError() || idsDiags.HasError() {
		return
	}

	partial := base
	partial.ID = types.StringValue(budgetID)
	partial.Versions = versionsMap
	partial.VersionIDs = versionIDsMap
	diagnostics.Append(stateSetter.Set(ctx, &partial)...)
}

func parseStartMonth(value string) (int, int, error) {
	matches := startMonthPattern.FindStringSubmatch(value)
	if len(matches) != 3 {
		return 0, 0, fmt.Errorf("start_month must be in YYYY-MM format with month 01-12, got %q", value)
	}
	year, err := strconv.Atoi(matches[1])
	if err != nil {
		return 0, 0, fmt.Errorf("invalid year in start_month %q: %w", value, err)
	}
	monthOneBased, err := strconv.Atoi(matches[2])
	if err != nil || monthOneBased < 1 || monthOneBased > 12 {
		return 0, 0, fmt.Errorf("invalid month in start_month %q", value)
	}
	return year, monthOneBased - 1, nil
}

func formatStartMonth(year, startMonthZeroBased int) string {
	return fmt.Sprintf("%04d-%02d", year, startMonthZeroBased+1)
}

func extractStringSet(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	if set.IsNull() || set.IsUnknown() {
		return []string{}, nil
	}
	var values []string
	diags := set.ElementsAs(ctx, &values, false)
	if values == nil {
		values = []string{}
	}
	sort.Strings(values)
	return values, diags
}

// extractOptionalStringSet is extractStringSet for a set that can be left
// unset: it returns nil when the set is null.
func extractOptionalStringSet(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	if set.IsNull() {
		return nil, nil
	}
	return extractStringSet(ctx, set)
}

func stringSetValue(values []string) (types.Set, diag.Diagnostics) {
	elems := make([]attr.Value, len(values))
	for i, v := range values {
		elems[i] = types.StringValue(v)
	}
	return types.SetValue(types.StringType, elems)
}

func stringMapValue(values map[string]string) (types.Map, diag.Diagnostics) {
	elems := make(map[string]attr.Value, len(values))
	for k, v := range values {
		elems[k] = types.StringValue(v)
	}
	return types.MapValue(types.StringType, elems)
}

func extractBudgetVersions(ctx context.Context, m types.Map) (map[string]budgetVersionModel, diag.Diagnostics) {
	if m.IsNull() || m.IsUnknown() {
		return map[string]budgetVersionModel{}, nil
	}
	out := map[string]budgetVersionModel{}
	diags := m.ElementsAs(ctx, &out, false)
	return out, diags
}

func extractBudgetLines(ctx context.Context, m types.Map) (map[string]budgetLineModel, diag.Diagnostics) {
	if m.IsNull() || m.IsUnknown() {
		return map[string]budgetLineModel{}, nil
	}
	out := map[string]budgetLineModel{}
	diags := m.ElementsAs(ctx, &out, false)
	return out, diags
}

func budgetLineInputsFromModel(ctx context.Context, linesMap types.Map) ([]costoryapi.BudgetLineInput, diag.Diagnostics) {
	linesByKey, diags := extractBudgetLines(ctx, linesMap)
	if diags.HasError() {
		return nil, diags
	}

	keys := sortedMapKeys(linesByKey)
	out := make([]costoryapi.BudgetLineInput, 0, len(keys))
	for _, key := range keys {
		line := linesByKey[key]
		var monthly []int64
		diags.Append(line.Monthly.ElementsAs(ctx, &monthly, false)...)
		if diags.HasError() {
			return nil, diags
		}

		input := costoryapi.BudgetLineInput{
			Value:       key,
			Allocations: monthly,
		}
		if !line.OwnerEmail.IsNull() && !line.OwnerEmail.IsUnknown() && line.OwnerEmail.ValueString() != "" {
			email := line.OwnerEmail.ValueString()
			input.OwnerEmail = &email
		} else if !line.OwnerID.IsNull() && !line.OwnerID.IsUnknown() && line.OwnerID.ValueString() != "" {
			ownerID := line.OwnerID.ValueString()
			input.OwnerID = &ownerID
		}

		out = append(out, input)
	}
	return out, diags
}

func budgetVersionModelFromAPI(v costoryapi.BudgetVersionDetail, priorLines map[string]budgetLineModel) (budgetVersionModel, diag.Diagnostics) {
	var allDiags diag.Diagnostics

	lineObjects := make(map[string]attr.Value, len(v.Lines))
	for _, line := range v.Lines {
		var prior *budgetLineModel
		if priorLines != nil {
			if p, ok := priorLines[line.Value]; ok {
				prior = &p
			}
		}

		ownerEmail, ownerID := reconcileLineOwner(line, prior)

		monthlyElems := make([]attr.Value, len(line.Allocations))
		for i, amount := range line.Allocations {
			monthlyElems[i] = types.Int64Value(amount)
		}
		monthlyList, diags := types.ListValue(types.Int64Type, monthlyElems)
		allDiags.Append(diags...)

		lineObj, diags := types.ObjectValue(budgetLineAttrTypes, map[string]attr.Value{
			"owner_email": ownerEmail,
			"owner_id":    ownerID,
			"monthly":     monthlyList,
		})
		allDiags.Append(diags...)
		lineObjects[line.Value] = lineObj
	}

	linesMap, diags := types.MapValue(budgetLineObjectType, lineObjects)
	allDiags.Append(diags...)

	return budgetVersionModel{
		Status: types.StringValue(v.Status),
		Filter: versionFilters{}.reconcile(v.VersionID, v.FilterCel, types.StringNull()),
		Lines:  linesMap,
	}, allDiags
}

// reconcileLineOwner preserves whichever owner attribute (owner_id vs owner_email)
// prior state used, matching owner_email case-insensitively so YAML casing does
// not drift (D11). On import or for out-of-band lines, prefers owner_email over owner_id.
func reconcileLineOwner(line costoryapi.BudgetLine, prior *budgetLineModel) (types.String, types.String) {
	serverEmail := ""
	serverOwnerID := ""
	if line.Owner != nil {
		serverEmail = line.Owner.EmailID
		serverOwnerID = line.Owner.ID
	}
	if serverEmail == "" && line.PendingOwnerEmail != nil {
		serverEmail = *line.PendingOwnerEmail
	}
	if line.OwnerID != nil && *line.OwnerID != "" {
		serverOwnerID = *line.OwnerID
	}

	if prior != nil {
		priorHasID := !prior.OwnerID.IsNull() && !prior.OwnerID.IsUnknown() && prior.OwnerID.ValueString() != ""
		priorHasEmail := !prior.OwnerEmail.IsNull() && !prior.OwnerEmail.IsUnknown() && prior.OwnerEmail.ValueString() != ""

		if priorHasID {
			if serverOwnerID != "" {
				return types.StringNull(), types.StringValue(serverOwnerID)
			}
			if serverEmail != "" {
				return types.StringValue(serverEmail), types.StringNull()
			}
			return types.StringNull(), types.StringNull()
		}

		if priorHasEmail {
			if serverEmail != "" {
				if strings.EqualFold(prior.OwnerEmail.ValueString(), serverEmail) {
					return prior.OwnerEmail, types.StringNull()
				}
				return types.StringValue(serverEmail), types.StringNull()
			}
			if serverOwnerID != "" {
				return types.StringNull(), types.StringValue(serverOwnerID)
			}
			return types.StringNull(), types.StringNull()
		}
	}

	if serverEmail != "" {
		return types.StringValue(serverEmail), types.StringNull()
	}
	if serverOwnerID != "" {
		return types.StringNull(), types.StringValue(serverOwnerID)
	}
	return types.StringNull(), types.StringNull()
}

func budgetVersionsMapValue(versions map[string]budgetVersionModel) (types.Map, diag.Diagnostics) {
	var allDiags diag.Diagnostics
	elems := make(map[string]attr.Value, len(versions))
	for name, v := range versions {
		obj, diags := types.ObjectValue(budgetVersionAttrTypes, map[string]attr.Value{
			"status": v.Status,
			"filter": v.Filter,
			"lines":  v.Lines,
		})
		allDiags.Append(diags...)
		elems[name] = obj
	}
	m, diags := types.MapValue(budgetVersionObjectType, elems)
	allDiags.Append(diags...)
	return m, allDiags
}

// savedVersion returns the version to keep in state after a write. An API that
// predates filterCel ignores the filter and does not return it: ok is then
// false and the filter is left out of the state.
func savedVersion(planned budgetVersionModel, serverFilter *string) (saved budgetVersionModel, ok bool) {
	if planned.Filter.ValueString() == "" || (serverFilter != nil && *serverFilter != "") {
		return planned, true
	}
	planned.Filter = types.StringNull()
	return planned, false
}

func addFilterNotSavedError(diagnostics *diag.Diagnostics, versionName string) {
	diagnostics.AddError(
		"Budget filter not saved",
		fmt.Sprintf("The Costory API saved version %q without its filter, so the version tracks all costs. "+
			"This Costory deployment does not support budget filters over the API yet.", versionName),
	)
}

func budgetVersionsEqual(a, b budgetVersionModel) bool {
	return a.Status.Equal(b.Status) && a.Filter.Equal(b.Filter) && a.Lines.Equal(b.Lines)
}

func stringSetsEqual(a, b []string) bool {
	sa := uniqueSortedStrings(a)
	sb := uniqueSortedStrings(b)
	if len(sa) != len(sb) {
		return false
	}
	for i := range sa {
		if sa[i] != sb[i] {
			return false
		}
	}
	return true
}

func uniqueSortedStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func defaultIfEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

type nonEmptyStringValidator struct{}

func (nonEmptyStringValidator) Description(context.Context) string {
	return "string length must be at least 1"
}

func (v nonEmptyStringValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (nonEmptyStringValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if len(req.ConfigValue.ValueString()) == 0 {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid String Length",
			"string length must be at least 1, got: 0",
		)
	}
}
