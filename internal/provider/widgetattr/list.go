package widgetattr

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/apivalue"
	"github.com/costory-io/costory-terraform/internal/provider/series"
)

const followsField = "extendDashboardConditions"

// Text returns a string attribute of an object, or "".
func Text(object types.Object, name string) string {
	value, _ := object.Attributes()[name].(types.String)
	return value.ValueString()
}

// Objects returns the elements of a list of objects.
func Objects(list types.List) []types.Object {
	out := make([]types.Object, len(list.Elements()))
	for i, element := range list.Elements() {
		out[i], _ = element.(types.Object)
	}
	return out
}

// List returns a list of widgets of type t.
func List(t types.ObjectType, widgets []types.Object) (types.List, diag.Diagnostics) {
	elements := make([]attr.Value, len(widgets))
	for i, widget := range widgets {
		elements[i] = widget
	}
	return types.ListValue(t, elements)
}

// Encode returns the fields of an object, as the API names them.
func Encode(object types.Object) (map[string]any, error) {
	encoded, err := apivalue.Encode(object)
	if err != nil {
		return nil, err
	}
	out, ok := encoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the value is not set")
	}
	return out, nil
}

// EncodeWidget returns the fields of a widget and of its series.
func EncodeWidget(widget types.Object) (map[string]any, error) {
	encoded, err := Encode(widget)
	if err != nil {
		return nil, err
	}
	for _, query := range Queries(encoded) {
		series.ToAPI(query)
	}
	return encoded, nil
}

// contextFields are the fields of a context whose attribute is named
// differently.
var contextFields = map[string]string{"costType": "metricId", "filter": "conditionsCel"}

// EncodeContext returns the fields of a context.
func EncodeContext(object types.Object) (map[string]any, error) {
	encoded, err := Encode(object)
	if err != nil {
		return nil, err
	}
	for attribute, field := range contextFields {
		move(encoded, attribute, field)
	}
	return encoded, nil
}

// DecodeContext builds a context of type t. It is null when nothing is set.
func DecodeContext(ctx context.Context, t types.ObjectType, received map[string]any) (types.Object, diag.Diagnostics) {
	fields := maps.Clone(received)
	dropEmpty(fields)
	for attribute, field := range contextFields {
		move(fields, field, attribute)
	}
	var raw any
	if len(fields) > 0 {
		raw = fields
	}
	value, diags := apivalue.Decode(ctx, t, raw)
	if diags.HasError() {
		return types.ObjectNull(t.AttrTypes), diags
	}
	return value.(types.Object), diags
}

func move(object map[string]any, from, to string) {
	if value, ok := object[from]; ok {
		delete(object, from)
		object[to] = value
	}
}

// dropEmpty removes the null fields and the empty lists.
func dropEmpty(object map[string]any) {
	maps.DeleteFunc(object, func(_ string, value any) bool {
		list, isList := value.([]any)
		return value == nil || (isList && len(list) == 0)
	})
}

// Queries returns the series of a widget of the API.
func Queries(widget map[string]any) []map[string]any {
	list, _ := widget["queries"].([]any)
	queries := make([]map[string]any, 0, len(list))
	for _, element := range list {
		if query, ok := element.(map[string]any); ok {
			queries = append(queries, query)
		}
	}
	return queries
}

// Answer holds the widgets returned by the API, as attribute values. IDs has the
// ID of each one, by position.
//
// Whether a series follows the filter of its dashboard or report comes from the
// series or from its widget. compared holds the result on each series, so that a
// change made on either one is seen on the series. Widgets holds what the API
// sent.
type Answer struct {
	Widgets  []types.Object
	IDs      []string
	compared []types.Object
}

// IDs returns the ID of each widget of the API.
func IDs(widgets []map[string]any) []string {
	ids := make([]string, len(widgets))
	for i, widget := range widgets {
		ids[i], _ = widget["id"].(string)
	}
	return ids
}

// Decode builds widgets of type t.
func Decode(ctx context.Context, t types.ObjectType, received []map[string]any) (*Answer, diag.Diagnostics) {
	// The conversion renames and drops fields, so it works on a copy.
	var widgets []map[string]any
	raw, err := json.Marshal(received)
	if err == nil {
		err = json.Unmarshal(raw, &widgets)
	}
	if err != nil {
		return nil, diag.Diagnostics{diag.NewErrorDiagnostic("Unable to read the widgets", err.Error())}
	}

	out := &Answer{IDs: IDs(widgets)}
	for _, widget := range widgets {
		if widget["description"] == "" {
			delete(widget, "description")
		}
		follows := widget[followsField] != false
		if follows {
			delete(widget, followsField)
		}
		for _, query := range Queries(widget) {
			series.FromAPI(query)
		}
		value, diags := apivalue.Decode(ctx, t, widget)
		if diags.HasError() {
			return nil, diags
		}
		out.Widgets = append(out.Widgets, value.(types.Object))

		for _, query := range Queries(widget) {
			if _, own := query[followsField]; !own && series.IsFiltered(query["type"]) {
				query[followsField] = follows
			}
		}
		value, diags = apivalue.Decode(ctx, t, widget)
		if diags.HasError() {
			return nil, diags
		}
		out.compared = append(out.compared, value.(types.Object))
	}
	return out, nil
}

// Refresh returns the widgets to keep in state after a read, and their IDs. They
// stay in the order of the configuration, whatever their order in the API. Those
// added in the app come last. before is the previous answer, with one widget for
// each one of prior.
func Refresh(prior []types.Object, before, now *Answer) ([]types.Object, []string) {
	widgets, ids := []types.Object{}, []string{}
	for i, id := range before.IDs {
		if j := slices.Index(now.IDs, id); j >= 0 {
			widgets = append(widgets, apivalue.Merge(prior[i], before.compared[i], now.compared[j]).(types.Object))
			ids = append(ids, id)
		}
	}
	for j, id := range now.IDs {
		if !slices.Contains(before.IDs, id) {
			widgets, ids = append(widgets, now.Widgets[j]), append(ids, id)
		}
	}
	return widgets, ids
}

// RefreshInOrder is Refresh for widgets whose order is part of the content: they
// come in the order of the API.
func RefreshInOrder(prior []types.Object, before, now *Answer) []types.Object {
	widgets := make([]types.Object, len(now.IDs))
	for j, id := range now.IDs {
		widgets[j] = now.Widgets[j]
		if i := slices.Index(before.IDs, id); i >= 0 {
			widgets[j] = apivalue.Merge(prior[i], before.compared[i], now.compared[j]).(types.Object)
		}
	}
	return widgets
}

// InOrder returns widgets of the API in the order of ids.
func InOrder(widgets []map[string]any, ids []string) []map[string]any {
	current := IDs(widgets)
	out := make([]map[string]any, len(ids))
	for i, id := range ids {
		out[i] = widgets[slices.Index(current, id)]
	}
	return out
}
