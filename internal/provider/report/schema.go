package report

import (
	"context"
	"maps"
	"math"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/series"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

const (
	widgetGraph        = "GRAPH_SNAPSHOT"
	widgetDigest       = "DIGEST"
	widgetTopFlop      = "TOP_FLOP"
	widgetText         = "TEXT"
	widgetDashboardPDF = "DASHBOARD_PDF"
	widgetDivider      = "DIVIDER"

	channelSlack = "SLACK"
	channelTeams = "TEAMS"
	channelEmail = "EMAIL"

	periodWeekly = "WEEKLY"

	statusActive = "ACTIVE"

	comparisonCustom = "CUSTOM"

	teamCopiesOnly = "ONLY"

	maxRows = 100
)

var (
	widgetTypes     = []string{widgetGraph, widgetDigest, widgetTopFlop, widgetText, widgetDashboardPDF, widgetDivider}
	channels        = []string{channelSlack, channelTeams, channelEmail}
	schedulePeriods = []string{"DAILY", "WEEKDAYS", periodWeekly, "MONTHLY"}
)

func contextFields(period, split, filter string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"date_preset": widgetattr.OptionalEnum(period+" Set either this or `start_date` and `end_date`.", widgetattr.DatePresets),
		"start_date":  widgetattr.OptionalText("First day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"end_date":    widgetattr.OptionalText("Last day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"group_by":    widgetattr.OptionalText(split, validate.NotBlank()),
		"filter":      widgetattr.OptionalText(filter, validate.NotBlank()),
		"cost_type":   widgetattr.OptionalEnum("Cost metric.", validate.CostTypes()),
		"currency":    widgetattr.OptionalEnum("Currency of the costs.", validate.Currencies),
		"scope_id":    widgetattr.OptionalText("ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies on top of `filter`.", validate.NotBlank()),
	}
}

// maxCopies is the number of copies that the API accepts.
const maxCopies = 50

func contextAttribute() schema.SingleNestedAttribute {
	return widgetattr.OptionalObject("Settings that every widget follows unless it sets its own.", contextFields(
		"Period of the widgets, relative to the day of the send.",
		"Column that splits the cost series. A report has only one: a digest adds deeper levels with `additional_group_by`.",
		"Cost filter as a CEL expression, for example `cos_provider == \"AWS\"`. It applies to the cost and usage series, on top of their own.",
	))
}

// recipientAttributes describe who receives a report.
func recipientAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"channel":          widgetattr.OptionalEnum("Kind of channel. Required unless `team_id` is set.", channels),
		"slack_channel_id": widgetattr.OptionalText("Slack channel ID, for `SLACK`.", validate.NotBlank()),
		"default_channel":  widgetattr.OptionalBool("Set to `true` for the shared Slack channel that Costory manages for the organization, in place of `slack_channel_id`."),
		"teams_channel_id": widgetattr.OptionalText("Microsoft Teams channel ID, for `TEAMS`.", validate.NotBlank()),
		"emails": schema.SetAttribute{
			ElementType:         types.StringType,
			Optional:            true,
			MarkdownDescription: "Email recipients, for `EMAIL`. At most 20.",
			Validators:          []validator.Set{validate.AtMost(20)},
		},
		"all_users": widgetattr.OptionalBool("Set to `true` to email every active user of the organization, in place of `emails`."),
		"team_id":   widgetattr.OptionalText("ID of a Costory team, in place of `channel`. The report goes where the team is notified at that time.", validate.NotBlank()),
	}
}

func recipientObject() schema.NestedAttributeObject {
	return schema.NestedAttributeObject{Attributes: recipientAttributes()}
}

func destinationObject() schema.NestedAttributeObject {
	object := recipientObject()
	object.Attributes["report_context"] = widgetattr.OptionalObject("Settings that replace those of the report, for this destination only.", contextFields(
		"Period, in place of the one of the report.",
		"Column that splits the cost series, in place of the one of the report.",
		"Cost filter as a CEL expression, in place of the one of the report.",
	))
	return object
}

func filterCopyObject() schema.NestedAttributeObject {
	return schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
		"label": schema.StringAttribute{
			Required:            true,
			MarkdownDescription: "Name of the copy, shown in the message. It is unique in the report: renaming a copy keeps its history only when its filter stays the same.",
			Validators:          []validator.String{validate.NotBlank()},
		},
		"filter":      widgetattr.OptionalText("Cost filter of the copy as a CEL expression, on top of the one of the report. Set this, `scope_id`, or both.", validate.NotBlank()),
		"scope_id":    widgetattr.OptionalText("ID of a team scope whose filter applies to the copy.", validate.NotBlank()),
		"destination": widgetattr.OptionalObject("Who receives the copy.", recipientAttributes()),
		"destinations": schema.ListNestedAttribute{
			Optional:            true,
			MarkdownDescription: "Several channels of the same kind that receive the copy, in place of `destination`.",
			NestedObject:        recipientObject(),
		},
	}}
}

