package apivalue

import (
	"context"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var testType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"text_value": types.StringType,
	"flag":       types.BoolType,
	"count":      types.Int64Type,
	"ratio":      types.Float64Type,
	"names":      types.ListType{ElemType: types.StringType},
	"by_key":     types.MapType{ElemType: types.Int64Type},
}}

func decode(t *testing.T, raw any) attr.Value {
	t.Helper()
	value, diags := Decode(context.Background(), testType, raw)
	if diags.HasError() {
		t.Fatal(diags)
	}
	return value
}

func TestDecodeThenEncode(t *testing.T) {
	raw := map[string]any{"textValue": "a", "count": 2.0, "ratio": 0.5, "names": []any{}, "byKey": map[string]any{"snake_key": 1.0}, "extra": true}
	got, err := Encode(decode(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"textValue": "a", "count": int64(2), "ratio": 0.5, "names": []any{}, "byKey": map[string]any{"snake_key": int64(1)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDecodeRefusesAnotherType(t *testing.T) {
	for _, raw := range []any{"text", map[string]any{"flag": "yes"}, map[string]any{"count": 1.5}, map[string]any{"names": []any{1.0}}} {
		if _, diags := Decode(context.Background(), testType, raw); !diags.HasError() {
			t.Errorf("%v was accepted", raw)
		}
	}
}

func TestMerge(t *testing.T) {
	type object = map[string]any
	cases := map[string]struct{ prior, before, now, want any }{
		"unchanged keeps the configuration": {
			object{"textValue": "a  b"}, object{"textValue": "a b", "count": 1.0}, object{"textValue": "a b", "count": 1.0},
			object{"textValue": "a  b"},
		},
		"only what changed moves": {
			object{"textValue": "a  b"}, object{"textValue": "a b", "count": 1.0}, object{"textValue": "a b", "count": 2.0},
			object{"textValue": "a  b", "count": 2.0},
		},
		"removed outside": {object{"flag": true}, object{"flag": true}, object{}, object{}},
		"list items": {
			object{"names": []any{"A", "B"}}, object{"names": []any{"a", "b"}}, object{"names": []any{"a", "c"}},
			object{"names": []any{"A", "c"}},
		},
		"longer list": {
			object{"names": []any{"A"}}, object{"names": []any{"a"}}, object{"names": []any{"a", "b"}},
			object{"names": []any{"a", "b"}},
		},
		"map keys": {
			object{"byKey": object{"x": 1.0}}, object{"byKey": object{"x": 10.0}}, object{"byKey": object{"x": 10.0, "y": 2.0}},
			object{"byKey": object{"x": 1.0, "y": 2.0}},
		},
	}
	for name, test := range cases {
		got := Merge(decode(t, test.prior), decode(t, test.before), decode(t, test.now))
		if want := decode(t, test.want); !got.Equal(want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
}
