package widgetattr

import (
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

// ValidatePeriod checks the dates of an object: a preset, or both ends.
func ValidatePeriod(at path.Path, object types.Object, start, end string, diags *diag.Diagnostics) {
	if object.IsNull() || object.IsUnknown() {
		return
	}
	attributes := object.Attributes()
	if validate.AnyUnknown(attributes["date_preset"], attributes[start], attributes[end]) {
		return
	}
	if validate.IsSet(attributes[start]) != validate.IsSet(attributes[end]) {
		diags.AddAttributeError(at.AtName(start), "Incomplete period", fmt.Sprintf("Set %s and %s together.", start, end))
	}
	if validate.IsSet(attributes["date_preset"]) && validate.IsSet(attributes[start]) {
		diags.AddAttributeError(at.AtName("date_preset"), "Conflicting periods", fmt.Sprintf("Set date_preset, or %s and %s, not both.", start, end))
	}
	from, to := Text(object, start), Text(object, end)
	if from != "" && to != "" && from > to {
		diags.AddAttributeError(at.AtName(end), "Invalid period", fmt.Sprintf("%s is before %s.", end, start))
	}
}

// LacksPeriod reports whether an object sets no period. start is the attribute of
// its first day.
func LacksPeriod(object types.Object, start string) bool {
	return !object.IsUnknown() && validate.IsMissing(object.Attributes()["date_preset"]) && validate.IsMissing(object.Attributes()[start])
}

// visibleChartTypes returns the chart type of each series that is drawn.
func visibleChartTypes(widget types.Object) []string {
	queries, _ := widget.Attributes()["queries"].(types.List)
	chartTypes := []string{}
	for _, element := range queries.Elements() {
		query, _ := element.(types.Object)
		if visible, ok := query.Attributes()["visible"].(types.Bool); ok && validate.IsSet(visible) && !visible.ValueBool() {
			continue
		}
		chartTypes = append(chartTypes, Text(query, "chart_type"))
	}
	return chartTypes
}

// fullyKnown reports whether the attributes that pick the chart are known.
func fullyKnown(queries types.List) bool {
	if queries.IsUnknown() {
		return false
	}
	for _, element := range queries.Elements() {
		query, _ := element.(types.Object)
		if query.IsUnknown() || validate.AnyUnknown(query.Attributes()["chart_type"], query.Attributes()["visible"]) {
			return false
		}
	}
	return true
}

// ValidateChart checks that the chart types of a widget can be drawn together,
// over its step.
func ValidateChart(at path.Path, widget types.Object, queries types.List, compare types.Object, diags *diag.Diagnostics) {
	if !fullyKnown(queries) || compare.IsUnknown() || widget.Attributes()["agg_by"].IsUnknown() {
		return
	}
	drawn := visibleChartTypes(widget)
	aggBy := Text(widget, "agg_by")
	for _, chartType := range periodChartTypes {
		if !slices.Contains(drawn, chartType) {
			continue
		}
		if slices.ContainsFunc(drawn, func(other string) bool { return other != chartType }) {
			diags.AddAttributeError(at.AtName("queries"), "Mixed chart types",
				chartType+" covers the whole widget: set it on every visible series, or set visible = false on the others.")
		}
		if !compare.IsNull() {
			diags.AddAttributeError(at.AtName("compare"), "Attribute not used by this chart", "compare does not work with chart_type "+chartType+".")
		}
		if aggBy != "" && aggBy != AggByPeriod {
			diags.AddAttributeError(at.AtName("agg_by"), "Invalid step", fmt.Sprintf("%s shows one value for the whole period: remove agg_by, or set it to %s.", chartType, AggByPeriod))
		}
		return
	}
	drawsOverTime := func(chartType string) bool {
		return slices.Contains([]string{"", "LINE", "BAR", "AREA", "WATERFALL"}, chartType)
	}
	if aggBy == AggByPeriod && compare.IsNull() && len(drawn) > 0 && drawsOverTime(drawn[0]) {
		diags.AddAttributeError(at.AtName("agg_by"), "Invalid step",
			"With one value for the whole period, the app draws a donut. Set chart_type to DONUT, or pick another agg_by.")
	}
}
