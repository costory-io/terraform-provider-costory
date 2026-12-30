package validate

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Items checks the elements of a list or a set.
type Items struct {
	high   int
	values []string
}

var (
	_ validator.List = Items{}
	_ validator.Set  = Items{}
)

// AtMost rejects more than high elements.
func AtMost(high int) Items { return Items{high: high} }

// SomeOf rejects an empty list, and an element that is not in values.
func SomeOf(values ...string) Items { return Items{values: values} }

// Description implements validator.Describer.
func (v Items) Description(context.Context) string {
	if v.values == nil {
		return fmt.Sprintf("at most %d elements", v.high)
	}
	return "at least one of: " + strings.Join(v.values, ", ")
}

// MarkdownDescription implements validator.Describer.
func (v Items) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

// ValidateList implements validator.List.
func (v Items) ValidateList(ctx context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if IsSet(req.ConfigValue) {
		v.check(ctx, req.Path, req.ConfigValue.Elements(), &resp.Diagnostics)
	}
}

// ValidateSet implements validator.Set.
func (v Items) ValidateSet(ctx context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if IsSet(req.ConfigValue) {
		v.check(ctx, req.Path, req.ConfigValue.Elements(), &resp.Diagnostics)
	}
}

func (v Items) check(ctx context.Context, at path.Path, elements []attr.Value, diags *diag.Diagnostics) {
	if v.values == nil {
		if len(elements) > v.high {
			diags.AddAttributeError(at, "Too many elements", fmt.Sprintf("Expected %s, got %d.", v.Description(ctx), len(elements)))
		}
		return
	}
	if len(elements) == 0 {
		diags.AddAttributeError(at, "Missing element", fmt.Sprintf("Expected %s.", v.Description(ctx)))
	}
	for _, element := range elements {
		if text, ok := element.(types.String); ok && !text.IsUnknown() && !slices.Contains(v.values, text.ValueString()) {
			diags.AddAttributeError(at, "Invalid value", fmt.Sprintf("Expected %s, got %q.", v.Description(ctx), text.ValueString()))
		}
	}
}
