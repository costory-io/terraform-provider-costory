// Package prototest drives resources through the provider protocol in tests,
// the way Terraform does: refresh, plan, then apply what was planned.
package prototest

import (
	"context"
	"fmt"
	"maps"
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

// Unknown is a value that is not known during the plan.
const Unknown = "<unknown>"

// Object holds the attributes of a resource: strings, []string or map[string]string.
type Object = map[string]any

type testProvider struct {
	client *costoryapi.Client
	create func() resource.Resource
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
	return []func() resource.Resource{p.create}
}

// Resource is one resource and its state.
type Resource struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	name     string
	object   tftypes.Object
	computed map[string]bool
	state    tftypes.Value
	// Warnings are those of the last call.
	Warnings []string
	// Replaces holds the attributes that force a replacement in the last plan.
	Replaces []string
}

// New starts a provider that only has this resource.
func New(t *testing.T, client *costoryapi.Client, create func() resource.Resource) *Resource {
	t.Helper()
	ctx := context.Background()
	server := providerserver.NewProtocol6(testProvider{client: client, create: create})()
	empty := tftypes.Object{AttributeTypes: map[string]tftypes.Type{}}
	config, err := tfprotov6.NewDynamicValue(empty, tftypes.NewValue(empty, map[string]tftypes.Value{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: &config}); err != nil {
		t.Fatal(err)
	}
	var metadata resource.MetadataResponse
	create().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "costory"}, &metadata)
	var schema resource.SchemaResponse
	create().Schema(ctx, resource.SchemaRequest{}, &schema)
	object := schema.Schema.Type().TerraformType(ctx).(tftypes.Object)
	computed := map[string]bool{}
	for name, attribute := range schema.Schema.Attributes {
		computed[name] = attribute.IsComputed()
	}
	return &Resource{t: t, server: server, name: metadata.TypeName, object: object, computed: computed, state: tftypes.NewValue(object, nil)}
}

// State returns the attributes that are set, or nil when the resource does not exist.
func (r *Resource) State() Object {
	r.t.Helper()
	return r.plain(r.state)
}

// SetState replaces the state, for example with the one of an older provider.
func (r *Resource) SetState(state Object) {
	r.t.Helper()
	r.state = r.value(state)
}

// Refresh reads the resource.
func (r *Resource) Refresh() error {
	r.t.Helper()
	resp, err := r.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: r.name, CurrentState: r.encode(r.state),
	})
	if err := r.failure(err, resp.Diagnostics); err != nil {
		return err
	}
	r.state = r.decode(resp.NewState)
	return nil
}

// Import replaces the state with an existing object and reads it.
func (r *Resource) Import(id string) error {
	r.t.Helper()
	resp, err := r.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: r.name, ID: id})
	if err := r.failure(err, resp.Diagnostics); err != nil {
		return err
	}
	r.state = r.decode(resp.ImportedResources[0].State)
	return r.Refresh()
}

// Plan returns the planned attributes and whether they differ from the state.
// It does not refresh. A nil configuration plans the deletion.
func (r *Resource) Plan(config Object) (planned Object, changed bool, err error) {
	r.t.Helper()
	next, err := r.plan(config)
	if err != nil {
		return nil, false, err
	}
	return r.plain(next), !next.Equal(r.state), nil
}

func (r *Resource) plan(config Object) (tftypes.Value, error) {
	r.t.Helper()
	proposed := maps.Clone(config)
	for name, value := range r.State() {
		if _, set := config[name]; config != nil && r.computed[name] && !set {
			proposed[name] = value
		}
	}
	resp, err := r.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: r.name, PriorState: r.encode(r.state),
		ProposedNewState: r.encode(r.value(proposed)), Config: r.encode(r.value(config)),
	})
	if err := r.failure(err, resp.Diagnostics); err != nil {
		return tftypes.Value{}, err
	}
	r.Replaces = nil
	for _, attribute := range resp.RequiresReplace {
		r.Replaces = append(r.Replaces, attribute.String())
	}
	return r.decode(resp.PlannedState), nil
}

