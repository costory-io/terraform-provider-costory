package virtualdimension

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/prototest"
)

const productYAML = `name: Product
rules:
  - name: payments
    conditions: cos_service_name == "Payments"
    allocation: { type: dimensionValue, dimensionValue: Payments }
`

func content(yaml string) prototest.Object { return prototest.Object{"content": yaml} }

func TestPlanOfANewDimension(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	api.unknown = []string{"virtual_team"}
	planned := expectPlan(t, r, content(productYAML), true)
	if planned["column"] != "virtual_product" || planned["content_sha256"] != hashContent(productYAML) || planned["definition_hash"] != prototest.Unknown {
		t.Fatalf("unexpected plan: %v", planned)
	}
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "virtual_team") {
		t.Fatalf("warnings = %q", r.Warnings)
	}
	api.expectWrites()

	planned = expectPlan(t, r, content(prototest.Unknown), true)
	for _, name := range []string{"id", "column", "content_sha256", "definition_hash"} {
		if planned[name] != prototest.Unknown {
			t.Errorf("%s = %v, want unknown", name, planned[name])
		}
	}
}

func TestPlanErrorsAreOnTheContent(t *testing.T) {
	t.Parallel()
	_, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	for yaml, want := range map[string]string{
		"name: [":                           "parse content",
		"- a":                               "parse content",
		"":                                  "content must contain one object",
		"rules: []":                         "name is required",
		"name: 2024":                        "name is required and must be text",
		"name: Équipe\nname: b":             "already defined",
		`name: "éà!"`:                       "gives no column name",
		"name: Product\nleftoverValue: bad": "rules[0] (payments): no such value",
	} {
		_, _, err := r.Plan(content(yaml))
		expectError(t, err, want, `AttributeName("content")`)
	}
}

func TestLifecycle(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	must(t, r.Apply(content(productYAML)))
	api.expectWrites("POST virtual_product")
	must(t, r.Refresh())
	// Nothing to save, so nothing to check.
	checks := api.validated
	expectPlan(t, r, content(productYAML), false)
	if api.validated != checks {
		t.Fatal("an unchanged file must not be validated")
	}

	renamed := strings.Replace(productYAML, "name: Product", "name: Business line", 1)
	planned := expectPlan(t, r, content(renamed), true)
	if planned["column"] != "virtual_product" || planned["id"] != "id-virtual_product" || planned["definition_hash"] != prototest.Unknown {
		t.Fatalf("unexpected plan: %v", planned)
	}
	must(t, r.Apply(content(renamed)))
	api.expectWrites("PUT virtual_product")

	planned = expectPlan(t, r, content(prototest.Unknown), true)
	if planned["column"] != "virtual_product" || planned["content_sha256"] != prototest.Unknown {
		t.Fatalf("unexpected plan: %v", planned)
	}

	delete(api.dimensions, "virtual_product")
	must(t, r.Refresh())
	if r.State() != nil {
		t.Fatalf("a deleted dimension must leave the state, got %v", r.State())
	}
}

func TestEditInTheAppIsReverted(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	must(t, r.Apply(content(productYAML)))
	stored := api.dimensions["virtual_product"]
	stored.live, stored.draft = stored.draft, nil
	must(t, r.Refresh())
	expectPlan(t, r, content(productYAML), false)

	// A draft that someone starts in the app is not a difference.
	stored.draft = &version{hash: "draft"}
	must(t, r.Refresh())
	expectPlan(t, r, content(productYAML), false)
	stored.draft = nil

	for _, notExportable := range []bool{false, true} {
		api.editInApp("virtual_product")
		api.notExportable = notExportable
		must(t, r.Refresh())
		if r.State()["content_sha256"] != "" {
			t.Fatalf("the state must show the edit, got %v", r.State())
		}
		must(t, r.Apply(content(productYAML)))
		if stored.draft.sha != hashContent(productYAML) {
			t.Fatal("the file must be the draft again")
		}
		// The draft waits for the publish: the file is saved.
		must(t, r.Refresh())
		api.notExportable = false
		expectPlan(t, r, content(productYAML), false)
		stored.live, stored.draft = stored.draft, nil
	}

	// The edit is undone in the app.
	before := stored.live
	api.editInApp("virtual_product")
	must(t, r.Refresh())
	stored.live = before
	must(t, r.Refresh())
	expectPlan(t, r, content(productYAML), false)
}

func TestDraftOfTheAppIsNotOverwritten(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	must(t, r.Apply(content(productYAML)))
	api.dimensions["virtual_product"].draft = &version{hash: "draft"}
	_, _, err := r.Plan(content(productYAML + "description: x\n"))
	expectError(t, err, "draft conflict", "written in the app")
}

