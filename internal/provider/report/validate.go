package report

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/series"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

// dataAttributes read the series of a widget.
var dataAttributes = []string{"queries", "agg_by", "date_preset", "from", "to", "forecast_days", "extend_dashboard_conditions", "scope_id"}

// widgetAttributes lists what each type accepts besides its title and
// description. The first one is required.
var widgetAttributes = map[string][]string{
	widgetGraph: append([]string{"queries", "compare", "limit", "display_options"}, dataAttributes...),
	widgetDigest: append([]string{
		"queries", "compare", "display", "show_value", "show_delta", "show_relative_delta", "top_largest_absolute_change",
		"min_absolute_diff", "min_relative_diff", "additional_group_by", "use_dashboard_group_by", "enable_ai_investigation",
	}, dataAttributes...),
	widgetTopFlop:      append([]string{"queries", "top_n", "flop_n", "cut_off", "comparison"}, dataAttributes...),
	widgetText:         append([]string{"content_markdown", "comparison"}, dataAttributes...),
	widgetDashboardPDF: {"dashboard_id", "date_preset", "from", "to"},
	widgetDivider:      {},
}

func (r *reportResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config model
	diags := &resp.Diagnostics
	diags.Append(req.Config.Get(ctx, &config)...)
	if diags.HasError() {
		return
	}

	validateSchedule(config.Schedule, diags)
	widgetattr.ValidatePeriod(path.Root("report_context"), config.Context, "start_date", "end_date", diags)
	validateDestinations(config, diags)
	validateFilterCopies(config.FilterCopies, diags)
	if teams, ok := config.TeamCopies.Attributes()["team_ids"].(types.Set); ok && !teams.IsUnknown() &&
		widgetattr.Text(config.TeamCopies, "mode") == teamCopiesOnly {
		at := path.Root("team_copies").AtName("team_ids")
		if len(teams.Elements()) == 0 {
			diags.AddAttributeError(at, "Missing team", "Set at least one team, or remove team_copies.")
		}
		if len(teams.Elements()) > maxCopies {
			diags.AddAttributeError(at, "Too many teams", fmt.Sprintf("ONLY takes at most %d teams.", maxCopies))
		}
	}

	if config.Widgets.IsUnknown() {
		return
	}
	hasDivider := false
	for i, widget := range widgetattr.Objects(config.Widgets) {
		if widget.IsUnknown() {
			continue
		}
		at := path.Root("widgets").AtListIndex(i)
		if widget.IsNull() {
			diags.AddAttributeError(at, "Missing widget", "A widget cannot be null. Remove it from the list.")
			continue
		}
		if widgetattr.Text(widget, "type") == widgetDivider {
			if hasDivider {
				diags.AddAttributeError(at, "Second divider", "A report has at most one DIVIDER.")
			}
			hasDivider = true
		}
		validateWidget(at, widget, config, diags)
	}
}

func validateSchedule(schedule types.Object, diags *diag.Diagnostics) {
	attributes := schedule.Attributes()
	if schedule.IsNull() || validate.AnyUnknown(schedule, attributes["period"], attributes["weekday"]) {
		return
	}
	at, weekly := path.Root("schedule").AtName("weekday"), widgetattr.Text(schedule, "period") == periodWeekly
	if weekly && validate.IsMissing(attributes["weekday"]) {
		diags.AddAttributeError(at, "Missing weekday", "A WEEKLY report needs weekday, from 0 for Sunday to 6 for Saturday.")
	}
	if !weekly && validate.IsSet(attributes["weekday"]) {
		diags.AddAttributeError(at, "Attribute not used by this schedule", "weekday is only for a WEEKLY report.")
	}
}