// Apply plans and applies. It fails the test when a known planned value is not
// the one in the new state, which Terraform refuses.
func (r *Resource) Apply(config Object) error {
	r.t.Helper()
	planned, err := r.plan(config)
	if err != nil {
		return err
	}
	if planned.Equal(r.state) {
		return nil
	}
	resp, err := r.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: r.name, PriorState: r.encode(r.state),
		PlannedState: r.encode(planned), Config: r.encode(r.value(config)),
	})
	failure := r.failure(err, resp.Diagnostics)
	r.state = r.decode(resp.NewState)
	if failure != nil {
		return failure
	}
	state := r.State()
	for name, value := range r.plain(planned) {
		if value != Unknown && fmt.Sprint(value) != fmt.Sprint(state[name]) {
			r.t.Fatalf("%s was planned as %v and is %v", name, value, state[name])
		}
	}
	return nil
}

func (r *Resource) failure(err error, diagnostics []*tfprotov6.Diagnostic) error {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	r.Warnings = nil
	var messages []string
	for _, d := range diagnostics {
		message := fmt.Sprintf("%s: %s: %s", d.Attribute, d.Summary, d.Detail)
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			messages = append(messages, message)
		} else {
			r.Warnings = append(r.Warnings, message)
		}
	}
	if messages == nil {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(messages, "\n"))
}

func (r *Resource) value(attributes Object) tftypes.Value {
	if attributes == nil {
		return tftypes.NewValue(r.object, nil)
	}
	out := map[string]tftypes.Value{}
	for name, attributeType := range r.object.AttributeTypes {
		var raw any
		switch value := attributes[name].(type) {
		case string:
			raw = value
			if value == Unknown {
				raw = tftypes.UnknownValue
			}
		case []string:
			elements := []tftypes.Value{}
			for _, element := range value {
				elements = append(elements, tftypes.NewValue(tftypes.String, element))
			}
			raw = elements
		case map[string]string:
			members := map[string]tftypes.Value{}
			for key, member := range value {
				members[key] = tftypes.NewValue(tftypes.String, member)
			}
			raw = members
		}
		out[name] = tftypes.NewValue(attributeType, raw)
	}
	return tftypes.NewValue(r.object, out)
}

func (r *Resource) plain(value tftypes.Value) Object {
	r.t.Helper()
	if value.IsNull() {
		return nil
	}
	var attributes map[string]tftypes.Value
	r.as(value, &attributes)
	out := Object{}
	for name, attribute := range attributes {
		switch {
		case attribute.IsNull():
		case !attribute.IsKnown():
			out[name] = Unknown
		case attribute.Type().Is(tftypes.Map{}):
			var members map[string]tftypes.Value
			r.as(attribute, &members)
			texts := map[string]string{}
			for key, member := range members {
				texts[key] = r.text(member)
			}
			out[name] = texts
		case attribute.Type().Is(tftypes.Set{}):
			var elements []tftypes.Value
			r.as(attribute, &elements)
			texts := []string{}
			for _, element := range elements {
				texts = append(texts, r.text(element))
			}
			out[name] = texts
		default:
			out[name] = r.text(attribute)
		}
	}
	return out
}

func (r *Resource) text(value tftypes.Value) string {
	r.t.Helper()
	var out string
	r.as(value, &out)
	return out
}

func (r *Resource) as(value tftypes.Value, target any) {
	r.t.Helper()
	if err := value.As(target); err != nil {
		r.t.Fatal(err)
	}
}

func (r *Resource) encode(value tftypes.Value) *tfprotov6.DynamicValue {
	r.t.Helper()
	out, err := tfprotov6.NewDynamicValue(r.object, value)
	if err != nil {
		r.t.Fatal(err)
	}
	return &out
}

func (r *Resource) decode(value *tfprotov6.DynamicValue) tftypes.Value {
	r.t.Helper()
	out, err := value.Unmarshal(r.object)
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}
