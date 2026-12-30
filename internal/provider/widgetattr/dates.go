package widgetattr

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// Date rejects a string that is not a date.
func Date() validator.String {
	return dateValidator{}
}

type dateValidator struct{}

func (dateValidator) Description(context.Context) string {
	return "must be a date written as YYYY-MM-DD"
}

func (v dateValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v dateValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := time.Parse(time.DateOnly, req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid date",
			fmt.Sprintf("The value %s, got %q.", v.Description(ctx), req.ConfigValue.ValueString()))
	}
}
