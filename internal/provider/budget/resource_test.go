package budget

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/access"
)

func budgetSchemaForTest(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func makeBudgetState(t *testing.T, s schema.Schema, model budgetResourceModel) tfsdk.State {
	t.Helper()
	st := tfsdk.State{Schema: s}
	if diags := st.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("state.Set failed: %v", diags)
	}
	return st
}

func makeBudgetPlan(t *testing.T, s schema.Schema, model budgetResourceModel) tfsdk.Plan {
	t.Helper()
	pl := tfsdk.Plan{Schema: s}
	if diags := pl.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("plan.Set failed: %v", diags)
	}
	return pl
}

func makeBudgetConfig(t *testing.T, s schema.Schema, model budgetResourceModel) tfsdk.Config {
	t.Helper()
	raw, err := modelToConfigValue(t, s, model)
	if err != nil {
		t.Fatalf("build config raw: %v", err)
	}
	return tfsdk.Config{Schema: s, Raw: raw}
}

func modelToConfigValue(t *testing.T, s schema.Schema, model budgetResourceModel) (tftypes.Value, error) {
	t.Helper()
	st := makeBudgetState(t, s, model)
	return st.Raw, nil
}

func twelveMonths(base int64) types.List {
	elems := make([]attr.Value, 12)
	for i := range 12 {
		elems[i] = types.Int64Value(base + int64(i))
	}
	return types.ListValueMust(types.Int64Type, elems)
}

func makeLineObj(email, ownerID types.String, monthly types.List) types.Object {
	return types.ObjectValueMust(budgetLineAttrTypes, map[string]attr.Value{
		"owner_email": email,
		"owner_id":    ownerID,
		"monthly":     monthly,
	})
}

func makeVersionObj(status types.String, lines map[string]attr.Value) types.Object {
	return types.ObjectValueMust(budgetVersionAttrTypes, map[string]attr.Value{
		"status": status,
		"filter": types.StringNull(),
		"lines":  types.MapValueMust(budgetLineObjectType, lines),
	})
}

func validBudgetModel() budgetResourceModel {
	return budgetResourceModel{
		ID:             types.StringUnknown(),
		Name:           types.StringValue("Platform 2027"),
		GroupBy:        types.StringValue("budget_line"),
		StartMonth:     types.StringValue("2027-01"),
		Currency:       types.StringValue("EUR"),
		CostType:       types.StringValue("cost"),
		ExcludedValues: types.SetValueMust(types.StringType, []attr.Value{types.StringValue("Unlabelled")}),
		TagIDs:         types.SetNull(types.StringType),
		Access:         types.ObjectNull(access.AttrTypes),
		Versions: types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
			"Initial": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{
				"compute": makeLineObj(types.StringValue("ada@example.com"), types.StringNull(), twelveMonths(1000)),
			}),
		}),
		VersionIDs: types.MapUnknown(types.StringType),
	}
}

