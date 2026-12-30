package budget

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

const (
	minAlertThresholds = 1
	maxAlertThresholds = 3
	minThresholdValue  = 0.0
	maxThresholdValue  = 1000.0
)

var (
	_ resource.Resource                   = &budgetAlertResource{}
	_ resource.ResourceWithConfigure      = &budgetAlertResource{}
	_ resource.ResourceWithImportState    = &budgetAlertResource{}
	_ resource.ResourceWithValidateConfig = &budgetAlertResource{}
)

var budgetAlertThresholdAttrTypes = map[string]attr.Type{
	"severity":       types.StringType,
	"value":          types.Float64Type,
	"condition_type": types.StringType,
}

var budgetAlertThresholdObjectType = types.ObjectType{AttrTypes: budgetAlertThresholdAttrTypes}

var budgetAlertNotificationAttrTypes = map[string]attr.Type{
	"channel":                   types.StringType,
	"slack_channel_id":          types.StringType,
	"teams_channel_id":          types.StringType,
	"emails":                    types.SetType{ElemType: types.StringType},
	"should_notify_line_owners": types.BoolType,
}

type budgetAlertResource struct {
	client *costoryapi.Client
}

type budgetAlertResourceModel struct {
	ID            types.String `tfsdk:"id"`
	BudgetID      types.String `tfsdk:"budget_id"`
	Name          types.String `tfsdk:"name"`
	SelectedLines types.Set    `tfsdk:"selected_lines"`
	Thresholds    types.Set    `tfsdk:"thresholds"`
	Notification  types.Object `tfsdk:"notification"`
	Archived      types.Bool   `tfsdk:"archived"`
}

type budgetAlertThresholdModel struct {
	Severity      types.String  `tfsdk:"severity"`
	Value         types.Float64 `tfsdk:"value"`
	ConditionType types.String  `tfsdk:"condition_type"`
}

type budgetAlertNotificationModel struct {
	Channel                types.String `tfsdk:"channel"`
	SlackChannelID         types.String `tfsdk:"slack_channel_id"`
	TeamsChannelID         types.String `tfsdk:"teams_channel_id"`
	Emails                 types.Set    `tfsdk:"emails"`
	ShouldNotifyLineOwners types.Bool   `tfsdk:"should_notify_line_owners"`
}

// NewAlertResource returns the costory_budget_alert resource.
func NewAlertResource() resource.Resource {
	return &budgetAlertResource{}
}

func (r *budgetAlertResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = fmt.Sprintf("%s_budget_alert", req.ProviderTypeName)
}

func (r *budgetAlertResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Costory budget alert attached to a `costory_budget` family (one alert per budget family). " +
			"Referencing `costory_budget.<name>.id` ensures Terraform destroys the alert before tearing down or replacing the budget.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Budget alert ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"budget_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Parent budget family ID (`parentBudgetId`, for example `costory_budget.<name>.id`). Changing this replaces the alert.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Alert display name.",
				Validators:          []validator.String{nonEmptyStringValidator{}},
			},
			"selected_lines": schema.SetAttribute{
				ElementType:         types.StringType,
				Required:            true,
				MarkdownDescription: "Set of monitored line values (the split-column values, sent as `selectedValues`). Must contain at least one non-empty entry.",
			},
			"thresholds": schema.SetNestedAttribute{
				Required:            true,
				MarkdownDescription: "1 to 3 alert thresholds. Severities must be unique, and values must be strictly descending per `condition_type` (`RED > WARNING > INFO`).",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"severity": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "Alert severity level. One of: `INFO`, `WARNING`, `RED`.",
						},
						"value": schema.Float64Attribute{
							Required:            true,
							MarkdownDescription: "Threshold percentage between `0` and `1000`.",
						},
						"condition_type": schema.StringAttribute{
							Optional:            true,
							Computed:            true,
							Default:             stringdefault.StaticString("ACTUAL_SPEND"),
							MarkdownDescription: "Metric compared against the budget. One of: `ACTUAL_SPEND`, `FORECASTED_EOM`. Defaults to `ACTUAL_SPEND`.",
						},
					},
				},
			},
			"notification": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "Delivery channel configuration.",
				Attributes: map[string]schema.Attribute{
					"channel": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "Notification channel. One of: `SLACK`, `TEAMS`, `EMAIL`.",
					},
					"slack_channel_id": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "Slack channel ID. Required when `channel` is `SLACK`; must be unset otherwise.",
						Validators:          []validator.String{nonEmptyStringValidator{}},
					},
					"teams_channel_id": schema.StringAttribute{
						Optional:            true,
						MarkdownDescription: "Microsoft Teams channel ID. Required when `channel` is `TEAMS`; must be unset otherwise.",
						Validators:          []validator.String{nonEmptyStringValidator{}},
					},
					"emails": schema.SetAttribute{
						ElementType:         types.StringType,
						Optional:            true,
						Computed:            true,
						Default:             setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
						MarkdownDescription: "Email recipients. Required (at least one) when `channel` is `EMAIL`; optional extra recipients on `SLACK` and `TEAMS`.",
					},
					"should_notify_line_owners": schema.BoolAttribute{
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(false),
						MarkdownDescription: "When `true`, also emails each triggered line's owner (or the budget creator when unset). Defaults to `false`.",
					},
				},
			},
			"archived": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "Whether the alert is currently archived in Costory (`archivedAt != null`). Archiving pauses notifications without deleting the alert.",
			},
		},
	}
}

