package budget

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

func alertSchemaForTest(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewAlertResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func makeAlertState(t *testing.T, s schema.Schema, m budgetAlertResourceModel) tfsdk.State {
	t.Helper()
	st := tfsdk.State{Schema: s}
	if diags := st.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("state.Set failed: %v", diags)
	}
	return st
}

func makeAlertPlan(t *testing.T, s schema.Schema, m budgetAlertResourceModel) tfsdk.Plan {
	t.Helper()
	pl := tfsdk.Plan{Schema: s}
	if diags := pl.Set(context.Background(), &m); diags.HasError() {
		t.Fatalf("plan.Set failed: %v", diags)
	}
	return pl
}

func makeAlertConfig(t *testing.T, s schema.Schema, m budgetAlertResourceModel) tfsdk.Config {
	t.Helper()
	st := makeAlertState(t, s, m)
	return tfsdk.Config{Schema: s, Raw: st.Raw}
}

func makeThresholdObj(severity string, value float64, cond types.String) types.Object {
	return types.ObjectValueMust(budgetAlertThresholdAttrTypes, map[string]attr.Value{
		"severity":       types.StringValue(severity),
		"value":          types.Float64Value(value),
		"condition_type": cond,
	})
}

func makeNotifObj(channel string, slack, teams types.String, emails types.Set, notifyOwners types.Bool) types.Object {
	return types.ObjectValueMust(budgetAlertNotificationAttrTypes, map[string]attr.Value{
		"channel":                   types.StringValue(channel),
		"slack_channel_id":          slack,
		"teams_channel_id":          teams,
		"emails":                    emails,
		"should_notify_line_owners": notifyOwners,
	})
}

func validSlackAlertModel() budgetAlertResourceModel {
	return budgetAlertResourceModel{
		ID:            types.StringUnknown(),
		BudgetID:      types.StringValue("budget-1"),
		Name:          types.StringValue("Platform 2027 monthly burn"),
		SelectedLines: types.SetValueMust(types.StringType, []attr.Value{types.StringValue("compute")}),
		Thresholds: types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{
			makeThresholdObj("WARNING", 80, types.StringValue("ACTUAL_SPEND")),
			makeThresholdObj("RED", 100, types.StringValue("ACTUAL_SPEND")),
		}),
		Notification: makeNotifObj(
			"SLACK",
			types.StringValue("C0123456789"),
			types.StringNull(),
			types.SetValueMust(types.StringType, []attr.Value{types.StringValue("finops@example.com")}),
			types.BoolValue(true),
		),
		Archived: types.BoolUnknown(),
	}
}

func TestBudgetAlertSchemaRequiresReplace(t *testing.T) {
	t.Parallel()

	s := alertSchemaForTest(t)
	ctx := context.Background()

	oldState := validSlackAlertModel()
	oldState.ID = types.StringValue("alert-1")
	oldState.Archived = types.BoolValue(false)

	budgetIDAttr := s.Attributes["budget_id"].(schema.StringAttribute)
	var pmResp planmodifier.StringResponse
	for _, pm := range budgetIDAttr.PlanModifiers {
		pm.PlanModifyString(ctx, planmodifier.StringRequest{
			Path:        path.Root("budget_id"),
			State:       makeAlertState(t, s, oldState),
			Plan:        makeAlertPlan(t, s, oldState),
			StateValue:  types.StringValue("budget-1"),
			PlanValue:   types.StringValue("budget-2"),
			ConfigValue: types.StringValue("budget-2"),
		}, &pmResp)
	}
	if !pmResp.RequiresReplace {
		t.Fatal("expected budget_id to carry RequiresReplace()")
	}
}