func TestBudgetSchemaPlanModifiersAndValidators(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	ctx := context.Background()

	// Verify RequiresReplace on group_by, start_month, currency.
	oldState := validBudgetModel()
	oldState.ID = types.StringValue("budget-1")
	for _, attrName := range []string{"group_by", "start_month", "currency"} {
		strAttr, ok := s.Attributes[attrName].(schema.StringAttribute)
		if !ok {
			t.Fatalf("attribute %s is not StringAttribute", attrName)
		}
		var pmResp planmodifier.StringResponse
		for _, pm := range strAttr.PlanModifiers {
			pm.PlanModifyString(ctx, planmodifier.StringRequest{
				Path:        path.Root(attrName),
				State:       makeBudgetState(t, s, oldState),
				Plan:        makeBudgetPlan(t, s, oldState),
				StateValue:  types.StringValue("old"),
				PlanValue:   types.StringValue("new"),
				ConfigValue: types.StringValue("new"),
			}, &pmResp)
		}
		if !pmResp.RequiresReplace {
			t.Fatalf("expected attribute %q to carry RequiresReplace()", attrName)
		}
	}

	// Verify UseStateForUnknown on id.
	idAttr := s.Attributes["id"].(schema.StringAttribute)
	var idResp planmodifier.StringResponse
	for _, pm := range idAttr.PlanModifiers {
		pm.PlanModifyString(ctx, planmodifier.StringRequest{
			Path:       path.Root("id"),
			State:      makeBudgetState(t, s, oldState),
			Plan:       makeBudgetPlan(t, s, oldState),
			StateValue: types.StringValue("budget-123"),
			PlanValue:  types.StringUnknown(),
		}, &idResp)
	}
	if idResp.PlanValue.ValueString() != "budget-123" {
		t.Fatalf("expected id UseStateForUnknown to preserve state value, got %v", idResp.PlanValue)
	}

	// Verify non-empty string validator on owner_email and owner_id.
	versionsAttr := s.Attributes["versions"].(schema.MapNestedAttribute)
	linesAttr := versionsAttr.NestedObject.Attributes["lines"].(schema.MapNestedAttribute)
	for _, field := range []string{"owner_email", "owner_id"} {
		ownerAttr := linesAttr.NestedObject.Attributes[field].(schema.StringAttribute)
		if len(ownerAttr.Validators) == 0 {
			t.Fatalf("expected %s to have a validator", field)
		}
		var emptyResp validator.StringResponse
		ownerAttr.Validators[0].ValidateString(ctx, validator.StringRequest{
			Path:        path.Root(field),
			ConfigValue: types.StringValue(""),
		}, &emptyResp)
		if !emptyResp.Diagnostics.HasError() {
			t.Fatalf("expected empty %s to fail validation", field)
		}

		var nullResp validator.StringResponse
		ownerAttr.Validators[0].ValidateString(ctx, validator.StringRequest{
			Path:        path.Root(field),
			ConfigValue: types.StringNull(),
		}, &nullResp)
		if nullResp.Diagnostics.HasError() {
			t.Fatalf("expected null %s to pass validation, got %v", field, nullResp.Diagnostics)
		}
	}
}

func TestBudgetValidateConfig(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	r := &budgetResource{}
	ctx := context.Background()

	run := func(m budgetResourceModel) resource.ValidateConfigResponse {
		var resp resource.ValidateConfigResponse
		r.ValidateConfig(ctx, resource.ValidateConfigRequest{
			Config: makeBudgetConfig(t, s, m),
		}, &resp)
		return resp
	}

	// Valid config passes.
	if resp := run(validBudgetModel()); resp.Diagnostics.HasError() {
		t.Fatalf("valid config should pass, got: %v", resp.Diagnostics)
	}

	// Unknown values pass cleanly.
	unknownModel := validBudgetModel()
	unknownModel.Name = types.StringUnknown()
	unknownModel.StartMonth = types.StringUnknown()
	unknownModel.Versions = types.MapUnknown(budgetVersionObjectType)
	if resp := run(unknownModel); resp.Diagnostics.HasError() {
		t.Fatalf("unknown values should pass, got: %v", resp.Diagnostics)
	}

	// Unknown nested lines/monthly/owners pass cleanly.
	unknownNested := validBudgetModel()
	unknownNested.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringUnknown(), map[string]attr.Value{
			"compute": makeLineObj(types.StringUnknown(), types.StringUnknown(), types.ListUnknown(types.Int64Type)),
		}),
	})
	if resp := run(unknownNested); resp.Diagnostics.HasError() {
		t.Fatalf("unknown nested values should pass, got: %v", resp.Diagnostics)
	}

	// Name < 3 chars.
	shortName := validBudgetModel()
	shortName.Name = types.StringValue("ab")
	if resp := run(shortName); !resp.Diagnostics.HasError() {
		t.Fatal("expected short name to fail")
	}

	// Invalid start_month.
	for _, badMonth := range []string{"2027-00", "2027-13", "27-01", "2027/01", "2027-1"} {
		m := validBudgetModel()
		m.StartMonth = types.StringValue(badMonth)
		if resp := run(m); !resp.Diagnostics.HasError() {
			t.Fatalf("expected start_month %q to fail", badMonth)
		}
	}

	// Invalid currency.
	badCurrency := validBudgetModel()
	badCurrency.Currency = types.StringValue("CAD")
	if resp := run(badCurrency); !resp.Diagnostics.HasError() {
		t.Fatal("expected invalid currency to fail")
	}

	// Invalid cost_type.
	badCostType := validBudgetModel()
	badCostType.CostType = types.StringValue("blended_cost")
	if resp := run(badCostType); !resp.Diagnostics.HasError() {
		t.Fatal("expected invalid cost_type to fail")
	}

	// Empty versions.
	emptyVersions := validBudgetModel()
	emptyVersions.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{})
	if resp := run(emptyVersions); !resp.Diagnostics.HasError() {
		t.Fatal("expected empty versions to fail")
	}

	// Invalid status.
	badStatus := validBudgetModel()
	badStatus.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("ARCHIVED"), map[string]attr.Value{
			"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(10)),
		}),
	})
	if resp := run(badStatus); !resp.Diagnostics.HasError() {
		t.Fatal("expected invalid status to fail")
	}

	// More than 500 lines.
	tooManyLines := make(map[string]attr.Value, 501)
	for i := range 501 {
		tooManyLines[fmt.Sprintf("line-%03d", i)] = makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(1))
	}
	overCap := validBudgetModel()
	overCap.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("DRAFT"), tooManyLines),
	})
	if resp := run(overCap); !resp.Diagnostics.HasError() {
		t.Fatal("expected >500 lines to fail")
	}

	// Monthly length != 12.
	badMonthly := validBudgetModel()
	badMonthly.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{
			"compute": makeLineObj(types.StringNull(), types.StringNull(), types.ListValueMust(types.Int64Type, []attr.Value{types.Int64Value(100)})),
		}),
	})
	if resp := run(badMonthly); !resp.Diagnostics.HasError() {
		t.Fatal("expected monthly length != 12 to fail")
	}

	// Both owner_email and owner_id set.
	bothOwners := validBudgetModel()
	bothOwners.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{
			"compute": makeLineObj(types.StringValue("ada@example.com"), types.StringValue("user-1"), twelveMonths(10)),
		}),
	})
	if resp := run(bothOwners); !resp.Diagnostics.HasError() {
		t.Fatal("expected both owner_email and owner_id to fail")
	}
}