func (r *budgetAlertResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *budgetAlertResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config budgetAlertResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.Name.IsNull() && !config.Name.IsUnknown() && config.Name.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(
			path.Root("name"),
			"Invalid alert name",
			"name must not be empty.",
		)
	}

	if !config.SelectedLines.IsUnknown() {
		if config.SelectedLines.IsNull() || len(config.SelectedLines.Elements()) == 0 {
			resp.Diagnostics.AddAttributeError(
				path.Root("selected_lines"),
				"Missing selected_lines",
				"selected_lines must contain at least one budget line.",
			)
		} else {
			for _, elem := range config.SelectedLines.Elements() {
				strVal, ok := elem.(types.String)
				if !ok || strVal.IsUnknown() {
					continue
				}
				if strVal.IsNull() || strVal.ValueString() == "" {
					resp.Diagnostics.AddAttributeError(
						path.Root("selected_lines"),
						"Invalid selected_lines entry",
						"selected_lines must not contain empty strings.",
					)
					break
				}
			}
		}
	}

	validateThresholdsConfig(config.Thresholds, &resp.Diagnostics)
	validateNotificationConfig(config.Notification, &resp.Diagnostics)
}

func validateThresholdsConfig(thresholds types.Set, diagnostics *diag.Diagnostics) {
	if thresholds.IsUnknown() {
		return
	}
	elements := thresholds.Elements()
	if thresholds.IsNull() || len(elements) < minAlertThresholds || len(elements) > maxAlertThresholds {
		diagnostics.AddAttributeError(
			path.Root("thresholds"),
			"Invalid thresholds count",
			fmt.Sprintf("thresholds must contain between %d and %d entries, got %d.", minAlertThresholds, maxAlertThresholds, len(elements)),
		)
		return
	}

	type thresholdEntry struct {
		severity string
		value    float64
	}

	seenSeverities := make(map[string]bool, len(elements))
	byCondition := make(map[string][]thresholdEntry)

	for _, elem := range elements {
		obj, ok := elem.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			continue
		}
		attrs := obj.Attributes()

		sevVal, _ := attrs["severity"].(types.String)
		valAttr, _ := attrs["value"].(types.Float64)
		condVal, _ := attrs["condition_type"].(types.String)

		validSeverity := false
		severity := ""
		if !sevVal.IsNull() && !sevVal.IsUnknown() {
			severity = sevVal.ValueString()
			if alertSeverityRank(severity) == 0 {
				diagnostics.AddAttributeError(
					path.Root("thresholds"),
					"Invalid threshold severity",
					fmt.Sprintf("severity must be INFO, WARNING, or RED, got %q.", severity),
				)
			} else if seenSeverities[severity] {
				diagnostics.AddAttributeError(
					path.Root("thresholds"),
					"Duplicate threshold severity",
					fmt.Sprintf("severity %q can only be specified once per alert.", severity),
				)
			} else {
				seenSeverities[severity] = true
				validSeverity = true
			}
		}

		validCondition := false
		conditionType := "ACTUAL_SPEND"
		if condVal.IsNull() {
			validCondition = true
		} else if !condVal.IsUnknown() {
			conditionType = condVal.ValueString()
			if conditionType != "ACTUAL_SPEND" && conditionType != "FORECASTED_EOM" {
				diagnostics.AddAttributeError(
					path.Root("thresholds"),
					"Invalid threshold condition_type",
					fmt.Sprintf("condition_type must be ACTUAL_SPEND or FORECASTED_EOM, got %q.", conditionType),
				)
			} else {
				validCondition = true
			}
		}

		validValue := false
		var value float64
		if !valAttr.IsNull() && !valAttr.IsUnknown() {
			value = valAttr.ValueFloat64()
			if math.IsNaN(value) || math.IsInf(value, 0) || value < minThresholdValue || value > maxThresholdValue {
				diagnostics.AddAttributeError(
					path.Root("thresholds"),
					"Invalid threshold value",
					fmt.Sprintf("value must be between %.0f and %.0f, got %v.", minThresholdValue, maxThresholdValue, value),
				)
			} else {
				validValue = true
			}
		}

		if validSeverity && validCondition && validValue {
			byCondition[conditionType] = append(byCondition[conditionType], thresholdEntry{
				severity: severity,
				value:    value,
			})
		}
	}

	for cond, entries := range byCondition {
		if len(entries) < 2 {
			continue
		}
		sort.Slice(entries, func(i, j int) bool {
			return alertSeverityRank(entries[i].severity) > alertSeverityRank(entries[j].severity)
		})
		for i := 1; i < len(entries); i++ {
			higher := entries[i-1]
			lower := entries[i]
			if lower.value >= higher.value {
				diagnostics.AddAttributeError(
					path.Root("thresholds"),
					"Invalid threshold ordering",
					fmt.Sprintf(
						"Threshold values for condition_type %s must be strictly descending (RED > WARNING > INFO): %s (%v) must be greater than %s (%v).",
						cond, higher.severity, higher.value, lower.severity, lower.value,
					),
				)
			}
		}
	}
}