func TestBudgetAlertValidateConfig(t *testing.T) {
	t.Parallel()

	s := alertSchemaForTest(t)
	r := &budgetAlertResource{}
	ctx := context.Background()

	run := func(m budgetAlertResourceModel) resource.ValidateConfigResponse {
		var resp resource.ValidateConfigResponse
		r.ValidateConfig(ctx, resource.ValidateConfigRequest{
			Config: makeAlertConfig(t, s, m),
		}, &resp)
		return resp
	}

	// Valid SLACK config passes.
	if resp := run(validSlackAlertModel()); resp.Diagnostics.HasError() {
		t.Fatalf("valid SLACK config should pass, got %v", resp.Diagnostics)
	}

	// Valid mixed condition_types where RED < WARNING across different conditions passes.
	mixedCond := validSlackAlertModel()
	mixedCond.Thresholds = types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{
		makeThresholdObj("RED", 80, types.StringValue("ACTUAL_SPEND")),
		makeThresholdObj("WARNING", 90, types.StringValue("FORECASTED_EOM")),
	})
	if resp := run(mixedCond); resp.Diagnostics.HasError() {
		t.Fatalf("different condition_type thresholds should validate independently, got %v", resp.Diagnostics)
	}

	// Unknown values pass cleanly.
	unknownModel := validSlackAlertModel()
	unknownModel.BudgetID = types.StringUnknown()
	unknownModel.SelectedLines = types.SetUnknown(types.StringType)
	unknownModel.Thresholds = types.SetUnknown(budgetAlertThresholdObjectType)
	unknownModel.Notification = types.ObjectUnknown(budgetAlertNotificationAttrTypes)
	if resp := run(unknownModel); resp.Diagnostics.HasError() {
		t.Fatalf("unknown values should pass, got %v", resp.Diagnostics)
	}

	// Empty name fails.
	emptyName := validSlackAlertModel()
	emptyName.Name = types.StringValue("")
	if resp := run(emptyName); !resp.Diagnostics.HasError() {
		t.Fatal("expected empty name to fail")
	}

	// Empty selected_lines fails.
	emptyLines := validSlackAlertModel()
	emptyLines.SelectedLines = types.SetValueMust(types.StringType, []attr.Value{})
	if resp := run(emptyLines); !resp.Diagnostics.HasError() {
		t.Fatal("expected empty selected_lines to fail")
	}

	// selected_lines with empty string fails.
	blankLine := validSlackAlertModel()
	blankLine.SelectedLines = types.SetValueMust(types.StringType, []attr.Value{types.StringValue("")})
	if resp := run(blankLine); !resp.Diagnostics.HasError() {
		t.Fatal("expected empty string in selected_lines to fail")
	}

	// 0 thresholds fails.
	noThresholds := validSlackAlertModel()
	noThresholds.Thresholds = types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{})
	if resp := run(noThresholds); !resp.Diagnostics.HasError() {
		t.Fatal("expected 0 thresholds to fail")
	}

	// 4 thresholds fails.
	fourThresholds := validSlackAlertModel()
	fourThresholds.Thresholds = types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{
		makeThresholdObj("RED", 100, types.StringValue("ACTUAL_SPEND")),
		makeThresholdObj("WARNING", 80, types.StringValue("ACTUAL_SPEND")),
		makeThresholdObj("INFO", 60, types.StringValue("ACTUAL_SPEND")),
		makeThresholdObj("INFO", 50, types.StringValue("FORECASTED_EOM")),
	})
	if resp := run(fourThresholds); !resp.Diagnostics.HasError() {
		t.Fatal("expected 4 thresholds to fail")
	}

	// Duplicate severity fails.
	dupSeverity := validSlackAlertModel()
	dupSeverity.Thresholds = types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{
		makeThresholdObj("WARNING", 90, types.StringValue("ACTUAL_SPEND")),
		makeThresholdObj("WARNING", 80, types.StringValue("FORECASTED_EOM")),
	})
	if resp := run(dupSeverity); !resp.Diagnostics.HasError() {
		t.Fatal("expected duplicate severity to fail")
	}

	// Non-descending value within same condition_type fails (including null default -> ACTUAL_SPEND).
	nonDesc := validSlackAlertModel()
	nonDesc.Thresholds = types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{
		makeThresholdObj("RED", 80, types.StringNull()),
		makeThresholdObj("WARNING", 80, types.StringValue("ACTUAL_SPEND")),
	})
	if resp := run(nonDesc); !resp.Diagnostics.HasError() {
		t.Fatal("expected non-descending thresholds within same condition_type to fail")
	}

	// Out-of-range value fails.
	for _, badVal := range []float64{-1, 1000.5} {
		m := validSlackAlertModel()
		m.Thresholds = types.SetValueMust(budgetAlertThresholdObjectType, []attr.Value{
			makeThresholdObj("RED", badVal, types.StringValue("ACTUAL_SPEND")),
		})
		if resp := run(m); !resp.Diagnostics.HasError() {
			t.Fatalf("expected value %v to fail", badVal)
		}
	}

	// Invalid channel fails.
	badChannel := validSlackAlertModel()
	badChannel.Notification = makeNotifObj("WEBHOOK", types.StringNull(), types.StringNull(), types.SetValueMust(types.StringType, []attr.Value{}), types.BoolValue(false))
	if resp := run(badChannel); !resp.Diagnostics.HasError() {
		t.Fatal("expected invalid channel to fail")
	}

	// SLACK without slack_channel_id fails.
	slackNoID := validSlackAlertModel()
	slackNoID.Notification = makeNotifObj("SLACK", types.StringNull(), types.StringNull(), types.SetValueMust(types.StringType, []attr.Value{}), types.BoolValue(false))
	if resp := run(slackNoID); !resp.Diagnostics.HasError() {
		t.Fatal("expected SLACK without slack_channel_id to fail")
	}

	// SLACK with teams_channel_id fails.
	slackWithTeams := validSlackAlertModel()
	slackWithTeams.Notification = makeNotifObj("SLACK", types.StringValue("C123"), types.StringValue("T123"), types.SetValueMust(types.StringType, []attr.Value{}), types.BoolValue(false))
	if resp := run(slackWithTeams); !resp.Diagnostics.HasError() {
		t.Fatal("expected SLACK with teams_channel_id to fail")
	}

	// TEAMS without teams_channel_id or with slack_channel_id fails.
	teamsBad := validSlackAlertModel()
	teamsBad.Notification = makeNotifObj("TEAMS", types.StringValue("C123"), types.StringNull(), types.SetValueMust(types.StringType, []attr.Value{}), types.BoolValue(false))
	if resp := run(teamsBad); !resp.Diagnostics.HasError() {
		t.Fatal("expected mismatched TEAMS config to fail")
	}

	// EMAIL with empty emails fails.
	emailEmpty := validSlackAlertModel()
	emailEmpty.Notification = makeNotifObj("EMAIL", types.StringNull(), types.StringNull(), types.SetNull(types.StringType), types.BoolValue(false))
	if resp := run(emailEmpty); !resp.Diagnostics.HasError() {
		t.Fatal("expected EMAIL without emails to fail")
	}

	// EMAIL with slack_channel_id fails.
	emailWithSlack := validSlackAlertModel()
	emailWithSlack.Notification = makeNotifObj("EMAIL", types.StringValue("C123"), types.StringNull(), types.SetValueMust(types.StringType, []attr.Value{types.StringValue("a@example.com")}), types.BoolValue(false))
	if resp := run(emailWithSlack); !resp.Diagnostics.HasError() {
		t.Fatal("expected EMAIL with slack_channel_id to fail")
	}

	// Malformed email address fails.
	for _, badEmail := range []string{"not-an-email", "a@localhost", "Ada <ada@example.com>", " ada@example.com"} {
		badEmailModel := validSlackAlertModel()
		badEmailModel.Notification = makeNotifObj("SLACK", types.StringValue("C123"), types.StringNull(), types.SetValueMust(types.StringType, []attr.Value{types.StringValue(badEmail)}), types.BoolValue(false))
		if resp := run(badEmailModel); !resp.Diagnostics.HasError() {
			t.Fatalf("expected malformed email %q to fail", badEmail)
		}
	}
}