func TestBudgetModifyPlanPreservesVersionIDs(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	r := &budgetResource{}
	ctx := context.Background()

	stateModel := validBudgetModel()
	stateModel.ID = types.StringValue("budget-1")
	stateModel.VersionIDs = types.MapValueMust(types.StringType, map[string]attr.Value{
		"Initial": types.StringValue("ver-1"),
		"Q2":      types.StringValue("ver-2"),
	})

	// 1. Line-only edit: version_ids stays fully known.
	planModel := validBudgetModel()
	planModel.ID = types.StringValue("budget-1")
	planModel.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{
			"compute": makeLineObj(types.StringValue("ada@example.com"), types.StringNull(), twelveMonths(2000)),
		}),
		"Q2": makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{
			"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(1500)),
		}),
	})
	planModel.VersionIDs = types.MapUnknown(types.StringType)

	resp := resource.ModifyPlanResponse{Plan: makeBudgetPlan(t, s, planModel)}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{
		State: makeBudgetState(t, s, stateModel),
		Plan:  makeBudgetPlan(t, s, planModel),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	var got budgetResourceModel
	resp.Plan.Get(ctx, &got)
	if got.VersionIDs.IsUnknown() {
		t.Fatal("expected version_ids to be known on line-only edit")
	}
	gotIDs := map[string]string{}
	got.VersionIDs.ElementsAs(ctx, &gotIDs, false)
	if !reflect.DeepEqual(gotIDs, map[string]string{"Initial": "ver-1", "Q2": "ver-2"}) {
		t.Fatalf("unexpected version_ids: %#v", gotIDs)
	}

	// 2. Adding a new version key keeps existing key known and marks new key unknown.
	addPlan := planModel
	addPlan.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{
			"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(1000)),
		}),
		"Q3": makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{
			"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(1000)),
		}),
	})
	addPlan.VersionIDs = types.MapUnknown(types.StringType)

	addResp := resource.ModifyPlanResponse{Plan: makeBudgetPlan(t, s, addPlan)}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{
		State: makeBudgetState(t, s, stateModel),
		Plan:  makeBudgetPlan(t, s, addPlan),
	}, &addResp)
	var gotAdd budgetResourceModel
	addResp.Plan.Get(ctx, &gotAdd)
	elems := gotAdd.VersionIDs.Elements()
	if elems["Initial"].(types.String).ValueString() != "ver-1" {
		t.Fatalf("expected Initial to keep ver-1, got %v", elems["Initial"])
	}
	if !elems["Q3"].IsUnknown() {
		t.Fatalf("expected Q3 to be unknown, got %v", elems["Q3"])
	}

	// 3. Replacement (group_by changed) leaves version_ids unknown.
	replacePlan := planModel
	replacePlan.GroupBy = types.StringValue("cos_service_name")
	replacePlan.VersionIDs = types.MapUnknown(types.StringType)

	replaceResp := resource.ModifyPlanResponse{Plan: makeBudgetPlan(t, s, replacePlan)}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{
		State: makeBudgetState(t, s, stateModel),
		Plan:  makeBudgetPlan(t, s, replacePlan),
	}, &replaceResp)
	var gotReplace budgetResourceModel
	replaceResp.Plan.Get(ctx, &gotReplace)
	if !gotReplace.VersionIDs.IsUnknown() {
		t.Fatalf("expected version_ids to stay unknown on replacement, got %v", gotReplace.VersionIDs)
	}
}

