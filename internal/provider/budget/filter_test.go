package budget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

// fakeBudgetAPI is an in-memory /budgets API for one budget. Like the real one,
// it returns a filter in its own format, not in the format it received.
type fakeBudgetAPI struct {
	t             *testing.T
	versions      []map[string]any // oldest first
	writes        []string
	ignoresFilter bool
	rejectTags    bool
	grants        []map[string]any
	limitedKey    bool
	rejectAccess  bool
}

func (f *fakeBudgetAPI) setFilter(version map[string]any, body map[string]any) {
	if f.ignoresFilter {
		return
	}
	version["filterCel"] = nil
	if cel, _ := body["filterCel"].(string); cel != "" {
		version["filterCel"] = strings.Join(strings.Fields(cel), " ")
	}
}

func tagObjects(ids any) []any {
	out := []any{}
	list, _ := ids.([]any)
	for _, id := range list {
		out = append(out, map[string]any{"id": id})
	}
	return out
}

func (f *fakeBudgetAPI) find(versionID string) map[string]any {
	for _, v := range f.versions {
		if v["versionId"] == versionID {
			return v
		}
	}
	return nil
}

func (f *fakeBudgetAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("decode %s body: %v", r.Method, err)
		}
	}
	versionID := strings.TrimPrefix(r.URL.Path, "/budgets/budget-1/versions/")
	var response any
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/budgets":
		f.writes = append(f.writes, fmt.Sprintf("POST %s", body["versionName"]))
		version := body
		version["parentBudgetId"] = "budget-1"
		version["versionId"] = fmt.Sprintf("ver-%d", len(f.versions)+1)
		version["startMonth"] = body["month"]
		if tagIDs, sent := body["tagIds"]; sent {
			version["tags"] = tagObjects(tagIDs)
		} else if len(f.versions) > 0 {
			version["tags"] = f.versions[len(f.versions)-1]["tags"]
		}
		f.setFilter(version, map[string]any{"filterCel": body["filterCel"]})
		if f.ignoresFilter {
			delete(version, "filterCel")
		}
		if len(f.versions) == 0 {
			f.grants = []map[string]any{
				{"id": "g1", "principalType": "USER", "role": "ADMIN", "userId": "key-user", "name": "Key", "email": nil},
				{"id": "g2", "principalType": "ORGANIZATION", "role": "EDITOR"},
			}
		}
		f.versions = append(f.versions, version)
		response = version
	case r.Method == http.MethodPut && f.find(versionID) != nil:
		f.writes = append(f.writes, "PUT "+versionID)
		if _, sent := body["tagIds"]; sent {
			f.t.Error("a version update must not send tagIds")
		}
		version := f.find(versionID)
		for key, value := range body {
			if key != "filterCel" {
				version[key] = value
			}
		}
		f.setFilter(version, body)
		response = version
	case r.Method == http.MethodPatch && r.URL.Path == "/budgets/budget-1/metadata":
		f.writes = append(f.writes, fmt.Sprintf("PATCH tags %v", body["tagIds"]))
		if f.rejectTags {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"TAG_NOT_FOUND","reason":"Tag(s) not found in this organization"}`))
			return
		}
		for _, v := range f.versions {
			v["tags"] = tagObjects(body["tagIds"])
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodGet && r.URL.Path == "/budgets/budget-1":
		newestFirst := slices.Clone(f.versions)
		slices.Reverse(newestFirst)
		response = map[string]any{"versions": newestFirst, "access": f.accessSummary()}
	case strings.HasPrefix(r.URL.Path, "/access/"):
		f.serveAccess(w, r, body)
		return
	default:
		f.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
		return
	}
	_ = json.NewEncoder(w).Encode(response)
}

func (f *fakeBudgetAPI) accessSummary() map[string]any {
	var organization any
	teams := []any{}
	for _, grant := range f.grants {
		switch grant["principalType"] {
		case "ORGANIZATION":
			organization = grant["role"]
		case "TEAM":
			teams = append(teams, map[string]any{"teamId": grant["teamId"], "name": "", "role": grant["role"]})
		}
	}
	return map[string]any{"organizationRole": organization, "teamGrants": teams}
}

// serveAccess refuses a limited key before it looks for the budget, like the API.
func (f *fakeBudgetAPI) serveAccess(w http.ResponseWriter, r *http.Request, body map[string]any) {
	switch {
	case f.limitedKey:
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"MISSING_SCOPE","reason":"This token cannot use this operation."}`))
		return
	case !strings.HasPrefix(r.URL.Path, "/access/budget/budget-1"):
		w.WriteHeader(http.StatusNotFound)
		return
	case r.Method == http.MethodPut && f.rejectAccess:
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"FORBIDDEN","reason":"nope"}`))
		return
	case r.Method == http.MethodPut:
		f.grants = nil
		list, _ := body["grants"].([]any)
		for _, grant := range list {
			f.grants = append(f.grants, grant.(map[string]any))
		}
		f.writes = append(f.writes, "PUT access "+f.grantList())
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"grants": f.grants})
}

func (f *fakeBudgetAPI) grantList() string {
	out := []string{}
	for _, grant := range f.grants {
		who, _ := grant["userId"].(string)
		if team, ok := grant["teamId"].(string); ok {
			who = team
		}
		if who == "" {
			who = "organization"
		}
		out = append(out, fmt.Sprintf("%s=%s", who, grant["role"]))
	}
	return strings.Join(out, " ")
}

func (f *fakeBudgetAPI) takeWrites() []string {
	writes := f.writes
	f.writes = nil
	return writes
}

type budgetOnlyProvider struct{ client *costoryapi.Client }

func (budgetOnlyProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "costory"
}
func (budgetOnlyProvider) Schema(context.Context, provider.SchemaRequest, *provider.SchemaResponse) {
}
func (p budgetOnlyProvider) Configure(_ context.Context, _ provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	resp.ResourceData = p.client
}
func (budgetOnlyProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }
func (budgetOnlyProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewResource}
}

// budgetHarness drives the resource through the provider protocol, the way
// Terraform does, so private state is carried from one step to the next.
type budgetHarness struct {
	t       *testing.T
	api     *fakeBudgetAPI
	server  tfprotov6.ProviderServer
	schema  schema.Schema
	state   tftypes.Value
	private []byte
}

func newBudgetHarness(t *testing.T) *budgetHarness {
	t.Helper()
	ctx := context.Background()
	api := &fakeBudgetAPI{t: t}
	httpServer := httptest.NewServer(api)
	t.Cleanup(httpServer.Close)

	server := providerserver.NewProtocol6(budgetOnlyProvider{
		client: costoryapi.NewClient(httpServer.URL, "tok", httpServer.Client()),
	})()
	emptyObject := tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}
	config, err := tfprotov6.NewDynamicValue(emptyObject, tftypes.NewValue(emptyObject, map[string]tftypes.Value{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &config}); err != nil {
		t.Fatal(err)
	}

	s := budgetSchemaForTest(t)
	return &budgetHarness{
		t: t, api: api, server: server, schema: s,
		state: tftypes.NewValue(s.Type().TerraformType(ctx), nil),
	}
}

func (h *budgetHarness) encode(v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	out, err := tfprotov6.NewDynamicValue(h.schema.Type().TerraformType(context.Background()), v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &out
}

func (h *budgetHarness) decode(v *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	out, err := v.Unmarshal(h.schema.Type().TerraformType(context.Background()))
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func diagnosticsError(diags []*tfprotov6.Diagnostic) error {
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return fmt.Errorf("%s: %s", d.Summary, d.Detail)
		}
	}
	return nil
}

func (h *budgetHarness) model() budgetResourceModel {
	h.t.Helper()
	var model budgetResourceModel
	state := tfsdk.State{Schema: h.schema, Raw: h.state}
	if diags := state.Get(context.Background(), &model); diags.HasError() {
		h.t.Fatal(diags)
	}
	return model
}

// plan returns the planned state and whether it differs from the current one.
func (h *budgetHarness) plan(config budgetResourceModel) (*tfprotov6.PlanResourceChangeResponse, bool) {
	h.t.Helper()
	config.ID = types.StringNull()
	config.VersionIDs = types.MapNull(types.StringType)
	proposed := config
	if !h.state.IsNull() {
		prior := h.model()
		proposed.ID = prior.ID
		proposed.VersionIDs = prior.VersionIDs
	}
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "costory_budget",
		PriorState:       h.encode(h.state),
		ProposedNewState: h.encode(makeBudgetState(h.t, h.schema, proposed).Raw),
		Config:           h.encode(makeBudgetState(h.t, h.schema, config).Raw),
		PriorPrivate:     h.private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := diagnosticsError(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	return resp, !h.decode(resp.PlannedState).Equal(h.state)
}

func (h *budgetHarness) tryApply(config budgetResourceModel) error {
	h.t.Helper()
	planned, _ := h.plan(config)
	config.ID = types.StringNull()
	config.VersionIDs = types.MapNull(types.StringType)
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "costory_budget",
		PriorState:     h.encode(h.state),
		PlannedState:   planned.PlannedState,
		Config:         h.encode(makeBudgetState(h.t, h.schema, config).Raw),
		PlannedPrivate: planned.PlannedPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.state = h.decode(resp.NewState)
	h.private = resp.Private
	return diagnosticsError(resp.Diagnostics)
}

func (h *budgetHarness) apply(config budgetResourceModel) {
	h.t.Helper()
	if err := h.tryApply(config); err != nil {
		h.t.Fatal(err)
	}
}

func (h *budgetHarness) refresh() {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName:     "costory_budget",
		CurrentState: h.encode(h.state),
		Private:      h.private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := diagnosticsError(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	h.state = h.decode(resp.NewState)
	h.private = resp.Private
}

func (h *budgetHarness) importBudget() {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "costory_budget", ID: "budget-1",
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := diagnosticsError(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	h.state = h.decode(resp.ImportedResources[0].State)
	h.private = resp.ImportedResources[0].Private
	h.refresh()
}

func (h *budgetHarness) expectChange(config budgetResourceModel, want bool, when string) {
	h.t.Helper()
	h.refresh()
	if _, changed := h.plan(config); changed != want {
		h.t.Fatalf("%s: plan has changes = %v, want %v", when, changed, want)
	}
}

func (h *budgetHarness) filter(version string) types.String {
	h.t.Helper()
	versions, diags := extractBudgetVersions(context.Background(), h.model().Versions)
	if diags.HasError() {
		h.t.Fatal(diags)
	}
	return versions[version].Filter
}

func (h *budgetHarness) expectWrites(want ...string) {
	h.t.Helper()
	if got := h.api.takeWrites(); !reflect.DeepEqual(got, want) {
		h.t.Fatalf("writes = %q, want %q", got, want)
	}
}

// budgetWithFilters builds a configuration with one version per filter; an
// empty filter is left out of the version.
func budgetWithFilters(filters map[string]string) budgetResourceModel {
	versions := map[string]attr.Value{}
	for name, filter := range filters {
		value := types.StringNull()
		if filter != "" {
			value = types.StringValue(filter)
		}
		versions[name] = types.ObjectValueMust(budgetVersionAttrTypes, map[string]attr.Value{
			"status": types.StringValue("VALIDATED"),
			"filter": value,
			"lines": types.MapValueMust(budgetLineObjectType, map[string]attr.Value{
				"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(100)),
			}),
		})
	}
	model := validBudgetModel()
	model.Versions = types.MapValueMust(budgetVersionObjectType, versions)
	return model
}

func withTags(model budgetResourceModel, ids ...string) budgetResourceModel {
	set, _ := stringSetValue(ids)
	model.TagIDs = set
	return model
}

const (
	multilineFilter = "cos_provider == \"GCP\"\n  && cos_region == \"eu\"\n"
	serverFilter    = `cos_provider == "GCP" && cos_region == "eu"`
)

func TestBudgetFilterLifecycle(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)

	config := budgetWithFilters(map[string]string{"Initial": multilineFilter})
	h.apply(config)
	h.expectWrites("POST Initial")
	if got := h.api.versions[0]["filterCel"]; got != serverFilter {
		t.Fatalf("API filter = %v", got)
	}
	h.expectChange(config, false, "after create, although the API reformats the filter")

	// A new version gets its own filter and leaves the first one alone.
	config = budgetWithFilters(map[string]string{"Initial": multilineFilter, "Q2": `cos_provider == "AWS"`})
	h.apply(config)
	h.expectWrites("POST Q2")
	h.expectChange(config, false, "after adding a version")

	config = budgetWithFilters(map[string]string{"Initial": multilineFilter, "Q2": "cos_provider  ==  \"Azure\""})
	h.apply(config)
	h.expectWrites("PUT ver-2")
	h.expectChange(config, false, "after changing one filter")

	// Another change to a filtered version sends the filter again.
	config.Name = types.StringValue("Renamed budget")
	h.apply(config)
	h.expectWrites("PUT ver-1", "PUT ver-2")
	if got := h.api.versions[0]["filterCel"]; got != serverFilter {
		t.Fatalf("filter lost by a rename: %v", got)
	}

	config = budgetWithFilters(map[string]string{"Initial": "", "Q2": "cos_provider  ==  \"Azure\""})
	config.Name = types.StringValue("Renamed budget")
	h.apply(config)
	h.expectWrites("PUT ver-1")
	if got := h.api.versions[0]["filterCel"]; got != nil {
		t.Fatalf("expected the filter to be removed, got %v", got)
	}
	h.expectChange(config, false, "after removing a filter")
}

func TestBudgetFilterDrift(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	config := budgetWithFilters(map[string]string{"Initial": multilineFilter})
	h.apply(config)

	h.api.versions[0]["filterCel"] = `cos_provider == "AWS"`
	h.expectChange(config, true, "after the filter changed in the app")
	if got := h.filter("Initial").ValueString(); got != `cos_provider == "AWS"` {
		t.Fatalf("state should show the app's filter, got %q", got)
	}

	// Back to the first filter in the app: the state must not keep the other one.
	h.api.versions[0]["filterCel"] = serverFilter
	h.refresh()
	if got := h.filter("Initial").ValueString(); got != serverFilter {
		t.Fatalf("state kept an outdated filter: %q", got)
	}
	h.apply(config)
	h.expectChange(config, false, "after applying over the drift")

	h.api.versions[0]["filterCel"] = nil
	h.expectChange(config, true, "after the filter was removed in the app")

	unfiltered := budgetWithFilters(map[string]string{"Initial": ""})
	h.apply(unfiltered)
	h.api.versions[0]["filterCel"] = serverFilter
	h.expectChange(unfiltered, true, "after a filter was added in the app")
}

func TestBudgetFilterImport(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	config := withAccess(budgetWithFilters(map[string]string{"Initial": serverFilter}), "EDITOR", nil)
	h.apply(config)

	h.importBudget()
	if got := h.filter("Initial").ValueString(); got != serverFilter {
		t.Fatalf("imported filter = %q", got)
	}
	h.expectChange(config, false, "after import")
}

func TestBudgetFilterIgnoredByOlderAPI(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	h.api.ignoresFilter = true

	h.apply(budgetWithFilters(map[string]string{"Initial": ""}))

	err := h.tryApply(budgetWithFilters(map[string]string{"Initial": multilineFilter}))
	if err == nil || !strings.Contains(err.Error(), "Budget filter not saved") {
		t.Fatalf("expected an error on update, got %v", err)
	}
	if !h.filter("Initial").IsNull() {
		t.Fatal("state must not claim a filter the API ignored")
	}

	fresh := newBudgetHarness(t)
	fresh.api.ignoresFilter = true
	err = fresh.tryApply(budgetWithFilters(map[string]string{"Initial": multilineFilter}))
	if err == nil || !strings.Contains(err.Error(), "Budget filter not saved") {
		t.Fatalf("expected an error on create, got %v", err)
	}
	if fresh.model().ID.ValueString() != "budget-1" {
		t.Fatal("the created budget must stay in state")
	}
}

func TestBudgetTagsLifecycle(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)

	config := withTags(budgetWithFilters(map[string]string{"Initial": ""}), "tag-b", "tag-a")
	h.apply(config)
	h.expectWrites("POST Initial")
	h.expectChange(config, false, "after create")

	// Tags change without touching the versions.
	config = withTags(config, "tag-c")
	h.apply(config)
	h.expectWrites("PATCH tags [tag-c]")
	h.expectChange(config, false, "after changing the tags")

	h.api.versions[0]["tags"] = tagObjects([]any{"tag-app"})
	h.expectChange(config, true, "after the tags changed in the app")

	h.apply(config)
	h.expectWrites("PATCH tags [tag-c]")

	// A version created outside Terraform without the tags is drift too.
	h.api.versions = append(h.api.versions, map[string]any{
		"parentBudgetId": "budget-1", "versionId": "ver-app", "versionName": "App", "tags": []any{},
	})
	h.expectChange(config, true, "after an untagged version was added in the app")
	h.apply(config)
	h.expectWrites("PATCH tags [tag-c]")
	h.expectChange(config, false, "after tagging the app's version")

	h.api.rejectTags = true
	if err := h.tryApply(withTags(config, "unknown")); err == nil || !strings.Contains(err.Error(), "TAG_NOT_FOUND") {
		t.Fatalf("expected the API error, got %v", err)
	}
	h.api.rejectTags = false
	h.api.takeWrites()
	h.expectChange(config, false, "after a rejected tag change")

	config.TagIDs = types.SetNull(types.StringType)
	h.apply(config)
	h.expectWrites("PATCH tags []")
	h.expectChange(config, false, "after removing tag_ids")
}

func TestBudgetTagsLeftAloneWhenNeverSet(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	config := budgetWithFilters(map[string]string{"Initial": ""})
	h.apply(config)

	h.api.versions[0]["tags"] = tagObjects([]any{"tag-app"})
	h.expectChange(config, false, "after a tag was added in the app")

	config = budgetWithFilters(map[string]string{"Initial": "", "Q2": ""})
	h.api.takeWrites()
	h.apply(config)
	h.expectWrites("POST Q2")
	if got := h.api.versions[1]["tags"]; !reflect.DeepEqual(got, tagObjects([]any{"tag-app"})) {
		t.Fatalf("a new version must keep the budget's tags, got %v", got)
	}

	h.api.takeWrites()
	h.apply(withTags(config))
	h.expectWrites("PATCH tags []")
	h.api.versions[1]["tags"] = tagObjects([]any{"tag-app"})

	h.importBudget()
	tagIDs, _ := extractOptionalStringSet(context.Background(), h.model().TagIDs)
	if !reflect.DeepEqual(tagIDs, []string{"tag-app"}) {
		t.Fatalf("import should load the tags, got %v", tagIDs)
	}
}

func TestBudgetFilterRejectsBlank(t *testing.T) {
	t.Parallel()
	for value, wantError := range map[string]bool{"": true, " \n": true, serverFilter: false} {
		var resp validator.StringResponse
		validate.NotBlank().ValidateString(context.Background(), validator.StringRequest{
			Path: path.Root("filter"), ConfigValue: types.StringValue(value),
		}, &resp)
		if resp.Diagnostics.HasError() != wantError {
			t.Fatalf("filter %q: error = %v, want %v", value, resp.Diagnostics, wantError)
		}
	}
}
