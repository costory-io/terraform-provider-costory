// Package apivalue converts attribute values to and from the JSON of the API,
// for the resources whose attributes follow the API contract. An attribute has
// the name of its API field in snake case: `date_preset` is `datePreset`.
package apivalue

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Encode returns the JSON value of an attribute. Null attributes are left out
// of their object.
func Encode(value attr.Value) (any, error) {
	if value.IsUnknown() {
		return nil, fmt.Errorf("the value is not known yet")
	}
	if value.IsNull() {
		return nil, nil
	}
	switch v := value.(type) {
	case types.String:
		return v.ValueString(), nil
	case types.Bool:
		return v.ValueBool(), nil
	case types.Int64:
		return v.ValueInt64(), nil
	case types.Float64:
		return v.ValueFloat64(), nil
	case types.List:
		return encodeElements(v.Elements())
	case types.Set:
		return encodeElements(v.Elements())
	case types.Map:
		return encodeMembers(v.Elements(), func(key string) string { return key })
	case types.Object:
		return encodeMembers(v.Attributes(), fieldName)
	default:
		return nil, fmt.Errorf("unsupported attribute type %T", value)
	}
}

func encodeElements(elements []attr.Value) (any, error) {
	out := make([]any, len(elements))
	for i, element := range elements {
		encoded, err := Encode(element)
		if err != nil {
			return nil, err
		}
		out[i] = encoded
	}
	return out, nil
}

func encodeMembers(members map[string]attr.Value, rename func(string) string) (any, error) {
	out := make(map[string]any, len(members))
	for name, member := range members {
		encoded, err := Encode(member)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if encoded != nil {
			out[rename(name)] = encoded
		}
	}
	return out, nil
}

// Decode builds a value of type t from decoded JSON. Fields the API does not
// return are null, and fields with no attribute are ignored.
func Decode(ctx context.Context, t attr.Type, raw any) (attr.Value, diag.Diagnostics) {
	if raw == nil {
		return null(ctx, t)
	}
	switch typed := t.(type) {
	case basetypes.StringType:
		if v, ok := raw.(string); ok {
			return types.StringValue(v), nil
		}
	case basetypes.BoolType:
		if v, ok := raw.(bool); ok {
			return types.BoolValue(v), nil
		}
	case basetypes.Int64Type:
		if v, ok := raw.(float64); ok {
			if whole, accuracy := big.NewFloat(v).Int64(); accuracy == big.Exact {
				return types.Int64Value(whole), nil
			}
		}
	case basetypes.Float64Type:
		if v, ok := raw.(float64); ok {
			return types.Float64Value(v), nil
		}
	case basetypes.ListType:
		if v, ok := raw.([]any); ok {
			elements, diags := decodeElements(ctx, typed.ElemType, v)
			if diags.HasError() {
				return nil, diags
			}
			return types.ListValue(typed.ElemType, elements)
		}
	case basetypes.SetType:
		if v, ok := raw.([]any); ok {
			elements, diags := decodeElements(ctx, typed.ElemType, v)
			if diags.HasError() {
				return nil, diags
			}
			return types.SetValue(typed.ElemType, elements)
		}
	case basetypes.MapType:
		if v, ok := raw.(map[string]any); ok {
			members := make(map[string]attr.Value, len(v))
			for key, member := range v {
				decoded, diags := Decode(ctx, typed.ElemType, member)
				if diags.HasError() {
					return nil, diags
				}
				members[key] = decoded
			}
			return types.MapValue(typed.ElemType, members)
		}
	case basetypes.ObjectType:
		if v, ok := raw.(map[string]any); ok {
			members := make(map[string]attr.Value, len(typed.AttrTypes))
			for name, memberType := range typed.AttrTypes {
				decoded, diags := Decode(ctx, memberType, v[fieldName(name)])
				if diags.HasError() {
					return nil, diags
				}
				members[name] = decoded
			}
			return types.ObjectValue(typed.AttrTypes, members)
		}
	}
	return nil, diag.Diagnostics{diag.NewErrorDiagnostic(
		"Unexpected Costory API response",
		fmt.Sprintf("Cannot read %v as %s. Update the provider, or report this if it is up to date.", raw, t),
	)}
}

func decodeElements(ctx context.Context, t attr.Type, raw []any) ([]attr.Value, diag.Diagnostics) {
	out := make([]attr.Value, len(raw))
	for i, element := range raw {
		decoded, diags := Decode(ctx, t, element)
		if diags.HasError() {
			return nil, diags
		}
		out[i] = decoded
	}
	return out, nil
}

func null(ctx context.Context, t attr.Type) (attr.Value, diag.Diagnostics) {
	value, err := t.ValueFromTerraform(ctx, tftypes.NewValue(t.TerraformType(ctx), nil))
	if err != nil {
		return nil, diag.Diagnostics{diag.NewErrorDiagnostic("Unable to build a null value", err.Error())}
	}
	return value, nil
}

// fieldName turns an attribute name into the name of its API field.
func fieldName(name string) string {
	head, rest, _ := strings.Cut(name, "_")
	var out strings.Builder
	out.WriteString(head)
	for rest != "" {
		var word string
		word, rest, _ = strings.Cut(rest, "_")
		if word != "" {
			out.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return out.String()
}

// Merge returns the value to keep in state. The API completes and reformats
// what it receives, so its answer is compared with its previous one: where they
// are equal nothing changed outside Terraform and prior is kept, as written in
// the configuration. Elsewhere the API's value wins.
func Merge(prior, before, now attr.Value) attr.Value {
	if before.Equal(now) {
		return prior
	}
	if prior.IsNull() || prior.IsUnknown() || before.IsNull() || now.IsNull() {
		return now
	}
	switch current := now.(type) {
	case types.Object:
		return types.ObjectValueMust(current.AttributeTypes(context.Background()),
			mergeMembers(prior.(types.Object).Attributes(), before.(types.Object).Attributes(), current.Attributes()))
	case types.Map:
		return types.MapValueMust(current.ElementType(context.Background()),
			mergeMembers(prior.(types.Map).Elements(), before.(types.Map).Elements(), current.Elements()))
	case types.List:
		priorElements, beforeElements := prior.(types.List).Elements(), before.(types.List).Elements()
		elements := current.Elements()
		if len(priorElements) != len(elements) || len(beforeElements) != len(elements) {
			return now
		}
		merged := make([]attr.Value, len(elements))
		for i := range elements {
			merged[i] = Merge(priorElements[i], beforeElements[i], elements[i])
		}
		return types.ListValueMust(current.ElementType(context.Background()), merged)
	}
	return now
}

func mergeMembers(prior, before, now map[string]attr.Value) map[string]attr.Value {
	merged := make(map[string]attr.Value, len(now))
	for name, value := range now {
		priorValue, hasPrior := prior[name]
		beforeValue, hasBefore := before[name]
		if hasPrior && hasBefore {
			value = Merge(priorValue, beforeValue, value)
		}
		merged[name] = value
	}
	return merged
}
