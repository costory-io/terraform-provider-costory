package report

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/provider/resourcetest"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

type object = resourcetest.Object

var expect = resourcetest.Expect

// fakeAPI is an in-memory /report-definitions API for one report. Like the real
// one, it formats filters its own way, leaves out the settings of a widget that
// have their default, and stores the destinations with the same settings as one.
type fakeAPI struct {
	t            *testing.T
	report       object
	nextID       int
	writes       []string
	lastBody     object
	limitedKey   bool
	rejectAccess bool
	grants       []any
}

func format(target object, field string) {
	if filter, ok := target[field].(string); ok {
		target[field] = strings.Join(strings.Fields(filter), " ")
	}
}

func fullContext(raw any) object {
	out := object{}
	for _, field := range []string{"metricId", "groupBy", "datePreset", "startDate", "endDate", "currency", "scopeId", "conditionsCel"} {
		out[field] = nil
	}
	sent, _ := raw.(object)
	maps.Copy(out, sent)
	format(out, "conditionsCel")
	return out
}

func (f *fakeAPI) save(body object) {
	f.lastBody = body
	raw, _ := json.Marshal(body)
	var stored object
	_ = json.Unmarshal(raw, &stored)
	stored["reportContext"] = fullContext(stored["reportContext"])
	for _, element := range stored["widgets"].([]any) {
		widget := element.(object)
		f.nextID++
		widget["id"] = fmt.Sprintf("w%d", f.nextID)
		for field, value := range (object{"title": "", "extendDashboardConditions": true, "cutOff": 10.0}) {
			if widget[field] == value {
				delete(widget, field)
			}
		}
		if widget["type"] == widgetTopFlop {
			for _, field := range []string{"topN", "flopN"} {
				if widget[field] == nil {
					widget[field] = 5.0
				}
			}
		}
		if text, ok := widget["contentMarkdown"].(string); ok {
			widget["contentMarkdown"] = strings.TrimSpace(text)
		}
		for _, query := range widgetattr.Queries(widget) {
			format(query, "filterCel")
			if widget["type"] == widgetGraph && query["chartType"] == nil {
				query["chartType"] = "LINE"
			}
		}
		if widget["queries"] != nil && widget["aggBy"] == nil {
			widget["aggBy"] = "Month"
			if widgetattr.Queries(widget)[0]["chartType"] == "DONUT" {
				widget["aggBy"] = "Period"
			}
		}
	}

	rows := []any{}
	for _, element := range stored["destinations"].([]any) {
		sent := element.(object)
		if sent["reportContext"] != nil {
			sent["reportContext"] = fullContext(sent["reportContext"])
		}
		i := slices.IndexFunc(rows, func(row any) bool {
			first, _ := row.(object)["destinationValues"].([]any)[0].(string)
			return row.(object)["destinationType"] == sent["destinationType"] && !strings.HasPrefix(first, "__") &&
				!strings.HasPrefix(sent["destinationValues"].([]any)[0].(string), "__") &&
				reflect.DeepEqual(row.(object)["reportContext"], sent["reportContext"])
		})
		if i < 0 {
			rows = append(rows, sent)
			continue
		}
		row := rows[i].(object)
		row["destinationValues"] = append(row["destinationValues"].([]any), sent["destinationValues"].([]any)...)
	}
	stored["destinations"] = rows
	for _, element := range stored["filterCopies"].([]any) {
		format(element.(object), "conditionsCel")
	}
	if ids, sent := stored["tagIds"].([]any); sent {
		f.setTags(ids...)
	}
	delete(stored, "tagIds")
	maps.Copy(f.report, stored)
}

func (f *fakeAPI) setTags(ids ...any) {
	tags := []any{}
	for _, id := range ids {
		tags = append(tags, object{"id": id})
	}
	f.report["tags"] = tags
}

