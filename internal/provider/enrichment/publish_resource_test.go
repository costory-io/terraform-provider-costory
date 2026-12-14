package enrichment

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

func TestRefreshWindowValidator(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := refreshWindowValidator{}

	var resp validator.StringResponse
	v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringNull()}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("omitted refresh_window should pass, got %v", resp.Diagnostics)
	}

	for _, window := range refreshWindows {
		resp = validator.StringResponse{}
		v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue(window)}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s should pass, got %v", window, resp.Diagnostics)
		}
	}

	resp = validator.StringResponse{}
	v.ValidateString(ctx, validator.StringRequest{ConfigValue: types.StringValue("forever")}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("unknown refresh_window should fail")
	}
}

func TestAddPublishErrorHistoryBudget(t *testing.T) {
	t.Parallel()

	var diagnostics diag.Diagnostics
	addPublishError(&diagnostics, &costoryapi.StatusError{
		Status: 400,
		Errors: []string{"HISTORY_REFRESH_LIMIT: All history is used up: 3 of 3 history refreshes"},
	})
	if diagnostics.HasError() == false {
		t.Fatal("expected an error diagnostic")
	}
	detail := diagnostics[0].Detail()
	if !strings.Contains(detail, "HISTORY_REFRESH_LIMIT") {
		t.Fatalf("expected the API error, got %q", detail)
	}
	if diagnostics[0].Summary() == "Enrichments do not compile" {
		t.Fatalf("budget errors must not look like compile errors, got %q", diagnostics[0].Summary())
	}
}