// validateRecipients checks that an object names one kind of recipient.
func validateRecipients(at path.Path, object types.Object, diags *diag.Diagnostics) {
	attributes := object.Attributes()
	targets := map[string][]string{
		channelSlack: {"slack_channel_id", "default_channel"},
		channelTeams: {"teams_channel_id"},
		channelEmail: {"emails", "all_users"},
	}
	for _, flag := range []string{"default_channel", "all_users"} {
		if value, ok := attributes[flag].(types.Bool); ok && validate.IsSet(value) && !value.ValueBool() {
			diags.AddAttributeError(at.AtName(flag), "Invalid value", flag+" can only be true. Remove it otherwise.")
			return
		}
	}
	if attributes["team_id"].IsUnknown() || attributes["channel"].IsUnknown() {
		return
	}
	if validate.IsSet(attributes["team_id"]) {
		for _, name := range []string{"channel", "slack_channel_id", "default_channel", "teams_channel_id", "emails", "all_users"} {
			if validate.IsSet(attributes[name]) {
				diags.AddAttributeError(at.AtName(name), "Conflicting destinations", name+" does not work with team_id: the team has its own destination.")
			}
		}
		return
	}
	channel := widgetattr.Text(object, "channel")
	if channel == "" {
		diags.AddAttributeError(at.AtName("channel"), "Missing destination", "Set channel, or team_id.")
		return
	}
	own, known := targets[channel]
	if !known {
		return
	}
	for _, other := range channels {
		for _, name := range targets[other] {
			if other != channel && validate.IsSet(attributes[name]) {
				diags.AddAttributeError(at.AtName(name), "Attribute not used by this channel", fmt.Sprintf("%s is only for the channel %s.", name, other))
			}
		}
	}
	set, unknown := 0, false
	for _, name := range own {
		unknown = unknown || attributes[name].IsUnknown()
		if validate.IsSet(attributes[name]) {
			set++
		}
	}
	if emails, ok := attributes["emails"].(types.Set); ok && validate.IsSet(emails) {
		if len(emails.Elements()) == 0 {
			set--
		}
		for _, element := range emails.Elements() {
			if email, _ := element.(types.String); validate.IsSet(element) && !validate.IsEmail(email.ValueString()) {
				diags.AddAttributeError(at.AtName("emails"), "Invalid email", fmt.Sprintf("%q is not an email address.", email.ValueString()))
			}
		}
	}
	if !unknown && set != 1 {
		diags.AddAttributeError(at.AtName(own[0]), "Missing destination", fmt.Sprintf("The channel %s needs %s.", channel, strings.Join(own, " or ")))
	}
}

func hasCopies(config model) bool {
	return !config.TeamCopies.IsNull() || config.FilterCopies.IsUnknown() || len(config.FilterCopies.Elements()) > 0
}

func validateDestinations(config model, diags *diag.Diagnostics) {
	root := path.Root("destinations")
	if config.Destinations.IsUnknown() {
		return
	}
	if len(config.Destinations.Elements()) == 0 && !hasCopies(config) {
		diags.AddAttributeError(root, "Missing destination", "Set at least one destination, team_copies or filter_copies: the report would reach no one.")
	}
	for i, destination := range widgetattr.Objects(config.Destinations) {
		at := root.AtListIndex(i)
		if destination.IsUnknown() {
			continue
		}
		if destination.IsNull() {
			diags.AddAttributeError(at, "Missing destination", "A destination cannot be null. Remove it from the list.")
			continue
		}
		validateRecipients(at, destination, diags)
		own, _ := destination.Attributes()["report_context"].(types.Object)
		widgetattr.ValidatePeriod(at.AtName("report_context"), own, "start_date", "end_date", diags)
		if validate.IsSet(own.Attributes()["start_date"]) && validate.IsSet(config.Context.Attributes()["date_preset"]) {
			diags.AddAttributeError(at.AtName("report_context").AtName("start_date"), "Dates not used",
				"The date_preset of the report wins over these dates. Use a date_preset here, or dates in the report_context of the report.")
		}
	}
}

func validateFilterCopies(copies types.List, diags *diag.Diagnostics) {
	labels := map[string]bool{}
	for i, filterCopy := range widgetattr.Objects(copies) {
		at := path.Root("filter_copies").AtListIndex(i)
		if filterCopy.IsUnknown() {
			continue
		}
		if filterCopy.IsNull() {
			diags.AddAttributeError(at, "Missing copy", "A copy cannot be null. Remove it from the list.")
			continue
		}
		attributes := filterCopy.Attributes()
		if validate.IsMissing(attributes["filter"]) && validate.IsMissing(attributes["scope_id"]) {
			diags.AddAttributeError(at.AtName("filter"), "Missing filter", "A copy needs filter, scope_id or both.")
		}
		if label := strings.ToLower(strings.TrimSpace(widgetattr.Text(filterCopy, "label"))); label != "" {
			if labels[label] {
				diags.AddAttributeError(at.AtName("label"), "Duplicate label", fmt.Sprintf("Two copies are named %q.", label))
			}
			labels[label] = true
		}
		validateCopyDestination(at, filterCopy, diags)
	}
}