func validateNotificationConfig(notification types.Object, diagnostics *diag.Diagnostics) {
	if notification.IsNull() || notification.IsUnknown() {
		return
	}
	attrs := notification.Attributes()
	channelVal, _ := attrs["channel"].(types.String)
	slackVal, _ := attrs["slack_channel_id"].(types.String)
	teamsVal, _ := attrs["teams_channel_id"].(types.String)
	emailsVal, _ := attrs["emails"].(types.Set)

	notifPath := path.Root("notification")

	if !emailsVal.IsNull() && !emailsVal.IsUnknown() {
		for _, elem := range emailsVal.Elements() {
			strVal, ok := elem.(types.String)
			if !ok || strVal.IsUnknown() {
				continue
			}
			if strVal.IsNull() || strVal.ValueString() == "" {
				diagnostics.AddAttributeError(
					notifPath.AtName("emails"),
					"Invalid notification email",
					"notification.emails must not contain empty strings.",
				)
				break
			}
			if !validate.IsEmail(strVal.ValueString()) {
				diagnostics.AddAttributeError(
					notifPath.AtName("emails"),
					"Invalid notification email",
					fmt.Sprintf("notification.emails contains an invalid email address: %q.", strVal.ValueString()),
				)
				break
			}
		}
	}

	if channelVal.IsNull() || channelVal.IsUnknown() {
		return
	}

	switch channel := channelVal.ValueString(); channel {
	case "SLACK":
		if !slackVal.IsUnknown() && (slackVal.IsNull() || slackVal.ValueString() == "") {
			diagnostics.AddAttributeError(
				notifPath.AtName("slack_channel_id"),
				"Missing slack_channel_id",
				"notification.slack_channel_id is required when notification.channel is SLACK.",
			)
		}
		if !teamsVal.IsUnknown() && !teamsVal.IsNull() {
			diagnostics.AddAttributeError(
				notifPath.AtName("teams_channel_id"),
				"Unexpected teams_channel_id",
				"notification.teams_channel_id must not be set when notification.channel is SLACK.",
			)
		}
	case "TEAMS":
		if !teamsVal.IsUnknown() && (teamsVal.IsNull() || teamsVal.ValueString() == "") {
			diagnostics.AddAttributeError(
				notifPath.AtName("teams_channel_id"),
				"Missing teams_channel_id",
				"notification.teams_channel_id is required when notification.channel is TEAMS.",
			)
		}
		if !slackVal.IsUnknown() && !slackVal.IsNull() {
			diagnostics.AddAttributeError(
				notifPath.AtName("slack_channel_id"),
				"Unexpected slack_channel_id",
				"notification.slack_channel_id must not be set when notification.channel is TEAMS.",
			)
		}
	case "EMAIL":
		if !slackVal.IsUnknown() && !slackVal.IsNull() {
			diagnostics.AddAttributeError(
				notifPath.AtName("slack_channel_id"),
				"Unexpected slack_channel_id",
				"notification.slack_channel_id must not be set when notification.channel is EMAIL.",
			)
		}
		if !teamsVal.IsUnknown() && !teamsVal.IsNull() {
			diagnostics.AddAttributeError(
				notifPath.AtName("teams_channel_id"),
				"Unexpected teams_channel_id",
				"notification.teams_channel_id must not be set when notification.channel is EMAIL.",
			)
		}
		if !emailsVal.IsUnknown() && (emailsVal.IsNull() || len(emailsVal.Elements()) == 0) {
			diagnostics.AddAttributeError(
				notifPath.AtName("emails"),
				"Missing notification emails",
				"notification.emails must contain at least one recipient when notification.channel is EMAIL.",
			)
		}
	default:
		diagnostics.AddAttributeError(
			notifPath.AtName("channel"),
			"Invalid notification channel",
			fmt.Sprintf("notification.channel must be SLACK, TEAMS, or EMAIL, got %q.", channel),
		)
	}
}

