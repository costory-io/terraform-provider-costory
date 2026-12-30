package costoryapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestVirtualDimensionNotFoundIsNotAMissingRoute(t *testing.T) {
	t.Parallel()

	body := `{"error":"NOT_FOUND","errors":["The virtual dimension \"virtual_a\" does not exist."]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	client := NewClient(server.URL, "test-token", server.Client())

	_, err := client.GetVirtualDimension(context.Background(), "virtual_a")
	if !errors.Is(err, ErrNotFound) || errors.Is(err, ErrVirtualDimensionsUnsupported) {
		t.Fatalf("expected not found, got %v", err)
	}
	body = "<pre>Cannot GET /virtual-dimension-definitions/virtual_a</pre>"
	_, err = client.GetVirtualDimension(context.Background(), "virtual_a")
	if !errors.Is(err, ErrVirtualDimensionsUnsupported) || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected an API without these routes, got %v", err)
	}
}

func TestVirtualDimensionWriteBody(t *testing.T) {
	t.Parallel()

	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(raw)
		_, _ = w.Write([]byte(`{"id":"1","column":"virtual_a","tagIds":[],"live":null,"draft":null,"definitionHash":"h","unknownColumns":[]}`))
	}))
	defer server.Close()
	client := NewClient(server.URL, "test-token", server.Client())

	write := VirtualDimensionWrite{Document: map[string]any{"name": "a"}, ContentSHA256: "s"}
	saved, err := client.CreateVirtualDimension(context.Background(), write)
	if err != nil || saved.DefinitionHash != "h" {
		t.Fatalf("unexpected answer: %+v, %v", saved, err)
	}
	if want := `POST /virtual-dimension-definitions {"document":{"name":"a"},"contentSha256":"s"}`; got != want {
		t.Fatalf("request = %s, want %s", got, want)
	}
	// An empty list removes the tags, a missing one keeps them.
	write.TagIDs = &[]string{}
	if _, err := client.UpdateVirtualDimension(context.Background(), "virtual_a", write); err != nil {
		t.Fatal(err)
	}
	if want := `PUT /virtual-dimension-definitions/virtual_a {"document":{"name":"a"},"contentSha256":"s","tagIds":[]}`; got != want {
		t.Fatalf("request = %s, want %s", got, want)
	}
}
