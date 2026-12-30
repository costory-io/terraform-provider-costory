package team_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/provider"
)

const teamType = "costory_team"

type object = map[string]any

// fakeTeam is an API with one team. Like the real one, it rebuilds the CEL.
type fakeTeam struct {
	team   object
	writes []object
}

func (f *fakeTeam) setScopes(filters ...string) {
	scopes := []object{}
	for i, filter := range filters {
		scopes = append(scopes, object{"id": "scope-" + string(rune('1'+i)), "name": "Scope " + string(rune('A'+i)), "filterCel": filter})
	}
	f.team["scopes"] = scopes
}

func (f *fakeTeam) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		body := object{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, body)
		if f.team == nil {
			f.team = object{
				"id": "team-1", "description": "", "visibility": "PRIVATE", "defaultCostMetric": "cost",
				"destinationEnabled": false, "destinationType": "EMAIL", "destination": nil,
				"scopes": []object{}, "createdAt": "2027-01-01", "updatedAt": "2027-01-01",
			}
		}
		for key, value := range body {
			if key == "scope" {
				f.setScopes(strings.ReplaceAll(value.(string), "'", `"`))
				continue
			}
			f.team[key] = value
		}
		if body["destinationEnabled"] == false {
			f.team["destination"] = nil
		}
	}
	_ = json.NewEncoder(w).Encode(f.team)
}

// harness drives the provider over the protocol Terraform uses.
type harness struct {
	t       *testing.T
	api     *fakeTeam
	server  tfprotov6.ProviderServer
	typ     tftypes.Object
	state   tftypes.Value
	private []byte
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx := context.Background()
	api := &fakeTeam{}
	httpServer := httptest.NewServer(api)
	t.Cleanup(httpServer.Close)

	server, err := providerserver.NewProtocol6WithError(provider.New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	providerType := schemas.Provider.ValueType()
	config, err := tfprotov6.NewDynamicValue(providerType, tftypes.NewValue(providerType, map[string]tftypes.Value{
		"token":    tftypes.NewValue(tftypes.String, "test"),
		"base_url": tftypes.NewValue(tftypes.String, httpServer.URL),
	}))
	if err != nil {
		t.Fatal(err)
	}
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &config})
	if err != nil || len(configured.Diagnostics) > 0 {
		t.Fatalf("configure: %v %v", err, configured)
	}
	typ := schemas.ResourceSchemas[teamType].ValueType().(tftypes.Object)
	return &harness{t: t, api: api, server: server, typ: typ, state: tftypes.NewValue(typ, nil)}
}

func (h *harness) dynamic(value tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	out, err := tfprotov6.NewDynamicValue(h.typ, value)
	if err != nil {
		h.t.Fatal(err)
	}
	return &out
}

func (h *harness) value(raw *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	out, err := raw.Unmarshal(h.typ)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func attributes(value tftypes.Value) map[string]tftypes.Value {
	out := map[string]tftypes.Value{}
	_ = value.As(&out)
	return out
}

func (h *harness) config(set object) map[string]tftypes.Value {
	out := map[string]tftypes.Value{}
	for name, typ := range h.typ.AttributeTypes {
		value := set[name]
		if destination, ok := value.(object); ok {
			fields := map[string]tftypes.Value{}
			for field, fieldType := range typ.(tftypes.Object).AttributeTypes {
				fieldValue := destination[field]
				if emails, ok := fieldValue.([]string); ok {
					elements := []tftypes.Value{}
					for _, email := range emails {
						elements = append(elements, tftypes.NewValue(tftypes.String, email))
					}
					fieldValue = elements
				}
				fields[field] = tftypes.NewValue(fieldType, fieldValue)
			}
			value = fields
		}
		out[name] = tftypes.NewValue(typ, value)
	}
	return out
}

func text(diagnostics []*tfprotov6.Diagnostic, severity tfprotov6.DiagnosticSeverity) string {
	out := []string{}
	for _, d := range diagnostics {
		if d.Severity == severity {
			out = append(out, d.Summary+": "+d.Detail)
		}
	}
	return strings.Join(out, "\n")
}

func (h *harness) validate(set object) string {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: teamType, Config: h.dynamic(tftypes.NewValue(h.typ, h.config(set))),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return text(resp.Diagnostics, tfprotov6.DiagnosticSeverityError)
}

func (h *harness) plan(set object) *tfprotov6.PlanResourceChangeResponse {
	h.t.Helper()
	config := h.config(set)
	// Terraform proposes the prior value for computed attributes left unset.
	proposed := map[string]tftypes.Value{}
	prior := attributes(h.state)
	for name, value := range config {
		proposed[name] = value
		switch name {
		case "scope", "destination", "default_cost_type":
		default:
			if priorValue, ok := prior[name]; ok && value.IsNull() {
				proposed[name] = priorValue
			}
		}
	}
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: teamType, PriorState: h.dynamic(h.state), PriorPrivate: h.private,
		Config:           h.dynamic(tftypes.NewValue(h.typ, config)),
		ProposedNewState: h.dynamic(tftypes.NewValue(h.typ, proposed)),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if len(resp.RequiresReplace) > 0 {
		h.t.Fatalf("the plan replaces the team: %v", resp.RequiresReplace)
	}
	return resp
}

func (h *harness) apply(set object) {
	h.t.Helper()
	planned := h.plan(set)
	if message := text(planned.Diagnostics, tfprotov6.DiagnosticSeverityError); message != "" {
		h.t.Fatal(message)
	}
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: teamType, PriorState: h.dynamic(h.state), PlannedState: planned.PlannedState,
		PlannedPrivate: planned.PlannedPrivate, Config: h.dynamic(tftypes.NewValue(h.typ, h.config(set))),
	})
	if err != nil || len(resp.Diagnostics) > 0 {
		h.t.Fatalf("apply: %v %v", err, text(resp.Diagnostics, tfprotov6.DiagnosticSeverityError))
	}
	plannedValues, newValues := attributes(h.value(planned.PlannedState)), attributes(h.value(resp.NewState))
	for name, value := range plannedValues {
		if value.IsFullyKnown() && !value.Equal(newValues[name]) {
			h.t.Fatalf("inconsistent result after apply for %s: %s became %s", name, value, newValues[name])
		}
	}
	h.state, h.private = h.value(resp.NewState), resp.Private
}

