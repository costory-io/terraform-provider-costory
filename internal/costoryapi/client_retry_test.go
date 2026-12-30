package costoryapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDoJSONRetriesRateLimitedRequests(t *testing.T) {
	for _, test := range []struct {
		name, retryAfter string
		wantCalls        int
		wantStatus       int
	}{
		{"waits then succeeds", "0", 2, http.StatusOK},
		{"no Retry-After", "", 1, http.StatusTooManyRequests},
		{"longer than a minute", "3600", 1, http.StatusTooManyRequests},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls > 1 {
					return
				}
				if test.retryAfter != "" {
					w.Header().Set("Retry-After", test.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer server.Close()

			client := NewClient(server.URL, "tok", server.Client())
			_, status, err := client.doJSON(context.Background(), http.MethodPost, "/budgets", map[string]string{})
			if err != nil {
				t.Fatal(err)
			}
			if status != test.wantStatus || calls != test.wantCalls {
				t.Fatalf("got status %d after %d calls, want %d after %d", status, calls, test.wantStatus, test.wantCalls)
			}
		})
	}
}
