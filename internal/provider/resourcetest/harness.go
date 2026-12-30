// Package resourcetest drives a resource in tests, the way Terraform does.
package resourcetest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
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

// Object is a configuration, a state or a JSON object, as plain values.
type Object = map[string]any

type testProvider struct {
	client      *costoryapi.Client
	newResource func() resource.Resource
}

func (testProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "costory"
}
func (testProvider) Schema(context.Context, provider.SchemaRequest, *provider.SchemaResponse) {}
func (p testProvider) Configure(_ context.Context, _ provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	resp.ResourceData = p.client
}
func (testProvider) DataSources(context.Context) []func() datasource.DataSource { return nil }
func (p testProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{p.newResource}
}

// Harness drives a resource through the provider protocol, the way Terraform
// does, so private state is carried from one step to the next.
type Harness struct {
	State      tftypes.Value
	Warnings   []string
	t          *testing.T
	typeName   string
	server     tfprotov6.ProviderServer
	schemaType tftypes.Object
	private    []byte
}

// New returns a harness for the resource typeName, whose requests go to api.
func New(t *testing.T, typeName string, newResource func() resource.Resource, api http.Handler) *Harness {
	t.Helper()
	ctx := context.Background()
	httpServer := httptest.NewServer(api)
	t.Cleanup(httpServer.Close)
	server := providerserver.NewProtocol6(testProvider{
		client: costoryapi.NewClient(httpServer.URL, "tok", httpServer.Client()), newResource: newResource,
	})()
	empty := tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}
	config, err := tfprotov6.NewDynamicValue(empty, tftypes.NewValue(empty, map[string]tftypes.Value{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &config}); err != nil {
		t.Fatal(err)
	}
	var schemaResp resource.SchemaResponse
	newResource().Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	schemaType := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	return &Harness{t: t, typeName: typeName, server: server, schemaType: schemaType, State: tftypes.NewValue(schemaType, nil)}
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
			out[name] = toValue(attributeType, raw.(Object)[name])
		}
		for name := range raw.(Object) {
			if _, exists := typed.AttributeTypes[name]; !exists {
				panic("unknown attribute " + name)
			}
		}
		return tftypes.NewValue(t, out)
	case tftypes.Map:
		out := map[string]tftypes.Value{}
		for key, item := range raw.(Object) {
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
		out := Object{}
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
		if !out.IsInt() {
			number, _ := out.Float64()
			return number
		}
		whole, _ := out.Int64()
		return whole
	}
	var out string
	_ = value.As(&out)
	return out
}

func (h *Harness) encode(v tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	out, err := tfprotov6.NewDynamicValue(h.schemaType, v)
	if err != nil {
		h.t.Fatal(err)
	}
	return &out
}

func (h *Harness) decode(v *tfprotov6.DynamicValue) tftypes.Value {
	h.t.Helper()
	out, err := v.Unmarshal(h.schemaType)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *Harness) errorOf(diags []*tfprotov6.Diagnostic) error {
	messages := []string{}
	for _, d := range diags {
		message := fmt.Sprintf("%s: %s: %s", d.Attribute, d.Summary, d.Detail)
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			messages = append(messages, message)
		} else {
			h.Warnings = append(h.Warnings, message)
		}
	}
	if len(messages) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(messages, "\n"))
}

// Validate checks a configuration.
func (h *Harness) Validate(config Object) error {
	h.t.Helper()
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: h.typeName, Config: h.encode(toValue(h.schemaType, config)),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.errorOf(resp.Diagnostics)
}

// Plan returns the planned state and whether it differs from the current one.
func (h *Harness) Plan(config Object) (*tfprotov6.PlanResourceChangeResponse, bool) {
	h.t.Helper()
	proposed := maps.Clone(config)
	if !h.State.IsNull() {
		current := h.Current()
		proposed["id"] = current["id"]
	}
	resp, err := h.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         h.typeName,
		PriorState:       h.encode(h.State),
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
	return resp, !h.decode(resp.PlannedState).Equal(h.State)
}

// TryApply plans and applies a configuration.
func (h *Harness) TryApply(config Object) error {
	h.t.Helper()
	if err := h.Validate(config); err != nil {
		h.t.Fatal(err)
	}
	planned, _ := h.Plan(config)
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:       h.typeName,
		PriorState:     h.encode(h.State),
		PlannedState:   planned.PlannedState,
		Config:         h.encode(toValue(h.schemaType, config)),
		PlannedPrivate: planned.PlannedPrivate,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.State, h.private = h.decode(resp.NewState), resp.Private
	return h.errorOf(resp.Diagnostics)
}

// Apply plans and applies a configuration, which must work.
func (h *Harness) Apply(config Object) {
	h.t.Helper()
	if err := h.TryApply(config); err != nil {
		h.t.Fatal(err)
	}
}

// Destroy destroys the resource, which must work.
func (h *Harness) Destroy() {
	h.t.Helper()
	gone := h.encode(tftypes.NewValue(h.schemaType, nil))
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: h.typeName, PriorState: h.encode(h.State), PlannedState: gone, Config: gone, PlannedPrivate: h.private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.errorOf(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	h.State, h.private = h.decode(resp.NewState), resp.Private
}

// TryRefresh reads the resource again.
func (h *Harness) TryRefresh() error {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: h.typeName, CurrentState: h.encode(h.State), Private: h.private,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.errorOf(resp.Diagnostics); err != nil {
		return err
	}
	h.State, h.private = h.decode(resp.NewState), resp.Private
	return nil
}

// Refresh reads the resource again, which must work.
func (h *Harness) Refresh() {
	h.t.Helper()
	if err := h.TryRefresh(); err != nil {
		h.t.Fatal(err)
	}
}

// TryImport imports the resource with this ID, then reads it.
func (h *Harness) TryImport(id string) error {
	h.t.Helper()
	resp, err := h.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{
		TypeName: h.typeName, ID: id,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.errorOf(resp.Diagnostics); err != nil {
		h.t.Fatal(err)
	}
	h.State, h.private = h.decode(resp.ImportedResources[0].State), resp.ImportedResources[0].Private
	return h.TryRefresh()
}

// Current returns the state, leaving null attributes out.
func (h *Harness) Current() Object {
	h.t.Helper()
	state, _ := fromValue(h.t, h.State).(Object)
	return state
}

// ExpectChange refreshes the state, then checks whether a plan has changes.
func (h *Harness) ExpectChange(config Object, want bool, when string) {
	h.t.Helper()
	h.Refresh()
	planned, changed := h.Plan(config)
	if changed != want {
		h.t.Fatalf("%s: plan has changes = %v, want %v\nstate: %v\nplan:  %v", when, changed, want,
			fromValue(h.t, h.State), fromValue(h.t, h.decode(planned.PlannedState)))
	}
}

// Expect compares two values as JSON.
func Expect(t *testing.T, what string, got, want any) {
	t.Helper()
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("%s = %s, want %s", what, gotJSON, wantJSON)
	}
}