func (r *budgetAlertResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var plan budgetAlertResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiReq, diags := plan.toAPIRequest(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreateBudgetAlert(ctx, apiReq)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create budget alert", err.Error())
		return
	}

	plan.ID = types.StringValue(created.ID)
	plan.Archived = types.BoolValue(created.ArchivedAt != nil)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *budgetAlertResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var state budgetAlertResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	current, err := r.client.GetBudgetAlert(ctx, state.ID.ValueString())
	if err != nil {
		if errors.Is(err, costoryapi.ErrNotFound) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Unable to read budget alert", err.Error())
		return
	}

	resp.Diagnostics.Append(state.applyAPIResponse(current)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *budgetAlertResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var plan, state budgetAlertResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiReq, diags := plan.toAPIRequest(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.client.UpdateBudgetAlert(ctx, state.ID.ValueString(), apiReq)
	if err != nil {
		resp.Diagnostics.AddError("Unable to update budget alert", err.Error())
		return
	}

	plan.ID = state.ID
	plan.Archived = types.BoolValue(updated.ArchivedAt != nil)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *budgetAlertResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if r.client == nil {
		resp.Diagnostics.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
		return
	}

	var state budgetAlertResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteBudgetAlert(ctx, state.ID.ValueString())
	if err != nil && !errors.Is(err, costoryapi.ErrNotFound) {
		resp.Diagnostics.AddError("Unable to delete budget alert", err.Error())
	}
}

func (r *budgetAlertResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (m budgetAlertResourceModel) toAPIRequest(ctx context.Context) (costoryapi.BudgetAlertRequest, diag.Diagnostics) {
	var allDiags diag.Diagnostics

	selectedLines, diags := extractStringSet(ctx, m.SelectedLines)
	allDiags.Append(diags...)

	var thresholdModels []budgetAlertThresholdModel
	allDiags.Append(m.Thresholds.ElementsAs(ctx, &thresholdModels, false)...)

	var notifModel budgetAlertNotificationModel
	allDiags.Append(m.Notification.As(ctx, &notifModel, basetypes.ObjectAsOptions{})...)

	emails, diags := extractStringSet(ctx, notifModel.Emails)
	allDiags.Append(diags...)

	if allDiags.HasError() {
		return costoryapi.BudgetAlertRequest{}, allDiags
	}

	thresholds := make([]costoryapi.BudgetAlertThresholdInput, len(thresholdModels))
	for i, t := range thresholdModels {
		cond := "ACTUAL_SPEND"
		if !t.ConditionType.IsNull() && !t.ConditionType.IsUnknown() && t.ConditionType.ValueString() != "" {
			cond = t.ConditionType.ValueString()
		}
		thresholds[i] = costoryapi.BudgetAlertThresholdInput{
			SeverityLevel: t.Severity.ValueString(),
			ConditionType: cond,
			Value:         t.Value.ValueFloat64(),
		}
	}

	notif := costoryapi.BudgetAlertNotificationInput{
		NotificationChannel:    notifModel.Channel.ValueString(),
		Emails:                 emails,
		ShouldNotifyLineOwners: !notifModel.ShouldNotifyLineOwners.IsNull() && notifModel.ShouldNotifyLineOwners.ValueBool(),
	}
	if !notifModel.SlackChannelID.IsNull() && !notifModel.SlackChannelID.IsUnknown() && notifModel.SlackChannelID.ValueString() != "" {
		v := notifModel.SlackChannelID.ValueString()
		notif.SlackChannelID = &v
	}
	if !notifModel.TeamsChannelID.IsNull() && !notifModel.TeamsChannelID.IsUnknown() && notifModel.TeamsChannelID.ValueString() != "" {
		v := notifModel.TeamsChannelID.ValueString()
		notif.TeamsChannelID = &v
	}

	return costoryapi.BudgetAlertRequest{
		Name:           m.Name.ValueString(),
		ParentBudgetID: m.BudgetID.ValueString(),
		SelectedValues: selectedLines,
		Thresholds:     thresholds,
		Notification:   notif,
	}, allDiags
}

func (m *budgetAlertResourceModel) applyAPIResponse(apiResp *costoryapi.BudgetAlert) diag.Diagnostics {
	var allDiags diag.Diagnostics
	if apiResp == nil {
		return allDiags
	}

	if apiResp.ID != "" {
		m.ID = types.StringValue(apiResp.ID)
	}
	m.BudgetID = types.StringValue(apiResp.ParentBudgetID)
	m.Name = types.StringValue(apiResp.Name)
	m.Archived = types.BoolValue(apiResp.ArchivedAt != nil)

	selectedSet, diags := stringSetValue(apiResp.SelectedValues)
	allDiags.Append(diags...)
	m.SelectedLines = selectedSet

	thresholdElems := make([]attr.Value, len(apiResp.Thresholds))
	for i, t := range apiResp.Thresholds {
		cond := defaultIfEmpty(t.ConditionType, defaultIfEmpty(apiResp.ConditionType, "ACTUAL_SPEND"))
		obj, diags := types.ObjectValue(budgetAlertThresholdAttrTypes, map[string]attr.Value{
			"severity":       types.StringValue(t.SeverityLevel),
			"value":          types.Float64Value(t.Value),
			"condition_type": types.StringValue(cond),
		})
		allDiags.Append(diags...)
		thresholdElems[i] = obj
	}
	thresholdsSet, diags := types.SetValue(budgetAlertThresholdObjectType, thresholdElems)
	allDiags.Append(diags...)
	m.Thresholds = thresholdsSet

	slackID := types.StringNull()
	if apiResp.NotificationChannel == "SLACK" && apiResp.SlackChannelID != nil && *apiResp.SlackChannelID != "" {
		slackID = types.StringValue(*apiResp.SlackChannelID)
	}
	teamsID := types.StringNull()
	if apiResp.NotificationChannel == "TEAMS" && apiResp.TeamsChannelID != nil && *apiResp.TeamsChannelID != "" {
		teamsID = types.StringValue(*apiResp.TeamsChannelID)
	}
	emailsSet, diags := stringSetValue(apiResp.Emails)
	allDiags.Append(diags...)

	notifObj, diags := types.ObjectValue(budgetAlertNotificationAttrTypes, map[string]attr.Value{
		"channel":                   types.StringValue(apiResp.NotificationChannel),
		"slack_channel_id":          slackID,
		"teams_channel_id":          teamsID,
		"emails":                    emailsSet,
		"should_notify_line_owners": types.BoolValue(apiResp.ShouldNotifyLineOwners),
	})
	allDiags.Append(diags...)
	m.Notification = notifObj

	return allDiags
}

func alertSeverityRank(severity string) int {
	switch severity {
	case "RED":
		return 3
	case "WARNING":
		return 2
	case "INFO":
		return 1
	default:
		return 0
	}
}