func (f *fakeAPI) refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(object{"error": code, "reason": "refused"})
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body object
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("decode %s body: %v", r.Method, err)
		}
	}
	isReport := r.URL.Path == "/report-definitions/report-1"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/report-definitions":
		f.writes = append(f.writes, "POST")
		f.report = object{"id": "report-1", "unsupported": []any{}}
		f.setTags()
		f.grants = []any{object{"principalType": "USER", "role": "ADMIN", "userId": "key-user"}}
		f.save(body)
	case isReport && f.report == nil:
		f.refuse(w, http.StatusNotFound, "NOT_FOUND")
		return
	case r.Method == http.MethodPut && isReport:
		f.writes = append(f.writes, "PUT")
		f.save(body)
	case r.Method == http.MethodGet && isReport:
	case r.Method == http.MethodDelete && isReport:
		f.writes = append(f.writes, "DELETE")
		f.report = nil
		w.WriteHeader(http.StatusNoContent)
		return
	case strings.HasPrefix(r.URL.Path, "/access/report/"):
		switch {
		case f.limitedKey, r.Method == http.MethodPut && f.rejectAccess:
			f.refuse(w, http.StatusForbidden, "FORBIDDEN")
			return
		case !strings.HasPrefix(r.URL.Path, "/access/report/report-1"):
			f.refuse(w, http.StatusNotFound, "NOT_FOUND")
			return
		case r.Method == http.MethodPut:
			f.writes = append(f.writes, "PUT access")
			f.grants = body["grants"].([]any)
		}
		_ = json.NewEncoder(w).Encode(object{"grants": f.grants})
		return
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
		return
	}

	organization := any(nil)
	for _, grant := range f.grants {
		if grant.(object)["principalType"] == "ORGANIZATION" {
			organization = grant.(object)["role"]
		}
	}
	answer := maps.Clone(f.report)
	answer["access"] = object{"organizationRole": organization, "teamGrants": []any{}}
	_ = json.NewEncoder(w).Encode(answer)
}

func (f *fakeAPI) row(list string, index int) object {
	return f.report[list].([]any)[index].(object)
}

type harness struct {
	*resourcetest.Harness
	t   *testing.T
	api *fakeAPI
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	api := &fakeAPI{t: t}
	return &harness{Harness: resourcetest.New(t, "costory_report", NewResource, api), t: t, api: api}
}

func (h *harness) expectWrites(want ...string) {
	h.t.Helper()
	got := h.api.writes
	h.api.writes = nil
	if !slices.Equal(got, want) {
		h.t.Fatalf("writes = %q, want %q", got, want)
	}
}

func with(base object, extra object) object {
	out := maps.Clone(base)
	maps.Copy(out, extra)
	return out
}

func cost(extra object) object { return with(object{"type": "cost", "name": "a"}, extra) }

func widget(kind string, extra object) object {
	return with(object{"type": kind, "queries": []any{cost(nil)}}, extra)
}

func slack(id string) object { return object{"channel": "SLACK", "slack_channel_id": id} }

func weekly(extra object) object {
	return with(object{
		"name":           "Weekly",
		"schedule":       object{"period": "WEEKLY", "weekday": 1},
		"report_context": object{"date_preset": "LAST_WEEK", "group_by": "cos_service_name"},
		"widgets":        []any{widget("DIGEST", object{"title": "What changed"}), widget("GRAPH_SNAPSHOT", object{"title": "Trend"})},
		"destinations":   []any{slack("C1")},
	}, extra)
}

func fullConfig() object {
	return object{
		"name": "Costs", "description": "For everyone", "status": "INACTIVE", "scout": "Ada",
		"schedule": object{"period": "WEEKLY", "weekday": 0, "first_run_at": "2027-01-10"},
		"report_context": object{
			"date_preset": "LAST_WEEK", "group_by": "cos_service_name", "cost_type": "list_cost", "filter": "cos_provider  == 'GCP'",
		},
		"widgets": []any{
			object{"type": "TEXT", "content_markdown": "# Hi\n"},
			widget("DIGEST", object{"additional_group_by": []any{"cos_region"}, "min_absolute_diff": 5, "extend_dashboard_conditions": true}),
			widget("GRAPH_SNAPSHOT", object{"title": "Share", "queries": []any{cost(object{"chart_type": "DONUT", "color_palette": "PIYG", "filter": "a  == 'b'"})}}),
			widget("TOP_FLOP", object{"cut_off": 50, "comparison": object{"kind": "CUSTOM", "from": "2026-01-01", "to": "2026-01-31"}}),
			object{"type": "DIVIDER"},
			object{"type": "DASHBOARD_PDF", "dashboard_id": "dash-1", "date_preset": "MTD"},
		},
		"destinations": []any{
			slack("C1"),
			with(slack("C2"), object{"report_context": object{"filter": "cos_region  == 'eu'", "date_preset": "LAST_MONTH"}}),
			slack("C3"),
			object{"channel": "SLACK", "default_channel": true},
			object{"channel": "TEAMS", "teams_channel_id": "T1"},
			object{"channel": "EMAIL", "emails": []any{"ada@example.com", "grace@example.com"}},
			object{"channel": "EMAIL", "all_users": true},
			object{"team_id": "team-1"},
		},
		"team_copies": object{"mode": "ONLY", "team_ids": []any{"team-1", "team-2"}},
		"filter_copies": []any{
			object{"label": "Europe", "filter": "cos_region  == 'eu'", "destination": slack("CE")},
			object{"label": "Asia", "scope_id": "s1", "destinations": []any{slack("CA"), slack("CB")}},
		},
		"tag_ids": []any{"t1"},
	}
}

