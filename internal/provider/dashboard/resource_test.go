package dashboard

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func cost(extra object) object {
	query := object{"type": "cost", "name": "a"}
	for name, value := range extra {
		query[name] = value
	}
	return query
}

func chart(title string, extra object) object {
	widget := object{"type": "chart", "title": title, "queries": []any{cost(nil)}}
	for name, value := range extra {
		widget[name] = value
	}
	return widget
}

func with(base, extra object) object {
	out := object{}
	for _, source := range []object{base, extra} {
		for name, value := range source {
			out[name] = value
		}
	}
	return out
}

func fullConfig() object {
	return object{
		"name": "FinOps",
		"dashboard_context": object{
			"date_preset": "LAST_3_MONTHS", "group_by": []any{"cos_provider"}, "cost_type": "cost",
			"filter": "cos_provider  in [\"AWS\"]",
		},
		"widgets": []any{
			object{"type": "text", "title": "Notes", "text_content": "# Hi", "w": 3},
			chart("Spend", object{
				"limit":    10,
				"scope_id": "s1", "extend_dashboard_conditions": false,
				"compare":         object{"chart_type": "KPI_BREAKDOWN"},
				"display_options": object{"kpi": object{"queries": object{"total_cost": object{"good_when": "down"}}}},
				"queries":         []any{object{"type": "cost", "name": "total_cost", "filter": "a  ==  \"b\"", "cost_type": "list_cost", "group_by": []any{}}},
			}),
			chart("Share", object{"queries": []any{cost(object{"chart_type": "DONUT", "color_palette": "PIYG"})}}),
			chart("Ratio", object{"forecast_days": 7, "queries": []any{
				cost(object{"visible": false, "extend_dashboard_conditions": false}),
				object{"type": "budget", "name": "b", "budget_version_id": "ver-1", "color_index": 3},
				object{"type": "formula", "name": "c", "formula": "a / b", "unit_override": "%"},
			}}),
			chart("CPU", object{"x": 8, "y": 2, "w": 4, "h": 2, "queries": []any{object{
				"type": "externalMetric", "name": "x", "provider": "datadog", "integration_id": "i1", "query": "avg:system.cpu.user{*}",
			}}}),
		},
	}
}

func TestDashboardIsSentInTheContractOfTheAPI(t *testing.T) {
	h := newHarness(t)
	h.Apply(fullConfig())
	h.expectWrites("POST")

	expect(t, "request", h.api.lastBody, object{
		"name": "FinOps", "description": "",
		"dashboardContext": object{
			"datePreset": "LAST_3_MONTHS", "groupBy": []any{"cos_provider"}, "metricId": "cost", "conditionsCel": "cos_provider  in [\"AWS\"]",
		},
		"widgets": []any{
			object{"type": "text", "title": "Notes", "textContent": "# Hi", "w": 3},
			object{"type": "chart", "title": "Spend", "limit": 10, "scopeId": "s1", "extendDashboardConditions": false,
				"compare":        object{"chartType": "KPI_BREAKDOWN"},
				"displayOptions": object{"kpi": object{"queries": object{"total_cost": object{"goodWhen": "down"}}}},
				"queries":        []any{object{"type": "cost", "name": "total_cost", "filterCel": "a  ==  \"b\"", "metricId": "list_cost", "groupBy": []any{}}}},
			object{"type": "chart", "title": "Share",
				"queries": []any{object{"type": "cost", "name": "a", "chartType": "DONUT", "colorPalette": "PIYG"}}},
			object{"type": "chart", "title": "Ratio", "forecastDays": 7, "queries": []any{
				object{"type": "cost", "name": "a", "visible": false, "extendDashboardConditions": false},
				object{"type": "budget", "name": "b", "budgetId": "ver-1", "colorIndex": 3},
				object{"type": "formula", "name": "c", "formula": "a / b", "unitOverride": "%"},
			}},
			object{"type": "chart", "title": "CPU", "x": 8, "y": 2, "w": 4, "h": 2, "queries": []any{object{
				"type": "externalMetric", "name": "x", "provider": "datadog", "integrationId": "i1", "query": "avg:system.cpu.user{*}",
			}}},
		},
	})
	h.ExpectChange(fullConfig(), false, "the API completed and formatted the dashboard")
	h.ExpectChange(fullConfig(), false, "a second refresh")
}

func page(widgets ...any) object {
	return object{"name": "D", "dashboard_context": object{"date_preset": "MTD"}, "widgets": widgets}
}

