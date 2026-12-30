package enrichment

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/prototest"
)

const columnsYAML = `
name: owners
keyField: cos_namespace
priority: 1
targetColumns:
  owner_org: { mode: merge }
  owner_team: { mode: replace }
entries: []
`

// recordingAPI stores one live enrichment and records the writes with their body.
func recordingAPI(t *testing.T, live map[string]any) (*[]string, *costoryapi.Client) {
	t.Helper()
	writes := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(live)
			return
		case strings.HasSuffix(r.URL.Path, "/validate"):
			return
		case r.URL.Path == "/enrichments/draft/publish":
			writes = append(writes, "publish "+string(body))
			_, _ = w.Write([]byte(`{"changes":{"added":[],"changed":[],"removed":[]},"workflowStarted":true}`))
			return
		}
		writes = append(writes, r.Method+" "+r.URL.Path)
	}))
	t.Cleanup(server.Close)
	return &writes, costoryapi.NewClient(server.URL, "tok", server.Client())
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectWrites(t *testing.T, writes *[]string, want ...string) {
	t.Helper()
	if !slices.Equal(*writes, want) {
		t.Fatalf("writes = %q, want %q", *writes, want)
	}
	*writes = nil
}

func TestColumnsAreKnownDuringThePlan(t *testing.T) {
	t.Parallel()
	_, client := recordingAPI(t, nil)
	r := prototest.New(t, client, NewResource)
	want := map[string]string{"owner_org": "owner_org", "owner_team": "owner_team"}
	list := strings.Replace(columnsYAML, `  owner_org: { mode: merge }
  owner_team: { mode: replace }`, `  - { name: owner_org, mode: merge }
  - { name: owner_team, mode: replace }`, 1)
	for _, yaml := range []string{columnsYAML, list} {
		planned, _, err := r.Plan(prototest.Object{"name": "owners", "content": yaml})
		check(t, err)
		if !reflect.DeepEqual(planned["columns"], want) {
			t.Fatalf("columns = %v, want %v", planned["columns"], want)
		}
	}
	planned, _, err := r.Plan(prototest.Object{"name": "owners", "content": prototest.Unknown})
	check(t, err)
	if planned["columns"] != prototest.Unknown {
		t.Fatalf("columns = %v, want unknown", planned["columns"])
	}
}

func TestStateWithoutColumnsNeedsNoWrite(t *testing.T) {
	t.Parallel()
	live, err := parseDocument("owners", []byte(columnsYAML))
	check(t, err)
	writes, client := recordingAPI(t, live)
	config := prototest.Object{"name": "owners", "content": columnsYAML}
	old := prototest.Object{
		"id": "owners", "name": "owners", "content": columnsYAML, "content_sha256": hashBytes([]byte(columnsYAML)),
	}

	r := prototest.New(t, client, NewResource)
	r.SetState(old)
	check(t, r.Refresh())
	if _, changed, err := r.Plan(config); err != nil || changed {
		t.Fatalf("changed = %v, %v: the refresh must fill the columns", changed, err)
	}

	// With -refresh=false the plan fills them, and the API is not called.
	r.SetState(old)
	check(t, r.Apply(config))
	expectWrites(t, writes)
	if len(r.State()["columns"].(map[string]string)) != 2 {
		t.Fatalf("state = %v", r.State())
	}
}

func TestPublishSendsTheNamesOfTheMap(t *testing.T) {
	t.Parallel()
	writes, client := recordingAPI(t, nil)
	r := prototest.New(t, client, NewPublishResource)
	config := prototest.Object{"enrichments": map[string]string{"b": "1", "a": "1"}}
	check(t, r.Apply(config))
	expectWrites(t, writes, `publish {"names":["a","b"]}`)
	if _, changed, err := r.Plan(config); err != nil || changed {
		t.Fatalf("changed = %v, %v", changed, err)
	}

	config["columns"] = map[string]string{"owner_org": "owner_org"}
	check(t, r.Apply(config))
	expectWrites(t, writes)

	config["enrichments"] = map[string]string{"b": "1"}
	check(t, r.Apply(config))
	expectWrites(t, writes, "DELETE /enrichments/a", `publish {"names":["a"]}`)

	config["refresh_window"] = "skip"
	check(t, r.Apply(config))
	expectWrites(t, writes)

	config["enrichments"] = map[string]string{"b": "2"}
	check(t, r.Apply(config))
	expectWrites(t, writes, `publish {"refreshWindow":"skip","names":["b"]}`)
}