func TestReportIsSentInTheContractOfTheAPI(t *testing.T) {
	h := newHarness(t)
	h.Apply(fullConfig())
	h.expectWrites("POST")

	to := func(channel string, values ...any) object {
		return object{"destinationType": channel, "destinationValues": values}
	}
	plain := func(channel string, values ...any) object {
		return with(to(channel, values...), object{"reportContext": nil})
	}
	query := object{"type": "cost", "name": "a"}
	expect(t, "request", h.api.lastBody, object{
		"name": "Costs", "description": "For everyone", "status": "INACTIVE", "scout": "Ada",
		"schedule": object{"period": "WEEKLY", "weekday": 0, "firstRunAt": "2027-01-10"},
		"reportContext": object{
			"datePreset": "LAST_WEEK", "groupBy": "cos_service_name", "metricId": "list_cost", "conditionsCel": "cos_provider  == 'GCP'",
		},
		"widgets": []any{
			object{"type": "TEXT", "contentMarkdown": "# Hi\n"},
			object{"type": "DIGEST", "additionalGroupBy": []any{"cos_region"}, "minAbsoluteDiff": 5, "extendDashboardConditions": true, "queries": []any{query}},
			object{"type": "GRAPH_SNAPSHOT", "title": "Share", "queries": []any{with(query, object{"chartType": "DONUT", "colorPalette": "PIYG", "filterCel": "a  == 'b'"})}},
			object{"type": "TOP_FLOP", "cutOff": 50, "comparison": object{"kind": "CUSTOM", "from": "2026-01-01", "to": "2026-01-31"}, "queries": []any{query}},
			object{"type": "DIVIDER"},
			object{"type": "DASHBOARD_PDF", "dashboardId": "dash-1", "datePreset": "MTD"},
		},
		"destinations": []any{
			plain("SLACK", "C1"),
			with(to("SLACK", "C2"), object{"reportContext": object{"conditionsCel": "cos_region  == 'eu'", "datePreset": "LAST_MONTH"}}),
			plain("SLACK", "C3"),
			plain("SLACK", "__costory_default"),
			plain("TEAMS", "T1"),
			plain("EMAIL", "ada@example.com", "grace@example.com"),
			plain("EMAIL", "__costory_all_active_users"),
			plain("EMAIL", "__costory_team:team-1"),
		},
		"teamCopies": object{"mode": "ONLY", "teamIds": []any{"team-1", "team-2"}},
		"filterCopies": []any{
			with(to("SLACK", "CE"), object{"label": "Europe", "scopeId": nil, "conditionsCel": "cos_region  == 'eu'"}),
			with(to("SLACK", "CA", "CB"), object{"label": "Asia", "scopeId": "s1", "conditionsCel": nil}),
		},
		"tagIds": []any{"t1"},
	})
	h.ExpectChange(fullConfig(), false, "the API completed, formatted and grouped the report")
	h.ExpectChange(fullConfig(), false, "a second refresh")
}

