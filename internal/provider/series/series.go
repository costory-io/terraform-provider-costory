// Package series holds the `queries` attribute shared by the resources that
// draw or watch data: its schema, its checks at plan time and its conversion to
// and from the API.
package series

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

// Types of a series.
const (
	TypeCost           = "cost"
	TypeUsage          = "usage"
	TypeMetric         = "metric"
	TypeFormula        = "formula"
	TypeBudget         = "budget"
	TypeExternalMetric = "externalMetric"
)

var (
	aggregators   = []string{"SUM", "AVG", "MAX", "MIN"}
	shiftUnits    = []string{"DAY", "WEEK", "MONTH"}
	windowPresets = []string{"WEEK", "MONTH"}
	gapMethods    = []string{"ZERO", "FORWARD_FILL", "LINEAR_INTERPOLATION", "SPREAD"}
	colorPalettes = []string{"DEFAULT", "PIYG", "RDYLBU", "CLASSIC"}
	providers     = []string{
		"amplitude", "azurestorage", "bigquery", "cloudmonitoring", "cloudwatch",
		"datadog", "push", "s3", "snowflake", "tsuga",
	}
)

// fields lists the attributes that only some types accept.
var fields = map[string][]string{
	TypeCost:    {"filter", "cost_type", "currency", "group_by", "aggregator", "reducer", "shift_amount", "shift_unit", "exclude_group_by_value", "color_palette"},
	TypeUsage:   {"filter", "metric_id", "group_by", "aggregator", "reducer", "shift_amount", "shift_unit", "exclude_group_by_value", "color_palette"},
	TypeMetric:  {"metric_id", "raw_metric", "group_by", "unit_override", "aggregator", "reducer", "shift_amount", "shift_unit", "color_palette"},
	TypeFormula: {"formula", "unit_override", "shift_amount", "shift_unit"},
	TypeBudget:  {"budget_version_id", "budget_line_value", "group_by", "color_palette"},
	TypeExternalMetric: {
		"provider", "integration_id", "query", "metric_name", "aggregator", "group_by_fields", "conditions",
		"date_column", "metric_column", "gap_filling_method", "unit_override", "color_palette",
	},
}

// required lists the attributes each type needs.
var required = map[string][]string{
	TypeUsage:          {"metric_id"},
	TypeMetric:         {"metric_id"},
	TypeFormula:        {"formula"},
	TypeBudget:         {"budget_version_id"},
	TypeExternalMetric: {"provider", "integration_id"},
}

// Types returns the types a series can have.
func Types() []string {
	return []string{TypeCost, TypeUsage, TypeMetric, TypeFormula, TypeBudget, TypeExternalMetric}
}

// IsFiltered reports whether the cost filters of a dashboard apply to a type.
func IsFiltered(seriesType any) bool {
	return seriesType == TypeCost || seriesType == TypeUsage
}

// Options adapts the series to the resource that uses them.
type Options struct {
	// ChartTypes are the chart types the resource can draw.
	ChartTypes []string
	// ChartTypeDetails completes the description of `chart_type`.
	ChartTypeDetails string
	// Inherits names what `cost_type`, `currency` and `group_by` come from when
	// they are left out, for example "the dashboard".
	Inherits string
}

func quoted(values []string) string {
	return "`" + strings.Join(values, "`, `") + "`"
}

func only(types ...string) string {
	return " Only for " + quoted(types) + "."
}

