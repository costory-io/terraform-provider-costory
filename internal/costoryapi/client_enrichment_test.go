package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidateEnrichment(t *testing.T) {
	t.Parallel()

	var putCalled bool
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putCalled = true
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
	client := NewClient(server.URL, "test-token", server.Client())
	document := map[string]any{"name": "llm_callers"}

	if err := client.ValidateEnrichment(context.Background(), "llm_callers", document); err != nil {
		t.Fatalf("expected 200 validate, got %v", err)
	}

	status = http.StatusBadRequest
	err := client.ValidateEnrichment(context.Background(), "llm_callers", document)
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusBadRequest || len(statusErr.Errors) != 1 {
		t.Fatalf("expected 400 errors, got %v", err)
	}

	status = http.StatusNotFound
	err = client.ValidateEnrichment(context.Background(), "llm_callers", document)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
	if putCalled {
		t.Fatal("validate must not PUT")
	}
}

func TestPutEnrichmentReturnsOneErrorPerMessage(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/enrichments/namespace" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errors":["priority must be an integer >= 0","name has an empty table suffix"]}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())
	err := client.PutEnrichment(context.Background(), "namespace", map[string]any{"name": "namespace"})
	var statusErr *StatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("expected StatusError, got %v", err)
	}
	if statusErr.Status != http.StatusBadRequest || len(statusErr.Errors) != 2 {
		t.Fatalf("unexpected status error: %+v", statusErr)
	}
}

func TestDeleteMissingEnrichmentIsNotFound(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())
	err := client.DeleteEnrichment(context.Background(), "gone")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestPublishEnrichments(t *testing.T) {
	t.Parallel()

	status := http.StatusOK
	var bodies [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/enrichments/draft/publish" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		bodies = append(bodies, body)
		w.WriteHeader(status)
		switch status {
		case http.StatusOK:
			_, _ = w.Write([]byte(`{"changes":{"added":["b"],"changed":[],"removed":["a"]},"workflowStarted":false,"workflowError":"please wait"}`))
		case http.StatusBadRequest:
			_, _ = w.Write([]byte(`{"errors":["b: cos_unknown is neither a known column nor a target of an earlier group"]}`))
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "test-token", server.Client())

	result, err := client.PublishEnrichments(context.Background(), "")
	if err != nil || result == nil || result.Changes.Added[0] != "b" || result.Changes.Removed[0] != "a" || result.WorkflowError != "please wait" {
		t.Fatalf("unexpected publish result: %+v, %v", result, err)
	}
	if len(bodies[0]) != 0 {
		t.Fatalf("empty window must post no body, got %q", bodies[0])
	}

	status = http.StatusNotFound
	result, err = client.PublishEnrichments(context.Background(), "")
	if err != nil || result != nil {
		t.Fatalf("expected nothing to publish, got %+v, %v", result, err)
	}

	status = http.StatusBadRequest
	_, err = client.PublishEnrichments(context.Background(), "")
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusBadRequest || len(statusErr.Errors) != 1 {
		t.Fatalf("expected the compile error, got %v", err)
	}
}

func TestPublishEnrichmentsSendsRefreshWindow(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/enrichments/draft/publish" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		var got map[string]string
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if got["refreshWindow"] != "last_3_months" || len(got) != 1 {
			t.Fatalf("unexpected body: %v", got)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"changes":{"added":[],"changed":[],"removed":[]},"workflowStarted":true}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())
	result, err := client.PublishEnrichments(context.Background(), "last_3_months")
	if err != nil || result == nil || !result.WorkflowStarted {
		t.Fatalf("unexpected publish result: %+v, %v", result, err)
	}
}

func TestPublishEnrichmentsHistoryBudget(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"HISTORY_REFRESH_LIMIT","message":"All history is used up: 3 of 3 history refreshes","resetsOn":"2026-12-16"}`))
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-token", server.Client())
	_, err := client.PublishEnrichments(context.Background(), "history")
	var statusErr *StatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 StatusError, got %v", err)
	}
	if len(statusErr.Errors) != 1 || statusErr.Errors[0] != "HISTORY_REFRESH_LIMIT: All history is used up: 3 of 3 history refreshes" {
		t.Fatalf("expected HISTORY_REFRESH_LIMIT message, got %+v", statusErr)
	}
}
