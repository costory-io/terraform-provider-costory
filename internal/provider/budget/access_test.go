package budget

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestBudgetAccessLifecycle(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)

	config := withAccess(plainBudget(), "READER", map[string]string{"team-a": "EDITOR"})
	h.apply(config)
	h.expectWrites("POST Initial", "PUT access key-user=ADMIN team-a=EDITOR organization=READER")
	h.expectChange(config, false, "after create")

	// Someone gets access in the app: not shown, and kept by the next change.
	h.api.grants = append(h.api.grants,
		map[string]any{"principalType": "USER", "userId": "guest", "role": "READER"},
		map[string]any{"principalType": "CLERK_ADMIN", "role": "EDITOR"})
	h.expectChange(config, false, "after a person got access in the app")

	config = withAccess(plainBudget(), "", map[string]string{"team-a": "ADMIN", "team-b": "READER"})
	h.apply(config)
	if len(h.api.grants) != 5 {
		t.Fatalf("grants = %v", h.api.grants)
	}
	if got := h.api.grantList(); got != "key-user=ADMIN guest=READER organization=EDITOR team-a=ADMIN team-b=READER" {
		t.Fatalf("grants = %s", got) // grantList prints CLERK_ADMIN as organization
	}
	if h.api.accessSummary()["organizationRole"] != nil {
		t.Fatal("the organization should have lost its access")
	}
	h.expectChange(config, false, "after closing the budget to the organization")
	h.api.takeWrites()

	h.api.grants = append(h.api.grants, map[string]any{"principalType": "ORGANIZATION", "role": "EDITOR"})
	h.expectChange(config, true, "after the budget was opened in the app")
	h.apply(config)
	h.api.takeWrites()

	// Removing access leaves the permissions alone.
	h.apply(plainBudget())
	h.expectWrites()
	h.expectChange(plainBudget(), false, "after removing access")

	// Setting it to what the budget already has writes nothing.
	h.apply(config)
	h.expectWrites()
}

func TestBudgetAccessEmptyValues(t *testing.T) {
	t.Parallel()
	for name, teams := range map[string]map[string]string{"unset": nil, "empty": {}} {
		h := newBudgetHarness(t)
		config := withAccess(plainBudget(), "", teams)
		h.apply(config)
		h.expectWrites("POST Initial", "PUT access key-user=ADMIN")
		h.expectChange(config, false, "teams "+name)
	}
}

func TestBudgetAccessLeftAloneWhenNeverSet(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	// Limited keys keep working without access.
	h.api.limitedKey = true
	h.apply(plainBudget())
	h.expectWrites("POST Initial")

	h.api.grants = append(h.api.grants, map[string]any{"principalType": "TEAM", "teamId": "team-a", "role": "ADMIN"})
	h.expectChange(plainBudget(), false, "after a team got access in the app")
}

func TestBudgetAccessImport(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	config := withAccess(plainBudget(), "READER", map[string]string{"team-a": "ADMIN"})
	h.apply(config)
	h.api.takeWrites()

	h.importBudget()
	h.expectChange(config, false, "after import")

	// Without access in the configuration, applying over an import changes nothing.
	h.apply(plainBudget())
	h.expectWrites()
}

func TestBudgetAccessLimitedKey(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	h.api.limitedKey = true

	config := withAccess(plainBudget(), "READER", nil)
	err := h.tryApply(config)
	if err == nil || !strings.Contains(err.Error(), "full-access API key") {
		t.Fatalf("expected an error that names the fix, got %v", err)
	}
	h.expectWrites() // no open budget is left behind
	if !h.state.IsNull() {
		t.Fatal("no budget was created, so there must be no state")
	}

	h.apply(plainBudget())
	h.api.takeWrites()
	config.Name = types.StringValue("Renamed budget")
	if err := h.tryApply(config); err == nil || !strings.Contains(err.Error(), "full-access API key") {
		t.Fatalf("expected an error on update, got %v", err)
	}
	h.expectWrites()
	if got := h.model().Name.ValueString(); got == "Renamed budget" {
		t.Fatal("the state must not claim a rename that was not sent")
	}
}

func TestBudgetAccessRejectedByAPI(t *testing.T) {
	t.Parallel()
	h := newBudgetHarness(t)
	h.api.rejectAccess = true
	config := withAccess(plainBudget(), "READER", nil)

	if err := h.tryApply(config); err == nil || !strings.Contains(err.Error(), "FORBIDDEN") {
		t.Fatalf("expected the API error, got %v", err)
	}
	if model := h.model(); model.ID.ValueString() != "budget-1" || !model.Access.IsNull() {
		t.Fatalf("the budget must stay in state without access, got %v %v", model.ID, model.Access)
	}

	// The next apply retries access only.
	h.api.rejectAccess = false
	h.api.takeWrites()
	h.apply(config)
	h.expectWrites("PUT access key-user=ADMIN organization=READER")

	h.api.rejectAccess = true
	renamed := withAccess(plainBudget(), "EDITOR", nil)
	renamed.Name = types.StringValue("Renamed budget")
	if err := h.tryApply(renamed); err == nil {
		t.Fatal("expected the API error on update")
	}
	if model := h.model(); model.Name.ValueString() != "Renamed budget" || !model.Access.Equal(config.Access) {
		t.Fatalf("state should have the rename and the old access, got %v %v", model.Name, model.Access)
	}
}
