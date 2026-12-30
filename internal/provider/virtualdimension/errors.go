package virtualdimension

import (
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

var errorTitles = map[string]string{
	costoryapi.VirtualDimensionNameExists:    "Virtual dimension already exists",
	costoryapi.VirtualDimensionDraftConflict: "Virtual dimension draft conflict",
	costoryapi.VirtualDimensionInUse:         "Virtual dimension in use",
	costoryapi.VirtualDimensionNotExportable: "Virtual dimension not supported by Terraform",
}

// addError adds each problem that the API names. The title is used for the
// errors that have none of their own.
func addError(title string, err error, add func(summary, detail string)) {
	var statusErr *costoryapi.StatusError
	if !errors.As(err, &statusErr) {
		add(title, err.Error())
		return
	}
	if own, ok := errorTitles[statusErr.Code]; ok {
		title = own
	}
	for _, message := range statusErr.Errors {
		add(title, message)
	}
}

func configured(client *costoryapi.Client, diags *diag.Diagnostics) bool {
	if client == nil {
		diags.AddError("Unconfigured Costory client", "The provider did not configure the Costory API client for the resource.")
	}
	return client != nil
}