// Everything the configuration can hold comes back from an import.
func TestImport(t *testing.T) {
	h := newHarness(t)
	h.Apply(fullConfig())
	h.api.writes = nil
	if err := h.TryImport("report-1"); err != nil {
		t.Fatal(err)
	}
	state, want := h.Current(), fullConfig()
	expect(t, "destinations", state["destinations"], []any{
		slack("C1"), slack("C3"),
		with(slack("C2"), object{"report_context": object{"filter": "cos_region == 'eu'", "date_preset": "LAST_MONTH"}}),
		want["destinations"].([]any)[3], want["destinations"].([]any)[4], want["destinations"].([]any)[5], want["destinations"].([]any)[6], want["destinations"].([]any)[7],
	})
	expect(t, "filter_copies", state["filter_copies"], []any{
		object{"label": "Europe", "filter": "cos_region == 'eu'", "destination": slack("CE")}, want["filter_copies"].([]any)[1],
	})
	for _, name := range []string{"name", "description", "status", "scout", "schedule", "team_copies", "tag_ids"} {
		expect(t, name, state[name], want[name])
	}
	expect(t, "report_context", state["report_context"], with(want["report_context"].(object), object{"filter": "cos_provider == 'GCP'"}))
	widgets := want["widgets"].([]any)
	// The API leaves out this default, adds others and trims the text.
	delete(widgets[1].(object), "extend_dashboard_conditions")
	for i, extra := range []object{{"content_markdown": "# Hi"}, {"agg_by": "Month"}, {"agg_by": "Period"}, {"agg_by": "Month", "top_n": 5, "flop_n": 5}} {
		widgets[i] = with(widgets[i].(object), extra)
	}
	widgetattr.Queries(widgets[2].(object))[0]["filter"] = "a == 'b'"
	expect(t, "widgets", state["widgets"], widgets)
	if state["access"] == nil {
		t.Fatal("an import must load the access")
	}
	delete(state, "id")
	if err := h.Validate(state); err != nil {
		t.Fatalf("the imported configuration must be valid: %v", err)
	}
	h.expectWrites()

	h.api.report["unsupported"] = []any{object{"location": `widget "Share"`, "settings": []any{"deleted budget"}}}
	h.Warnings = nil
	h.Refresh()
	if len(h.Warnings) != 1 || !strings.Contains(h.Warnings[0], `widget "Share": deleted budget`) {
		t.Fatalf("warnings = %q", h.Warnings)
	}
	if err := h.TryImport("report-1"); err == nil || !strings.Contains(err.Error(), `widget "Share": deleted budget`) {
		t.Fatalf("import error = %v", err)
	}
}

func TestRemovedSettingsAreCleared(t *testing.T) {
	h := newHarness(t)
	h.Apply(fullConfig())
	minimal := object{
		"name":         "Costs",
		"widgets":      []any{object{"type": "TEXT", "content_markdown": "Hi"}},
		"destinations": []any{slack("C1")},
	}
	h.Apply(minimal)
	h.expectWrites("POST", "PUT")
	expect(t, "request", h.api.lastBody, object{
		"name": "Costs", "description": "", "status": "ACTIVE", "scout": nil, "schedule": nil, "reportContext": object{},
		"widgets":      []any{object{"type": "TEXT", "contentMarkdown": "Hi"}},
		"destinations": []any{object{"destinationType": "SLACK", "destinationValues": []any{"C1"}, "reportContext": nil}},
		"teamCopies":   nil, "filterCopies": []any{}, "tagIds": []any{},
	})
	h.ExpectChange(minimal, false, "after the settings are removed")

	h.api.setTags("ui")
	h.ExpectChange(minimal, false, "tags that are no longer managed")
	h.Apply(with(minimal, object{"name": "Renamed"}))
	if _, sent := h.api.lastBody["tagIds"]; sent {
		t.Fatal("tags that are not managed must not be sent")
	}
}

