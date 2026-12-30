package series

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

const (
	// MaxSeries is the number of series a chart can have.
	MaxSeries          = 26
	maxAliasLength     = 50
	maxExternalGroupBy = 7
	reservedNamePrefix = "__presence_"
)

var namePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type nameValidator struct{}

func (nameValidator) Description(context.Context) string {
	return "name must start with a letter or an underscore, then have only letters, digits and underscores"
}

func (v nameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v nameValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	name := req.ConfigValue.ValueString()
	if !namePattern.MatchString(name) || strings.HasPrefix(name, reservedNamePrefix) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid series name",
			fmt.Sprintf("%s, got %q. Put the label in alias.", v.Description(ctx), name))
	}
}

func text(object types.Object, name string) string {
	value, _ := object.Attributes()[name].(types.String)
	return value.ValueString()
}

// Validate checks what the schema cannot: the attributes each type accepts and
// needs, and the names of the series. Unknown values are left to the API.
func Validate(at path.Path, queries types.List) diag.Diagnostics {
	var diags diag.Diagnostics
	if queries.IsNull() || queries.IsUnknown() {
		return diags
	}
	if count := len(queries.Elements()); count == 0 || count > MaxSeries {
		diags.AddAttributeError(at, "Invalid number of series", fmt.Sprintf("Set between 1 and %d series, got %d.", MaxSeries, count))
	}
	names := map[string]bool{}
	for i, element := range queries.Elements() {
		query, ok := element.(types.Object)
		if !ok || query.IsUnknown() {
			continue
		}
		queryPath := at.AtListIndex(i)
		if query.IsNull() {
			diags.AddAttributeError(queryPath, "Missing series", "A series cannot be null. Remove it from the list.")
			continue
		}
		validateSeries(queryPath, query, &diags)
		if name := text(query, "name"); name != "" {
			if names[name] {
				diags.AddAttributeError(queryPath.AtName("name"), "Duplicate series name", fmt.Sprintf("Two series are named %q.", name))
			}
			names[name] = true
		}
	}
	return diags
}

func validateSeries(at path.Path, query types.Object, diags *diag.Diagnostics) {
	attributes := query.Attributes()

	if alias := text(query, "alias"); utf8.RuneCountInString(alias) > maxAliasLength {
		diags.AddAttributeError(at.AtName("alias"), "Alias too long", fmt.Sprintf("alias can have at most %d characters.", maxAliasLength))
	}
	if !validate.AnyUnknown(attributes["shift_amount"], attributes["shift_unit"]) && validate.IsSet(attributes["shift_amount"]) != validate.IsSet(attributes["shift_unit"]) {
		diags.AddAttributeError(at.AtName("shift_amount"), "Incomplete time shift", "Set shift_amount and shift_unit together.")
	}
	if amount, ok := attributes["shift_amount"].(types.Int64); ok && validate.IsSet(amount) && amount.ValueInt64() == 0 {
		diags.AddAttributeError(at.AtName("shift_amount"), "Invalid time shift", "shift_amount cannot be 0. Remove it to leave the series in place.")
	}
	validateWindow(at.AtName("rolling_aggregation").AtName("window"), attributes["rolling_aggregation"], diags)

	// An unknown or invalid type has no known attributes to check.
	seriesType := text(query, "type")
	if _, known := fields[seriesType]; !known {
		return
	}
	for _, name := range typedAttributes() {
		if validate.IsSet(attributes[name]) && !accepts(seriesType, name) {
			diags.AddAttributeError(at.AtName(name), "Attribute not used by this series", fmt.Sprintf("%s This one is of type %s.", acceptedBy(name), seriesType))
		}
	}
	for _, name := range required[seriesType] {
		if validate.IsMissing(attributes[name]) {
			diags.AddAttributeError(at.AtName(name), "Missing attribute", fmt.Sprintf("A series of type %s needs %s.", seriesType, name))
		}
	}
	if seriesType == TypeExternalMetric {
		validateExternalMetric(at, attributes, diags)
	}
	if groupBy, ok := attributes["group_by"].(types.List); ok && seriesType == TypeBudget && len(groupBy.Elements()) > 1 {
		diags.AddAttributeError(at.AtName("group_by"), "Too many columns", "A budget can only be split by one column, the one of its lines.")
	}
}

func validateExternalMetric(at path.Path, attributes map[string]attr.Value, diags *diag.Diagnostics) {
	if fields, ok := attributes["group_by_fields"].(types.List); ok {
		provider, _ := attributes["provider"].(types.String)
		limit := maxExternalGroupBy
		if provider.ValueString() == "amplitude" {
			limit = 1
		}
		if len(fields.Elements()) > limit {
			diags.AddAttributeError(at.AtName("group_by_fields"), "Too many fields", fmt.Sprintf("Set at most %d.", limit))
		}
	}
	if attributes["query"] != nil && attributes["query"].IsUnknown() {
		return
	}
	if validate.IsSet(attributes["query"]) {
		if provider, ok := attributes["provider"].(types.String); ok && validate.IsSet(provider) && provider.ValueString() != "datadog" {
			diags.AddAttributeError(at.AtName("query"), "Attribute not used by this provider", "query is only for the provider datadog.")
		}
		// The app keeps metric_name and the rest next to a query, so an imported
		// chart can have both. The API then reads the query only.
		return
	}
	for _, name := range []string{"metric_name", "aggregator"} {
		if validate.IsMissing(attributes[name]) {
			diags.AddAttributeError(at.AtName(name), "Missing attribute", "An external metric with no query needs "+name+".")
		}
	}
}

func validateWindow(at path.Path, rolling attr.Value, diags *diag.Diagnostics) {
	object, ok := rolling.(types.Object)
	if !ok || object.IsNull() || object.IsUnknown() {
		return
	}
	window, ok := object.Attributes()["window"].(types.Object)
	if !ok || window.IsNull() || window.IsUnknown() {
		return
	}
	if validate.AnyUnknown(slices.Collect(maps.Values(window.Attributes()))...) {
		return
	}
	set := 0
	for _, value := range window.Attributes() {
		if validate.IsSet(value) {
			set++
		}
	}
	if set != 1 {
		diags.AddAttributeError(at, "Invalid window", "Set exactly one of preset, previous_preset or relative_days.")
	}
}
