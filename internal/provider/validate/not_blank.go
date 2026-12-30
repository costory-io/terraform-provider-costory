package validate

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// NotBlank rejects an empty or blank string.
func NotBlank() validator.String {
	return notBlank{}
}

type notBlank struct{}

func (notBlank) Description(context.Context) string {
	return "string must not be blank"
}

func (v notBlank) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v notBlank) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if strings.TrimSpace(req.ConfigValue.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Blank string", v.Description(ctx)+". Enter a value, or remove the attribute if it is optional.")
	}
}
