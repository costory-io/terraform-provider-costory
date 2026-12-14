package enrichment

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
)

const planYAML = `
name: llm_callers
keyField: cos_service_name
priority: 1
targetColumns:
  - { name: caller, mode: replace }
entries:
  - key: shared
    then: { caller: llm }
`

func TestValidateDocumentAtPlan(t *testing.T) {
	t.Parallel()

	if err := validateDocumentAtPlan(context.Background(), nil, "llm_callers", []byte(planYAML)); err != nil {
		t.Fatalf("unconfigured client should skip, got %v", err)
	}

	var putCount int
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putCount++
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/enrichments/llm_callers/validate" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		if status == http.StatusBadRequest {
			_, _ = w.Write([]byte(`{"errors":["metric uses table; this source needs metricName. Did you mean metricName?"]}`))
		}
	}))
	defer server.Close()
	client := costoryapi.NewClient(server.URL, "test-token", server.Client())

	if err := validateDocumentAtPlan(context.Background(), client, "llm_callers", []byte(planYAML)); err != nil {
		t.Fatalf("200 validate should succeed, got %v", err)
	}

	status = http.StatusBadRequest
	err := validateDocumentAtPlan(context.Background(), client, "llm_callers", []byte(planYAML))
	var statusErr *costoryapi.StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400, got %v", err)
	}

	status = http.StatusNotFound
	if err := validateDocumentAtPlan(context.Background(), client, "llm_callers", []byte(planYAML)); err != nil {
		t.Fatalf("404 should skip, got %v", err)
	}

	putOnly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putCount++
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer putOnly.Close()
	oldClient := costoryapi.NewClient(putOnly.URL, "test-token", putOnly.Client())
	if err := validateDocumentAtPlan(context.Background(), oldClient, "llm_callers", []byte(planYAML)); err != nil {
		t.Fatalf("PUT-only backend should skip, got %v", err)
	}
	if putCount != 0 {
		t.Fatalf("plan must not PUT, called %d times", putCount)
	}
}
