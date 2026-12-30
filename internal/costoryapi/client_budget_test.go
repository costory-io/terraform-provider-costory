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

func TestClientBudgetCRUDAndDeterministicSorting(t *testing.T) {
	t.Parallel()

	var (
		createCalls        int
		getCalls           int
		updateCalls        int
		deleteVersionCalls int
		deleteBudgetCalls  int
	)

	ownerEmail := "ada@example.com"
	ownerID := "user-2"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/budgets":
			createCalls++
			var raw map[string]any
			if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
				t.Fatalf("decode create body: %v", err)
			}
			if got, ok := raw["month"]; !ok || got != float64(0) {
				t.Fatalf("expected 0-based month=0 in payload, got %#v", raw["month"])
			}
			if raw["year"] != float64(2027) {
				t.Fatalf("expected year=2027, got %#v", raw["year"])
			}
			if createCalls == 1 {
				if _, exists := raw["parentBudgetId"]; exists {
					t.Fatalf("expected parentBudgetId to be omitted on initial create, got %#v", raw["parentBudgetId"])
				}
			} else if raw["parentBudgetId"] != "budget-1" {
				t.Fatalf("expected parentBudgetId=budget-1 on second version create, got %#v", raw["parentBudgetId"])
			}

			excluded := raw["excludedValues"].([]any)
			if !reflect.DeepEqual(excluded, []any{"Shared", "Unlabelled"}) {
				t.Fatalf("expected sorted excludedValues, got %#v", excluded)
			}
			lines := raw["lines"].([]any)
			if len(lines) != 2 ||
				lines[0].(map[string]any)["value"] != "compute" ||
				lines[1].(map[string]any)["value"] != "storage" {
				t.Fatalf("expected lines sorted by value, got %#v", lines)
			}

			versionID := "ver-1"
			if createCalls == 2 {
				versionID = "ver-2"
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"parentBudgetId": "budget-1",
				"versionId": "` + versionID + `",
				"name": "Platform 2027",
				"versionName": "Initial",
				"status": "VALIDATED",
				"groupBy": "budget_line",
				"costType": "cost",
				"year": 2027,
				"startMonth": 0,
				"currency": "EUR",
				"excludedValues": ["Shared", "Unlabelled"]
			}`))

		case r.Method == http.MethodGet && r.URL.Path == "/budgets/budget-1":
			getCalls++
			if got := r.URL.Query().Get("includeFormData"); got != "false" {
				t.Fatalf("expected includeFormData=false, got %q", got)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"versions": [
					{
						"parentBudgetId": "budget-1",
						"versionId": "ver-2",
						"name": "Platform 2027",
						"versionName": "Q2 Revision",
						"status": "DRAFT",
						"groupBy": "",
						"virtualDimension": { "bqName": "budget_line" },
						"costType": "cost",
						"year": 2027,
						"startMonth": 0,
						"currency": "EUR",
						"excludedValues": ["Shared", "Unlabelled"],
						"lines": [
							{
								"id": "line-1",
								"value": "compute",
								"allocations": [100,100,100,100,100,100,100,100,100,100,100,100],
								"ownerId": "user-1",
								"owner": { "id": "user-1", "emailId": "ada@example.com" }
							}
						]
					}
				]
			}`))

		case r.Method == http.MethodPut && r.URL.Path == "/budgets/budget-1/versions/ver-1":
			updateCalls++
			var payload budgetVersionUpdateAPIRequest
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode update body: %v", err)
			}
			if !reflect.DeepEqual(payload.ExcludedValues, []string{"Alpha", "Beta"}) {
				t.Fatalf("expected sorted excludedValues on update, got %#v", payload.ExcludedValues)
			}
			if len(payload.Lines) != 2 || payload.Lines[0].Value != "a-line" || payload.Lines[1].Value != "z-line" {
				t.Fatalf("expected sorted lines on update, got %#v", payload.Lines)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"parentBudgetId": "budget-1",
				"versionId": "ver-1",
				"name": "Platform 2027",
				"versionName": "Initial",
				"status": "VALIDATED",
				"groupBy": "budget_line",
				"costType": "cost",
				"year": 2027,
				"startMonth": 0,
				"currency": "EUR",
				"excludedValues": ["Alpha", "Beta"],
				"unchanged": true
			}`))

		case r.Method == http.MethodDelete && r.URL.Path == "/budgets/budget-1/versions/ver-2":
			deleteVersionCalls++
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodDelete && r.URL.Path == "/budgets/budget-1":
			deleteBudgetCalls++
			w.WriteHeader(http.StatusNoContent)

		default:
			t.Fatalf("unexpected request: %s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())

	alloc := []int64{100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100}
	created, err := client.CreateBudgetVersion(context.Background(), BudgetVersionCreateRequest{
		Name:           "Platform 2027",
		VersionName:    "Initial",
		Status:         "VALIDATED",
		GroupBy:        "budget_line",
		Year:           2027,
		Month:          0,
		Currency:       "EUR",
		CostType:       "cost",
		ExcludedValues: []string{"Unlabelled", "Shared"},
		Lines: []BudgetLineInput{
			{Value: "storage", Allocations: alloc, OwnerID: &ownerID},
			{Value: "compute", Allocations: alloc, OwnerEmail: &ownerEmail},
		},
	})
	if err != nil {
		t.Fatalf("CreateBudgetVersion failed: %v", err)
	}
	if created.ParentBudgetID != "budget-1" || created.VersionID != "ver-1" {
		t.Fatalf("unexpected created response: %+v", created)
	}

	second, err := client.CreateBudgetVersion(context.Background(), BudgetVersionCreateRequest{
		ParentBudgetID: "budget-1",
		Name:           "Platform 2027",
		VersionName:    "Q2 Revision",
		Status:         "DRAFT",
		GroupBy:        "budget_line",
		Year:           2027,
		Month:          0,
		Currency:       "EUR",
		CostType:       "cost",
		ExcludedValues: []string{"Unlabelled", "Shared"},
		Lines: []BudgetLineInput{
			{Value: "storage", Allocations: alloc},
			{Value: "compute", Allocations: alloc},
		},
	})
	if err != nil {
		t.Fatalf("second CreateBudgetVersion failed: %v", err)
	}
	if second.VersionID != "ver-2" {
		t.Fatalf("unexpected second version id: %q", second.VersionID)
	}

	detail, err := client.GetBudget(context.Background(), "budget-1")
	if err != nil {
		t.Fatalf("GetBudget failed: %v", err)
	}
	if len(detail.Versions) != 1 {
		t.Fatalf("expected 1 version, got %d", len(detail.Versions))
	}
	if detail.Versions[0].GroupBy != "budget_line" {
		t.Fatalf("expected groupBy fallback to virtualDimension.bqName, got %q", detail.Versions[0].GroupBy)
	}
	if detail.Versions[0].Lines[0].Owner == nil || detail.Versions[0].Lines[0].Owner.EmailID != "ada@example.com" {
		t.Fatalf("unexpected line owner: %+v", detail.Versions[0].Lines[0].Owner)
	}

	updated, err := client.UpdateBudgetVersion(context.Background(), "budget-1", "ver-1", BudgetVersionUpdateRequest{
		Name:           "Platform 2027",
		VersionName:    "Initial",
		Status:         "VALIDATED",
		GroupBy:        "budget_line",
		CostType:       "cost",
		ExcludedValues: []string{"Beta", "Alpha"},
		Lines: []BudgetLineInput{
			{Value: "z-line", Allocations: alloc},
			{Value: "a-line", Allocations: alloc},
		},
	})
	if err != nil {
		t.Fatalf("UpdateBudgetVersion failed: %v", err)
	}
	if !updated.Unchanged {
		t.Fatalf("expected unchanged=true")
	}

	if err := client.DeleteBudgetVersion(context.Background(), "budget-1", "ver-2"); err != nil {
		t.Fatalf("DeleteBudgetVersion failed: %v", err)
	}
	if err := client.DeleteBudget(context.Background(), "budget-1"); err != nil {
		t.Fatalf("DeleteBudget failed: %v", err)
	}

	if createCalls != 2 || getCalls != 1 || updateCalls != 1 || deleteVersionCalls != 1 || deleteBudgetCalls != 1 {
		t.Fatalf("unexpected call counts: create=%d get=%d update=%d delVer=%d delBudget=%d",
			createCalls, getCalls, updateCalls, deleteVersionCalls, deleteBudgetCalls)
	}
}

func TestClientBudgetNotFoundAndConflict(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/budgets/missing-404":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet && r.URL.Path == "/budgets/missing-empty":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"versions":[]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/budgets/missing-404":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodDelete && r.URL.Path == "/budgets/missing-404/versions/ver-1":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodDelete && r.URL.Path == "/budgets/with-alert":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"BUDGET_HAS_ALERTS","reason":"Budget cannot be deleted while attached to alert(s): Platform Burn Alert"}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())

	if _, err := client.GetBudget(context.Background(), "missing-404"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on 404, got %v", err)
	}
	if _, err := client.GetBudget(context.Background(), "missing-empty"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on 200 with empty versions, got %v", err)
	}
	if err := client.DeleteBudget(context.Background(), "missing-404"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on DeleteBudget 404, got %v", err)
	}
	if err := client.DeleteBudgetVersion(context.Background(), "missing-404", "ver-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on DeleteBudgetVersion 404, got %v", err)
	}

	err := client.DeleteBudget(context.Background(), "with-alert")
	if err == nil {
		t.Fatal("expected 409 error, got nil")
	}
	if !strings.Contains(err.Error(), "BUDGET_HAS_ALERTS") || !strings.Contains(err.Error(), "Platform Burn Alert") {
		t.Fatalf("expected 409 error to preserve alert names, got: %v", err)
	}
}

func TestClientBudgetAllowsLargeResponseBody(t *testing.T) {
	t.Parallel()

	// Build a > 1 MB JSON payload (under 12 MB) to verify the /budgets limit raise (D13).
	var b strings.Builder
	b.WriteString(`{"versions":[{"parentBudgetId":"big","versionId":"v1","name":"Large Budget","versionName":"Initial","status":"VALIDATED","groupBy":"budget_line","costType":"cost","year":2027,"startMonth":0,"currency":"USD","excludedValues":[],"lines":[`)
	padding := strings.Repeat("a", 2500)
	for i := range 500 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"id":"l","value":"`)
		b.WriteString(padding)
		b.WriteString(`","allocations":[1,2,3,4,5,6,7,8,9,10,11,12],"ownerId":null,"owner":null}`)
	}
	b.WriteString(`]}]}`)
	payload := b.String()
	if len(payload) <= maxResponseBodyBytes {
		t.Fatalf("test fixture must exceed 1 MB, got %d bytes", len(payload))
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())
	detail, err := client.GetBudget(context.Background(), "big")
	if err != nil {
		t.Fatalf("expected >1 MB /budgets response to succeed, got: %v", err)
	}
	if len(detail.Versions) != 1 || len(detail.Versions[0].Lines) != 500 {
		t.Fatalf("unexpected decoded versions/lines: %d", len(detail.Versions))
	}
}