func scheduleAttribute() schema.SingleNestedAttribute {
	return widgetattr.OptionalObject("When the report is sent, once the cost data of the day is there. Omit it for a report that is only sent from the app.", map[string]schema.Attribute{
		"period":       widgetattr.RequiredEnum("How often the report is sent. `MONTHLY` is on the 3rd of the month, once the costs of the month before are complete.", schedulePeriods),
		"weekday":      widgetattr.OptionalInt("Day of a `WEEKLY` report, from 0 for Sunday to 6 for Saturday. Required for `WEEKLY`; must be unset otherwise.", 0, 6),
		"first_run_at": widgetattr.OptionalText("Day of the first send, as `YYYY-MM-DD`, even when it is not a day of the schedule. A past day sends at the next run. Without it, a new report can go out on the day it is created. It has no effect after the first send.", widgetattr.Date()),
	})
}

func teamCopiesAttribute() schema.SingleNestedAttribute {
	return widgetattr.OptionalObject("One copy per team, with the costs of its scopes, sent where the team is notified. A team with no scope or no destination is skipped.", map[string]schema.Attribute{
		"mode": widgetattr.RequiredEnum("`ONLY` sends to the listed teams. `ALL_EXCEPT` sends to every other team, including the ones created later, and needs the key of an organization admin.",
			[]string{teamCopiesOnly, "ALL_EXCEPT"}),
		"team_ids": schema.SetAttribute{
			ElementType:         types.StringType,
			Required:            true,
			MarkdownDescription: "IDs of the teams, at most 50 with `ONLY`.",
		},
	})
}

