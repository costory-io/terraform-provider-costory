package series

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/apivalue"
)

var testObject = NestedObject(Options{ChartTypes: []string{"LINE", "BAR"}, Inherits: "the dashboard"})

func queries(t *testing.T, raw ...any) types.List {
	t.Helper()
	list, diags := apivalue.Decode(context.Background(), types.ListType{ElemType: testObject.Type()}, raw)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return list.(types.List)
}

// The tables that say which type accepts an attribute must name real ones.
func TestTypedAttributesExist(t *testing.T) {
	for _, name := range typedAttributes() {
		if _, exists := testObject.Attributes[name]; !exists {
			t.Errorf("%s is not an attribute", name)
		}
	}
	for seriesType, names := range required {
		for _, name := range names {
			if !accepts(seriesType, name) {
				t.Errorf("%s needs %s but does not accept it", seriesType, name)
			}
		}
	}
}

func TestValidate(t *testing.T) {
	type query = map[string]any
	external := func(extra query) query {
		out := query{"type": "externalMetric", "name": "a", "provider": "datadog", "integrationId": "i"}
		for name, value := range extra {
			out[name] = value
		}
		return out
	}
	cases := map[string]struct {
		queries []any
		want    string // empty when valid
	}{
		"cost":                        {[]any{query{"type": "cost", "name": "a", "filter": "x", "groupBy": []any{}}}, ""},
		"no series":                   {[]any{}, "between 1 and 26"},
		"same name twice":             {[]any{query{"type": "cost", "name": "a"}, query{"type": "cost", "name": "a"}}, "Two series are named"},
		"formula without formula":     {[]any{query{"type": "formula", "name": "a"}}, "needs formula"},
		"filter on a saved metric":    {[]any{query{"type": "metric", "name": "a", "metricId": "m", "filter": "x"}}, "filter is only for a series of type cost, usage"},
		"budget split twice":          {[]any{query{"type": "budget", "name": "a", "budgetVersionId": "b", "groupBy": []any{"x", "y"}}}, "only be split by one column"},
		"half a shift":                {[]any{query{"type": "cost", "name": "a", "shiftUnit": "DAY"}}, "shift_amount and shift_unit together"},
		"external query":              {[]any{external(query{"query": "q"})}, ""},
		"external metric":             {[]any{external(query{"metricName": "m", "aggregator": "SUM"})}, ""},
		"external with nothing":       {[]any{external(nil)}, "needs metric_name"},
		"external query, not datadog": {[]any{external(query{"query": "q", "provider": "s3"})}, "only for the provider datadog"},
		"too many amplitude fields":   {[]any{external(query{"provider": "amplitude", "metricName": "m", "aggregator": "SUM", "groupByFields": []any{"x", "y"}})}, "at most 1"},
		"two windows": {[]any{query{"type": "cost", "name": "a", "rollingAggregation": query{
			"aggregator": "SUM", "window": query{"preset": "WEEK", "relativeDays": 7.0},
		}}}, "exactly one of preset"},
	}
	for name, test := range cases {
		messages := []string{}
		for _, d := range Validate(path.Root("queries"), queries(t, test.queries...)) {
			messages = append(messages, d.Detail())
		}
		got := strings.Join(messages, "\n")
		if (test.want == "") != (got == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s: errors = %q, want %q", name, got, test.want)
		}
	}
}

// The app keeps the picked metric when a chart moves to a query.
func TestQueryNextToAPickedMetric(t *testing.T) {
	list := queries(t, map[string]any{
		"type": "externalMetric", "name": "a", "provider": "datadog", "integrationId": "i",
		"query": "q", "metricName": "m", "aggregator": "SUM",
	})
	if diags := Validate(path.Root("queries"), list); diags.HasError() {
		t.Fatal(diags)
	}
}

func TestUnknownValuesAreLeftToTheAPI(t *testing.T) {
	list := queries(t, map[string]any{"type": "usage", "name": "a", "metricId": "m"})
	attributes := list.Elements()[0].(types.Object).Attributes()
	attributes["metric_id"] = types.StringUnknown()
	attrTypes := testObject.Type().(types.ObjectType).AttrTypes
	unknown := types.ListValueMust(testObject.Type(), []attr.Value{types.ObjectValueMust(attrTypes, attributes)})
	if diags := Validate(path.Root("queries"), unknown); diags.HasError() {
		t.Fatal(diags)
	}
}

func TestNamesOfTheAPI(t *testing.T) {
	cases := []struct{ terraform, api map[string]any }{
		{map[string]any{"type": "cost", "filter": "f", "costType": "cost"}, map[string]any{"type": "cost", "filterCel": "f", "metricId": "cost"}},
		{map[string]any{"type": "usage", "filter": "f", "metricId": "m"}, map[string]any{"type": "usage", "filterCel": "f", "metricId": "m"}},
		{map[string]any{"type": "budget", "budgetVersionId": "v"}, map[string]any{"type": "budget", "budgetId": "v"}},
		{map[string]any{"type": "metric", "metricId": "m"}, map[string]any{"type": "metric", "metricId": "m"}},
	}
	for _, test := range cases {
		got := map[string]any{}
		for name, value := range test.terraform {
			got[name] = value
		}
		if ToAPI(got); !reflect.DeepEqual(got, test.api) {
			t.Errorf("ToAPI = %v, want %v", got, test.api)
		}
		if FromAPI(got); !reflect.DeepEqual(got, test.terraform) {
			t.Errorf("FromAPI = %v, want %v", got, test.terraform)
		}
	}
}