func validateCopyDestination(at path.Path, filterCopy types.Object, diags *diag.Diagnostics) {
	one, several := filterCopy.Attributes()["destination"], filterCopy.Attributes()["destinations"]
	if validate.AnyUnknown(one, several) {
		return
	}
	if validate.IsSet(one) == validate.IsSet(several) {
		diags.AddAttributeError(at.AtName("destination"), "Missing destination", "A copy needs either destination or destinations.")
		return
	}
	recipients := copyRecipients(filterCopy)
	if len(recipients) == 0 {
		diags.AddAttributeError(at.AtName("destinations"), "Missing destination", "Set at least one destination.")
	}
	channel := ""
	for i, recipient := range recipients {
		itemAt := at.AtName("destination")
		if validate.IsSet(several) {
			itemAt = at.AtName("destinations").AtListIndex(i)
		}
		if recipient.IsUnknown() {
			continue
		}
		if recipient.IsNull() {
			diags.AddAttributeError(itemAt, "Missing destination", "A destination cannot be null. Remove it from the list.")
			continue
		}
		validateRecipients(itemAt, recipient, diags)
		if len(recipients) == 1 {
			continue
		}
		for _, alone := range []string{"team_id", "all_users", "default_channel"} {
			if validate.IsSet(recipient.Attributes()[alone]) {
				diags.AddAttributeError(itemAt.AtName(alone), "Conflicting destinations", alone+" must be the only destination of a copy.")
			}
		}
		if next := widgetattr.Text(recipient, "channel"); channel == "" {
			channel = next
		} else if next != "" && next != channel {
			diags.AddAttributeError(itemAt.AtName("channel"), "Conflicting destinations",
				"The destinations of a copy are of the same channel. Add another copy with its own label.")
		}
	}
}

// fromReport reports whether every message has a setting for its widgets, from
// the report or from each destination. An unknown one may have it.
func fromReport(config model, lacks func(object types.Object) bool) bool {
	if !lacks(config.Context) || config.Destinations.IsUnknown() {
		return true
	}
	if hasCopies(config) || len(config.Destinations.Elements()) == 0 {
		return false
	}
	return !slices.ContainsFunc(widgetattr.Objects(config.Destinations), func(destination types.Object) bool {
		own, _ := destination.Attributes()["report_context"].(types.Object)
		return !destination.IsUnknown() && lacks(own)
	})
}

func lacksPeriod(object types.Object) bool { return widgetattr.LacksPeriod(object, "start_date") }

func lacksGroupBy(object types.Object) bool {
	return !object.IsUnknown() && validate.IsMissing(object.Attributes()["group_by"])
}

func validateWidget(at path.Path, widget types.Object, config model, diags *diag.Diagnostics) {
	attributes := widget.Attributes()
	widgetType := widgetattr.Text(widget, "type")
	accepted, known := widgetAttributes[widgetType]
	if !known {
		return
	}
	for name, value := range attributes {
		if validate.IsSet(value) && !slices.Contains([]string{"type", "title", "description"}, name) && !slices.Contains(accepted, name) {
			diags.AddAttributeError(at.AtName(name), "Attribute not used by this widget", fmt.Sprintf("%s is not for a %s widget.", name, widgetType))
		}
	}
	if len(accepted) > 0 && validate.IsMissing(attributes[accepted[0]]) {
		diags.AddAttributeError(at.AtName(accepted[0]), "Missing attribute", fmt.Sprintf("A %s widget needs %s.", widgetType, accepted[0]))
		return
	}
	widgetattr.ValidatePeriod(at, widget, "from", "to", diags)
	if comparison, ok := attributes["comparison"].(types.Object); ok {
		validateComparison(at.AtName("comparison"), comparison, diags)
	}
	if widgetType == widgetDashboardPDF && hasCopies(config) {
		diags.AddAttributeWarning(at.AtName("dashboard_id"), "Check the attached dashboard",
			"A copy does not filter its saved and external metrics, and filters a budget only when it matches one of its lines.")
	}
	if !slices.Contains(accepted, "queries") {
		return
	}
	if validate.IsMissing(attributes["queries"]) {
		for _, name := range dataAttributes {
			if validate.IsSet(attributes[name]) {
				diags.AddAttributeError(at.AtName(name), "Attribute not used by this widget", name+" needs queries.")
			}
		}
		return
	}

	queries, _ := attributes["queries"].(types.List)
	diags.Append(series.Validate(at.AtName("queries"), queries)...)
	if widgetattr.LacksPeriod(widget, "from") && !fromReport(config, lacksPeriod) {
		diags.AddAttributeError(at.AtName("date_preset"), "Missing period", "Set the period of the widget here, or for every widget in report_context.")
	}
	compare, _ := attributes["compare"].(types.Object)
	widgetattr.ValidatePeriod(at.AtName("compare"), compare, "from", "to", diags)
	if widgetType == widgetGraph {
		widgetattr.ValidateChart(at, widget, queries, compare, diags)
	} else {
		validateCostSeries(at, widgetType, queries, diags)
	}
	if widgetType == widgetDigest {
		validateSplit(at, attributes, queries, config, diags)
	}
	if hasCopies(config) {
		warnUnfiltered(at.AtName("queries"), queries, diags)
	}
}