func (h *harness) refresh() {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: teamType, CurrentState: h.dynamic(h.state), Private: h.private,
	})
	if err != nil || len(resp.Diagnostics) > 0 {
		h.t.Fatalf("read: %v %v", err, text(resp.Diagnostics, tfprotov6.DiagnosticSeverityError))
	}
	h.state, h.private = h.value(resp.NewState), resp.Private
}

// changed refreshes, then returns the attributes that the next plan changes.
func (h *harness) changed(set object) map[string]bool {
	h.t.Helper()
	h.refresh()
	planned := attributes(h.value(h.plan(set).PlannedState))
	out := map[string]bool{}
	for name, value := range attributes(h.state) {
		if !value.Equal(planned[name]) {
			out[name] = true
		}
	}
	return out
}

func (h *harness) wantChanged(set object, names ...string) {
	h.t.Helper()
	want := map[string]bool{}
	for _, name := range names {
		want[name] = true
	}
	if got := h.changed(set); !reflect.DeepEqual(got, want) {
		h.t.Fatalf("changed attributes: got %v, want %v", got, want)
	}
}

func (h *harness) wantLastWrite(want object) {
	h.t.Helper()
	got := object{}
	for key, value := range h.api.writes[len(h.api.writes)-1] {
		switch key {
		case "name", "description", "visibility":
		default:
			got[key] = value
		}
	}
	if !reflect.DeepEqual(got, want) {
		h.t.Fatalf("settings written: got %v, want %v", got, want)
	}
}

func TestTeamSettingsLifecycle(t *testing.T) {
	h := newHarness(t)
	set := object{
		"name": "Platform", "scope": "cos_team == 'platform'", "default_cost_type": "effective_cost",
		"destination": object{"slack_channel_id": "C1"},
	}
	h.apply(set)
	h.wantLastWrite(object{
		"scope": "cos_team == 'platform'", "defaultCostMetric": "effective_cost",
		"destinationEnabled": true, "destinationType": "SLACK", "destination": "C1",
	})
	if id := attributes(h.state)["scope_id"]; !id.Equal(tftypes.NewValue(tftypes.String, "scope-1")) {
		t.Fatalf("scope_id: %s", id)
	}
	// The API returned the filter with double quotes.
	h.wantChanged(set)

	set["destination"] = object{"emails": []string{"b@example.com", "a@example.com"}}
	// id stays known: otherwise Terraform replaces every costory_team_member.
	h.wantChanged(set, "destination", "updated_at")
	h.apply(set)
	h.wantLastWrite(object{"destinationEnabled": true, "destinationType": "EMAIL", "destination": "a@example.com,b@example.com"})
	h.api.team["destination"] = "b@example.com, a@example.com"
	h.wantChanged(set)

	set["destination"] = object{"all_team_members": true}
	h.apply(set)
	h.wantLastWrite(object{"destinationEnabled": true, "destinationType": "EMAIL", "destination": "__costory_all_team_members"})
	h.wantChanged(set)

	set["destination"] = object{"teams_channel_id": "19:abc"}
	h.apply(set)
	h.wantLastWrite(object{"destinationEnabled": true, "destinationType": "TEAMS", "destination": "19:abc"})
	h.wantChanged(set)
}

