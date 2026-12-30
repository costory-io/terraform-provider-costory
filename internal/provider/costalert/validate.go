package costalert

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/provider/series"
	"github.com/costory-io/costory-terraform/internal/provider/validate"
)

func (r *costAlertResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config model
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(series.Validate(path.Root("queries"), config.Queries)...)
	validateChoice(path.Root("dedup"), config.Dedup, "kind", map[string]string{
		dedupCalendar: "calendar_unit",
		dedupRolling:  "window_days",
	}, &resp.Diagnostics)
	validateChoice(path.Root("notification"), config.Notification, "channel", map[string]string{
		channelSlack: "slack_channel_id",
		channelTeams: "teams_channel_id",
		channelEmail: "emails",
	}, &resp.Diagnostics)
	validateEmails(config.Notification, &resp.Diagnostics)
}

// validateChoice checks that an object has the attribute that goes with its
// choice, and only that one.
func validateChoice(at path.Path, object types.Object, choice string, attributes map[string]string, diags *diag.Diagnostics) {
	if object.IsNull() || object.IsUnknown() {
		return
	}
	chosen, _ := object.Attributes()[choice].(types.String)
	wanted, valid := attributes[chosen.ValueString()]
	if !valid {
		// Unknown, or refused by the schema.
		return
	}
	for _, name := range attributes {
		value := object.Attributes()[name]
		if name == wanted && isEmpty(value) {
			diags.AddAttributeError(at.AtName(name), "Missing attribute", fmt.Sprintf("%s is required when %s is %s.", name, choice, chosen.ValueString()))
		}
		if name != wanted && validate.IsSet(value) {
			diags.AddAttributeError(at.AtName(name), "Unexpected attribute", fmt.Sprintf("%s must not be set when %s is %s.", name, choice, chosen.ValueString()))
		}
	}
}

func isEmpty(value attr.Value) bool {
	set, isSet := value.(types.Set)
	return validate.IsMissing(value) || (isSet && !set.IsUnknown() && len(set.Elements()) == 0)
}

func validateEmails(notification types.Object, diags *diag.Diagnostics) {
	emails, ok := notification.Attributes()["emails"].(types.Set)
	if !ok {
		return
	}
	for _, element := range emails.Elements() {
		if email := text(element); !element.IsUnknown() && !validate.IsEmail(email) {
			diags.AddAttributeError(path.Root("notification").AtName("emails"), "Invalid notification email",
				fmt.Sprintf("%q is not an email address.", email))
		}
	}
}

// ModifyPlan warns when the alert loses its scope: it then watches the whole
// organization, which happens when a team loses its only scope.
func (r *costAlertResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var before, after types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("scope_id"), &before)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("scope_id"), &after)...)
	if resp.Diagnostics.HasError() || before.IsNull() || !after.IsNull() {
		return
	}
	resp.Diagnostics.AddAttributeWarning(path.Root("scope_id"), "The alert loses its scope",
		"scope_id was "+before.ValueString()+" and is now null, so the alert will watch the costs of the whole organization. "+
			"A team with no scope, or with several, has a null scope_id. Add a precondition to stop there.")
}
