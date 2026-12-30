package widgetattr

import (
	"maps"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

// AggByPeriod is the step that gives one value for the whole period.
const AggByPeriod = "Period"

var (
	// ChartTypes are the ways to draw a series.
	ChartTypes = []string{"LINE", "BAR", "AREA", "DONUT", "TABLE", "WATERFALL", "GAUGE", "TREEMAP"}
	// periodChartTypes draw the whole widget over one period.
	periodChartTypes  = []string{"DONUT", "GAUGE", "TREEMAP"}
	compareChartTypes = []string{"WATERFALL", "TABLE", "KPI_BREAKDOWN"}
	// Steps are the values of `agg_by`.
	Steps = []string{"Hour", "Day", "Week", "Month", AggByPeriod}
	// DatePresets are the periods relative to today.
	DatePresets = []string{
		"TRAILING_1_DAYS", "TRAILING_3_DAYS", "TRAILING_7_DAYS", "TRAILING_30_DAYS", "TRAILING_45_DAYS", "TRAILING_90_DAYS",
		"TRAILING_14_WEEKS", "MTD", "QTD", "YTD", "CURRENT_MONTH", "CURRENT_QUARTER", "CURRENT_YEAR", "LAST_WEEK", "LAST_MONTH",
		"LAST_3_MONTHS", "LAST_6_MONTHS", "LAST_12_MONTHS", "LAST_4_YEARS", "LAST_INVOICE_MONTH",
	}
	statuses = []string{"good", "bad", "warning", "neutral"}
)

// Quoted lists values in a description.
func Quoted(values []string) string {
	return "`" + strings.Join(values, "`, `") + "`"
}

// OptionalText returns an optional string attribute.
func OptionalText(description string, validators ...validator.String) schema.StringAttribute {
	return schema.StringAttribute{Optional: true, MarkdownDescription: description, Validators: validators}
}

// OptionalEnum returns an optional attribute that takes one of values.
func OptionalEnum(description string, values []string) schema.StringAttribute {
	return OptionalText(description+" One of: "+Quoted(values)+".", validate.OneOf(values...))
}

// RequiredEnum returns a required attribute that takes one of values.
func RequiredEnum(description string, values []string) schema.StringAttribute {
	attribute := OptionalEnum(description, values)
	attribute.Optional, attribute.Required = false, true
	return attribute
}

// OptionalBool returns an optional boolean attribute.
func OptionalBool(description string) schema.BoolAttribute {
	return schema.BoolAttribute{Optional: true, MarkdownDescription: description}
}

// OptionalInt returns an optional number from low to high. math.MaxInt64 stands
// for no maximum.
func OptionalInt(description string, low, high int64) schema.Int64Attribute {
	return schema.Int64Attribute{Optional: true, MarkdownDescription: description, Validators: []validator.Int64{validate.IntBetween(low, high)}}
}

// OptionalList returns an optional list of strings.
func OptionalList(description string, validators ...validator.List) schema.ListAttribute {
	return schema.ListAttribute{ElementType: types.StringType, Optional: true, MarkdownDescription: description, Validators: validators}
}

// OptionalObject returns an optional nested attribute.
func OptionalObject(description string, attributes map[string]schema.Attribute) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{Optional: true, MarkdownDescription: description, Attributes: attributes}
}

// Compare returns the `compare` attribute of a chart.
func Compare() schema.SingleNestedAttribute {
	return OptionalObject("Compares the period with another one. Use `{}` for the previous period as a waterfall.", map[string]schema.Attribute{
		"chart_type": OptionalEnum("How the comparison is drawn. Defaults to `WATERFALL`.", compareChartTypes),
		"from":       OptionalText("First day to compare with, as `YYYY-MM-DD`. Defaults to the previous period.", Date()),
		"to":         OptionalText("Last day to compare with, as `YYYY-MM-DD`.", Date()),
	})
}

func thresholdSteps(description string, attributes map[string]schema.Attribute) schema.ListNestedAttribute {
	all := map[string]schema.Attribute{
		"from":   schema.Float64Attribute{Required: true, MarkdownDescription: "Value from which the step applies."},
		"status": RequiredEnum("Color of the step.", statuses),
	}
	maps.Copy(all, attributes)
	return schema.ListNestedAttribute{
		Required:            true,
		MarkdownDescription: description + " The highest one reached applies.",
		NestedObject:        schema.NestedAttributeObject{Attributes: all},
	}
}