func threeWidgets() object {
	return page(chart("One", nil), chart("Two", nil), chart("Three", nil))
}

func TestWidgetsKeepTheirID(t *testing.T) {
	month := object{"agg_by": "Month"}
	cases := map[string]struct {
		widgets []any
		want    []string
	}{
		"added at the top": {[]any{chart("New", nil), chart("One", nil), chart("Two", nil), chart("Three", nil)},
			[]string{"New:<nil>", "One:w1", "Two:w2", "Three:w3"}},
		"removed":             {[]any{chart("Two", nil), chart("Three", nil)}, []string{"Two:w2", "Three:w3"}},
		"moved and changed":   {[]any{chart("Three", month), chart("One", nil), chart("Two", nil)}, []string{"Three:w3", "One:w1", "Two:w2"}},
		"renamed and changed": {[]any{chart("One", nil), chart("New", month), chart("Three", nil)}, []string{"One:w1", "New:w2", "Three:w3"}},
		"another type":        {[]any{object{"type": "text", "title": "One", "text_content": "x"}, chart("Two", nil), chart("Three", nil)}, []string{"One:<nil>", "Two:w2", "Three:w3"}},
		"same title twice":    {[]any{chart("One", month), chart("One", nil), chart("Two", nil), chart("Three", nil)}, []string{"One:<nil>", "One:w1", "Two:w2", "Three:w3"}},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.Apply(threeWidgets())
			h.Apply(page(test.widgets...))
			h.expectWrites("POST", "PUT")
			expect(t, "IDs", h.sentIDs(), test.want)
			h.ExpectChange(page(test.widgets...), false, "after the update")
		})
	}
}

func TestChangesMadeInTheApp(t *testing.T) {
	config := func() object {
		return with(threeWidgets(), object{"dashboard_context": object{"date_preset": "MTD", "filter": "a  ==  \"b\""}})
	}
	one, two, three := chart("One", nil), chart("Two", nil), chart("Three", nil)
	cases := map[string]struct {
		change func(api *fakeAPI)
		want   []any
	}{
		"filter": {
			func(api *fakeAPI) { api.dashboard["dashboardContext"].(object)["conditionsCel"] = "a == \"c\"" },
			[]any{one, two, three},
		},
		"title and series": {
			func(api *fakeAPI) {
				widget := api.widget("One")
				queriesOf(widget)[0]["alias"] = "Cost"
				widget["title"] = "Renamed"
			},
			[]any{chart("Renamed", object{"queries": []any{cost(object{"alias": "Cost"})}}), two, three},
		},
		"moved and resized": {
			func(api *fakeAPI) { api.widget("One")["y"], api.widget("Two")["w"] = float64(6), float64(4) },
			[]any{chart("One", object{"y": 6}), chart("Two", object{"w": 4}), three},
		},
		"returned in another order": {
			func(api *fakeAPI) {
				widgets := api.dashboard["widgets"].([]any)
				widgets[0], widgets[2] = widgets[2], widgets[0]
				api.widget("Three")["title"] = "Last"
			},
			[]any{one, two, chart("Last", nil)},
		},
		"added": {
			func(api *fakeAPI) {
				added := object{"id": "new", "type": "text", "title": "New", "textContent": "x", "x": 0.0, "y": 0.0, "w": 12.0, "h": 2.0}
				api.dashboard["widgets"] = append([]any{added}, api.dashboard["widgets"].([]any)...)
			},
			[]any{one, two, three, object{"type": "text", "title": "New", "text_content": "x", "x": 0, "y": 0, "w": 12, "h": 2}},
		},
		"removed": {
			func(api *fakeAPI) { api.dashboard["widgets"] = api.dashboard["widgets"].([]any)[1:] },
			[]any{two, three},
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.Apply(config())
			test.change(h.api)
			h.ExpectChange(config(), true, "after a change in the app")
			expect(t, "widgets", h.widgets(), test.want)
			if filter := h.Current()["dashboard_context"].(object)["filter"]; name == "filter" && filter != "a == \"c\"" {
				t.Fatalf("filter = %v", filter)
			}
			h.Refresh()
			expect(t, "widgets after a second refresh", h.widgets(), test.want)
			h.Apply(config())
			h.expectWrites("POST", "PUT")
			h.ExpectChange(config(), false, "after the change is undone")
		})
	}
}

