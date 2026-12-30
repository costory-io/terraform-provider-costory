package budget

import (
	"context"
	"encoding/json"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// versionFiltersKey is the private state key that holds versionFilters.
const versionFiltersKey = "version_filters"

// versionFilters maps a versionId to the CEL the API returned for the filter
// kept in state. The API stores a rule tree and rebuilds the CEL from it, so
// its text can differ from the configuration (spaces, line breaks) while the
// filter is the same.
type versionFilters map[string]string

type privateStateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateStateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func readVersionFilters(ctx context.Context, private privateStateReader) (versionFilters, diag.Diagnostics) {
	filters := versionFilters{}
	raw, diags := private.GetKey(ctx, versionFiltersKey)
	if diags.HasError() || len(raw) == 0 {
		return filters, diags
	}
	if err := json.Unmarshal(raw, &filters); err != nil {
		diags.AddError("Unable to read the saved budget filters", err.Error())
	}
	return filters, diags
}

func (f versionFilters) save(ctx context.Context, private privateStateWriter) diag.Diagnostics {
	raw, err := json.Marshal(f)
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Unable to save the budget filters", err.Error())
		return diags
	}
	return private.SetKey(ctx, versionFiltersKey, raw)
}

// set records the CEL returned by the API for one version.
func (f versionFilters) set(versionID string, serverFilter *string) {
	if serverFilter == nil || *serverFilter == "" {
		delete(f, versionID)
		return
	}
	f[versionID] = *serverFilter
}

// reconcile returns the filter to keep in state: the prior text while the API
// still returns the filter that text produced, the API's text otherwise.
func (f versionFilters) reconcile(versionID string, serverFilter *string, prior types.String) types.String {
	if serverFilter == nil || *serverFilter == "" {
		return types.StringNull()
	}
	if saved, ok := f[versionID]; ok && saved == *serverFilter && prior.ValueString() != "" {
		return prior
	}
	return types.StringValue(*serverFilter)
}
