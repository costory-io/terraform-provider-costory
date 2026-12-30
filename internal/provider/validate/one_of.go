package validate

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// Currencies are the currencies Costory converts costs to.
var Currencies = []string{"USD", "EUR", "GBP", "CNY", "KRW"}

// CostTypes returns the Costory cost metrics.
func CostTypes() []string {
	names := make([]string, 0, len(costTypes))
	for name := range costTypes {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// OneOf rejects a string that is not in values.
func OneOf(values ...string) validator.String {
	return oneOf{values: values}
}

type oneOf struct{ values []string }

func (v oneOf) Description(context.Context) string {
	return "value must be one of: " + strings.Join(v.values, ", ")
}

func (v oneOf) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v oneOf) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || slices.Contains(v.values, req.ConfigValue.ValueString()) {
		return
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid value",
		fmt.Sprintf("%s, got %q.", v.Description(ctx), req.ConfigValue.ValueString()))
}

// IntBetween rejects a number out of a range. math.MaxInt64 stands for no maximum.
func IntBetween(low, high int64) validator.Int64 {
	return intBetween{low: low, high: high}
}

type intBetween struct{ low, high int64 }

func (v intBetween) Description(context.Context) string {
	if v.high == math.MaxInt64 {
		return fmt.Sprintf("value must be at least %d", v.low)
	}
	return fmt.Sprintf("value must be between %d and %d", v.low, v.high)
}

func (v intBetween) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v intBetween) ValidateInt64(ctx context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if value := req.ConfigValue.ValueInt64(); value < v.low || value > v.high {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("%s, got %d.", v.Description(ctx), value))
	}
}