// The API can only return the flag of the widget once no series follows.
func TestSeriesStopsFollowingTheDashboardInTheApp(t *testing.T) {
	config := page(chart("One", object{
		"extend_dashboard_conditions": false,
		"queries":                     []any{cost(object{"extend_dashboard_conditions": true})},
	}))
	h := newHarness(t)
	h.Apply(config)
	widget := h.api.dashboard["widgets"].([]any)[0].(object)
	if widget["extendDashboardConditions"] != true {
		t.Fatal("the API returns the flag of the series on the widget")
	}
	h.ExpectChange(config, false, "the API moved the flag to the widget")
	widget["extendDashboardConditions"] = false
	h.ExpectChange(config, true, "the series was detached in the app")
}

func TestImport(t *testing.T) {
	h := newHarness(t)
	h.Apply(fullConfig())
	h.api.setTags([]any{"t1"})
	h.api.writes = nil
	if err := h.TryImport("dash-1"); err != nil {
		t.Fatal(err)
	}
	state := h.Current()
	expect(t, "first widget", state["widgets"].([]any)[0],
		object{"type": "text", "title": "Notes", "text_content": "# Hi", "x": 0, "y": 0, "w": 3, "h": 2})
	expect(t, "tag_ids", state["tag_ids"], []any{"t1"})
	if state["access"] == nil {
		t.Fatal("an import must load the access")
	}
	h.expectWrites()

	delete(state, "id")
	h.api.dashboard["unsupported"] = []any{object{"widgetId": "w2", "title": "Spend", "settings": []any{"deleted line"}}}
	h.Refresh()
	if len(h.Warnings) != 1 || !strings.Contains(h.Warnings[0], `widget "Spend": deleted line`) {
		t.Fatalf("warnings = %q", h.Warnings)
	}
	if err := h.TryImport("dash-1"); err == nil || !strings.Contains(err.Error(), `widget "Spend": deleted line`) {
		t.Fatalf("import error = %v", err)
	}
}

func TestTagsAndAccess(t *testing.T) {
	h := newHarness(t)
	plain := threeWidgets()
	h.Apply(plain)
	h.api.setTags([]any{"ui"})
	h.ExpectChange(plain, false, "tags and access that were never set")

	tagged := with(plain, object{"tag_ids": []any{"t1"}, "access": object{"organization": "READER"}})
	h.Apply(tagged)
	h.expectWrites("POST", "PATCH [t1]", "PUT access")
	h.ExpectChange(tagged, false, "after both are set")

	h.Apply(plain)
	h.expectWrites("PATCH []")
}

func TestFailedWritesKeepWhatWasDone(t *testing.T) {
	config := with(threeWidgets(), object{"access": object{"organization": "READER"}})

	limited := newHarness(t)
	limited.api.limitedKey = true
	if err := limited.TryApply(config); err == nil || !limited.State.IsNull() {
		t.Fatalf("a key that cannot set the access must not create the dashboard: %v", err)
	}
	limited.expectWrites()

	h := newHarness(t)
	h.api.rejectAccess = true
	if err := h.TryApply(config); err == nil {
		t.Fatal("want an error")
	}
	expect(t, "id", h.Current()["id"], "dash-1")
	expect(t, "access", h.Current()["access"], nil)
	h.api.rejectAccess = false
	h.expectWrites("POST")
	h.Apply(config)
	h.expectWrites("PUT access")

	h.api.rejectTags = true
	renamed := with(config, object{"name": "E", "tag_ids": []any{"gone"}})
	if err := h.TryApply(renamed); err == nil || !strings.Contains(err.Error(), "TAG_NOT_FOUND") {
		t.Fatalf("error = %v", err)
	}
	expect(t, "name", h.Current()["name"], "E")
	expect(t, "tag_ids", h.Current()["tag_ids"], nil)
}

func TestDashboardDeletedInTheApp(t *testing.T) {
	h := newHarness(t)
	h.Apply(threeWidgets())
	h.api.dashboard = nil
	h.Refresh()
	if !h.State.IsNull() {
		t.Fatal("the dashboard must leave the state")
	}
}

