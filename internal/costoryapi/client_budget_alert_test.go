package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestClientBudgetAlertCRUDAndChannels(t *testing.T) {
	t.Parallel()

	slackID := "C0123456789"
	teamsID := "teams-chan-1"

	var lastReq map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/alerts-v2/budgetAlerts":
			lastReq = nil
			if err := json.NewDecoder(r.Body).Decode(&lastReq); err != nil {
				t.Fatalf("decode create body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"id": "alert-1",
				"parentBudgetId": "budget-1",
				"name": "Platform Burn",
				"archivedAt": null,
				"selectedValues": ["compute", "storage"],
				"notificationChannel": "SLACK",
				"slackChannelId": "C0123456789",
				"teamsChannelId": null,
				"emails": ["ada@example.com", "finops@example.com"],
				"shouldNotifyLineOwners": true,
				"conditionType": "ACTUAL_SPEND"
			}`))

		case r.Method == http.MethodGet && r.URL.Path == "/alerts-v2/budgetAlerts/alert-1":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"id": "alert-1",
				"parentBudgetId": "budget-1",
				"name": "Platform Burn",
				"archivedAt": "2026-12-10T00:00:00.000Z",
				"selectedValues": ["compute", "storage"],
				"notificationChannel": "SLACK",
				"slackChannelId": "C0123456789",
				"teamsChannelId": null,
				"emails": ["ada@example.com", "finops@example.com"],
				"shouldNotifyLineOwners": true,
				"conditionType": "ACTUAL_SPEND",
				"thresholds": [
					{"id": "th-1", "severityLevel": "RED", "conditionType": "ACTUAL_SPEND", "value": 100},
					{"id": "th-2", "severityLevel": "WARNING", "conditionType": null, "value": 80}
				]
			}`))

		case r.Method == http.MethodPut && r.URL.Path == "/alerts-v2/budgetAlerts/alert-1":
			lastReq = nil
			if err := json.NewDecoder(r.Body).Decode(&lastReq); err != nil {
				t.Fatalf("decode update body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"id": "alert-1",
				"parentBudgetId": "budget-1",
				"name": "Platform Burn Updated",
				"archivedAt": null,
				"selectedValues": ["compute"],
				"notificationChannel": "TEAMS",
				"slackChannelId": null,
				"teamsChannelId": "teams-chan-1",
				"emails": [],
				"shouldNotifyLineOwners": false,
				"conditionType": "FORECASTED_EOM"
			}`))

		case r.Method == http.MethodDelete && r.URL.Path == "/alerts-v2/budgetAlerts/alert-1":
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())

	// Create SLACK alert with unsorted lines, emails, and thresholds.
	created, err := client.CreateBudgetAlert(context.Background(), BudgetAlertRequest{
		Name:           "Platform Burn",
		ParentBudgetID: "budget-1",
		SelectedValues: []string{"storage", "compute"},
		Thresholds: []BudgetAlertThresholdInput{
			{SeverityLevel: "INFO", ConditionType: "FORECASTED_EOM", Value: 60},
			{SeverityLevel: "RED", ConditionType: "ACTUAL_SPEND", Value: 100},
			{SeverityLevel: "WARNING", ConditionType: "ACTUAL_SPEND", Value: 80},
		},
		Notification: BudgetAlertNotificationInput{
			NotificationChannel:    "SLACK",
			SlackChannelID:         &slackID,
			TeamsChannelID:         &teamsID, // must be omitted for SLACK
			Emails:                 []string{"finops@example.com", "ada@example.com"},
			ShouldNotifyLineOwners: true,
		},
	})
	if err != nil {
		t.Fatalf("CreateBudgetAlert failed: %v", err)
	}
	if created.ID != "alert-1" {
		t.Fatalf("unexpected alert id: %q", created.ID)
	}

	// Verify deterministic sorting & channel field hygiene.
	if !reflect.DeepEqual(lastReq["selectedValues"], []any{"compute", "storage"}) {
		t.Fatalf("expected sorted selectedValues, got %#v", lastReq["selectedValues"])
	}
	notif := lastReq["notification"].(map[string]any)
	if notif["slackChannelId"] != "C0123456789" {
		t.Fatalf("expected slackChannelId on SLACK, got %#v", notif["slackChannelId"])
	}
	if _, exists := notif["teamsChannelId"]; exists {
		t.Fatalf("expected teamsChannelId to be omitted for SLACK, got %#v", notif["teamsChannelId"])
	}
	if !reflect.DeepEqual(notif["emails"], []any{"ada@example.com", "finops@example.com"}) {
		t.Fatalf("expected sorted emails, got %#v", notif["emails"])
	}
	thresholds := lastReq["thresholds"].([]any)
	if len(thresholds) != 3 ||
		thresholds[0].(map[string]any)["severityLevel"] != "RED" ||
		thresholds[1].(map[string]any)["severityLevel"] != "WARNING" ||
		thresholds[2].(map[string]any)["severityLevel"] != "INFO" {
		t.Fatalf("expected thresholds sorted RED -> WARNING -> INFO, got %#v", thresholds)
	}

	// Get alert and verify threshold conditionType fallback + archivedAt.
	got, err := client.GetBudgetAlert(context.Background(), "alert-1")
	if err != nil {
		t.Fatalf("GetBudgetAlert failed: %v", err)
	}
	if got.ArchivedAt == nil || *got.ArchivedAt == "" {
		t.Fatalf("expected archivedAt to be populated, got %#v", got.ArchivedAt)
	}
	if len(got.Thresholds) != 2 || got.Thresholds[1].ConditionType != "ACTUAL_SPEND" {
		t.Fatalf("expected null threshold conditionType to fall back to ACTUAL_SPEND, got %+v", got.Thresholds)
	}

	// Update to TEAMS.
	updated, err := client.UpdateBudgetAlert(context.Background(), "alert-1", BudgetAlertRequest{
		Name:           "Platform Burn Updated",
		ParentBudgetID: "budget-1",
		SelectedValues: []string{"compute"},
		Thresholds: []BudgetAlertThresholdInput{
			{SeverityLevel: "RED", ConditionType: "FORECASTED_EOM", Value: 95},
		},
		Notification: BudgetAlertNotificationInput{
			NotificationChannel:    "TEAMS",
			SlackChannelID:         &slackID, // must be omitted for TEAMS
			TeamsChannelID:         &teamsID,
			Emails:                 nil,
			ShouldNotifyLineOwners: false,
		},
	})
	if err != nil {
		t.Fatalf("UpdateBudgetAlert failed: %v", err)
	}
	if updated.NotificationChannel != "TEAMS" {
		t.Fatalf("unexpected updated channel: %q", updated.NotificationChannel)
	}
	notif = lastReq["notification"].(map[string]any)
	if notif["teamsChannelId"] != "teams-chan-1" {
		t.Fatalf("expected teamsChannelId on TEAMS, got %#v", notif["teamsChannelId"])
	}
	if _, exists := notif["slackChannelId"]; exists {
		t.Fatalf("expected slackChannelId to be omitted for TEAMS, got %#v", notif["slackChannelId"])
	}
	if !reflect.DeepEqual(notif["emails"], []any{}) {
		t.Fatalf("expected empty emails array, got %#v", notif["emails"])
	}

	// Delete alert.
	if err := client.DeleteBudgetAlert(context.Background(), "alert-1"); err != nil {
		t.Fatalf("DeleteBudgetAlert failed: %v", err)
	}
}

func TestClientBudgetAlertEmailChannelNotFoundAndConflict(t *testing.T) {
	t.Parallel()

	var emailReq map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/alerts-v2/budgetAlerts":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body["parentBudgetId"] == "dup-budget" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"BUDGET_ALERT_ALREADY_EXISTS","reason":"An alert already exists for this budget"}`))
				return
			}
			emailReq = body
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"alert-email","parentBudgetId":"budget-2","name":"Email Alert","archivedAt":null,"selectedValues":["compute"],"notificationChannel":"EMAIL","slackChannelId":null,"teamsChannelId":null,"emails":["finops@example.com"],"shouldNotifyLineOwners":false,"conditionType":"ACTUAL_SPEND"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/alerts-v2/budgetAlerts/missing":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodDelete && r.URL.Path == "/alerts-v2/budgetAlerts/missing":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())

	slackID := "C999"
	created, err := client.CreateBudgetAlert(context.Background(), BudgetAlertRequest{
		Name:           "Email Alert",
		ParentBudgetID: "budget-2",
		SelectedValues: []string{"compute"},
		Thresholds: []BudgetAlertThresholdInput{
			{SeverityLevel: "WARNING", ConditionType: "ACTUAL_SPEND", Value: 80},
		},
		Notification: BudgetAlertNotificationInput{
			NotificationChannel: "EMAIL",
			SlackChannelID:      &slackID, // must be omitted for EMAIL
			Emails:              []string{"finops@example.com"},
		},
	})
	if err != nil {
		t.Fatalf("expected EMAIL create to succeed, got %v", err)
	}
	if created.ID != "alert-email" {
		t.Fatalf("unexpected id: %q", created.ID)
	}
	notif := emailReq["notification"].(map[string]any)
	if _, exists := notif["slackChannelId"]; exists {
		t.Fatalf("expected slackChannelId omitted for EMAIL")
	}
	if _, exists := notif["teamsChannelId"]; exists {
		t.Fatalf("expected teamsChannelId omitted for EMAIL")
	}

	_, err = client.CreateBudgetAlert(context.Background(), BudgetAlertRequest{
		Name:           "Dup",
		ParentBudgetID: "dup-budget",
		SelectedValues: []string{"compute"},
		Thresholds: []BudgetAlertThresholdInput{
			{SeverityLevel: "RED", ConditionType: "ACTUAL_SPEND", Value: 100},
		},
		Notification: BudgetAlertNotificationInput{
			NotificationChannel: "EMAIL",
			Emails:              []string{"finops@example.com"},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "BUDGET_ALERT_ALREADY_EXISTS") {
		t.Fatalf("expected 409 BUDGET_ALERT_ALREADY_EXISTS error, got %v", err)
	}

	if _, err := client.GetBudgetAlert(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on GetBudgetAlert 404, got %v", err)
	}
	if err := client.DeleteBudgetAlert(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on DeleteBudgetAlert 404, got %v", err)
	}
}
