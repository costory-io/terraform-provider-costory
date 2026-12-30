package enrichment

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/prototest"
)

// draftAPI keeps drafts and live documents like the Costory API: a publish only
// takes the drafts it names, and answers 404 when it finds none.
type draftAPI struct {
	live, drafts map[string]map[string]any
	published    []string
	failPublish  bool
	failRead     bool
}

func newDraftAPI(t *testing.T) (*draftAPI, *costoryapi.Client) {
	t.Helper()
	api := &draftAPI{live: map[string]map[string]any{}, drafts: map[string]map[string]any{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, costoryapi.NewClient(server.URL, "tok", server.Client())
}

func (a *draftAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/enrichments/")
	switch {
	case strings.HasSuffix(name, "/validate"):
	case name == "draft/publish":
		a.publish(w, r)
	case r.Method == http.MethodPut:
		var document map[string]any
		_ = json.NewDecoder(r.Body).Decode(&document)
		a.drafts[name] = document
	case r.Method == http.MethodDelete:
		a.drafts[name] = nil
	case a.failRead:
		w.WriteHeader(http.StatusInternalServerError)
	case a.live[name] == nil:
		w.WriteHeader(http.StatusNotFound)
	default:
		_ = json.NewEncoder(w).Encode(a.live[name])
	}
}

func (a *draftAPI) publish(w http.ResponseWriter, r *http.Request) {
	if a.failPublish {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errors":["a: unknown column"]}`))
		return
	}
	var request struct{ Names []string }
	_ = json.NewDecoder(r.Body).Decode(&request)
	changed := []string{}
	for _, name := range request.Names {
		document, ok := a.drafts[name]
		if !ok {
			continue
		}
		changed = append(changed, name)
		a.published = append(a.published, name)
		delete(a.drafts, name)
		a.live[name] = document
	}
	if len(changed) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"changes":         map[string]any{"added": []string{}, "changed": changed, "removed": []string{}},
		"workflowStarted": true,
	})
}

func (a *draftAPI) expectPublished(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(a.published, want) {
		t.Fatalf("published = %q, want %q", a.published, want)
	}
	a.published = nil
}

func ruleYAML(name string, priority int) string {
	return fmt.Sprintf("name: %s\nkeyField: cos_namespace\npriority: %d\ntargetColumns:\n  col_%s: { mode: merge }\nentries: []\n", name, priority, name)
}

// workspace is two enrichments and their publish, applied in the order of Terraform.
type workspace struct {
	t       *testing.T
	files   map[string]string
	each    map[string]*prototest.Resource
	publish *prototest.Resource
}

func newWorkspace(t *testing.T, client *costoryapi.Client) *workspace {
	t.Helper()
	w := &workspace{
		t:       t,
		files:   map[string]string{"a": ruleYAML("a", 1), "b": ruleYAML("b", 2)},
		each:    map[string]*prototest.Resource{},
		publish: prototest.New(t, client, NewPublishResource),
	}
	for name := range w.files {
		w.each[name] = prototest.New(t, client, NewResource)
	}
	return w
}

func (w *workspace) publishConfig() prototest.Object {
	hashes := map[string]string{}
	for name, content := range w.files {
		hashes[name] = hashBytes([]byte(content))
	}
	return prototest.Object{"enrichments": hashes}
}

func (w *workspace) saveDrafts() {
	w.t.Helper()
	for name, content := range w.files {
		if w.each[name].State() != nil {
			check(w.t, w.each[name].Refresh())
		}
		check(w.t, w.each[name].Apply(prototest.Object{"name": name, "content": content}))
	}
}

func (w *workspace) apply() error {
	w.t.Helper()
	if w.publish.State() != nil {
		check(w.t, w.publish.Refresh())
	}
	w.saveDrafts()
	return w.publish.Apply(w.publishConfig())
}

func (w *workspace) expectEmptyPlan() {
	w.t.Helper()
	for name, content := range w.files {
		check(w.t, w.each[name].Refresh())
		_, changed, err := w.each[name].Plan(prototest.Object{"name": name, "content": content})
		if err != nil || changed {
			w.t.Fatalf("%s changed = %v, %v", name, changed, err)
		}
	}
	check(w.t, w.publish.Refresh())
	if _, changed, err := w.publish.Plan(w.publishConfig()); err != nil || changed {
		w.t.Fatalf("publish changed = %v, %v", changed, err)
	}
}

func document(t *testing.T, name string, priority int) map[string]any {
	t.Helper()
	parsed, err := parseDocument(name, []byte(ruleYAML(name, priority)))
	check(t, err)
	return parsed
}

func appliedWorkspace(t *testing.T) (*draftAPI, *workspace) {
	t.Helper()
	api, client := newDraftAPI(t)
	w := newWorkspace(t, client)
	check(t, w.apply())
	api.expectPublished(t, "a", "b")
	w.expectEmptyPlan()
	return api, w
}

func TestApplyRestoresAnOutsideChange(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*testing.T, *draftAPI){
		"changed": func(t *testing.T, api *draftAPI) { api.live["a"] = document(t, "a", 9) },
		"removed": func(_ *testing.T, api *draftAPI) { delete(api.live, "a") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api, w := appliedWorkspace(t)
			change(t, api)

			check(t, w.publish.Refresh())
			if got := w.publish.State()["enrichments"].(map[string]string)["a"]; got != "" {
				t.Fatalf("entry = %q, want it empty in the plan", got)
			}
			check(t, w.apply())
			api.expectPublished(t, "a")
			if !reflect.DeepEqual(api.live["a"], document(t, "a", 1)) {
				t.Fatalf("live = %v", api.live["a"])
			}
			w.expectEmptyPlan()
		})
	}
}