func TestChangesMadeInTheApp(t *testing.T) {
	copies := []any{
		object{"label": "Europe", "filter": "r  == 'eu'", "destination": slack("CE")},
		object{"label": "Asia", "filter": "r  == 'as'", "destination": slack("CA")},
	}
	config := weekly(object{"filter_copies": copies, "destinations": []any{slack("C1"), slack("C2")}})
	cases := map[string]struct {
		change func(api *fakeAPI)
		field  string
		want   any
	}{
		"channel added": {
			func(api *fakeAPI) { api.row("destinations", 0)["destinationValues"] = []any{"C1", "C2", "C3"} },
			"destinations", []any{slack("C1"), slack("C2"), slack("C3")},
		},
		"destinations moved, one replaced": {
			func(api *fakeAPI) {
				api.row("destinations", 0)["destinationValues"] = []any{"C9", "C2"}
			},
			"destinations", []any{slack("C9"), slack("C2")},
		},
		"every destination removed": {
			func(api *fakeAPI) { api.report["destinations"] = []any{} }, "destinations", nil,
		},
		"paused": {func(api *fakeAPI) { api.report["status"] = "INACTIVE" }, "status", "INACTIVE"},
		"schedule removed": {
			func(api *fakeAPI) { api.report["schedule"] = nil }, "schedule", nil,
		},
		"day changed": {
			func(api *fakeAPI) { api.report["schedule"].(object)["weekday"] = 5.0 },
			"schedule", object{"period": "WEEKLY", "weekday": 5},
		},
		"copy changed, another added": {
			func(api *fakeAPI) {
				api.row("filterCopies", 1)["conditionsCel"] = "r == 'jp'"
				api.report["filterCopies"] = append(api.report["filterCopies"].([]any), object{
					"label": "US", "scopeId": "s1", "conditionsCel": nil, "destinationType": "EMAIL", "destinationValues": []any{"__costory_team:t1"},
				})
			},
			"filter_copies", []any{
				copies[0],
				object{"label": "Asia", "filter": "r == 'jp'", "destination": slack("CA")},
				object{"label": "US", "scope_id": "s1", "destination": object{"team_id": "t1"}},
			},
		},
		"copy removed": {
			func(api *fakeAPI) { api.report["filterCopies"] = api.report["filterCopies"].([]any)[1:] },
			"filter_copies", copies[1:],
		},
		"color of a series": {
			func(api *fakeAPI) { widgetattr.Queries(api.row("widgets", 1))[0]["colorPalette"] = "PIYG" },
			"widgets", []any{config["widgets"].([]any)[0], widget("GRAPH_SNAPSHOT", object{"title": "Trend", "queries": []any{cost(object{"color_palette": "PIYG"})}})},
		},
		"widgets moved": {
			func(api *fakeAPI) { slices.Reverse(api.report["widgets"].([]any)) },
			"widgets", []any{config["widgets"].([]any)[1], config["widgets"].([]any)[0]},
		},
		"widget added on top": {
			func(api *fakeAPI) {
				api.report["widgets"] = append([]any{object{"id": "new", "type": "DIVIDER"}}, api.report["widgets"].([]any)...)
			},
			"widgets", append([]any{object{"type": "DIVIDER"}}, config["widgets"].([]any)...),
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.Apply(config)
			test.change(h.api)
			h.ExpectChange(config, true, "after a change in the app")
			expect(t, test.field, h.Current()[test.field], test.want)
			h.Refresh()
			expect(t, test.field+" after a second refresh", h.Current()[test.field], test.want)
			h.Apply(config)
			h.expectWrites("POST", "PUT")
			h.ExpectChange(config, false, "after the change is undone")
		})
	}
}

func TestAccess(t *testing.T) {
	config := weekly(object{"access": object{"organization": "READER"}})

	limited := newHarness(t)
	limited.api.limitedKey = true
	if err := limited.TryApply(config); err == nil || !limited.State.IsNull() {
		t.Fatalf("a key that cannot set the access must not create the report: %v", err)
	}
	limited.expectWrites()

	h := newHarness(t)
	h.api.rejectAccess = true
	if err := h.TryApply(config); err == nil {
		t.Fatal("want an error")
	}
	expect(t, "id", h.Current()["id"], "report-1")
	expect(t, "access", h.Current()["access"], nil)
	h.api.rejectAccess = false
	h.expectWrites("POST")
	h.Apply(config)
	h.expectWrites("PUT access")
	expect(t, "grants", h.api.grants, []any{
		object{"principalType": "USER", "role": "ADMIN", "userId": "key-user"}, object{"principalType": "ORGANIZATION", "role": "READER"},
	})
	h.ExpectChange(config, false, "after the access is set")
}

func TestDestroyArchivesTheReport(t *testing.T) {
	h := newHarness(t)
	h.Apply(weekly(nil))
	h.Destroy()
	h.expectWrites("POST", "DELETE")
}

func TestReportArchivedInTheApp(t *testing.T) {
	h := newHarness(t)
	h.Apply(weekly(nil))
	h.api.report = nil
	h.Refresh()
	if !h.State.IsNull() {
		t.Fatal("the report must leave the state")
	}
}

func many(count int, element func(i int) any) []any {
	out := make([]any, count)
	for i := range out {
		out[i] = element(i)
	}
	return out
}