// DisplayOptions returns the `display_options` attribute of a chart.
func DisplayOptions() schema.SingleNestedAttribute {
	requiredLabel := schema.StringAttribute{Required: true, MarkdownDescription: "Word shown with the color."}
	axes := func(description string) schema.ListAttribute {
		return schema.ListAttribute{
			ElementType: types.StringType, Required: true,
			MarkdownDescription: description + " Any of: `groupBy`, `query`, `time`, outer first.",
			Validators:          []validator.List{validate.SomeOf("groupBy", "query", "time")},
		}
	}

	return OptionalObject("How a table, a KPI or a gauge is shown.", map[string]schema.Attribute{
		"sort": OptionalObject("Order of the rows of a table.", map[string]schema.Attribute{
			"by": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`groupBy`, `current`, `previous`, `change`, `absChange`, `changePercent` or the name of a series.",
			},
			"query":     OptionalText("Name of the series that `by` applies to.", validate.NotBlank()),
			"direction": OptionalEnum("Defaults to `DESC`.", []string{"ASC", "DESC"}),
		}),
		"hide_empty_rows": OptionalBool("Hides the rows of a table that are close to zero."),
		"top_n":           OptionalInt("Number of rows of a table, from 1 to 100.", 1, 100),
		"show_total":      OptionalBool("Shows a total in a table."),
		"precision":       OptionalInt("Number of decimals, from 0 to 6.", 0, 6),
		"pivot": OptionalObject("What the rows and columns of a table are. Each axis is used once.", map[string]schema.Attribute{
			"rows":    axes("Axes on the rows."),
			"columns": axes("Axes on the columns."),
		}),
		"series": schema.MapNestedAttribute{
			Optional:            true,
			MarkdownDescription: "How each series is shown in a table, keyed by the name of the series.",
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"comparison_columns": OptionalList("Columns of a comparison table, in order. Any of: `previous`, `current`, `change`, `changePercent`.",
					validate.SomeOf("previous", "current", "change", "changePercent")),
				"cell_style": OptionalEnum("Defaults to `number`.", []string{"number", "bar", "progress"}),
			}},
		},
		"kpi": OptionalObject("Options of a KPI: a `compare` with `chart_type = \"KPI_BREAKDOWN\"`.", map[string]schema.Attribute{
			"show": OptionalObject("What the tile shows. Everything by default.", map[string]schema.Attribute{
				"change_pct":    OptionalBool("Shows the change in percent."),
				"change_amount": OptionalBool("Shows the change as an amount."),
				"previous":      OptionalBool("Shows the previous value."),
			}),
			"color_mode": OptionalEnum("What takes the color.", []string{"badge", "value", "background"}),
			"align":      OptionalEnum("Position of the text.", []string{"left", "center"}),
			"empty_text": OptionalText("Text shown when there is no data."),
			"queries": schema.MapNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Colors of each tile, keyed by the name of the series.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"good_when": OptionalEnum("Direction that is good.", []string{"down", "up", "neutral"}),
					"thresholds": OptionalObject("Colors by value. They replace `good_when`.", map[string]schema.Attribute{
						"on":    RequiredEnum("What the steps apply to.", []string{"changePct", "value"}),
						"base":  RequiredEnum("Color below the first step.", statuses),
						"steps": thresholdSteps("Steps of the color.", nil),
					}),
				}},
			},
		}),
		"gauge": OptionalObject("Options of a `GAUGE`.", map[string]schema.Attribute{
			"value": OptionalText("Name of the series that fills the gauge.", validate.NotBlank()),
			"max": OptionalObject("What a full gauge is.", map[string]schema.Attribute{
				"kind":  RequiredEnum("Where the maximum comes from.", []string{"query", "fixed"}),
				"query": OptionalText("Name of the series, usually a budget. For the kind `query`.", validate.NotBlank()),
				"value": schema.Float64Attribute{Optional: true, MarkdownDescription: "Number, where 1 is 100% for a series in `%`. For the kind `fixed`."},
			}),
			"show": OptionalObject("What the gauge shows. Everything by default.", map[string]schema.Attribute{
				"amount":   OptionalBool("Shows the amount."),
				"forecast": OptionalBool("Shows the forecast."),
				"status":   OptionalBool("Shows the status."),
			}),
			"color_by": OptionalEnum("What picks the color. Defaults to `forecast` when there is one.", []string{"forecast", "actual"}),
			"thresholds": OptionalObject("Colors by percentage of the maximum.", map[string]schema.Attribute{
				"base": schema.SingleNestedAttribute{
					Required:            true,
					MarkdownDescription: "Color and label below the first step.",
					Attributes: map[string]schema.Attribute{
						"status": RequiredEnum("Color.", statuses),
						"label":  requiredLabel,
					},
				},
				"steps": thresholdSteps("Steps of the color, where `from` is a percentage: 80 is 80%.", map[string]schema.Attribute{
					"label":          requiredLabel,
					"forecast_label": OptionalText("Replaces `label` when only the forecast reaches the step."),
				}),
			}),
			"empty_text": OptionalText("Text shown when the maximum is missing."),
		}),
	})
}