func TestBudgetCreateMultipleVersionsAndPartialFailure(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	ctx := context.Background()

	var createdOrder []string
	var failSecond bool

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/budgets" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		vName := body["versionName"].(string)
		createdOrder = append(createdOrder, vName)
		if failSecond && len(createdOrder) == 2 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"USER_NOT_FOUND","reason":"Unknown owner email"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{
			"parentBudgetId": "budget-1",
			"versionId": "ver-%d",
			"name": "Platform 2027",
			"versionName": %q,
			"status": "VALIDATED",
			"groupBy": "budget_line",
			"costType": "cost",
			"year": 2027,
			"startMonth": 0,
			"currency": "EUR",
			"excludedValues": ["Unlabelled"]
		}`, len(createdOrder), vName)
	}))
	defer server.Close()

	r := &budgetResource{client: costoryapi.NewClient(server.URL, "tok", server.Client())}

	// Multi-version create succeeds in deterministic sorted order.
	plan := validBudgetModel()
	plan.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Q2":      makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(200))}),
		"Initial": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{"compute": makeLineObj(types.StringValue("ada@example.com"), types.StringNull(), twelveMonths(100))}),
	})

	resp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(ctx, resource.CreateRequest{Plan: makeBudgetPlan(t, s, plan)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create failed: %v", resp.Diagnostics)
	}
	if !reflect.DeepEqual(createdOrder, []string{"Initial", "Q2"}) {
		t.Fatalf("expected sorted version create order [Initial Q2], got %v", createdOrder)
	}
	var got budgetResourceModel
	resp.State.Get(ctx, &got)
	if got.ID.ValueString() != "budget-1" {
		t.Fatalf("unexpected id: %q", got.ID.ValueString())
	}
	gotIDs := map[string]string{}
	got.VersionIDs.ElementsAs(ctx, &gotIDs, false)
	if !reflect.DeepEqual(gotIDs, map[string]string{"Initial": "ver-1", "Q2": "ver-2"}) {
		t.Fatalf("unexpected version_ids: %#v", gotIDs)
	}

	// Partial failure on second version persists the first version's id & version_ids.
	createdOrder = nil
	failSecond = true
	partialResp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(ctx, resource.CreateRequest{Plan: makeBudgetPlan(t, s, plan)}, &partialResp)
	if !partialResp.Diagnostics.HasError() {
		t.Fatal("expected error diagnostic on partial failure")
	}
	var partialState budgetResourceModel
	if diags := partialResp.State.Get(ctx, &partialState); diags.HasError() {
		t.Fatalf("expected partial state to be persisted, got %v", diags)
	}
	if partialState.ID.ValueString() != "budget-1" {
		t.Fatalf("expected partial id budget-1, got %q", partialState.ID.ValueString())
	}
	partialIDs := map[string]string{}
	partialState.VersionIDs.ElementsAs(ctx, &partialIDs, false)
	if !reflect.DeepEqual(partialIDs, map[string]string{"Initial": "ver-1"}) {
		t.Fatalf("expected partial version_ids with Initial only, got %#v", partialIDs)
	}
}

func TestBudgetReadStateScopedOwnerReconciliationAndMultiVersionDrift(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	ctx := context.Background()

	payload := `{
		"versions": [
			{
				"parentBudgetId": "budget-1",
				"versionId": "ver-ui-extra",
				"name": "UI Experimental",
				"versionName": "UI Draft",
				"status": "DRAFT",
				"groupBy": "budget_line",
				"costType": "effective_cost",
				"year": 2027,
				"startMonth": 0,
				"currency": "EUR",
				"excludedValues": ["Other"],
				"lines": []
			},
			{
				"parentBudgetId": "budget-1",
				"versionId": "ver-2",
				"name": "Platform 2027",
				"versionName": "Q2",
				"status": "DRAFT",
				"groupBy": "budget_line",
				"costType": "cost",
				"year": 2027,
				"startMonth": 0,
				"currency": "EUR",
				"excludedValues": ["Unlabelled"],
				"lines": [
					{
						"id": "l-1",
						"value": "compute",
						"allocations": [100,101,102,103,104,105,106,107,108,109,110,111],
						"ownerId": "user-1",
						"owner": {"id": "user-1", "emailId": "ada@example.com"}
					},
					{
						"id": "l-2",
						"value": "storage",
						"allocations": [200,201,202,203,204,205,206,207,208,209,210,211],
						"ownerId": "user-2",
						"owner": {"id": "user-2", "emailId": "bob@example.com"}
					}
				]
			},
			{
				"parentBudgetId": "budget-1",
				"versionId": "ver-1",
				"name": "Drifted Name In UI",
				"versionName": "Initial",
				"status": "VALIDATED",
				"groupBy": "budget_line",
				"costType": "cost",
				"year": 2027,
				"startMonth": 0,
				"currency": "EUR",
				"excludedValues": ["Unlabelled"],
				"lines": [
					{
						"id": "l-3",
						"value": "compute",
						"allocations": [100,101,102,103,104,105,106,107,108,109,110,111],
						"ownerId": "user-1",
						"owner": {"id": "user-1", "emailId": "ada@example.com"}
					}
				]
			}
		]
	}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/budgets/gone" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"versions":[]}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	r := &budgetResource{client: costoryapi.NewClient(server.URL, "tok", server.Client())}

	state := validBudgetModel()
	state.ID = types.StringValue("budget-1")
	state.VersionIDs = types.MapValueMust(types.StringType, map[string]attr.Value{
		"Initial": types.StringValue("ver-1"),
		"Q2":      types.StringValue("ver-2"),
	})
	state.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Initial": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{
			"compute": makeLineObj(types.StringValue("Ada@Example.COM"), types.StringNull(), twelveMonths(100)),
		}),
		"Q2": makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{
			"compute": makeLineObj(types.StringValue("Ada@Example.COM"), types.StringNull(), twelveMonths(100)),
			"storage": makeLineObj(types.StringNull(), types.StringValue("user-2"), twelveMonths(200)),
		}),
	})

	resp := resource.ReadResponse{State: makeBudgetState(t, s, state)}
	r.Read(ctx, resource.ReadRequest{State: makeBudgetState(t, s, state)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("read failed: %v", resp.Diagnostics)
	}

	var got budgetResourceModel
	resp.State.Get(ctx, &got)

	// UI-added version is ignored.
	gotIDs := map[string]string{}
	got.VersionIDs.ElementsAs(ctx, &gotIDs, false)
	if !reflect.DeepEqual(gotIDs, map[string]string{"Initial": "ver-1", "Q2": "ver-2"}) {
		t.Fatalf("expected UI version to be ignored, got %#v", gotIDs)
	}

	// Multi-version drift on older managed version's name is surfaced.
	if got.Name.ValueString() != "Drifted Name In UI" {
		t.Fatalf("expected older managed version name drift to surface, got %q", got.Name.ValueString())
	}

	// Owner reconciliation: preserves case-insensitive owner_email on compute, and owner_id on storage.
	versions, _ := extractBudgetVersions(ctx, got.Versions)
	q2Lines, _ := extractBudgetLines(ctx, versions["Q2"].Lines)
	if q2Lines["compute"].OwnerEmail.ValueString() != "Ada@Example.COM" || !q2Lines["compute"].OwnerID.IsNull() {
		t.Fatalf("expected case-insensitive owner_email preserved, got email=%v id=%v", q2Lines["compute"].OwnerEmail, q2Lines["compute"].OwnerID)
	}
	if q2Lines["storage"].OwnerID.ValueString() != "user-2" || !q2Lines["storage"].OwnerEmail.IsNull() {
		t.Fatalf("expected owner_id preserved, got email=%v id=%v", q2Lines["storage"].OwnerEmail, q2Lines["storage"].OwnerID)
	}

	// Empty versions removes resource from state.
	goneState := state
	goneState.ID = types.StringValue("gone")
	goneResp := resource.ReadResponse{State: makeBudgetState(t, s, goneState)}
	r.Read(ctx, resource.ReadRequest{State: makeBudgetState(t, s, goneState)}, &goneResp)
	if goneResp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics on gone read: %v", goneResp.Diagnostics)
	}
	if !goneResp.State.Raw.IsNull() {
		t.Fatal("expected resource to be removed from state on ErrNotFound")
	}

	// If all managed versions were deleted out-of-band while a UI version remains,
	// repeated refreshes must keep version_ids empty and never adopt the UI version.
	deletedManagedState := validBudgetModel()
	deletedManagedState.ID = types.StringValue("budget-1")
	deletedManagedState.VersionIDs = types.MapValueMust(types.StringType, map[string]attr.Value{
		"Initial": types.StringValue("ver-deleted-in-ui"),
	})

	firstRefresh := resource.ReadResponse{State: makeBudgetState(t, s, deletedManagedState)}
	r.Read(ctx, resource.ReadRequest{State: makeBudgetState(t, s, deletedManagedState)}, &firstRefresh)
	if firstRefresh.Diagnostics.HasError() {
		t.Fatalf("first refresh failed: %v", firstRefresh.Diagnostics)
	}

	secondRefresh := resource.ReadResponse{State: firstRefresh.State}
	r.Read(ctx, resource.ReadRequest{State: firstRefresh.State}, &secondRefresh)
	if secondRefresh.Diagnostics.HasError() {
		t.Fatalf("second refresh failed: %v", secondRefresh.Diagnostics)
	}

	var refreshedModel budgetResourceModel
	secondRefresh.State.Get(ctx, &refreshedModel)
	if refreshedModel.VersionIDs.IsNull() {
		t.Fatal("expected version_ids to remain a non-null empty map")
	}
	refreshedIDs := map[string]string{}
	refreshedModel.VersionIDs.ElementsAs(ctx, &refreshedIDs, false)
	if len(refreshedIDs) != 0 {
		t.Fatalf("expected UI versions not to be adopted on repeated refresh, got %#v", refreshedIDs)
	}
}