func TestTeamSettingsDrift(t *testing.T) {
	h := newHarness(t)
	set := object{
		"name": "Platform", "scope": "cos_team == 'platform'", "default_cost_type": "effective_cost",
		"destination": object{"slack_channel_id": "C1"},
	}
	h.apply(set)

	h.api.setScopes(`cos_team == "data"`)
	h.wantChanged(set, "scope", "updated_at")
	h.apply(set)
	h.wantLastWrite(object{"scope": "cos_team == 'platform'"})

	h.api.team["defaultCostMetric"] = "list_cost"
	h.api.team["destinationEnabled"] = false
	h.wantChanged(set, "default_cost_type", "destination", "updated_at")
	h.apply(set)
	h.wantChanged(set)
}

// The app changes the scope between the refresh and the apply of another change.
func TestTeamScopeDriftSurvivesAnotherUpdate(t *testing.T) {
	h := newHarness(t)
	set := object{"name": "Platform", "scope": "cos_team == 'platform'"}
	h.apply(set)

	h.api.setScopes(`cos_team == "data"`)
	set["name"] = "Platform team"
	h.apply(set)
	h.wantChanged(set, "scope", "updated_at")
}

func TestTeamSettingsRemoved(t *testing.T) {
	h := newHarness(t)
	h.apply(object{
		"name": "Platform", "scope": "cos_team == 'platform'", "default_cost_type": "effective_cost",
		"destination": object{"slack_channel_id": "C1"},
	})

	bare := object{"name": "Platform"}
	h.refresh()
	if warning := text(h.plan(bare).Diagnostics, tfprotov6.DiagnosticSeverityWarning); !strings.Contains(warning, "will show all costs") {
		t.Fatalf("missing warning, got %q", warning)
	}
	h.apply(bare)
	h.wantLastWrite(object{"scope": "", "defaultCostMetric": "cost", "destinationEnabled": false})
	h.wantChanged(bare)
}

func TestTeamSettingsNeverSetAreLeftAlone(t *testing.T) {
	h := newHarness(t)
	set := object{"name": "Platform"}
	h.apply(set)
	h.wantLastWrite(object{})

	h.api.setScopes(`cos_team == "platform"`)
	h.api.team["defaultCostMetric"] = "list_cost"
	h.api.team["destinationEnabled"] = true
	h.api.team["destination"] = "a@example.com"
	h.wantChanged(set)

	set["description"] = "New"
	h.apply(set)
	h.wantLastWrite(object{})
}

func TestTeamWithSeveralScopes(t *testing.T) {
	h := newHarness(t)
	set := object{"name": "Platform", "scope": "cos_team == 'platform'"}
	h.apply(set)
	h.api.setScopes("a == 1", "b == 1")

	h.refresh()
	if message := text(h.plan(set).Diagnostics, tfprotov6.DiagnosticSeverityError); !strings.Contains(message, "2 scopes in Costory: Scope A, Scope B") {
		t.Fatalf("missing error, got %q", message)
	}

	// Removing scope stops managing it, without touching the scopes.
	bare := object{"name": "Platform"}
	h.apply(bare)
	h.wantLastWrite(object{})
	h.wantChanged(bare)
}

func TestTeamImport(t *testing.T) {
	h := newHarness(t)
	h.apply(object{"name": "Platform"})
	h.api.setScopes(`cos_team == "platform"`)
	h.api.team["defaultCostMetric"] = "list_cost"
	h.api.team["destinationEnabled"] = true
	h.api.team["destination"] = "a@example.com"

	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: teamType, ID: "team-1"})
	if err != nil || len(resp.Diagnostics) > 0 {
		t.Fatalf("import: %v %v", err, resp.Diagnostics)
	}
	h.state, h.private = h.value(resp.ImportedResources[0].State), resp.ImportedResources[0].Private
	h.wantChanged(object{
		"name": "Platform", "scope": `cos_team == "platform"`, "default_cost_type": "list_cost",
		"destination": object{"emails": []string{"a@example.com"}},
	})
}

func TestTeamValidate(t *testing.T) {
	h := newHarness(t)
	for name, test := range map[string]struct {
		set  object
		want string
	}{
		"valid":            {object{"destination": object{"slack_channel_id": "C1"}}, ""},
		"unknown channel":  {object{"destination": object{"slack_channel_id": tftypes.UnknownValue}}, ""},
		"no destination":   {object{"destination": object{}}, "Set exactly one"},
		"two destinations": {object{"destination": object{"slack_channel_id": "C1", "all_team_members": true}}, "Set exactly one"},
		"blank channel":    {object{"destination": object{"slack_channel_id": " "}}, "must not be blank"},
		"false members":    {object{"destination": object{"all_team_members": false}}, "can only be true"},
		"no emails":        {object{"destination": object{"emails": []string{}}}, "at least one"},
		"bad email":        {object{"destination": object{"emails": []string{"nope"}}}, "invalid email"},
		"blank scope":      {object{"scope": " "}, "must not be blank"},
		"bad cost type":    {object{"default_cost_type": "EFFECTIVE"}, "not a supported"},
	} {
		t.Run(name, func(t *testing.T) {
			test.set["name"] = "Platform"
			got := h.validate(test.set)
			if (test.want == "") != (got == "") || !strings.Contains(got, test.want) {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}
