package dashboard

import (
	"context"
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
	widgetText  = "text"
	widgetChart = "chart"

	gridColumns = 12
)

func contextAttribute() schema.SingleNestedAttribute {
	return widgetattr.OptionalObject("Settings that every chart follows unless it sets its own.", map[string]schema.Attribute{
		"date_preset": widgetattr.OptionalEnum("Period of the charts, relative to today. Set either this or `start_date` and `end_date`.", widgetattr.DatePresets),
		"start_date":  widgetattr.OptionalText("First day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"end_date":    widgetattr.OptionalText("Last day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"group_by":    widgetattr.OptionalList("Columns that split the cost, usage and saved metric series, in order."),
		"filter": widgetattr.OptionalText("Cost filter as a CEL expression, for example `cos_provider == \"AWS\"`. It applies to the cost and usage series, on top of their own.",
			validate.NotBlank()),
		"cost_type": widgetattr.OptionalEnum("Cost metric. Defaults to `cost`.", validate.CostTypes()),
		"currency":  widgetattr.OptionalEnum("Currency of the costs. Defaults to `USD`.", validate.Currencies),
		"scope_id":  widgetattr.OptionalText("ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies to every chart that does not set `extend_dashboard_conditions = false`.", validate.NotBlank()),
	})
}

func widgetObject() schema.NestedAttributeObject {
	return schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
		"type":         widgetattr.RequiredEnum("Kind of widget.", []string{widgetText, widgetChart}),
		"title":        schema.StringAttribute{Required: true, MarkdownDescription: "Title of the widget."},
		"description":  widgetattr.OptionalText("Description of the widget."),
		"w":            widgetattr.OptionalInt("Width, from 1 to 12 columns. Defaults to a width that fits the chart.", 1, gridColumns),
		"h":            widgetattr.OptionalInt("Height, in grid rows. Defaults to a height that fits the chart.", 1, math.MaxInt64),
		"x":            widgetattr.OptionalInt("Column of the left edge, from 0. Set it with `y` for an exact position.", 0, gridColumns-1),
		"y":            widgetattr.OptionalInt("Grid row of the top edge, from 0. Set it with `x`.", 0, math.MaxInt64),
		"text_content": widgetattr.OptionalText("Markdown of a `text` widget. `file(\"notes.md\")` works well here."),
		"agg_by": widgetattr.OptionalEnum("Step of a chart. `Period` gives one value for the whole period. Defaults to `Period` for `DONUT`, `GAUGE` and `TREEMAP`, else to `Month`.",
			widgetattr.Steps),
		"date_preset":                 widgetattr.OptionalEnum("Period of this chart, in place of the one of the dashboard.", widgetattr.DatePresets),
		"from":                        widgetattr.OptionalText("First day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"to":                          widgetattr.OptionalText("Last day of a fixed period, as `YYYY-MM-DD`.", widgetattr.Date()),
		"forecast_days":               widgetattr.OptionalInt("Days to forecast after the period. For the end of the current month, quarter or year, use a `CURRENT_*` `date_preset` instead.", 1, math.MaxInt32),
		"compare":                     widgetattr.Compare(),
		"limit":                       widgetattr.OptionalInt("Number of groups drawn before the rest is summed as Others. Defaults to a number that fits the chart. For a table, set `display_options.top_n` instead.", 1, 1000),
		"extend_dashboard_conditions": widgetattr.OptionalBool("Set to `false` to ignore the `filter` and the `scope_id` of the dashboard."),
		"scope_id": widgetattr.OptionalText("ID of a team scope for this chart alone, such as `costory_team.platform.scope_id`. It filters the cost and usage series, and needs `extend_dashboard_conditions = false`.",
			validate.NotBlank()),
		"display_options": widgetattr.DisplayOptions(),
		"queries": schema.ListNestedAttribute{
			Optional:            true,
			MarkdownDescription: "Series of a chart, from 1 to 26.",
			NestedObject:        seriesObject(),
		},
	}}
}

// seriesObject adds to a series what only a dashboard has.
func seriesObject() schema.NestedAttributeObject {
	object := series.NestedObject(series.Options{
		ChartTypes: widgetattr.ChartTypes,
		ChartTypeDetails: " Defaults to `LINE`. `DONUT`, `GAUGE` and `TREEMAP` cover the whole widget: set them on every visible series, " +
			"with no `compare`. A `compare` replaces the chart type.",
		Inherits: "the dashboard",
	})
	object.Attributes["extend_dashboard_conditions"] = widgetattr.OptionalBool("For this series alone: whether it follows the `filter` and the `scope_id` of the dashboard. " +
		"Defaults to the one of the widget. Only for `cost`, `usage`.")
	return object
}

// widgetType is the type of one widget.
func widgetType() types.ObjectType {
	return widgetObject().Type().(types.ObjectType)
}

func contextType() types.ObjectType {
	return contextAttribute().GetType().(types.ObjectType)
}

func (r *dashboardResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a Costory dashboard: its settings, its widgets, and optionally its tags and who can access it. " +
			"Changes made in the Costory UI are overwritten on the next apply, including widgets added there.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Dashboard ID.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Name of the dashboard.",
				Validators:          []validator.String{validate.NotBlank()},
			},
			"description":       widgetattr.OptionalText("Description of the dashboard."),
			"dashboard_context": contextAttribute(),
			"widgets": schema.ListNestedAttribute{
				Required: true,
				MarkdownDescription: "Widgets, in order. Those with no `x` and `y` fill the page from left to right, then from top to bottom, below the ones that have them. " +
					"In each row, they grow to fill the 12 columns and share the tallest height.",
				NestedObject: widgetObject(),
			},
			"tag_ids": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				MarkdownDescription: "IDs of the tags on the dashboard. When never set, Terraform leaves the tags alone. " +
					"Removing it after it was set removes the tags.",
			},
			"access": accessObject.Attribute(""),
		},
	}
}