func TestBudgetImportLoadsAllVersionsWithFallbackKeys(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("includeFormData") != "false" {
			t.Fatalf("expected includeFormData=false")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{
			"versions": [
				{
					"parentBudgetId": "budget-imp",
					"versionId": "ver-a",
					"name": "Imported",
					"versionName": "Dup",
					"status": "VALIDATED",
					"groupBy": "budget_line",
					"costType": "cost",
					"year": 2027,
					"startMonth": 2,
					"currency": "USD",
					"excludedValues": [],
					"lines": [
						{
							"id": "l1",
							"value": "compute",
							"allocations": [1,2,3,4,5,6,7,8,9,10,11,12],
							"ownerId": "user-1",
							"owner": {"id": "user-1", "emailId": "ada@example.com"}
						},
						{
							"id": "l2",
							"value": "db",
							"allocations": [1,2,3,4,5,6,7,8,9,10,11,12],
							"ownerId": "user-no-email",
							"owner": null
						}
					]
				},
				{
					"parentBudgetId": "budget-imp",
					"versionId": "ver-b",
					"name": "Imported",
					"versionName": "Dup",
					"status": "DRAFT",
					"groupBy": "budget_line",
					"costType": "cost",
					"year": 2027,
					"startMonth": 2,
					"currency": "USD",
					"excludedValues": [],
					"lines": []
				},
				{
					"parentBudgetId": "budget-imp",
					"versionId": "ver-c",
					"name": "Imported",
					"versionName": "",
					"status": "DRAFT",
					"groupBy": "budget_line",
					"costType": "cost",
					"year": 2027,
					"startMonth": 2,
					"currency": "USD",
					"excludedValues": [],
					"lines": []
				},
				{
					"parentBudgetId": "budget-imp",
					"versionId": "ver-d",
					"name": "Imported",
					"versionName": "UniqueName",
					"status": "DRAFT",
					"groupBy": "budget_line",
					"costType": "cost",
					"year": 2027,
					"startMonth": 2,
					"currency": "USD",
					"excludedValues": [],
					"lines": []
				}
			]
		}`))
	}))
	defer server.Close()

	r := &budgetResource{client: costoryapi.NewClient(server.URL, "tok", server.Client())}

	// Simulate ImportState followed by Read.
	importResp := resource.ImportStateResponse{
		State: tfsdk.State{
			Schema: s,
			Raw:    tftypes.NewValue(s.Type().TerraformType(ctx), nil),
		},
	}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "budget-imp"}, &importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("ImportState failed: %v", importResp.Diagnostics)
	}

	readResp := resource.ReadResponse{State: importResp.State}
	r.Read(ctx, resource.ReadRequest{State: importResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("Read after import failed: %v", readResp.Diagnostics)
	}

	var got budgetResourceModel
	readResp.State.Get(ctx, &got)
	if got.StartMonth.ValueString() != "2027-03" {
		t.Fatalf("expected start_month 2027-03, got %q", got.StartMonth.ValueString())
	}

	gotIDs := map[string]string{}
	got.VersionIDs.ElementsAs(ctx, &gotIDs, false)
	wantIDs := map[string]string{
		"ver-a":      "ver-a",
		"ver-b":      "ver-b",
		"ver-c":      "ver-c",
		"UniqueName": "ver-d",
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("unexpected imported version keys: got %#v, want %#v", gotIDs, wantIDs)
	}

	versions, _ := extractBudgetVersions(ctx, got.Versions)
	linesA, _ := extractBudgetLines(ctx, versions["ver-a"].Lines)
	if linesA["compute"].OwnerEmail.ValueString() != "ada@example.com" || !linesA["compute"].OwnerID.IsNull() {
		t.Fatalf("import should prefer owner_email over owner_id: %+v", linesA["compute"])
	}
	if linesA["db"].OwnerID.ValueString() != "user-no-email" || !linesA["db"].OwnerEmail.IsNull() {
		t.Fatalf("import should fall back to owner_id when email absent: %+v", linesA["db"])
	}
}

func TestBudgetUpdateOrderingAndSkippingUnchanged(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	ctx := context.Background()

	var ops []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/budgets":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			ops = append(ops, "POST:"+body["versionName"].(string))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"parentBudgetId":"budget-1","versionId":"ver-new","name":"Platform 2027","versionName":"Added","status":"DRAFT","groupBy":"budget_line","costType":"cost","year":2027,"startMonth":0,"currency":"EUR","excludedValues":["Unlabelled"]}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/budgets/budget-1/versions/"):
			versionID := strings.TrimPrefix(r.URL.Path, "/budgets/budget-1/versions/")
			ops = append(ops, "PUT:"+versionID)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"parentBudgetId":"budget-1","versionId":"` + versionID + `","name":"Platform 2027","versionName":"Changed","status":"VALIDATED","groupBy":"budget_line","costType":"cost","year":2027,"startMonth":0,"currency":"EUR","excludedValues":["Unlabelled"],"unchanged":false}`))
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/budgets/budget-1/versions/"):
			versionID := strings.TrimPrefix(r.URL.Path, "/budgets/budget-1/versions/")
			ops = append(ops, "DELETE:"+versionID)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	r := &budgetResource{client: costoryapi.NewClient(server.URL, "tok", server.Client())}

	state := validBudgetModel()
	state.ID = types.StringValue("budget-1")
	state.VersionIDs = types.MapValueMust(types.StringType, map[string]attr.Value{
		"Unchanged": types.StringValue("ver-unchanged"),
		"Changed":   types.StringValue("ver-changed"),
		"Removed":   types.StringValue("ver-removed"),
	})
	state.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Unchanged": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(10))}),
		"Changed":   makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(20))}),
		"Removed":   makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(30))}),
	})

	plan := state
	plan.Versions = types.MapValueMust(budgetVersionObjectType, map[string]attr.Value{
		"Unchanged": makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(10))}),
		"Changed":   makeVersionObj(types.StringValue("VALIDATED"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(99))}),
		"Added":     makeVersionObj(types.StringValue("DRAFT"), map[string]attr.Value{"compute": makeLineObj(types.StringNull(), types.StringNull(), twelveMonths(40))}),
	})

	resp := resource.UpdateResponse{State: makeBudgetState(t, s, state)}
	r.Update(ctx, resource.UpdateRequest{
		State: makeBudgetState(t, s, state),
		Plan:  makeBudgetPlan(t, s, plan),
	}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update failed: %v", resp.Diagnostics)
	}

	// Must execute Added -> Updated -> Removed and skip Unchanged!
	wantOps := []string{"POST:Added", "PUT:ver-changed", "DELETE:ver-removed"}
	if !reflect.DeepEqual(ops, wantOps) {
		t.Fatalf("unexpected operation order: got %v, want %v", ops, wantOps)
	}

	// Changing top-level name updates all remaining managed versions.
	ops = nil
	var nextState budgetResourceModel
	resp.State.Get(ctx, &nextState)

	renamePlan := nextState
	renamePlan.Name = types.StringValue("Platform 2027 Renamed")

	renameResp := resource.UpdateResponse{State: resp.State}
	r.Update(ctx, resource.UpdateRequest{
		State: resp.State,
		Plan:  makeBudgetPlan(t, s, renamePlan),
	}, &renameResp)
	if renameResp.Diagnostics.HasError() {
		t.Fatalf("rename update failed: %v", renameResp.Diagnostics)
	}
	wantRenameOps := []string{"PUT:ver-new", "PUT:ver-changed", "PUT:ver-unchanged"}
	if !reflect.DeepEqual(ops, wantRenameOps) {
		t.Fatalf("expected all managed versions updated on name change, got %v, want %v", ops, wantRenameOps)
	}
}

