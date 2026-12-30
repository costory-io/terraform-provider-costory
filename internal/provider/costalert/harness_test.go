package costalert

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

type object = map[string]any

// fakeAPI is an in-memory /cost-alerts API for one alert. Like the real one, it
// formats filters its own way and fills the defaults in its answers.
type fakeAPI struct {
	t            *testing.T
	alert        object
	writes       []string
	lastBody     object
	refusal      string
	limitedKey   bool
	rejectAccess bool
	grants       []any
}

func (f *fakeAPI) save(body object) {
	f.lastBody = body
	raw, _ := json.Marshal(body)
	var stored object
	_ = json.Unmarshal(raw, &stored)
	for field, value := range (object{"slackChannelId": nil, "teamsChannelId": nil, "emails": []any{}}) {
		if _, sent := stored[field]; !sent {
			stored[field] = value
		}
	}
	for _, element := range stored["queries"].([]any) {
		query := element.(object)
		if filter, ok := query["filterCel"].(string); ok {
			query["filterCel"] = strings.Join(strings.Fields(filter), " ")
		}
		defaults := object{"chartType": "LINE"}
		if query["type"] == "cost" {
			defaults["metricId"], defaults["currency"], defaults["groupBy"] = "cost", "USD", []any{}
		}
		for field, value := range defaults {
			if _, sent := query[field]; !sent {
				query[field] = value
			}
		}
	}
	if ids, sent := stored["tagIds"].([]any); sent {
		tags := []any{}
		for _, id := range ids {
			tags = append(tags, object{"id": id})
		}
		f.alert["tags"] = tags
		delete(stored, "tagIds")
	}
	maps.Copy(f.alert, stored)
}

func (f *fakeAPI) query(i int) object {
	return f.alert["queries"].([]any)[i].(object)
}

