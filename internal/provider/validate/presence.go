package validate

import (
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
)

// IsSet reports whether an attribute has a value. An unknown one can still turn
// out to be null, so it is neither set nor missing.
func IsSet(value attr.Value) bool {
	return value != nil && !value.IsNull() && !value.IsUnknown()
}

// IsMissing reports whether an attribute is left out.
func IsMissing(value attr.Value) bool {
	return value == nil || value.IsNull()
}

// AnyUnknown reports whether a value is not known yet.
func AnyUnknown(values ...attr.Value) bool {
	return slices.ContainsFunc(values, func(value attr.Value) bool { return value != nil && value.IsUnknown() })
}