func TestBudgetDeleteIgnoresNotFoundAndSurfacesConflict(t *testing.T) {
	t.Parallel()

	s := budgetSchemaForTest(t)
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/budgets/ok":
			w.WriteHeader(http.StatusNoContent)
		case "/budgets/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/budgets/has-alert":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"BUDGET_HAS_ALERTS","reason":"Budget cannot be deleted while attached to alert(s): Monthly Burn"}`))
		default:
			t.Fatalf("unexpected delete path: %s", r.URL.Path)
		}
	}))
	defer server.Close()

	r := &budgetResource{client: costoryapi.NewClient(server.URL, "tok", server.Client())}

	for _, id := range []string{"ok", "missing"} {
		st := validBudgetModel()
		st.ID = types.StringValue(id)
		var resp resource.DeleteResponse
		r.Delete(ctx, resource.DeleteRequest{State: makeBudgetState(t, s, st)}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("delete %s should succeed, got %v", id, resp.Diagnostics)
		}
	}

	conflictState := validBudgetModel()
	conflictState.ID = types.StringValue("has-alert")
	var conflictResp resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{State: makeBudgetState(t, s, conflictState)}, &conflictResp)
	if !conflictResp.Diagnostics.HasError() {
		t.Fatal("expected 409 error diagnostic")
	}
	if !strings.Contains(conflictResp.Diagnostics[0].Detail(), "Monthly Burn") {
		t.Fatalf("expected diagnostic to surface alert name, got %q", conflictResp.Diagnostics[0].Detail())
	}
}

func TestReconcileLineOwnerPendingEmail(t *testing.T) {
	t.Parallel()

	pending := "new@acme.com"
	memberEmail := "Ada@Example.com"
	memberID := "user-2"

	priorEmail := &budgetLineModel{
		OwnerEmail: types.StringValue("New@Acme.com"),
		OwnerID:    types.StringNull(),
	}

	email, id := reconcileLineOwner(costoryapi.BudgetLine{
		PendingOwnerEmail: &pending,
	}, priorEmail)
	if email.ValueString() != "New@Acme.com" || !id.IsNull() {
		t.Fatalf("pending GET should keep YAML owner_email case, got email=%v id=%v", email, id)
	}

	email, id = reconcileLineOwner(costoryapi.BudgetLine{
		Owner:   &costoryapi.BudgetLineOwner{ID: memberID, EmailID: "ada@example.com"},
		OwnerID: &memberID,
	}, priorEmail)
	if email.ValueString() != "ada@example.com" || !id.IsNull() {
		t.Fatalf("claimed owner.emailId that does not EqualFold prior should use server email, got email=%v id=%v", email, id)
	}

	priorSameCase := &budgetLineModel{
		OwnerEmail: types.StringValue(memberEmail),
		OwnerID:    types.StringNull(),
	}
	email, id = reconcileLineOwner(costoryapi.BudgetLine{
		Owner:   &costoryapi.BudgetLineOwner{ID: memberID, EmailID: "ada@example.com"},
		OwnerID: &memberID,
	}, priorSameCase)
	if email.ValueString() != memberEmail || !id.IsNull() {
		t.Fatalf("after claim, EqualFold owner.emailId should keep YAML case, got email=%v id=%v", email, id)
	}
}