// NestedObject returns the schema of one series.
func NestedObject(options Options) schema.NestedAttributeObject {
	inherited := " Defaults to the one of " + options.Inherits + "."
	text := func(description string, validators ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{Optional: true, MarkdownDescription: description, Validators: validators}
	}
	enum := func(description string, values []string) schema.StringAttribute {
		return text(description+" One of: "+quoted(values)+".", validate.OneOf(values...))
	}

	chartType := enum("How the series is drawn.", options.ChartTypes)
	chartType.MarkdownDescription += options.ChartTypeDetails

	return schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
		"type": schema.StringAttribute{
			Required:            true,
			MarkdownDescription: "What the series measures. One of: " + quoted(Types()) + ".",
			Validators:          []validator.String{validate.OneOf(Types()...)},
		},
		"name": schema.StringAttribute{
			Required:            true,
			MarkdownDescription: "Short name used in formulas, such as `a`: letters, digits and underscores. Put the label in `alias`.",
			Validators:          []validator.String{nameValidator{}},
		},
		"alias":      text("Label shown in the chart, at most 50 characters.", validate.NotBlank()),
		"chart_type": chartType,
		"visible": schema.BoolAttribute{
			Optional:            true,
			MarkdownDescription: "Set to `false` to hide the series. Formulas can still use it.",
		},
		"filter": text("Cost filter as a CEL expression, for example `cos_service_name == \"AmazonEC2\"`."+only(TypeCost, TypeUsage),
			validate.NotBlank()),
		"cost_type":         enum("Cost metric."+inherited+only(TypeCost), validate.CostTypes()),
		"currency":          enum("Currency of the costs."+inherited+only(TypeCost), validate.Currencies),
		"metric_id":         text("ID of the usage metric or of the saved metric."+only(TypeUsage, TypeMetric), validate.NotBlank()),
		"raw_metric":        text("Name of the metric in its source, when `metric_id` does not hold it."+only(TypeMetric), validate.NotBlank()),
		"budget_version_id": text("ID of a budget version, such as `costory_budget.aws.version_ids[\"Initial\"]`."+only(TypeBudget), validate.NotBlank()),
		"budget_line_value": text("Draws one line of the budget, by its value. Omit it for the whole budget." + only(TypeBudget)),
		"group_by": schema.ListAttribute{
			ElementType: types.StringType,
			Optional:    true,
			MarkdownDescription: "Columns that split the series, in order. Defaults to those of " + options.Inherits + "; use `[]` for no split. " +
				"A `budget` series never takes them by default and accepts one column. All split series of a chart need the same columns." +
				only(TypeCost, TypeUsage, TypeMetric, TypeBudget),
		},
		"formula":       text("Formula over the names of other series, for example `a / b`."+only(TypeFormula), validate.NotBlank()),
		"unit_override": text("Unit shown with the values, for example `%` or `USD`."+only(TypeMetric, TypeFormula, TypeExternalMetric), validate.NotBlank()),
		"aggregator": enum("How values are combined over each step. Defaults to `SUM`; an `externalMetric` with no `query` has no default."+
			only(TypeCost, TypeUsage, TypeMetric, TypeExternalMetric), aggregators),
		"reducer": enum("How the steps are combined into the total."+only(TypeCost, TypeUsage, TypeMetric), aggregators),
		"shift_amount": schema.Int64Attribute{
			Optional:            true,
			MarkdownDescription: "Moves the series in time by this many `shift_unit`, for example `1` to draw the month before." + only(TypeCost, TypeUsage, TypeMetric, TypeFormula),
		},
		"shift_unit": enum("Unit of `shift_amount`."+only(TypeCost, TypeUsage, TypeMetric, TypeFormula), shiftUnits),
		"rolling_aggregation": schema.SingleNestedAttribute{
			Optional:            true,
			MarkdownDescription: "Combines each step with the ones before it, for example for a cumulative sum.",
			Attributes: map[string]schema.Attribute{
				"aggregator": schema.StringAttribute{
					Required:            true,
					MarkdownDescription: "One of: " + quoted(aggregators) + ".",
					Validators:          []validator.String{validate.OneOf(aggregators...)},
				},
				"window": schema.SingleNestedAttribute{
					Required:            true,
					MarkdownDescription: "Steps to combine. Set exactly one attribute.",
					Attributes: map[string]schema.Attribute{
						"preset":          enum("Since the start of the week or month.", windowPresets),
						"previous_preset": enum("The whole previous week or month.", windowPresets),
						"relative_days": schema.Int64Attribute{
							Optional:            true,
							MarkdownDescription: "This many days back.",
							Validators:          []validator.Int64{validate.IntBetween(1, 36500)},
						},
					},
				},
			},
		},
		"exclude_group_by_value": schema.SingleNestedAttribute{
			Optional:            true,
			MarkdownDescription: "Leaves out the values that already had costs before the period, to show only the new ones. Needs one `group_by` column." + only(TypeCost, TypeUsage),
			Attributes: map[string]schema.Attribute{
				"source": schema.SingleNestedAttribute{
					Required:            true,
					MarkdownDescription: "Where the known values come from.",
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							Required:            true,
							MarkdownDescription: "`indexation`.",
							Validators:          []validator.String{validate.OneOf("indexation")},
						},
					},
				},
			},
		},
		"color_palette": enum("Colors of a series split by columns. Defaults to `DEFAULT`."+
			only(TypeCost, TypeUsage, TypeMetric, TypeBudget, TypeExternalMetric), colorPalettes),
		"color_index": schema.Int64Attribute{
			Optional:            true,
			MarkdownDescription: "Position of the color in the palette, from 0, for a series with no split. Defaults to the position of the series in `queries`.",
			Validators:          []validator.Int64{validate.IntBetween(0, 1000)},
		},
		"provider":       enum("Provider of the metric. It must match the integration."+only(TypeExternalMetric), providers),
		"integration_id": text("ID of the integration that reads the metric."+only(TypeExternalMetric), validate.NotBlank()),
		"query":          text("Datadog query, sent as is. When it is set, `metric_name`, `aggregator`, `group_by_fields` and `conditions` have no effect."+only(TypeExternalMetric), validate.NotBlank()),
		"metric_name":    text("Name of the metric at the provider, or of the table."+only(TypeExternalMetric), validate.NotBlank()),
		"group_by_fields": schema.ListAttribute{
			ElementType:         types.StringType,
			Optional:            true,
			MarkdownDescription: "Fields of the provider that split the series, at most 7." + only(TypeExternalMetric),
		},
		"conditions":         text("Filter, in the syntax of the provider."+only(TypeExternalMetric), validate.NotBlank()),
		"date_column":        text("Date column, for a metric read from a table."+only(TypeExternalMetric), validate.NotBlank()),
		"metric_column":      text("Value column, for a metric read from a table."+only(TypeExternalMetric), validate.NotBlank()),
		"gap_filling_method": enum("How days with no value are filled. Needed for a metric read from a table."+only(TypeExternalMetric), gapMethods),
	}}
}

