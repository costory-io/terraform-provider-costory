package virtualdimension

import (
	"reflect"
	"strings"
	"testing"

	"github.com/costory-io/costory-terraform/internal/provider/prototest"
)

const teamYAML = "name: Team\n"

func published(shas map[string]string) prototest.Object {
	return prototest.Object{"virtual_dimensions": shas}
}

// setUp saves two dimensions and publishes them.
func setUp(t *testing.T) (*fakeAPI, *prototest.Resource, *prototest.Resource, prototest.Object) {
	t.Helper()
	api, client := newAPI(t)
	product := prototest.New(t, client, NewResource)
	must(t, product.Apply(content(productYAML)))
	must(t, prototest.New(t, client, NewResource).Apply(content(teamYAML)))
	config := published(map[string]string{"virtual_product": hashContent(productYAML), "virtual_team": hashContent(teamYAML)})
	publish := prototest.New(t, client, NewPublishResource)
	must(t, publish.Apply(config))
	return api, product, publish, config
}

func TestPublish(t *testing.T) {
	t.Parallel()
	api, _, publish, config := setUp(t)
	if api.dimensions["virtual_product"].live == nil || len(api.publishes) != 1 {
		t.Fatal("the drafts must be live after one call")
	}
	if _, sent := api.publishes[0]["refreshWindow"]; sent {
		t.Fatal("the default window is left to the API")
	}
	want := map[string]string{"virtual_product": "virtual_product", "virtual_team": "virtual_team"}
	if !reflect.DeepEqual(publish.State()["columns"], want) {
		t.Fatalf("columns = %v", publish.State()["columns"])
	}
	must(t, publish.Refresh())
	expectPlan(t, publish, config, false)

	// The window alone waits for the next publish.
	config["refresh_window"] = "last_3_months"
	expectPlan(t, publish, config, true)
	must(t, publish.Apply(config))
	if len(api.publishes) != 1 {
		t.Fatal("a new refresh_window must not call the API")
	}

	// A column that leaves the map is left to its own resource.
	must(t, publish.Apply(prototest.Object{
		"refresh_window": "last_3_months", "virtual_dimensions": map[string]string{"virtual_team": hashContent(teamYAML)},
	}))
	last := api.publishes[1]
	if len(last["dimensions"].(object)) != 1 || last["refreshWindow"] != "last_3_months" {
		t.Fatalf("unexpected publish: %v", last)
	}
	if api.dimensions["virtual_product"] == nil {
		t.Fatal("the publish must delete nothing")
	}
	must(t, publish.Apply(nil))
	if len(api.publishes) != 2 || api.dimensions["virtual_team"] == nil {
		t.Fatal("destroying the publish resource must change nothing")
	}
}

func TestColumnsAreKnownInTheFirstPlan(t *testing.T) {
	t.Parallel()
	_, client := newAPI(t)
	r := prototest.New(t, client, NewPublishResource)
	planned := expectPlan(t, r, published(map[string]string{"virtual_product": prototest.Unknown}), true)
	if !reflect.DeepEqual(planned["columns"], map[string]string{"virtual_product": "virtual_product"}) || planned["published_hashes"] != prototest.Unknown {
		t.Fatalf("unexpected plan: %v", planned)
	}
	planned = expectPlan(t, r, prototest.Object{"virtual_dimensions": prototest.Unknown}, true)
	if planned["columns"] != prototest.Unknown {
		t.Fatalf("unexpected plan: %v", planned)
	}
}

func TestAnEditInTheAppIsPublishedAgain(t *testing.T) {
	t.Parallel()
	api, product, publish, config := setUp(t)
	hash := api.dimensions["virtual_product"].live.hash

	// A pending draft alone changes nothing live.
	api.dimensions["virtual_team"].draft = &version{hash: "draft"}
	must(t, publish.Refresh())
	expectPlan(t, publish, config, false)
	api.dimensions["virtual_team"].draft = nil

	api.editInApp("virtual_product")
	must(t, product.Refresh())
	must(t, publish.Refresh())
	entries := publish.State()["virtual_dimensions"].(map[string]string)
	if entries["virtual_product"] != "" || entries["virtual_team"] == "" {
		t.Fatalf("only the edited dimension must differ: %v", entries)
	}
	must(t, product.Apply(content(productYAML)))
	must(t, publish.Apply(config))
	if api.dimensions["virtual_product"].live.hash != hash {
		t.Fatal("the file must be live again")
	}
	must(t, product.Refresh())
	must(t, publish.Refresh())
	expectPlan(t, product, content(productYAML), false)
	expectPlan(t, publish, config, false)

	delete(api.dimensions, "virtual_product")
	must(t, publish.Refresh())
	expectPlan(t, publish, config, true)
	expectError(t, publish.Apply(config), "virtual_product: It does not exist")
}

func TestADraftThatIsNotValidFailsTheApplyAndIsRetried(t *testing.T) {
	t.Parallel()
	api, client := newAPI(t)
	must(t, prototest.New(t, client, NewResource).Apply(content(productYAML)))
	must(t, prototest.New(t, client, NewResource).Apply(content(teamYAML)))
	config := published(map[string]string{"virtual_product": hashContent(productYAML), "virtual_team": hashContent(teamYAML)})
	publish := prototest.New(t, client, NewPublishResource)

	api.invalid = "virtual_team"
	expectError(t, publish.Apply(config), "virtual_team: the column cos_typo does not exist")
	if api.dimensions["virtual_product"].live == nil || api.dimensions["virtual_team"].live != nil {
		t.Fatal("only the valid draft must be live")
	}
	api.invalid = ""
	must(t, publish.Apply(config))
	if api.dimensions["virtual_team"].live == nil {
		t.Fatal("the next apply must publish the rest")
	}
	must(t, publish.Refresh())
	expectPlan(t, publish, config, false)
}

func TestPublishWarnings(t *testing.T) {
	t.Parallel()
	month := "current_month"
	for name, test := range map[string]struct {
		refresh object
		want    string
	}{
		"quota":      {object{"requested": month, "window": nil, "notStartedReason": "The quota is used up."}, "The quota is used up."},
		"skip":       {object{"requested": "skip", "window": nil}, `refresh_window is "skip"`},
		"downgraded": {object{"requested": "last_3_months", "window": month, "downgradedFrom": "last_3_months"}, "covers current_month only"},
		"started":    {object{"requested": month, "window": month}, ""},
	} {
		api, client := newAPI(t)
		api.refresh = test.refresh
		must(t, prototest.New(t, client, NewResource).Apply(content(teamYAML)))
		publish := prototest.New(t, client, NewPublishResource)
		must(t, publish.Apply(published(map[string]string{"virtual_team": hashContent(teamYAML)})))
		got := strings.Join(publish.Warnings, "\n")
		if (test.want == "") != (got == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s: warnings = %q, want %q", name, got, test.want)
		}
	}
}

func TestADraftOfTheAppIsSkippedWithAWarning(t *testing.T) {
	t.Parallel()
	api, _, publish, config := setUp(t)
	api.dimensions["virtual_team"].draft = &version{hash: "draft"}
	config["virtual_dimensions"].(map[string]string)["virtual_team"] = hashContent(teamYAML + "# comment\n")
	must(t, publish.Apply(config))
	if len(publish.Warnings) != 1 || !strings.Contains(publish.Warnings[0], "virtual_team") {
		t.Fatalf("warnings = %q", publish.Warnings)
	}
	must(t, publish.Refresh())
	expectPlan(t, publish, config, false)
}