func TestApplyRestoresAfterDraftsWereSavedAlone(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	api.live["a"] = document(t, "a", 9)
	w.saveDrafts() // terraform apply -target=costory_enrichment.all
	api.expectPublished(t)

	check(t, w.apply())
	api.expectPublished(t, "a")
	w.expectEmptyPlan()
}

func TestPublishLeavesTheDraftOfAnUnchangedEnrichment(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	api.drafts["a"] = document(t, "a", 7)
	w.expectEmptyPlan()

	w.files["b"] = ruleYAML("b", 3)
	check(t, w.apply())
	api.expectPublished(t, "b")
	if api.drafts["a"] == nil || !reflect.DeepEqual(api.live["a"], document(t, "a", 1)) {
		t.Fatalf("draft = %v, live = %v", api.drafts["a"], api.live["a"])
	}
	w.expectEmptyPlan()
}

func TestStateWithoutHashesPublishesWhatWaitsOnce(t *testing.T) {
	t.Parallel()
	for name, outOfStep := range map[string]bool{"in step": false, "out of step": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			api, w := appliedWorkspace(t)
			old := w.publishConfig()
			old["id"] = publishID
			w.publish.SetState(old)
			var want []string
			if outOfStep {
				api.live["a"] = document(t, "a", 9)
				want = []string{"a"}
			}

			check(t, w.publish.Refresh())
			planned, changed, err := w.publish.Plan(w.publishConfig())
			if err != nil || !changed || planned["published_hashes"] != prototest.Unknown {
				t.Fatalf("planned = %v, changed = %v, %v", planned, changed, err)
			}
			check(t, w.apply())
			api.expectPublished(t, want...)
			w.expectEmptyPlan()
		})
	}
}

func TestUpgradeLeavesTheDraftOfAColleague(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	old := w.publishConfig()
	old["id"] = publishID
	w.publish.SetState(old)
	api.drafts["a"] = document(t, "a", 7)

	check(t, w.apply())
	api.expectPublished(t)
	w.expectEmptyPlan()

	// The colleague publishes it: the next apply must still see the difference.
	api.live["a"] = api.drafts["a"]
	delete(api.drafts, "a")
	check(t, w.apply())
	api.expectPublished(t, "a")
	w.expectEmptyPlan()
}

// The publish resource can be added when the enrichments are already applied. It
// cannot know whose drafts wait then, so it must not take one as its own.
func TestNewPublishNeverAdoptsTheDraftOfAColleague(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	w.publish.SetState(nil)
	api.drafts["a"] = document(t, "a", 7)

	check(t, w.apply())
	api.expectPublished(t, "a")
	check(t, w.apply())
	api.expectPublished(t, "a")
	if !reflect.DeepEqual(api.live["a"], document(t, "a", 1)) {
		t.Fatalf("live = %v, want the file", api.live["a"])
	}
	w.expectEmptyPlan()
}

// Provider aliases do not share a client, so the publish cannot see who saved.
func TestApplyRestoresAcrossProviderConfigurations(t *testing.T) {
	t.Parallel()
	api, client := newDraftAPI(t)
	w := newWorkspace(t, client)
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	w.publish = prototest.New(t, costoryapi.NewClient(server.URL, "tok", server.Client()), NewPublishResource)
	check(t, w.apply())
	check(t, w.apply()) // records the hashes
	api.expectPublished(t, "a", "b")
	w.expectEmptyPlan()

	api.live["a"] = document(t, "a", 9)
	check(t, w.apply())
	api.expectPublished(t, "a")
	if !reflect.DeepEqual(api.live["a"], document(t, "a", 1)) {
		t.Fatalf("live = %v, want the file", api.live["a"])
	}
	check(t, w.apply())
	api.expectPublished(t)
	w.expectEmptyPlan()
}

// prototest fails when a known planned value changes, as Terraform does.
func TestMissingHashWithoutRefreshKeepsThePlan(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	state := w.publish.State()
	delete(state["published_hashes"].(map[string]string), "a")
	w.publish.SetState(state)

	config := w.publishConfig()
	config["refresh_window"] = "history"
	check(t, w.publish.Apply(config))
	api.expectPublished(t)
	check(t, w.apply())
	w.expectEmptyPlan()
}

func TestFailedPublishIsTriedAgain(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	api.live["a"] = document(t, "a", 9)
	api.failPublish = true
	if err := w.apply(); err == nil || !strings.Contains(err.Error(), "unknown column") {
		t.Fatalf("err = %v", err)
	}
	api.failPublish = false
	check(t, w.apply())
	api.expectPublished(t, "a")
	w.expectEmptyPlan()
}

func TestUnreadableHashIsAWarning(t *testing.T) {
	t.Parallel()
	api, w := appliedWorkspace(t)
	w.files["b"] = ruleYAML("b", 3)
	w.saveDrafts()
	api.failRead = true
	check(t, w.publish.Apply(w.publishConfig()))
	if len(w.publish.Warnings) != 1 || !strings.Contains(w.publish.Warnings[0], "b") {
		t.Fatalf("warnings = %q", w.publish.Warnings)
	}
	api.expectPublished(t, "b")

	api.failRead = false
	check(t, w.apply())
	api.expectPublished(t)
	w.expectEmptyPlan()
}