// ToAPI renames, in place, the fields whose attribute is named differently.
func ToAPI(query map[string]any) {
	for attribute, field := range renames(query["type"]) {
		move(query, attribute, field)
	}
}

// FromAPI undoes ToAPI.
func FromAPI(query map[string]any) {
	for attribute, field := range renames(query["type"]) {
		move(query, field, attribute)
	}
}

func renames(seriesType any) map[string]string {
	switch seriesType {
	case TypeCost:
		return map[string]string{"filter": "filterCel", "costType": "metricId"}
	case TypeUsage:
		return map[string]string{"filter": "filterCel"}
	case TypeBudget:
		return map[string]string{"budgetVersionId": "budgetId"}
	}
	return nil
}

func move(object map[string]any, from, to string) {
	if value, ok := object[from]; ok {
		delete(object, from)
		object[to] = value
	}
}

// accepts reports whether a type has the attribute.
func accepts(seriesType, attribute string) bool {
	return slices.Contains(fields[seriesType], attribute)
}

// typedAttributes returns the attributes that only some types accept.
func typedAttributes() []string {
	seen := map[string]bool{}
	names := []string{}
	for _, attributes := range fields {
		for _, name := range attributes {
			if !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}

func acceptedBy(attribute string) string {
	names := []string{}
	for _, seriesType := range Types() {
		if accepts(seriesType, attribute) {
			names = append(names, seriesType)
		}
	}
	return fmt.Sprintf("%s is only for a series of type %s.", attribute, strings.Join(names, ", "))
}
