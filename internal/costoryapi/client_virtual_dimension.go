package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

const (
	routeVirtualDimensionsBase     = "/virtual-dimension-definitions"
	routeVirtualDimensionsValidate = routeVirtualDimensionsBase + "/validate"
	routeVirtualDimensionsPublish  = routeVirtualDimensionsBase + "/publish"
)

// Error codes of the virtual dimension routes.
const (
	VirtualDimensionNameExists    = "VIRTUAL_DIMENSION_NAME_EXISTS"
	VirtualDimensionDraftConflict = "VIRTUAL_DIMENSION_DRAFT_CONFLICT"
	VirtualDimensionInUse         = "VIRTUAL_DIMENSION_IN_USE"
	VirtualDimensionNotExportable = "VIRTUAL_DIMENSION_NOT_EXPORTABLE"
)

// ErrVirtualDimensionsUnsupported is returned when the API has no virtual
// dimension routes. It is not ErrNotFound: nothing was deleted.
var ErrVirtualDimensionsUnsupported = errors.New(
	"this Costory API has no routes for virtual dimensions in Terraform. Check base_url, or wait for the next Costory release and apply again")

// VirtualDimensionLive is the published version of a dimension.
type VirtualDimensionLive struct {
	DefinitionHash string `json:"definitionHash"`
}

// VirtualDimensionDraft is the pending draft of a dimension.
type VirtualDimensionDraft struct {
	DefinitionHash string `json:"definitionHash"`
	// ContentSHA256 is nil when the app wrote the draft.
	ContentSHA256 *string `json:"contentSha256"`
}

// VirtualDimension is a dimension returned by the API.
type VirtualDimension struct {
	ID     string                 `json:"id"`
	Column string                 `json:"column"`
	TagIDs []string               `json:"tagIds"`
	Live   *VirtualDimensionLive  `json:"live"`
	Draft  *VirtualDimensionDraft `json:"draft"`
	// YAML is only set by GetVirtualDimension.
	YAML string `json:"yaml"`
	// DefinitionHash is only set by a write: the hash of what was sent.
	DefinitionHash string `json:"definitionHash"`
}

// VirtualDimensionWrite is one document to save as a draft.
type VirtualDimensionWrite struct {
	Document      map[string]any `json:"document"`
	ContentSHA256 string         `json:"contentSha256"`
	// TagIDs is nil to keep the tags.
	TagIDs *[]string `json:"tagIds,omitempty"`
}

// VirtualDimensionPublishRequest names the drafts to publish.
type VirtualDimensionPublishRequest struct {
	// Dimensions maps a column to the SHA-256 of the file saved as its draft.
	Dimensions    map[string]string `json:"dimensions"`
	RefreshWindow string            `json:"refreshWindow,omitempty"`
}

// RefreshOutcome says what a publish recomputes.
type RefreshOutcome struct {
	Requested string `json:"requested"`
	// Window is nil when nothing started.
	Window           *string `json:"window"`
	DowngradedFrom   string  `json:"downgradedFrom"`
	NotStartedReason string  `json:"notStartedReason"`
}

// VirtualDimensionPublishResult is the answer of a publish.
type VirtualDimensionPublishResult struct {
	// Skipped lists the columns whose pending draft was written in the app.
	Skipped []string `json:"skipped"`
	// Unpublished lists the drafts that stay drafts. The others are live.
	Unpublished []UnpublishedVirtualDimension `json:"unpublished"`
	// DefinitionHashes maps each requested column to the hash of what is live.
	DefinitionHashes map[string]string `json:"definitionHashes"`
	// Refresh is nil when nothing was published.
	Refresh *RefreshOutcome `json:"refresh"`
}

// UnpublishedVirtualDimension says why a draft was not published.
type UnpublishedVirtualDimension struct {
	Column string   `json:"column"`
	Errors []string `json:"errors"`
}

type virtualDimensionValidateRequest struct {
	Column   string         `json:"column,omitempty"`
	Document map[string]any `json:"document"`
}

type virtualDimensionValidateResponse struct {
	UnknownColumns []string `json:"unknownColumns"`
}

// ValidateVirtualDimension checks a document without writing it. The column is
// empty for a new dimension. It returns the columns that do not exist yet.
func (c *Client) ValidateVirtualDimension(ctx context.Context, column string, document map[string]any) ([]string, error) {
	out, err := sendVirtualDimension[virtualDimensionValidateResponse](ctx, c, http.MethodPost, routeVirtualDimensionsValidate,
		virtualDimensionValidateRequest{Column: column, Document: document})
	return out.UnknownColumns, err
}

// ListVirtualDimensions returns every dimension of the organization.
func (c *Client) ListVirtualDimensions(ctx context.Context) ([]VirtualDimension, error) {
	return sendVirtualDimension[[]VirtualDimension](ctx, c, http.MethodGet, routeVirtualDimensionsBase, nil)
}

// GetVirtualDimension reads a dimension by column or ID, with its YAML.
func (c *Client) GetVirtualDimension(ctx context.Context, columnOrID string) (VirtualDimension, error) {
	return sendVirtualDimension[VirtualDimension](ctx, c, http.MethodGet, virtualDimensionPath(columnOrID), nil)
}

// CreateVirtualDimension saves a new dimension as a draft. Nothing is live until
// PublishVirtualDimensions.
func (c *Client) CreateVirtualDimension(ctx context.Context, write VirtualDimensionWrite) (VirtualDimension, error) {
	return sendVirtualDimension[VirtualDimension](ctx, c, http.MethodPost, routeVirtualDimensionsBase, write)
}

// UpdateVirtualDimension saves the draft of a dimension. The tags apply at once.
func (c *Client) UpdateVirtualDimension(ctx context.Context, column string, write VirtualDimensionWrite) (VirtualDimension, error) {
	return sendVirtualDimension[VirtualDimension](ctx, c, http.MethodPut, virtualDimensionPath(column), write)
}

// DeleteVirtualDimension deletes a dimension and its draft.
func (c *Client) DeleteVirtualDimension(ctx context.Context, column string) error {
	_, err := sendVirtualDimension[struct{}](ctx, c, http.MethodDelete, virtualDimensionPath(column), nil)
	return err
}

// PublishVirtualDimensions makes the valid drafts live. The others come back in
// Unpublished, which is not an error here.
func (c *Client) PublishVirtualDimensions(ctx context.Context, request VirtualDimensionPublishRequest) (VirtualDimensionPublishResult, error) {
	return sendVirtualDimension[VirtualDimensionPublishResult](ctx, c, http.MethodPost, routeVirtualDimensionsPublish, request)
}

func virtualDimensionPath(columnOrID string) string {
	return routeVirtualDimensionsBase + "/" + url.PathEscape(columnOrID)
}

func sendVirtualDimension[Response any](ctx context.Context, c *Client, method, path string, payload any) (Response, error) {
	var out Response
	body, statusCode, err := c.doJSON(ctx, method, path, payload)
	if err != nil {
		return out, err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		err := statusError(statusCode, body)
		// These routes always send a code. Without one the route does not exist.
		var statusErr *StatusError
		if statusCode == http.StatusNotFound && !errors.As(err, &statusErr) {
			return out, ErrVirtualDimensionsUnsupported
		}
		return out, err
	}
	if statusCode == http.StatusNoContent {
		return out, nil
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, fmt.Errorf("decode the virtual dimension response: %w", err)
	}
	return out, nil
}
