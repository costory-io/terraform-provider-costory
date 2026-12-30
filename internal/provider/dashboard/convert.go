package dashboard

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/apivalue"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

type model struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Context     types.Object `tfsdk:"dashboard_context"`
	Widgets     types.List   `tfsdk:"widgets"`
	TagIDs      types.Set    `tfsdk:"tag_ids"`
	Access      types.Object `tfsdk:"access"`
}

// sameDefinition reports whether both hold the same content, leaving out what
// has its own route: the tags and the access.
func (m model) sameDefinition(other model) bool {
	return m.Name.Equal(other.Name) && m.Description.Equal(other.Description) && m.Context.Equal(other.Context) &&
		m.Widgets.Equal(other.Widgets)
}

func (m model) widgets() []types.Object {
	return widgetattr.Objects(m.Widgets)
}

func number(widget types.Object, name string) int64 {
	value, _ := widget.Attributes()[name].(types.Int64)
	return value.ValueInt64()
}

// definition returns the request for the API. ids has the ID of each widget to
// update, by position. A widget with no ID is created.
func (m model) definition(ids []string) (costoryapi.DashboardDefinition, error) {
	definition := costoryapi.DashboardDefinition{
		Name:             m.Name.ValueString(),
		Description:      m.Description.ValueString(),
		DashboardContext: map[string]any{},
		Widgets:          []map[string]any{},
	}
	if !m.Context.IsNull() {
		encoded, err := widgetattr.EncodeContext(m.Context)
		if err != nil {
			return definition, fmt.Errorf("dashboard_context: %w", err)
		}
		definition.DashboardContext = encoded
	}

	for i, widget := range m.widgets() {
		encoded, err := widgetattr.EncodeWidget(widget)
		if err != nil {
			return definition, fmt.Errorf("widget %d: %w", i+1, err)
		}
		if i < len(ids) && ids[i] != "" {
			encoded["id"] = ids[i]
		}
		definition.Widgets = append(definition.Widgets, encoded)
	}
	return definition, nil
}

// matchWidgets returns the ID that each planned widget keeps, or "" for a new
// one. A list has no key, so a widget is found by its content, then by its
// title, then by its position. The ID carries the event markers of the widget.
func matchWidgets(planned, current []types.Object, ids []string) []string {
	matched, used := make([]string, len(planned)), make([]bool, len(current))
	if len(ids) != len(current) {
		return matched
	}
	rules := []func(i, j int) bool{
		func(i, j int) bool { return planned[i].Equal(current[j]) },
		func(i, j int) bool {
			return widgetattr.Text(planned[i], "title") == widgetattr.Text(current[j], "title")
		},
		func(i, j int) bool { return i == j },
	}
	for _, same := range rules {
		for i := range planned {
			for j := range current {
				if matched[i] == "" && !used[j] && widgetattr.Text(planned[i], "type") == widgetattr.Text(current[j], "type") && same(i, j) {
					matched[i], used[j] = ids[j], true
				}
			}
		}
	}
	return matched
}

// answer is a definition returned by the API, as attribute values.
type answer struct {
	Name        types.String
	Description types.String
	Context     types.Object
	*widgetattr.Answer
}

func decodeAnswer(ctx context.Context, received costoryapi.DashboardDefinition) (*answer, diag.Diagnostics) {
	out := &answer{Name: types.StringValue(received.Name), Description: types.StringNull()}
	if received.Description != "" {
		out.Description = types.StringValue(received.Description)
	}
	var diags diag.Diagnostics
	if out.Context, diags = widgetattr.DecodeContext(ctx, contextType(), received.DashboardContext); diags.HasError() {
		return nil, diags
	}
	if out.Answer, diags = widgetattr.Decode(ctx, widgetType(), received.Widgets); diags.HasError() {
		return nil, diags
	}
	return out, nil
}

// refresh returns the state after a read, and the ID of each of its widgets.
// before is the previous answer of the API, or nil when there is none, as for an
// import.
func (m model) refresh(before, now *answer) (model, []string, diag.Diagnostics) {
	prior := m.widgets()
	if before == nil || len(before.Widgets) != len(prior) {
		m.Name, m.Description, m.Context = now.Name, now.Description, now.Context
		list, diags := widgetattr.List(widgetType(), now.Widgets)
		m.Widgets = list
		return m, now.IDs, diags
	}
	m.Name = apivalue.Merge(m.Name, before.Name, now.Name).(types.String)
	m.Description = apivalue.Merge(m.Description, before.Description, now.Description).(types.String)
	m.Context = apivalue.Merge(m.Context, before.Context, now.Context).(types.Object)
	widgets, ids := widgetattr.Refresh(prior, before.Answer, now.Answer)
	list, diags := widgetattr.List(widgetType(), widgets)
	m.Widgets = list
	return m, ids, diags
}