func (f *fakeAPI) refuse(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(object{"error": code, "reason": "refused"})
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body object
	if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			f.t.Errorf("decode %s body: %v", r.Method, err)
		}
	}
	isAlert := r.URL.Path == "/cost-alerts/alert-1"
	switch {
	case f.refusal != "" && (r.Method == http.MethodPost || r.Method == http.MethodPut):
		f.refuse(w, http.StatusBadRequest, f.refusal)
		return
	case r.Method == http.MethodPost && r.URL.Path == "/cost-alerts":
		f.writes = append(f.writes, "POST")
		f.alert = object{"id": "alert-1", "tags": []any{}, "unsupported": []any{}}
		f.grants = []any{object{"id": "g1", "principalType": "USER", "role": "ADMIN", "userId": "key-user"}}
		f.save(body)
	case isAlert && f.alert == nil:
		f.refuse(w, http.StatusNotFound, "NOT_FOUND")
		return
	case r.Method == http.MethodPut && isAlert:
		f.writes = append(f.writes, "PUT")
		f.save(body)
	case r.Method == http.MethodGet && isAlert:
	case r.Method == http.MethodDelete && isAlert:
		f.writes = append(f.writes, "DELETE")
		f.alert = nil
		w.WriteHeader(http.StatusNoContent)
		return
	case strings.HasPrefix(r.URL.Path, "/access/costAlert/"):
		switch {
		case f.limitedKey, r.Method == http.MethodPut && f.rejectAccess:
			f.refuse(w, http.StatusForbidden, "FORBIDDEN")
			return
		case !strings.HasPrefix(r.URL.Path, "/access/costAlert/alert-1"):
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
	answer := maps.Clone(f.alert)
	answer["access"] = object{"organizationRole": organization, "teamGrants": teams}
	_ = json.NewEncoder(w).Encode(answer)
}

type testProvider struct{ client *costoryapi.Client }

func (testProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "costory"
}
func (testProvider) Schema(context.Context, provider.SchemaRequest, *provider.SchemaResponse) {}
func (p testProvider) Configure(_ context.Context, _ provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	resp.ResourceData = p.client
}
func (testProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }
func (testProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{NewResource}
}

// harness drives the resource through the provider protocol, the way Terraform
// does, so private state is carried from one step to the next.
type harness struct {
	t          *testing.T
	api        *fakeAPI
	server     tfprotov6.ProviderServer
	schemaType tftypes.Object
	state      tftypes.Value
	private    []byte
	warnings   []string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	api := &fakeAPI{t: t}
	httpServer := httptest.NewServer(api)
	t.Cleanup(httpServer.Close)
	server := providerserver.NewProtocol6(testProvider{client: costoryapi.NewClient(httpServer.URL, "tok", httpServer.Client())})()
	empty := tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}
	config, err := tfprotov6.NewDynamicValue(empty, tftypes.NewValue(empty, map[string]tftypes.Value{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &config}); err != nil {
		t.Fatal(err)
	}
	var schemaResp resource.SchemaResponse
	NewResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	schemaType := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	return &harness{t: t, api: api, server: server, schemaType: schemaType, state: tftypes.NewValue(schemaType, nil)}
}

// toValue builds a Terraform value from plain Go values. Missing attributes are
// null, as in a configuration.
func toValue(t tftypes.Type, raw any) tftypes.Value {
	if raw == nil {
		return tftypes.NewValue(t, nil)
	}
	if raw == tftypes.UnknownValue {
		return tftypes.NewValue(t, raw)
	}
	list := func(element tftypes.Type) []tftypes.Value {
		out := []tftypes.Value{}
		for _, item := range raw.([]any) {
			out = append(out, toValue(element, item))
		}
		return out
	}
	switch typed := t.(type) {
	case tftypes.Object:
		out := map[string]tftypes.Value{}
		for name, attributeType := range typed.AttributeTypes {
			out[name] = toValue(attributeType, raw.(object)[name])
		}
		for name := range raw.(object) {
			if _, exists := typed.AttributeTypes[name]; !exists {
				panic("unknown attribute " + name)
			}
		}
		return tftypes.NewValue(t, out)
	case tftypes.Map:
		out := map[string]tftypes.Value{}
		for key, item := range raw.(object) {
			out[key] = toValue(typed.ElementType, item)
		}
		return tftypes.NewValue(t, out)
	case tftypes.List:
		return tftypes.NewValue(t, list(typed.ElementType))
	case tftypes.Set:
		return tftypes.NewValue(t, list(typed.ElementType))
	}
	return tftypes.NewValue(t, raw)
}

// fromValue undoes toValue, leaving null attributes out.
func fromValue(t *testing.T, value tftypes.Value) any {
	t.Helper()
	if value.IsNull() {
		return nil
	}
	if !value.IsKnown() {
		return "unknown"
	}
	switch {
	case value.Type().Is(tftypes.Object{}), value.Type().Is(tftypes.Map{}):
		var members map[string]tftypes.Value
		if err := value.As(&members); err != nil {
			t.Fatal(err)
		}
		out := object{}
		for name, member := range members {
			if plain := fromValue(t, member); plain != nil {
				out[name] = plain
			}
		}
		return out
	case value.Type().Is(tftypes.List{}), value.Type().Is(tftypes.Set{}):
		var elements []tftypes.Value
		if err := value.As(&elements); err != nil {
			t.Fatal(err)
		}
		out := []any{}
		for _, element := range elements {
			out = append(out, fromValue(t, element))
		}
		return out
	case value.Type().Is(tftypes.Bool):
		var out bool
		_ = value.As(&out)
		return out
	case value.Type().Is(tftypes.Number):
		var out big.Float
		_ = value.As(&out)
		whole, _ := out.Int64()
		return whole
	}
	var out string
	_ = value.As(&out)
	return out
}

func (h *harness) encode(v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	out, err := tfprotov6.NewDynamicValue(h.schemaType, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &out
}

func (h *harness) decode(v *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	out, err := v.Unmarshal(h.schemaType)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) errorOf(diags []*tfprotov6.Diagnostic) error {
	messages := []string{}
	for _, d := range diags {
		message := fmt.Sprintf("%s: %s: %s", d.Attribute, d.Summary, d.Detail)
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			messages = append(messages, message)
		} else {
			h.warnings = append(h.warnings, message)
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(messages, "\n"))
}

func (h *harness) validate(config object) error {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "costory_cost_alert", Config: h.encode(toValue(h.schemaType, config)),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.errorOf(resp.Diagnostics)
}

// plan returns the planned state and whether it differs from the current one.
func (h *harness) plan(config object) (*tfprotov6.PlanResourceChangeResponse, bool) {
	h.t.Helper()
	proposed := maps.Clone(config)
	if !h.state.IsNull() {
		current := h.current()
		proposed["id"] = current["id"]
	}
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "costory_cost_alert",
		PriorState:       h.encode(h.state),
		ProposedNewState: h.encode(toValue(h.schemaType, proposed)),
		Config:           h.encode(toValue(h.schemaType, config)),
		PriorPrivate:     h.private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.errorOf(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	return resp, !h.decode(resp.PlannedState).Equal(h.state)
}

func (h *harness) tryApply(config object) error {
	h.t.Helper()
	if err := h.validate(config); err != nil {
		h.t.Fatal(err)
	}
	planned, _ := h.plan(config)
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       "costory_cost_alert",
		PriorState:     h.encode(h.state),
		PlannedState:   planned.PlannedState,
		Config:         h.encode(toValue(h.schemaType, config)),
		PlannedPrivate: planned.PlannedPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.state, h.private = h.decode(resp.NewState), resp.Private
	return h.errorOf(resp.Diagnostics)
}

func (h *harness) apply(config object) {
	h.t.Helper()
	if err := h.tryApply(config); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) tryRefresh() error {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: "costory_cost_alert", CurrentState: h.encode(h.state), Private: h.private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.errorOf(resp.Diagnostics); err != nil {
		return err
	}
	h.state, h.private = h.decode(resp.NewState), resp.Private
	return nil
}

func (h *harness) refresh() {
	h.t.Helper()
	if err := h.tryRefresh(); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) tryImport() error {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: "costory_cost_alert", ID: "alert-1",
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.errorOf(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	h.state, h.private = h.decode(resp.ImportedResources[0].State), resp.ImportedResources[0].Private
	return h.tryRefresh()
}

func (h *harness) current() object {
	h.t.Helper()
	state, _ := fromValue(h.t, h.state).(object)
	return state
}

func (h *harness) expectChange(config object, want bool, when string) {
	h.t.Helper()
	h.refresh()
	planned, changed := h.plan(config)
	if changed != want {
		h.t.Fatalf("%s: plan has changes = %v, want %v\nstate: %v\nplan:  %v", when, changed, want,
			fromValue(h.t, h.state), fromValue(h.t, h.decode(planned.PlannedState)))
	}
}

func (h *harness) expectWrites(want ...string) {
	h.t.Helper()
	got := h.api.writes
	h.api.writes = nil
	if !reflect.DeepEqual(got, want) {
		h.t.Fatalf("writes = %q, want %q", got, want)
	}
}

func expect(t *testing.T, what string, got, want any) {
	t.Helper()
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("%s = %s, want %s", what, gotJSON, wantJSON)
	}
}