func TestInvalidConfigurations(t *testing.T) {
	valid := threeWidgets()
	single := func(widget object) object {
		return object{"name": "D", "widgets": []any{widget}}
	}
	donut := []any{cost(object{"chart_type": "DONUT"})}
	cases := map[string]struct {
		config object
		want   string
	}{
		"half a position":      {single(chart("W", object{"date_preset": "MTD", "x": 0})), "Set x and y together"},
		"outside the grid":     {single(chart("W", object{"date_preset": "MTD", "x": 8, "y": 0, "w": 6})), "Widget too wide"},
		"text with series":     {single(object{"type": "text", "title": "W", "text_content": "x", "queries": []any{cost(nil)}}), "queries is only for a chart"},
		"text with a limit":    {single(object{"type": "text", "title": "W", "text_content": "", "limit": 5}), "limit is only for a chart"},
		"waterfall by period":  {single(chart("W", object{"agg_by": "Period", "queries": []any{cost(object{"chart_type": "WATERFALL"})}})), "Set chart_type to DONUT"},
		"scope not used":       {single(chart("W", object{"date_preset": "MTD", "scope_id": "s1"})), "Set extend_dashboard_conditions = false"},
		"scope on one series":  {single(chart("W", object{"date_preset": "MTD", "scope_id": "s1", "extend_dashboard_conditions": false, "queries": []any{cost(object{"extend_dashboard_conditions": true})}})), "Set extend_dashboard_conditions = false"},
		"filter on a formula":  {single(chart("W", object{"date_preset": "MTD", "queries": []any{cost(nil), object{"type": "formula", "name": "b", "formula": "a", "extend_dashboard_conditions": false}}})), "only for a series of type cost, usage"},
		"scope on a budget":    {single(chart("W", object{"date_preset": "MTD", "scope_id": "s1", "extend_dashboard_conditions": false, "queries": []any{object{"type": "budget", "name": "a", "budget_version_id": "v"}}})), "only filters cost and usage"},
		"text without content": {single(object{"type": "text", "title": "W"}), "needs text_content"},
		"chart without series": {single(object{"type": "chart", "title": "W"}), "needs queries"},
		"donut with compare":   {single(chart("W", object{"queries": donut, "compare": object{}})), "does not work with chart_type DONUT"},
		"donut by month":       {single(chart("W", object{"queries": donut, "agg_by": "Month"})), "one value for the whole period"},
		"donut and a line":     {single(chart("W", object{"queries": []any{donut[0], object{"type": "cost", "name": "b"}}})), "Mixed chart types"},
		"bar over the period":  {single(chart("W", object{"agg_by": "Period"})), "Set chart_type to DONUT"},
		"two periods":          {single(chart("W", object{"date_preset": "MTD", "from": "2026-01-01", "to": "2026-01-31"})), "Conflicting periods"},
		"half a period":        {single(chart("W", object{"from": "2026-01-01"})), "Incomplete period"},
		"end before start":     {single(chart("W", object{"from": "2026-02-01", "to": "2026-01-31"})), "to is before from"},
		"date format":          {single(chart("W", object{"from": "01/02/2026", "to": "2026-01-31"})), "YYYY-MM-DD"},
		"no period":            {single(chart("W", nil)), "Set the period of the chart here"},
		"null series":          {single(chart("W", object{"queries": []any{nil}})), "A series cannot be null"},
		"null scoped series":   {single(chart("W", object{"date_preset": "MTD", "scope_id": "s1", "extend_dashboard_conditions": false, "queries": []any{nil}})), "A series cannot be null"},
		"null widget":          {object{"name": "D", "widgets": []any{nil}}, "A widget cannot be null"},
		"series":               {single(chart("W", object{"queries": []any{object{"type": "usage", "name": "a"}}})), "needs metric_id"},
	}
	h := newHarness(t)
	if err := h.Validate(valid); err != nil {
		t.Fatal(err)
	}
	if err := h.Validate(fullConfig()); err != nil {
		t.Fatal(err)
	}
	for name, test := range cases {
		if err := h.Validate(test.config); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", name, err, test.want)
		}
	}
}

// An unknown value can turn out to be null, so it conflicts with nothing yet.
func TestUnknownValuesAreAccepted(t *testing.T) {
	h := newHarness(t)
	config := object{
		"name":              "D",
		"dashboard_context": object{"date_preset": tftypes.UnknownValue, "start_date": "2026-01-01"},
		"widgets": []any{chart("W", object{
			"x": tftypes.UnknownValue, "h": 200,
			"queries": []any{object{
				"type": "externalMetric", "name": "a", "provider": "datadog", "integration_id": "i",
				"query": tftypes.UnknownValue, "metric_name": "m", "aggregator": "SUM",
			}},
		})},
	}
	if err := h.Validate(config); err != nil {
		t.Fatal(err)
	}
}