func TestUnchangedDestinationsStayAsWritten(t *testing.T) {
	h := newHarness(t)
	eu := with(slack("C2"), object{"report_context": object{"filter": "cos_region  == 'eu'"}})
	emails := object{"channel": "EMAIL", "emails": []any{"ada@example.com", "grace@example.com"}}
	h.Apply(weekly(object{"destinations": []any{slack("C1"), eu, emails, slack("C3")}}))
	h.api.row("destinations", 0)["destinationValues"] = []any{"C3", "C4"}
	h.Refresh()
	expect(t, "destinations", h.Current()["destinations"], []any{slack("C4"), eu, emails, slack("C3")})
}

func TestInvalidConfigurations(t *testing.T) {
	one := func(widget object) object { return weekly(object{"widgets": []any{widget}}) }
	to := func(destination object) object { return weekly(object{"destinations": []any{destination}}) }
	copies := func(copies ...any) object { return weekly(object{"filter_copies": copies}) }
	europe := object{"label": "Europe", "filter": "a == 'b'", "destination": slack("C1")}
	cases := map[string]struct {
		config object
		want   string
	}{
		"weekly without a day":        {weekly(object{"schedule": object{"period": "WEEKLY"}}), "needs weekday"},
		"daily with a day":            {weekly(object{"schedule": object{"period": "DAILY", "weekday": 1}}), "only for a WEEKLY report"},
		"no destination":              {weekly(object{"destinations": nil}), "would reach no one"},
		"no channel":                  {to(object{"slack_channel_id": "C1"}), "Set channel, or team_id"},
		"channel without its ID":      {to(object{"channel": "SLACK"}), "needs slack_channel_id or default_channel"},
		"no address":                  {to(object{"channel": "EMAIL", "emails": []any{}}), "needs emails or all_users"},
		"two Slack channels":          {to(with(slack("C1"), object{"default_channel": true})), "needs slack_channel_id or default_channel"},
		"attribute of a channel":      {to(with(slack("C1"), object{"emails": []any{"a@b.co"}})), "only for the channel EMAIL"},
		"team and channel":            {to(with(slack("C1"), object{"team_id": "t"})), "does not work with team_id"},
		"flag set to false":           {to(object{"channel": "EMAIL", "all_users": false}), "can only be true"},
		"dates under a preset":        {to(with(slack("C1"), object{"report_context": object{"start_date": "2026-01-01", "end_date": "2026-01-31"}})), "date_preset of the report wins"},
		"no team":                     {weekly(object{"team_copies": object{"mode": "ONLY", "team_ids": []any{}}}), "at least one team"},
		"copy without a filter":       {copies(object{"label": "Europe", "destination": slack("C1")}), "needs filter, scope_id or both"},
		"copy without a destination":  {copies(object{"label": "Europe", "scope_id": "s"}), "either destination or destinations"},
		"same label":                  {copies(europe, with(europe, object{"label": "europe "})), "Duplicate label"},
		"copy to two kinds":           {copies(object{"label": "E", "scope_id": "s", "destinations": []any{slack("C1"), object{"channel": "EMAIL", "emails": []any{"a@b.co"}}}}), "of the same channel"},
		"text without content":        {one(object{"type": "TEXT"}), "needs content_markdown"},
		"text with an unused period":  {one(object{"type": "TEXT", "content_markdown": "x", "date_preset": "MTD"}), "date_preset needs queries"},
		"divider with series":         {one(widget("DIVIDER", nil)), "queries is not for a DIVIDER"},
		"too many addresses":          {to(object{"channel": "EMAIL", "emails": many(21, func(i int) any { return fmt.Sprintf("u%d@b.co", i) })}), "at most 20 elements"},
		"too many copies":             {copies(many(51, func(i int) any { return with(europe, object{"label": fmt.Sprint(i)}) })...), "at most 50 elements"},
		"too many teams":              {weekly(object{"team_copies": object{"mode": "ONLY", "team_ids": many(51, func(i int) any { return fmt.Sprint(i) })}}), "at most 50 teams"},
		"unknown pivot axis":          {one(widget("GRAPH_SNAPSHOT", object{"display_options": object{"pivot": object{"rows": []any{"region"}, "columns": []any{"time"}}}})), "at least one of: groupBy"},
		"no comparison column":        {one(widget("GRAPH_SNAPSHOT", object{"display_options": object{"series": object{"a": object{"comparison_columns": []any{}}}}})), "at least one of: previous"},
		"digest ignoring the report":  {with(one(widget("DIGEST", object{"use_dashboard_group_by": false})), object{"report_context": object{"date_preset": "MTD", "group_by": "cos_region"}}), "use_dashboard_group_by = false"},
		"two dividers":                {weekly(object{"widgets": []any{object{"type": "DIVIDER"}, object{"type": "DIVIDER"}}}), "at most one DIVIDER"},
		"not an address":              {to(object{"channel": "EMAIL", "emails": []any{"ada"}}), "is not an email address"},
		"PDF without a dashboard":     {one(object{"type": "DASHBOARD_PDF"}), "needs dashboard_id"},
		"color in a digest":           {one(widget("DIGEST", object{"queries": []any{cost(object{"color_index": 1})}})), "only for a GRAPH_SNAPSHOT"},
		"top and flop with no cost":   {one(widget("TOP_FLOP", object{"queries": []any{cost(object{"visible": false})}})), "needs a visible series"},
		"custom comparison, no dates": {one(widget("TOP_FLOP", object{"comparison": object{"kind": "CUSTOM"}})), "Set from and to"},
		"donut by week":               {one(widget("GRAPH_SNAPSHOT", object{"agg_by": "Week", "queries": []any{cost(object{"chart_type": "DONUT"})}})), "one value for the whole period"},
		"digest with no column":       {weekly(object{"report_context": object{"date_preset": "MTD"}}), "needs a column to split by"},
		"no period":                   {weekly(object{"report_context": object{"group_by": "x"}}), "Set the period of the widget here"},
	}
	h := newHarness(t)
	if err := h.Validate(weekly(nil)); err != nil {
		t.Fatal(err)
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			if err := h.Validate(test.config); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestValidConfigurations(t *testing.T) {
	unknown := tftypes.UnknownValue
	cases := map[string]object{
		"values not known yet": weekly(object{
			"schedule":       object{"period": unknown, "weekday": unknown},
			"report_context": object{"date_preset": unknown, "scope_id": unknown, "group_by": unknown},
			"destinations":   []any{object{"team_id": unknown}, object{"channel": "SLACK", "slack_channel_id": unknown}},
			"team_copies":    object{"mode": "ONLY", "team_ids": unknown},
		}),
		"lists not known yet": {"name": "R", "widgets": unknown, "destinations": unknown, "filter_copies": unknown},
		"copies only":         weekly(object{"destinations": nil, "team_copies": object{"mode": "ALL_EXCEPT", "team_ids": []any{}}}),
		"period of every destination": weekly(object{
			"report_context": object{"group_by": "x"},
			"destinations":   []any{with(slack("C1"), object{"report_context": object{"date_preset": "MTD"}})},
		}),
	}
	h := newHarness(t)
	for name, config := range cases {
		t.Run(name, func(t *testing.T) {
			if err := h.Validate(config); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWarnsAboutWhatCopiesDoNotFilter(t *testing.T) {
	chart := func(extra object) object {
		return widget("GRAPH_SNAPSHOT", object{"queries": []any{cost(nil), with(object{"name": "b"}, extra)}})
	}
	cases := map[string]struct {
		widget object
		want   string
	}{
		"saved metric":       {chart(object{"type": "metric", "metric_id": "m"}), "Same values in every copy"},
		"whole budget":       {chart(object{"type": "budget", "budget_version_id": "v"}), "sees the whole budget"},
		"one line":           {chart(object{"type": "budget", "budget_version_id": "v", "budget_line_value": "x"}), ""},
		"attached dashboard": {object{"type": "DASHBOARD_PDF", "dashboard_id": "d"}, "Check the attached dashboard"},
		"costs":              {chart(object{"type": "usage", "metric_id": "u"}), ""},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			config := weekly(object{"widgets": []any{test.widget}})
			if err := h.Validate(config); err != nil || len(h.Warnings) > 0 {
				t.Fatalf("with no copies: error = %v, warnings = %q", err, h.Warnings)
			}
			config["team_copies"] = object{"mode": "ONLY", "team_ids": []any{"t"}}
			if err := h.Validate(config); err != nil {
				t.Fatal(err)
			}
			got := strings.Join(h.Warnings, "\n")
			if (test.want == "") != (got == "") || !strings.Contains(got, test.want) {
				t.Fatalf("warnings = %q, want %q", got, test.want)
			}
		})
	}
}