func widgetObject() schema.NestedAttributeObject {
	only := func(description string, widgets ...string) string {
		return description + " Only for " + widgetattr.Quoted(widgets) + "."
	}
	row := func(description string) schema.Int64Attribute {
		return widgetattr.OptionalInt(only(description, widgetTopFlop), 0, maxRows)
	}
	number := func(description, widget string) schema.Float64Attribute {
		return schema.Float64Attribute{Optional: true, MarkdownDescription: only(description, widget)}
	}

	compare := widgetattr.Compare()
	compare.MarkdownDescription += " A digest always compares: set this for another period. Only for `GRAPH_SNAPSHOT`, `DIGEST`."
	displayOptions := widgetattr.DisplayOptions()
	displayOptions.MarkdownDescription = only(displayOptions.MarkdownDescription, widgetGraph)

	attributes := map[string]schema.Attribute{
		"type":        widgetattr.RequiredEnum("Kind of widget. A `DIVIDER` sends what follows it in the Slack thread; a report has at most one.", widgetTypes),
		"title":       widgetattr.OptionalText("Title of the widget."),
		"description": widgetattr.OptionalText("Description of the widget."),
		"date_preset": widgetattr.OptionalEnum("Period of this widget, in place of the one of the report.", widgetattr.DatePresets),
		"from":        widgetattr.OptionalText("First day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"to":          widgetattr.OptionalText("Last day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"agg_by": widgetattr.OptionalEnum("Step of the series. `Period` gives one value for the whole period. Defaults to `Period` for `DONUT`, `GAUGE` and `TREEMAP`, else to `Month`.",
			widgetattr.Steps),
		"forecast_days":               widgetattr.OptionalInt("Days to forecast after the period. For the end of the current month, quarter or year, use a `CURRENT_*` `date_preset` instead.", 1, math.MaxInt32),
		"extend_dashboard_conditions": widgetattr.OptionalBool("Set to `false` to ignore the `filter` of the report."),
		"scope_id":                    widgetattr.OptionalText("ID of a team scope for this widget, in place of the one of the report.", validate.NotBlank()),
		"queries": schema.ListNestedAttribute{
			Optional: true,
			MarkdownDescription: "Series of the widget, from 1 to 26. A `TEXT` uses them in its Liquid template, and reads the cost of the report by default. " +
				only("", widgetGraph, widgetDigest, widgetTopFlop, widgetText)[1:],
			NestedObject: seriesObject(),
		},

		"compare":         compare,
		"limit":           widgetattr.OptionalInt(only("Number of groups drawn before the rest is summed as Others. Defaults to a number that fits the chart. For a table, set `display_options.top_n` instead.", widgetGraph), 1, 1000),
		"display_options": displayOptions,

		"content_markdown": widgetattr.OptionalText(only("Markdown text, with Liquid templates. `file(\"intro.md\")` works well here.", widgetText), validate.NotBlank()),
		"dashboard_id":     widgetattr.OptionalText(only("ID of the dashboard to attach as a PDF.", widgetDashboardPDF), validate.NotBlank()),

		"top_n":   row("Number of largest increases, from 0 to 100. Defaults to 5."),
		"flop_n":  row("Number of largest decreases, from 0 to 100. Defaults to 5."),
		"cut_off": number("Leaves out the changes below this amount. Defaults to 10, also for `0`.", widgetTopFlop),
		"comparison": widgetattr.OptionalObject(only("What the period is compared with. Defaults to the previous period.", widgetTopFlop, widgetText), map[string]schema.Attribute{
			"kind": widgetattr.RequiredEnum("`CUSTOM` needs `from` and `to`.", []string{"PREVIOUS_PERIOD", comparisonCustom}),
			"from": widgetattr.OptionalText("First day to compare with, as `YYYY-MM-DD`.", widgetattr.Date()),
			"to":   widgetattr.OptionalText("Last day to compare with, as `YYYY-MM-DD`.", widgetattr.Date()),
		}),
	}
	maps.Copy(attributes, map[string]schema.Attribute{
		"display":                     widgetattr.OptionalEnum(only("How the changes are shown. Defaults to `tree`.", widgetDigest), []string{"tree", "table", "summary"}),
		"show_value":                  widgetattr.OptionalBool(only("Shows the cost of each row. Defaults to `true`.", widgetDigest)),
		"show_delta":                  widgetattr.OptionalBool(only("Shows the change as an amount. Defaults to `true`.", widgetDigest)),
		"show_relative_delta":         widgetattr.OptionalBool(only("Shows the change in percent. Defaults to `true`.", widgetDigest)),
		"top_largest_absolute_change": widgetattr.OptionalInt(only("Number of largest changes shown at each level, from 1 to 100. Defaults to 20.", widgetDigest), 1, maxRows),
		"min_absolute_diff":           number("Leaves out the changes below this amount. Defaults to 100.", widgetDigest),
		"min_relative_diff":           number("Leaves out the changes below this percentage. Defaults to 5.", widgetDigest),
		"additional_group_by":         widgetattr.OptionalList(only("Columns that add deeper levels, in order.", widgetDigest)),
		"use_dashboard_group_by":      widgetattr.OptionalBool(only("Set to `false` to leave out the column of the report. `additional_group_by` then gives the first level.", widgetDigest)),
		"enable_ai_investigation":     widgetattr.OptionalBool(only("Set to `true` to have the AI investigate the largest changes. The report waits for its answer.", widgetDigest)),
	})
	return schema.NestedAttributeObject{Attributes: attributes}
}

func seriesObject() schema.NestedAttributeObject {
	object := series.NestedObject(series.Options{
		ChartTypes: widgetattr.ChartTypes,
		ChartTypeDetails: " Defaults to `LINE`. `DONUT`, `GAUGE` and `TREEMAP` cover the whole widget: set them on every visible series, " +
			"with no `compare`. Only for a `GRAPH_SNAPSHOT`, as `color_palette` and `color_index`.",
		Inherits: "the report",
	})
	groupBy := object.Attributes["group_by"].(schema.ListAttribute)
	groupBy.MarkdownDescription = "Columns that split the series, in order. A `cost` series defaults to the column of the report; use `[]` for no split. " +
		"The other types have no split by default, and a `budget` accepts one column. All split series of a widget need the same columns. " +
		"Only for `cost`, `usage`, `metric`, `budget`."
	object.Attributes["group_by"] = groupBy
	object.Attributes["extend_dashboard_conditions"] = widgetattr.OptionalBool("For this series alone: whether it follows the `filter` of the report. " +
		"Defaults to the one of the widget. Only for `cost`, `usage`.")
	return object
}

func objectType(object schema.NestedAttributeObject) types.ObjectType {
	return object.Type().(types.ObjectType)
}

func attributeType(attribute schema.Attribute) types.ObjectType {
	return attribute.GetType().(types.ObjectType)
}

func (r *reportResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Costory report: its schedule, its widgets, who receives it, and optionally its tags and who can access it. " +
			"An apply never sends the report. Destroying it archives the report. " +
			"Changes made in the Costory UI are overwritten on the next apply, including widgets and destinations added there.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Report ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Name of the report.",
				Validators:          []validator.String{validate.NotBlank()},
			},
			"description":    widgetattr.OptionalText("Description of the report."),
			"status":         widgetattr.OptionalEnum("`INACTIVE` pauses the report. Defaults to `ACTIVE`.", []string{statusActive, "INACTIVE"}),
			"schedule":       scheduleAttribute(),
			"scout":          widgetattr.OptionalText("Name or ID of the scout that writes about the report.", validate.NotBlank()),
			"report_context": contextAttribute(),
			"widgets": schema.ListNestedAttribute{
				Required:            true,
				MarkdownDescription: "Widgets, in the order they are sent.",
				NestedObject:        widgetObject(),
			},
			"destinations": schema.ListNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Who receives the report: one entry per channel or group of emails. Required unless the report has copies.",
				NestedObject:        destinationObject(),
			},
			"team_copies": teamCopiesAttribute(),
			"filter_copies": schema.ListNestedAttribute{
				Optional:            true,
				MarkdownDescription: "One copy per entry, each with its own filter and destination. At most 50.",
				Validators:          []validator.List{validate.AtMost(maxCopies)},
				NestedObject:        filterCopyObject(),
			},
			"tag_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: "IDs of the tags on the report. When never set, Terraform leaves the tags alone. " +
					"Removing it after it was set removes the tags.",
			},
			"access": accessObject.Attribute(""),
		},
	}
}