func validateComparison(at path.Path, comparison types.Object, diags *diag.Diagnostics) {
	attributes := comparison.Attributes()
	if comparison.IsNull() || validate.AnyUnknown(comparison, attributes["kind"], attributes["from"], attributes["to"]) {
		return
	}
	custom := widgetattr.Text(comparison, "kind") == comparisonCustom
	if custom != validate.IsSet(attributes["from"]) || custom != validate.IsSet(attributes["to"]) {
		diags.AddAttributeError(at.AtName("from"), "Invalid comparison", "Set from and to with the kind CUSTOM, and only then.")
		return
	}
	if from, to := widgetattr.Text(comparison, "from"), widgetattr.Text(comparison, "to"); from > to {
		diags.AddAttributeError(at.AtName("to"), "Invalid comparison", "to is before from.")
	}
}

func isHidden(query types.Object) bool {
	visible, _ := query.Attributes()["visible"].(types.Bool)
	return validate.IsSet(visible) && !visible.ValueBool()
}

// firstCost returns the first visible series that reads costs. The second value
// is false when it depends on a value that is not known yet.
func firstCost(queries types.List) (types.Object, bool) {
	if queries.IsUnknown() {
		return types.Object{}, false
	}
	for _, query := range widgetattr.Objects(queries) {
		if query.IsUnknown() || validate.AnyUnknown(query.Attributes()["type"], query.Attributes()["visible"]) {
			return types.Object{}, false
		}
		if !isHidden(query) && series.IsFiltered(widgetattr.Text(query, "type")) {
			return query, true
		}
	}
	return types.Object{}, true
}

// validateCostSeries checks the series of a widget that is not a chart.
func validateCostSeries(at path.Path, widgetType string, queries types.List, diags *diag.Diagnostics) {
	for i, query := range widgetattr.Objects(queries) {
		for _, name := range []string{"chart_type", "color_index", "color_palette"} {
			if validate.IsSet(query.Attributes()[name]) {
				diags.AddAttributeError(at.AtName("queries").AtListIndex(i).AtName(name), "Attribute not used by this widget", name+" is only for a GRAPH_SNAPSHOT.")
			}
		}
	}
	if first, known := firstCost(queries); known && first.IsNull() && len(queries.Elements()) > 0 {
		diags.AddAttributeError(at.AtName("queries"), "Missing series", fmt.Sprintf("A %s widget needs a visible series of type cost or usage.", widgetType))
	}
}

// validateSplit checks that a digest has a first level.
func validateSplit(at path.Path, widget map[string]attr.Value, queries types.List, config model, diags *diag.Diagnostics) {
	additional, _ := widget["additional_group_by"].(types.List)
	first, known := firstCost(queries)
	if !known || first.IsNull() || additional.IsUnknown() || len(additional.Elements()) > 0 || first.Attributes()["group_by"].IsUnknown() {
		return
	}
	own, _ := first.Attributes()["group_by"].(types.List)
	follows, _ := widget["use_dashboard_group_by"].(types.Bool)
	ignoresReport := validate.IsSet(follows) && !follows.ValueBool()
	if len(own.Elements()) == 0 && (ignoresReport || !fromReport(config, lacksGroupBy)) {
		diags.AddAttributeError(at.AtName("additional_group_by"), "Missing split",
			"A digest needs a column to split by: set group_by in report_context, or additional_group_by here. With use_dashboard_group_by = false, the one of the report has no effect.")
	}
}

// warnUnfiltered tells that every copy can show the same values.
func warnUnfiltered(at path.Path, queries types.List, diags *diag.Diagnostics) {
	const summary = "Same values in every copy"
	for i, query := range widgetattr.Objects(queries) {
		switch seriesType := widgetattr.Text(query, "type"); seriesType {
		case series.TypeMetric, series.TypeExternalMetric:
			diags.AddAttributeWarning(at.AtListIndex(i), summary,
				fmt.Sprintf("A copy does not filter a series of type %s: each recipient sees all its values.", seriesType))
		case series.TypeBudget:
			if validate.IsMissing(query.Attributes()["budget_line_value"]) {
				diags.AddAttributeWarning(at.AtListIndex(i), summary,
					"A copy filters a budget only when it matches one of its lines. Otherwise each recipient sees the whole budget.")
			}
		}
	}
}
