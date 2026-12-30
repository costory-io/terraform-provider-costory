package dashboard

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/costory-io/costory-terraform/internal/provider/resourcetest"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

type object = resourcetest.Object

var (
	queriesOf = widgetattr.Queries
	expect    = resourcetest.Expect
)

// fakeAPI is an in-memory /dashboards API for one dashboard. Like the real one,
// it formats filters its own way and fills the defaults of a widget
// in its answers. It does not widen a row to fill the page.
type fakeAPI struct {
	t            *testing.T
	dashboard    object
	nextID       int
	writes       []string
	lastBody     object
	rejectTags   bool
	limitedKey   bool
	rejectAccess bool
	grants       []any
}

func (f *fakeAPI) save(body object) {
	f.lastBody = body
	raw, _ := json.Marshal(body)
	var stored object
	_ = json.Unmarshal(raw, &stored)
	dashboardContext := stored["dashboardContext"].(object)
	for field, value := range (object{"metricId": "cost", "currency": "USD", "groupBy": []any{}, "scopeId": nil}) {
		if _, sent := dashboardContext[field]; !sent {
			dashboardContext[field] = value
		}
	}
	format(dashboardContext, "conditionsCel")
	bottom := 0
	for _, element := range stored["widgets"].([]any) {
		widget := element.(object)
		for field, value := range (object{"x": 0, "y": bottom, "w": 12, "h": 2}) {
			if widget[field] == nil {
				widget[field] = float64(value.(int))
			}
		}
		bottom += 2
		if widget["id"] == nil {
			f.nextID++
			widget["id"] = fmt.Sprintf("w%d", f.nextID)
		}
		if widget["type"] == "chart" {
			if widget["aggBy"] == nil {
				widget["aggBy"] = "Month"
				if queriesOf(widget)[0]["chartType"] == "DONUT" {
					widget["aggBy"] = "Period"
				}
			}
			returnFilterFlags(widget)
			if compare, ok := widget["compare"].(object); ok {
				compare["enabled"] = true
				if compare["chartType"] == nil {
					compare["chartType"] = "WATERFALL"
				}
			}
		}
		if widget["description"] == nil {
			widget["description"] = ""
		}
		for _, query := range queriesOf(widget) {
			format(query, "filterCel")
			if query["chartType"] == nil {
				query["chartType"] = "LINE"
			}
		}
	}
	for _, field := range []string{"name", "description", "dashboardContext", "widgets"} {
		f.dashboard[field] = stored[field]
	}
}

// returnFilterFlags moves to the widget the flag that all its series share, and
// names on the series only those that do not follow a widget that does.
func returnFilterFlags(widget object) {
	own, anyFollows, anyFiltered := widget["extendDashboardConditions"], false, false
	for _, query := range queriesOf(widget) {
		if query["type"] != "cost" && query["type"] != "usage" {
			continue
		}
		if query["extendDashboardConditions"] == nil {
			query["extendDashboardConditions"] = own != false
		}
		anyFiltered = true
		anyFollows = anyFollows || query["extendDashboardConditions"] == true
	}
	widget["extendDashboardConditions"] = anyFollows || !anyFiltered
	for _, query := range queriesOf(widget) {
		if query["extendDashboardConditions"] == widget["extendDashboardConditions"] {
			delete(query, "extendDashboardConditions")
		}
	}
}

func format(target object, field string) {
	if filter, ok := target[field].(string); ok {
		target[field] = strings.Join(strings.Fields(filter), " ")
	}
}

func (f *fakeAPI) refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(object{"error": code, "reason": "refused"})
}

func (f *fakeAPI) setTags(ids any) {
	tags := []any{}
	list, _ := ids.([]any)
	for _, id := range list {
		tags = append(tags, object{"id": id})
	}
	f.dashboard["tags"] = tags
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body object
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("decode %s body: %v", r.Method, err)
		}
	}
	isDashboard := r.URL.Path == "/dashboards/dash-1"
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/dashboards":
		f.writes = append(f.writes, "POST")
		f.dashboard = object{"id": "dash-1", "unsupported": []any{}}
		f.setTags(body["tagIds"])
		f.grants = []any{object{"id": "g1", "principalType": "USER", "role": "ADMIN", "userId": "key-user"}}
		f.save(body)
	case isDashboard && f.dashboard == nil:
		f.refuse(w, http.StatusNotFound, "DASHBOARD_NOT_FOUND")
		return
	case r.Method == http.MethodPut && isDashboard:
		f.writes = append(f.writes, "PUT")
		f.save(body)
	case r.Method == http.MethodGet && isDashboard:
	case r.Method == http.MethodDelete && isDashboard:
		f.writes = append(f.writes, "DELETE")
		f.dashboard = nil
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodPatch && r.URL.Path == "/dashboard-v2/dash-1/metadata":
		if f.rejectTags {
			f.refuse(w, http.StatusNotFound, "TAG_NOT_FOUND")
			return
		}
		f.writes = append(f.writes, fmt.Sprintf("PATCH %v", body["tagIds"]))
		f.setTags(body["tagIds"])
		w.WriteHeader(http.StatusOK)
		return
	case strings.HasPrefix(r.URL.Path, "/access/dashboard/"):
		switch {
		case f.limitedKey, r.Method == http.MethodPut && f.rejectAccess:
			f.refuse(w, http.StatusForbidden, "FORBIDDEN")
			return
		case !strings.HasPrefix(r.URL.Path, "/access/dashboard/dash-1"):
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

	teams, organization := []any{}, any(nil)
	for _, element := range f.grants {
		switch grant := element.(object); grant["principalType"] {
		case "ORGANIZATION":
			organization = grant["role"]
		case "TEAM":
			teams = append(teams, object{"teamId": grant["teamId"], "role": grant["role"]})
		}
	}
	answer := maps.Clone(f.dashboard)
	answer["access"] = object{"organizationRole": organization, "teamGrants": teams}
	_ = json.NewEncoder(w).Encode(answer)
}

func (f *fakeAPI) widget(title string) object {
	f.t.Helper()
	for _, element := range f.dashboard["widgets"].([]any) {
		if widget := element.(object); widget["title"] == title {
			return widget
		}
	}
	f.t.Fatalf("no widget %q", title)
	return nil
}

type harness struct {
	*resourcetest.Harness
	t   *testing.T
	api *fakeAPI
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	api := &fakeAPI{t: t}
	return &harness{Harness: resourcetest.New(t, "costory_dashboard", NewResource, api), t: t, api: api}
}

func (h *harness) widgets() []any {
	h.t.Helper()
	widgets, _ := h.Current()["widgets"].([]any)
	return widgets
}

// sentIDs returns the title and ID of each widget of the last write.
func (h *harness) sentIDs() []string {
	h.t.Helper()
	out := []string{}
	for _, element := range h.api.lastBody["widgets"].([]any) {
		widget := element.(object)
		out = append(out, fmt.Sprintf("%v:%v", widget["title"], widget["id"]))
	}
	return out
}

func (h *harness) expectWrites(want ...string) {
	h.t.Helper()
	got := h.api.writes
	h.api.writes = nil
	if !reflect.DeepEqual(got, want) {
		h.t.Fatalf("writes = %q, want %q", got, want)
	}
}
