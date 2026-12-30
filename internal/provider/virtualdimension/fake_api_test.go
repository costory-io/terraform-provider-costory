package virtualdimension

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/prototest"
)

type object = map[string]any

type version struct {
	hash string
	// sha is empty when the app wrote the version.
	sha  string
	uses string
}

type dimension struct {
	id          string
	tags        []string
	live, draft *version
}

// fakeAPI is an in-memory /virtual-dimension-definitions API. Two documents
// with the same JSON have the same definition hash.
type fakeAPI struct {
	t          *testing.T
	mu         sync.Mutex
	dimensions map[string]*dimension
	writes     []string
	validated  int
	publishes  []object
	// old answers like an API that does not have these routes.
	old           bool
	notExportable bool
	usedBy        string
	// invalid is the column of a draft that cannot be published.
	invalid string
	refresh object
	unknown []string
}

func newAPI(t *testing.T) (*fakeAPI, *costoryapi.Client) {
	t.Helper()
	api := &fakeAPI{t: t, dimensions: map[string]*dimension{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, costoryapi.NewClient(server.URL, "tok", server.Client())
}

func definitionOf(document any) *version {
	raw, _ := json.Marshal(document)
	uses := ""
	for _, column := range []string{"virtual_a", "virtual_b"} {
		if strings.Contains(string(raw), column+" ==") {
			uses = column
		}
	}
	return &version{hash: hashContent(string(raw)), uses: uses}
}

func (f *fakeAPI) answer(column string) object {
	stored := f.dimensions[column]
	out := object{"id": stored.id, "column": column, "tagIds": stored.tags, "live": nil, "draft": nil}
	if stored.live != nil {
		out["live"] = object{"definitionHash": stored.live.hash}
	}
	if stored.draft != nil {
		draft := object{"definitionHash": stored.draft.hash, "contentSha256": nil}
		if stored.draft.sha != "" {
			draft["contentSha256"] = stored.draft.sha
		}
		out["draft"] = draft
	}
	return out
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	send := func(status int, body any) {
		w.WriteHeader(status)
		if body != nil {
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	refuse := func(status int, code string, messages ...string) {
		send(status, object{"error": code, "errors": messages})
	}
	if f.old {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("Cannot " + r.Method + " " + r.URL.Path))
		return
	}
	var body object
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("decode the body: %v", err)
		}
	}
	key := strings.Trim(strings.TrimPrefix(r.URL.Path, "/virtual-dimension-definitions"), "/")
	document, _ := body["document"].(object)
	switch r.Method + " " + key {
	case "GET ":
		all := []object{}
		for column := range f.dimensions {
			all = append(all, f.answer(column))
		}
		send(http.StatusOK, all)
		return
	case "POST validate":
		f.validated++
		column, _ := body["column"].(string)
		if document["leftoverValue"] == "bad" {
			refuse(http.StatusBadRequest, "VALIDATION_FAILED", "rules[0] (payments): no such value", "leftoverValue: bad")
			return
		}
		if stored := f.dimensions[column]; stored != nil && stored.draft != nil && stored.draft.sha == "" {
			refuse(http.StatusConflict, costoryapi.VirtualDimensionDraftConflict, "unpublished draft written in the app")
			return
		}
		if column == "" {
			column, _ = columnForName(document["name"].(string))
			if f.dimensions[column] != nil {
				refuse(http.StatusConflict, costoryapi.VirtualDimensionNameExists, "Import "+column)
				return
			}
		}
		send(http.StatusOK, object{"column": column, "unknownColumns": f.unknown})
		return
	case "POST ":
		column, _ := columnForName(document["name"].(string))
		f.dimensions[column] = &dimension{id: "id-" + column, tags: []string{}}
		f.write(column, body)
		f.writes = append(f.writes, "POST "+column)
		out := f.answer(column)
		out["definitionHash"] = definitionOf(document).hash
		send(http.StatusCreated, out)
		return
	case "POST publish":
		f.publish(body, send)
		return
	}
	for column, stored := range f.dimensions {
		if stored.id == key {
			key = column
		}
	}
	stored := f.dimensions[key]
	if stored == nil {
		refuse(http.StatusNotFound, "NOT_FOUND", "The virtual dimension does not exist.")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if f.notExportable {
			refuse(http.StatusUnprocessableEntity, costoryapi.VirtualDimensionNotExportable, "rules[0] (payments): no CEL form")
			return
		}
		out := f.answer(key)
		out["yaml"] = productYAML
		send(http.StatusOK, out)
	case http.MethodPut:
		f.write(key, body)
		f.writes = append(f.writes, "PUT "+key)
		out := f.answer(key)
		out["definitionHash"] = definitionOf(document).hash
		send(http.StatusOK, out)
	case http.MethodDelete:
		if f.usedBy != "" {
			refuse(http.StatusConflict, costoryapi.VirtualDimensionInUse,
				fmt.Sprintf(`Cannot delete "x" (%s). It is used by %s. Remove it from them first.`, key, f.usedBy))
			return
		}
		for name, other := range f.dimensions {
			if other.live != nil && other.live.uses == key || other.draft != nil && other.draft.uses == key {
				refuse(http.StatusConflict, costoryapi.VirtualDimensionInUse,
					fmt.Sprintf(`Cannot delete "x" (%s). It is used by virtual dimension(s): %s. Remove it from them first.`, key, name))
				return
			}
		}
		delete(f.dimensions, key)
		f.writes = append(f.writes, "DELETE "+key)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (f *fakeAPI) write(column string, body object) {
	stored := f.dimensions[column]
	if ids, sent := body["tagIds"].([]any); sent {
		stored.tags = []string{}
		for _, id := range ids {
			stored.tags = append(stored.tags, id.(string))
		}
	}
	draft := definitionOf(body["document"])
	draft.sha = body["contentSha256"].(string)
	if stored.live != nil && stored.live.hash == draft.hash {
		draft = nil
	}
	stored.draft = draft
}

func (f *fakeAPI) publish(body object, send func(int, any)) {
	f.publishes = append(f.publishes, body)
	hashes, skipped, unpublished, published := object{}, []string{}, []object{}, 0
	refuse := func(column, message string) {
		unpublished = append(unpublished, object{"column": column, "errors": []string{message}})
	}
	for column, sha := range body["dimensions"].(object) {
		stored := f.dimensions[column]
		switch {
		case stored == nil:
			refuse(column, "It does not exist.")
			continue
		case stored.draft == nil:
		case stored.draft.sha == "":
			skipped = append(skipped, column)
		case stored.draft.sha != sha:
			refuse(column, "Its draft changed.")
		case f.invalid == column:
			refuse(column, "the column cos_typo does not exist")
		default:
			stored.live, stored.draft = stored.draft, nil
			published++
		}
		if stored.live != nil {
			hashes[column] = stored.live.hash
		}
	}
	out := object{"published": []string{}, "skipped": skipped, "unpublished": unpublished, "definitionHashes": hashes}
	if published > 0 {
		out["refresh"] = f.refresh
	}
	send(http.StatusOK, out)
}

func (f *fakeAPI) expectWrites(want ...string) {
	f.t.Helper()
	if !slices.Equal(f.writes, want) {
		f.t.Fatalf("writes = %q, want %q", f.writes, want)
	}
	f.writes = nil
}

// editInApp publishes other rules, as the app does.
func (f *fakeAPI) editInApp(column string) {
	f.dimensions[column].live = &version{hash: "edited-in-the-app"}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func expectPlan(t *testing.T, r *prototest.Resource, config prototest.Object, want bool) prototest.Object {
	t.Helper()
	planned, changed, err := r.Plan(config)
	must(t, err)
	if changed != want {
		t.Fatalf("changed = %v, want %v\nstate: %v\nplan:  %v", changed, want, r.State(), planned)
	}
	return planned
}

func expectError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error with %q", parts)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error %q does not contain %q", err, part)
		}
	}
}
