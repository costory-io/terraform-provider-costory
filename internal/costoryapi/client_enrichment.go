package costoryapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// StatusError is an API failure that carries the `errors` array.
type StatusError struct {
	Status int
	// Code is the error code of the API, when it sends one.
	Code   string
	Errors []string
}

func (e *StatusError) Error() string {
	if len(e.Errors) == 0 {
		return fmt.Sprintf("unexpected status code %d", e.Status)
	}
	return strings.Join(e.Errors, "\n")
}

// Is matches ErrNotFound when the API says that the object does not exist.
func (e *StatusError) Is(target error) bool {
	return target == ErrNotFound && e.Status == http.StatusNotFound && e.Code == "NOT_FOUND"
}

// ValidateEnrichment runs the same parse and integration checks as PutEnrichment
// without writing a draft. ErrNotFound when the backend has no validate route.
func (c *Client) ValidateEnrichment(ctx context.Context, name string, document map[string]any) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodPost, enrichmentPath(name)+"/validate", document)
	if err != nil {
		return err
	}
	if statusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		return nil
	}
	return statusError(statusCode, body)
}

// PutEnrichment stores one enrichment document as a draft. Nothing is live
// until PublishEnrichments.
func (c *Client) PutEnrichment(ctx context.Context, name string, document map[string]any) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodPut, enrichmentPath(name), document)
	if err != nil {
		return err
	}
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		c.savedEnrichments.Store(name, true)
		return nil
	}
	return statusError(statusCode, body)
}

// EnrichmentSaved tells whether this client saved the enrichment since its last
// publish, so that a waiting draft is its own and not the one of someone else.
func (c *Client) EnrichmentSaved(name string) bool {
	_, saved := c.savedEnrichments.Load(name)
	return saved
}

// GetEnrichment reads one live enrichment document.
func (c *Client) GetEnrichment(ctx context.Context, name string) (map[string]any, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodGet, enrichmentPath(name), nil)
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if statusCode != http.StatusOK {
		return nil, statusError(statusCode, body)
	}
	var document map[string]any
	if err := json.Unmarshal(body, &document); err != nil {
		return nil, fmt.Errorf("decode enrichment: %w", err)
	}
	return document, nil
}

// DeleteEnrichment drafts the removal of a live enrichment document, or drops
// the draft of one that is not live. ErrNotFound when there is neither.
func (c *Client) DeleteEnrichment(ctx context.Context, name string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, enrichmentPath(name), nil)
	if err != nil {
		return err
	}
	if statusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if statusCode == http.StatusNoContent || statusCode == http.StatusOK {
		return nil
	}
	return statusError(statusCode, body)
}

// EnrichmentChanges lists enrichment names by change.
type EnrichmentChanges struct {
	Added   []string `json:"added"`
	Changed []string `json:"changed"`
	Removed []string `json:"removed"`
}

// EnrichmentPublishResult is the answer of a publish.
type EnrichmentPublishResult struct {
	Changes         EnrichmentChanges `json:"changes"`
	WorkflowStarted bool              `json:"workflowStarted"`
	WorkflowError   string            `json:"workflowError,omitempty"`
}

type enrichmentPublishRequest struct {
	RefreshWindow string   `json:"refreshWindow,omitempty"`
	Names         []string `json:"names"`
}

// PublishEnrichments compiles the live set with the drafts of names applied and
// makes it live in one transaction, then starts the billing update. An API that
// does not know names publishes every draft. An empty refreshWindow is left out,
// so the API refreshes the current month. It returns nil when there is no draft.
// A set that does not compile is a StatusError (400), drafts that changed while
// publishing are a StatusError (409).
func (c *Client) PublishEnrichments(ctx context.Context, refreshWindow string, names []string) (*EnrichmentPublishResult, error) {
	request := enrichmentPublishRequest{RefreshWindow: refreshWindow, Names: sortedStringCopy(names)}
	body, statusCode, err := c.doJSON(ctx, http.MethodPost, "/enrichments/draft/publish", request)
	if err != nil {
		return nil, err
	}
	if statusCode != http.StatusOK && statusCode != http.StatusNotFound {
		return nil, statusError(statusCode, body)
	}
	for _, name := range names {
		c.savedEnrichments.Delete(name)
	}
	if statusCode == http.StatusNotFound {
		return nil, nil
	}
	var result EnrichmentPublishResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode enrichment publish: %w", err)
	}
	return &result, nil
}

func enrichmentPath(name string) string {
	return "/enrichments/" + url.PathEscape(name)
}

func statusError(statusCode int, body []byte) error {
	var payload struct {
		Errors  []string `json:"errors"`
		Error   string   `json:"error"`
		Message string   `json:"message"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		if len(payload.Errors) > 0 {
			return &StatusError{Status: statusCode, Code: payload.Error, Errors: payload.Errors}
		}
		if payload.Error != "" {
			message := payload.Error
			if m := strings.TrimSpace(payload.Message); m != "" {
				message = message + ": " + m
			}
			return &StatusError{Status: statusCode, Code: payload.Error, Errors: []string{message}}
		}
	}
	return unexpectedStatusError(statusCode, body)
}
