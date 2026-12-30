package dashboard

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/series"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

func (r *dashboardResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config model
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	widgetattr.ValidatePeriod(path.Root("dashboard_context"), config.Context, "start_date", "end_date", &resp.Diagnostics)
	if config.Widgets.IsUnknown() {
		return
	}
	for i, widget := range config.widgets() {
		if widget.IsUnknown() {
			continue
		}
		at := path.Root("widgets").AtListIndex(i)
		if widget.IsNull() {
			resp.Diagnostics.AddAttributeError(at, "Missing widget", "A widget cannot be null. Remove it from the list.")
			continue
		}
		validateWidget(at, widget, &resp.Diagnostics)
		if widgetattr.Text(widget, "type") == widgetChart && widgetattr.LacksPeriod(config.Context, "start_date") && widgetattr.LacksPeriod(widget, "from") {
			resp.Diagnostics.AddAttributeError(at.AtName("date_preset"), "Missing period",
				"Set the period of the chart here, or for every chart in dashboard_context.")
		}
	}
}

func validateWidget(at path.Path, widget types.Object, diags *diag.Diagnostics) {
	attributes := widget.Attributes()
	validatePlacement(at, widget, diags)
	switch widgetattr.Text(widget, "type") {
	case widgetText:
		if validate.IsMissing(attributes["text_content"]) {
			diags.AddAttributeError(at.AtName("text_content"), "Missing attribute", "A text widget needs text_content.")
		}
		for _, name := range []string{"queries", "agg_by", "date_preset", "from", "to", "forecast_days", "compare", "limit", "display_options", "extend_dashboard_conditions", "scope_id"} {
			if validate.IsSet(attributes[name]) {
				diags.AddAttributeError(at.AtName(name), "Attribute not used by this widget", name+" is only for a chart widget.")
			}
		}
	case widgetChart:
		if validate.IsMissing(attributes["queries"]) {
			diags.AddAttributeError(at.AtName("queries"), "Missing attribute", "A chart widget needs queries.")
			return
		}
		if validate.IsSet(attributes["text_content"]) {
			diags.AddAttributeError(at.AtName("text_content"), "Attribute not used by this widget", "text_content is only for a text widget.")
		}
		queries, _ := attributes["queries"].(types.List)
		diags.Append(series.Validate(at.AtName("queries"), queries)...)
		widgetattr.ValidatePeriod(at, widget, "from", "to", diags)
		compare, _ := attributes["compare"].(types.Object)
		widgetattr.ValidatePeriod(at.AtName("compare"), compare, "from", "to", diags)
		widgetattr.ValidateChart(at, widget, queries, compare, diags)
		validateDashboardFilter(at, attributes, queries, diags)
	}
}

// validateDashboardFilter checks which series follow the filters of the
// dashboard, and that a chart with its own scope has none that does.
func validateDashboardFilter(at path.Path, widget map[string]attr.Value, queries types.List, diags *diag.Diagnostics) {
	const flag = "extend_dashboard_conditions"
	filtered, follows, unknown := false, false, queries.IsUnknown()
	for i, element := range queries.Elements() {
		query, _ := element.(types.Object)
		if query.IsNull() {
			return
		}
		own := query.Attributes()[flag]
		if query.IsUnknown() || validate.AnyUnknown(query.Attributes()["type"], own) {
			unknown = true
			continue
		}
		if !series.IsFiltered(widgetattr.Text(query, "type")) {
			if validate.IsSet(own) {
				diags.AddAttributeError(at.AtName("queries").AtListIndex(i).AtName(flag), "Attribute not used by this series", flag+" is only for a series of type cost, usage.")
			}
			continue
		}
		filtered = true
		if validate.IsMissing(own) {
			own = widget[flag]
		}
		value, _ := own.(types.Bool)
		unknown = unknown || value.IsUnknown()
		follows = follows || value.IsNull() || value.ValueBool()
	}
	if !validate.IsSet(widget["scope_id"]) || unknown {
		return
	}
	if follows {
		diags.AddAttributeError(at.AtName("scope_id"), "Scope not used by this chart",
			"A chart that follows the dashboard uses the scope of the dashboard. Set extend_dashboard_conditions = false to give it its own.")
	}
	if !filtered {
		diags.AddAttributeError(at.AtName("scope_id"), "Scope not used by this chart", "scope_id only filters cost and usage series.")
	}
}

func validatePlacement(at path.Path, widget types.Object, diags *diag.Diagnostics) {
	x, y, w := widget.Attributes()["x"], widget.Attributes()["y"], widget.Attributes()["w"]
	if validate.AnyUnknown(x, y, w) {
		return
	}
	if validate.IsSet(x) != validate.IsSet(y) {
		diags.AddAttributeError(at.AtName("x"), "Incomplete position", "Set x and y together, or neither to place the widget after the previous one.")
	}
	if number(widget, "x")+number(widget, "w") > gridColumns {
		diags.AddAttributeError(at.AtName("w"), "Widget too wide", fmt.Sprintf("x + w cannot be more than %d columns.", gridColumns))
	}
}