func TestBudgetAlertLifecycleAcrossChannelsAndArchivedState(t *testing.T) {
	t.Parallel()

	s := alertSchemaForTest(t)
	ctx := context.Background()

	var storedAlert map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/alerts-v2/budgetAlerts":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode create: %v", err)
			}
			notif := body["notification"].(map[string]any)
			storedAlert = map[string]any{
				"id":                     "alert-1",
				"parentBudgetId":         body["parentBudgetId"],
				"name":                   body["name"],
				"archivedAt":             nil,
				"selectedValues":         body["selectedValues"],
				"notificationChannel":    notif["notificationChannel"],
				"slackChannelId":         notif["slackChannelId"],
				"teamsChannelId":         notif["teamsChannelId"],
				"emails":                 notif["emails"],
				"shouldNotifyLineOwners": notif["shouldNotifyLineOwners"],
				"conditionType":          "ACTUAL_SPEND",
				"thresholds":             body["thresholds"],
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(storedAlert)

		case r.Method == http.MethodGet && r.URL.Path == "/alerts-v2/budgetAlerts/alert-1":
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(storedAlert)

		case r.Method == http.MethodGet && r.URL.Path == "/alerts-v2/budgetAlerts/missing":
			w.WriteHeader(http.StatusNotFound)

		case r.Method == http.MethodPut && r.URL.Path == "/alerts-v2/budgetAlerts/alert-1":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode update: %v", err)
			}
			notif := body["notification"].(map[string]any)
			storedAlert["name"] = body["name"]
			storedAlert["selectedValues"] = body["selectedValues"]
			storedAlert["notificationChannel"] = notif["notificationChannel"]
			storedAlert["slackChannelId"] = notif["slackChannelId"]
			storedAlert["teamsChannelId"] = notif["teamsChannelId"]
			storedAlert["emails"] = notif["emails"]
			storedAlert["shouldNotifyLineOwners"] = notif["shouldNotifyLineOwners"]
			storedAlert["thresholds"] = body["thresholds"]
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(storedAlert)

		case r.Method == http.MethodDelete && r.URL.Path == "/alerts-v2/budgetAlerts/alert-1":
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodDelete && r.URL.Path == "/alerts-v2/budgetAlerts/missing":
			w.WriteHeader(http.StatusNotFound)

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	r := &budgetAlertResource{client: costoryapi.NewClient(server.URL, "tok", server.Client())}

	// 1. Create (SLACK).
	createPlan := validSlackAlertModel()
	createResp := resource.CreateResponse{State: tfsdk.State{Schema: s}}
	r.Create(ctx, resource.CreateRequest{Plan: makeAlertPlan(t, s, createPlan)}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create failed: %v", createResp.Diagnostics)
	}
	var state budgetAlertResourceModel
	createResp.State.Get(ctx, &state)
	if state.ID.ValueString() != "alert-1" || state.Archived.ValueBool() {
		t.Fatalf("unexpected created state: id=%q archived=%v", state.ID.ValueString(), state.Archived.ValueBool())
	}

	// 2. Read when archived in UI keeps the resource in state with archived=true (D16).
	storedAlert["archivedAt"] = "2026-12-12T10:00:00.000Z"
	readResp := resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read failed: %v", readResp.Diagnostics)
	}
	if readResp.State.Raw.IsNull() {
		t.Fatal("archived alert must NOT be removed from state")
	}
	var archivedState budgetAlertResourceModel
	readResp.State.Get(ctx, &archivedState)
	if !archivedState.Archived.ValueBool() {
		t.Fatal("expected archived=true on archived alert")
	}

	// 3. Update to TEAMS, then EMAIL.
	teamsPlan := archivedState
	teamsPlan.Name = types.StringValue("Platform Teams Alert")
	teamsPlan.Notification = makeNotifObj(
		"TEAMS",
		types.StringNull(),
		types.StringValue("teams-1"),
		types.SetValueMust(types.StringType, []attr.Value{}),
		types.BoolValue(false),
	)
	updateResp := resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{
		State: readResp.State,
		Plan:  makeAlertPlan(t, s, teamsPlan),
	}, &updateResp)
	if updateResp.Diagnostics.HasError() {
		t.Fatalf("update to TEAMS failed: %v", updateResp.Diagnostics)
	}

	emailPlan := teamsPlan
	emailPlan.Notification = makeNotifObj(
		"EMAIL",
		types.StringNull(),
		types.StringNull(),
		types.SetValueMust(types.StringType, []attr.Value{types.StringValue("finops@example.com")}),
		types.BoolValue(true),
	)
	emailResp := resource.UpdateResponse{State: updateResp.State}
	r.Update(ctx, resource.UpdateRequest{
		State: updateResp.State,
		Plan:  makeAlertPlan(t, s, emailPlan),
	}, &emailResp)
	if emailResp.Diagnostics.HasError() {
		t.Fatalf("update to EMAIL failed: %v", emailResp.Diagnostics)
	}

	// 4. Import + Read round-trip.
	importResp := resource.ImportStateResponse{
		State: tfsdk.State{
			Schema: s,
			Raw:    tftypes.NewValue(s.Type().TerraformType(ctx), nil),
		},
	}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "alert-1"}, &importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("ImportState failed: %v", importResp.Diagnostics)
	}
	importReadResp := resource.ReadResponse{State: importResp.State}
	r.Read(ctx, resource.ReadRequest{State: importResp.State}, &importReadResp)
	if importReadResp.Diagnostics.HasError() {
		t.Fatalf("Read after import failed: %v", importReadResp.Diagnostics)
	}
	var imported budgetAlertResourceModel
	importReadResp.State.Get(ctx, &imported)
	if imported.BudgetID.ValueString() != "budget-1" || !strings.Contains(imported.Name.ValueString(), "Teams") {
		t.Fatalf("unexpected imported alert: %+v", imported)
	}

	// 5. Read 404 removes resource from state.
	missingState := state
	missingState.ID = types.StringValue("missing")
	missingResp := resource.ReadResponse{State: makeAlertState(t, s, missingState)}
	r.Read(ctx, resource.ReadRequest{State: makeAlertState(t, s, missingState)}, &missingResp)
	if missingResp.Diagnostics.HasError() || !missingResp.State.Raw.IsNull() {
		t.Fatalf("expected 404 read to remove resource cleanly, diags=%v", missingResp.Diagnostics)
	}

	// 6. Delete succeeds on 204 and ignores 404.
	for _, id := range []string{"alert-1", "missing"} {
		delState := state
		delState.ID = types.StringValue(id)
		var delResp resource.DeleteResponse
		r.Delete(ctx, resource.DeleteRequest{State: makeAlertState(t, s, delState)}, &delResp)
		if delResp.Diagnostics.HasError() {
			t.Fatalf("delete %s should succeed, got %v", id, delResp.Diagnostics)
		}
	}
}
