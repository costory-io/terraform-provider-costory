package costalert

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/series"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

const (
	channelSlack = "SLACK"
	channelTeams = "TEAMS"
	channelEmail = "EMAIL"

	dedupCalendar = "CALENDAR"
	dedupRolling  = "ROLLING"
)

var (
	channels      = []string{channelSlack, channelTeams, channelEmail}
	dedupKinds    = []string{dedupCalendar, dedupRolling}
	calendarUnits = []string{"WEEK", "MONTH"}
	chartTypes    = []string{"LINE", "BAR", "AREA", "TABLE", "WATERFALL"}
)

func quoted(values []string) string {
	return "`" + strings.Join(values, "`, `") + "`"
}

func optionalText(description string, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{Optional: true, MarkdownDescription: description, Validators: validators}
}

func requiredText(description string, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{Required: true, MarkdownDescription: description, Validators: validators}
}

// queryObject is a series of an alert. An alert has nothing to inherit from, so
// the defaults are its own.
func queryObject() schema.NestedAttributeObject {
	object := series.NestedObject(series.Options{
		ChartTypes:       chartTypes,
		ChartTypeDetails: " It only changes the chart in the Costory UI, not when the alert fires.",
	})
	describe := func(name, description string) {
		switch attribute := object.Attributes[name].(type) {
		case schema.StringAttribute:
			attribute.MarkdownDescription = description
			object.Attributes[name] = attribute
		case schema.ListAttribute:
			attribute.MarkdownDescription = description
			object.Attributes[name] = attribute
		}
	}
	describe("cost_type", "Cost metric. One of: "+quoted(validate.CostTypes())+". Defaults to `cost`. Only for `cost`.")
	describe("currency", "Currency of the costs. One of: "+quoted(validate.Currencies)+". Defaults to `USD`. Only for `cost`.")
	describe("group_by", "Columns that split the series, in order. The condition is then checked for each group, and one message lists the groups that fire. "+
		"A `budget` series accepts one column. All split series of an alert need the same columns. Only for `cost`, `usage`, `metric`, `budget`.")
	if rolling, ok := object.Attributes["rolling_aggregation"].(schema.SingleNestedAttribute); ok {
		rolling.MarkdownDescription = "Combines each step with the ones before it. The condition only sees it through a `formula` series: " +
			"where it reads the series by name, use a window such as `monthToDateSum(a)` instead."
		object.Attributes["rolling_aggregation"] = rolling
	}
	return object
}

func queriesAttribute() schema.ListNestedAttribute {
	return schema.ListNestedAttribute{
		Required:            true,
		MarkdownDescription: "Series that the condition reads, by their `name`. At most 26.",
		NestedObject:        queryObject(),
	}
}

func dedupAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional:            true,
		MarkdownDescription: "How often the alert can notify about the same group. Left out: the alert notifies every time it fires.",
		Attributes: map[string]schema.Attribute{
			"kind": requiredText("`CALENDAR` notifies once per week or month. `ROLLING` notifies once every `window_days` days.",
				validate.OneOf(dedupKinds...)),
			"calendar_unit": optionalText("One of: "+quoted(calendarUnits)+". Required when `kind` is `CALENDAR`; must be unset otherwise.",
				validate.OneOf(calendarUnits...)),
			"window_days": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Number of days. Required when `kind` is `ROLLING`; must be unset otherwise.",
				Validators:          []validator.Int64{validate.IntBetween(1, 36500)},
			},
		},
	}
}

func notificationAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required:            true,
		MarkdownDescription: "Where the alert is sent. Costory does not check the destination before the alert fires.",
		Attributes: map[string]schema.Attribute{
			"channel": requiredText("Notification channel. One of: "+quoted(channels)+".", validate.OneOf(channels...)),
			"slack_channel_id": optionalText("Slack channel ID. Required when `channel` is `SLACK`; must be unset otherwise.",
				validate.NotBlank()),
			"teams_channel_id": optionalText("Microsoft Teams channel ID. Required when `channel` is `TEAMS`; must be unset otherwise.",
				validate.NotBlank()),
			"emails": schema.SetAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "Email recipients. Required (at least one) when `channel` is `EMAIL`; must be unset otherwise.",
			},
		},
	}
}

func queriesType() types.ListType {
	return queriesAttribute().GetType().(types.ListType)
}

func dedupType() types.ObjectType {
	return dedupAttribute().GetType().(types.ObjectType)
}

func notificationType() types.ObjectType {
	return notificationAttribute().GetType().(types.ObjectType)
}

func (r *costAlertResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Costory cost alert: the series it watches, the condition that fires it, and where it is sent. " +
			"Destroying it archives the alert, which can be restored in the Costory UI for 30 days. " +
			"For an alert on a budget, use `costory_budget_alert`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Cost alert ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name":        requiredText("Name of the alert.", validate.NotBlank()),
			"description": optionalText("Description of the alert."),
			"scope_id": optionalText("ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies to the `cost` and `usage` series. "+
				"Omit it to watch the whole organization.", validate.NotBlank()),
			"queries": queriesAttribute(),
			"condition": requiredText("When the alert fires, as a formula over the names of the series, for example `rollingSum(a, 7, DAY) > 1000`. "+
				"It is checked every day, and can be written on several lines.", validate.NotBlank()),
			"dedup":        dedupAttribute(),
			"notification": notificationAttribute(),
			"tag_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: "IDs of the tags on the alert. When never set, Terraform leaves the tags alone. " +
					"Removing it after it was set removes the tags.",
			},
			"access": accessObject.Attribute(""),
		},
	}
}
