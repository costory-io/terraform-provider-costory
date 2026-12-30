package billingdatasource

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

const nameDescription = "Billing datasource display name. It cannot be changed after creation: a plan that changes it stops with an error, and nothing is destroyed."

// renameGuard stops a plan that changes the name. Replacing the datasource
// would delete its billing data.
type renameGuard struct{}

func (renameGuard) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var planned, current types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &current)...)
	replaced := replacedAnyway(req, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || replaced {
		return
	}
	checkName(&resp.Diagnostics, planned, current)
}

// replacedAnyway tells whether an attribute other than the name and the
// credentials changes. The plan then creates a new datasource, which can take a
// new name. The framework does not tell ModifyPlan which attributes replace.
func replacedAnyway(req resource.ModifyPlanRequest, diagnostics *diag.Diagnostics) bool {
	planned, current := rawAttributes(req.Plan.Raw, req.State.Raw, diagnostics)
	for name, attribute := range req.Plan.Schema.GetAttributes() {
		computed := attribute.IsComputed() && !attribute.IsOptional()
		inPlace := attribute.IsSensitive()
		switch name {
		// Credentials that are not sensitive: the Azure identity and the ClickHouse Cloud key ID.
		case "name", "client_id", "tenant_id", "key_id":
			inPlace = true
		}
		if !computed && !inPlace && !planned[name].Equal(current[name]) {
			return true
		}
	}
	return false
}

func rawAttributes(plan, state tftypes.Value, diagnostics *diag.Diagnostics) (planned, current map[string]tftypes.Value) {
	if err := plan.As(&planned); err != nil {
		diagnostics.AddError("Unable to read the plan", err.Error())
	}
	if err := state.As(&current); err != nil {
		diagnostics.AddError("Unable to read the state", err.Error())
	}
	return planned, current
}

func checkName(diagnostics *diag.Diagnostics, planned, current types.String) {
	if planned.IsUnknown() || current.IsNull() || planned.Equal(current) {
		return
	}

	diagnostics.AddAttributeError(
		path.Root("name"),
		"Billing datasource cannot be renamed",
		fmt.Sprintf(
			"Costory has this datasource under the name %q, and the configuration has %q. Renaming a billing datasource is not supported yet. Set name back to %q. Nothing was changed or destroyed.",
			current.ValueString(), planned.ValueString(), current.ValueString(),
		),
	)
}

// updateDatasource sends the credentials that changed to Costory, which keeps
// the datasource and its data. credentialFields maps each credential attribute
// to its API field, and is nil for a datasource without credentials.
func updateDatasource(
	ctx context.Context,
	client *costoryapi.Client,
	req resource.UpdateRequest,
	resp *resource.UpdateResponse,
	datasourceType string,
	credentialFields map[string]string,
) {
	var id, plannedName, currentName types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("name"), &plannedName)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &currentName)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The plan cannot check a name that is only known during the apply.
	checkName(&resp.Diagnostics, plannedName, currentName)
	if resp.Diagnostics.HasError() {
		return
	}

	changed := false
	credentials := map[string]*string{}
	for attribute, field := range credentialFields {
		var planned, current types.String
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(attribute), &planned)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(attribute), &current)...)
		changed = changed || !planned.Equal(current)
		// Nil removes a credential. One that was never set is left out, so Costory keeps what it has.
		if planned.ValueString() != "" {
			credentials[field] = optionalString(planned)
		} else if !current.IsNull() {
			credentials[field] = nil
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	var updated *costoryapi.UpdatedBillingDatasource
	if changed {
		if client == nil {
			addUnconfiguredClientError(&resp.Diagnostics)
			return
		}

		var err error
		updated, err = client.UpdateBillingDatasourceCredentials(ctx, id.ValueString(), datasourceType, credentials)
		if err != nil {
			resp.Diagnostics.AddError(
				"Unable to update the credentials of the billing datasource",
				fmt.Sprintf("The datasource and its data are kept. %s", err),
			)
			return
		}
	}

	saveUpdate(req, resp, updated)
}

// saveUpdate stores the plan. Values that were unknown in the plan come from
// the response when it has them, and from the previous state otherwise.
func saveUpdate(req resource.UpdateRequest, resp *resource.UpdateResponse, updated *costoryapi.UpdatedBillingDatasource) {
	planned, current := rawAttributes(req.Plan.Raw, req.State.Raw, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	returned := map[string]*string{}
	if updated != nil {
		returned["status"] = updated.Status
		returned["bq_table_uri"] = updated.BQTableURI
	}

	for name, value := range planned {
		if value.IsKnown() {
			continue
		}
		planned[name] = current[name]
		if returned[name] != nil {
			planned[name] = tftypes.NewValue(tftypes.String, *returned[name])
		}
	}
	resp.State.Raw = tftypes.NewValue(req.Plan.Raw.Type(), planned)
}