func TestTags(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	must(t, r.Apply(content(productYAML)))
	stored := api.dimensions["virtual_product"]
	stored.tags = []string{"from-app"}
	must(t, r.Refresh())
	expectPlan(t, r, content(productYAML), false)
	must(t, r.Apply(content(productYAML+"# comment\n")))
	if !reflect.DeepEqual(stored.tags, []string{"from-app"}) {
		t.Fatalf("tags that were never set must stay, got %v", stored.tags)
	}

	tagged := prototest.Object{"content": productYAML, "tag_ids": []string{"t1"}}
	must(t, r.Apply(tagged))
	stored.tags = []string{"t2"}
	must(t, r.Refresh())
	planned := expectPlan(t, r, tagged, true)
	if planned["definition_hash"] == prototest.Unknown {
		t.Fatal("tags do not change the definition")
	}
	must(t, r.Apply(tagged))
	must(t, r.Apply(content(productYAML)))
	if len(stored.tags) != 0 {
		t.Fatalf("tags removed from the configuration must go, got %v", stored.tags)
	}
}

func TestImport(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"virtual_product", "uuid-1"} {
		api, client := newAPI(t)
		api.dimensions["virtual_product"] = &dimension{id: "uuid-1", tags: []string{"t1"}, live: &version{hash: "h"}}
		r := prototest.New(t, client, NewResource)
		must(t, r.Import(id))
		want := prototest.Object{
			"id": "uuid-1", "column": "virtual_product", "content": productYAML, "tag_ids": []string{"t1"},
			"content_sha256": hashContent(productYAML), "definition_hash": "h",
		}
		if !reflect.DeepEqual(r.State(), want) {
			t.Fatalf("state = %v, want %v", r.State(), want)
		}
		must(t, r.Refresh())
		expectPlan(t, r, prototest.Object{"content": productYAML, "tag_ids": []string{"t1"}}, false)

		_, _, err := prototest.New(t, client, NewResource).Plan(content(productYAML))
		expectError(t, err, "already exists", "Import virtual_product")

		api.notExportable = true
		expectError(t, r.Import(id), "not supported by Terraform", "no CEL form")
	}
}

func TestDeleteWaitsForOtherDimensions(t *testing.T) {
	deleteRetryFor, deleteRetryEvery = 300*time.Millisecond, 10*time.Millisecond
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	must(t, r.Apply(content("name: a")))
	api.dimensions["virtual_b"] = &dimension{live: &version{uses: "virtual_a"}}
	expectError(t, r.Apply(nil), "in use", "virtual_b", "apply that change first")

	time.AfterFunc(50*time.Millisecond, func() {
		api.mu.Lock()
		defer api.mu.Unlock()
		delete(api.dimensions, "virtual_b")
	})
	must(t, r.Apply(nil))

	must(t, r.Apply(content("name: a")))
	api.usedBy = "dashboard(s): Costs"
	start := time.Now()
	expectError(t, r.Apply(nil), "dashboard(s): Costs")
	if time.Since(start) > deleteRetryFor/2 {
		t.Fatal("a dashboard is not waited for")
	}
	api.usedBy = ""
	delete(api.dimensions, "virtual_a")
	must(t, r.Apply(nil))
}

func TestOlderAPI(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	r := prototest.New(t, client, NewResource)
	must(t, r.Apply(content(productYAML)))
	api.old = true
	expectError(t, r.Refresh(), "has no routes for virtual dimensions")
	expectPlan(t, r, content(productYAML+"#\n"), true)
	fresh := prototest.New(t, client, NewResource)
	expectPlan(t, fresh, content(productYAML), true)
	expectError(t, fresh.Apply(content(productYAML)), "has no routes for virtual dimensions")
}

func TestInSync(t *testing.T) {
	t.Parallel()
	sha, other := "mine", "other"
	live := func(hash string) *costoryapi.VirtualDimensionLive {
		return &costoryapi.VirtualDimensionLive{DefinitionHash: hash}
	}
	draft := func(sha *string) *costoryapi.VirtualDimensionDraft {
		return &costoryapi.VirtualDimensionDraft{ContentSHA256: sha}
	}
	for name, test := range map[string]struct {
		current costoryapi.VirtualDimension
		want    bool
	}{
		"live":                             {costoryapi.VirtualDimension{Live: live("hash")}, true},
		"edited in the app":                {costoryapi.VirtualDimension{Live: live("app")}, false},
		"saved, not published":             {costoryapi.VirtualDimension{Live: live("app"), Draft: draft(&sha)}, true},
		"live with a draft of the app":     {costoryapi.VirtualDimension{Live: live("hash"), Draft: draft(nil)}, true},
		"live with a draft of other files": {costoryapi.VirtualDimension{Live: live("hash"), Draft: draft(&other)}, false},
	} {
		if got := inSync(test.current, "hash", sha); got != test.want {
			t.Errorf("%s: inSync = %v, want %v", name, got, test.want)
		}
	}
}
