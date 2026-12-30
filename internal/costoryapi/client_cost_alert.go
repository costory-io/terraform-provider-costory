package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

const routeCostAlertsBase = "/cost-alerts"

// CostAlertDefinition is the content of a cost alert. The series and the dedup
// keep the JSON names of the API contract.
type CostAlertDefinition struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	ScopeID     *string          `json:"scopeId"`
	Queries     []map[string]any `json:"queries"`
	Condition   string           `json:"condition"`
	// Dedup is nil when the alert notifies each time it fires.
	Dedup               map[string]any `json:"dedup"`
	NotificationChannel string         `json:"notificationChannel"`
	// Only the destination of the channel is set.
	SlackChannelID string   `json:"slackChannelId,omitempty"`
	TeamsChannelID string   `json:"teamsChannelId,omitempty"`
	Emails         []string `json:"emails,omitempty"`
}

// CostAlert is a cost alert returned by the API.
type CostAlert struct {
	CostAlertDefinition
	ID     string
	TagIDs []string
	// Unsupported names the settings that the API cannot write.
	Unsupported []string
	// Access is nil when the API does not return it.
	Access *ObjectAccess
}

type costAlertAPIRequest struct {
	CostAlertDefinition
	// TagIDs is nil to leave the tags alone.
	TagIDs *[]string `json:"tagIds,omitempty"`
}

type costAlertAPIResponse struct {
	CostAlertDefinition
	ID   string `json:"id"`
	Tags []struct {
		ID string `json:"id"`
	} `json:"tags"`
	Unsupported []string          `json:"unsupported"`
	Access      *accessSummaryAPI `json:"access"`
}

// CreateCostAlert creates a cost alert via POST /cost-alerts. A nil tagIDs
// leaves the tags alone.
func (c *Client) CreateCostAlert(ctx context.Context, definition CostAlertDefinition, tagIDs *[]string) (*CostAlert, error) {
	return c.sendCostAlert(ctx, http.MethodPost, routeCostAlertsBase, costAlertRequest(definition, tagIDs))
}

// GetCostAlert reads a cost alert via GET /cost-alerts/{id}. An archived alert
// is not found.
func (c *Client) GetCostAlert(ctx context.Context, id string) (*CostAlert, error) {
	return c.sendCostAlert(ctx, http.MethodGet, costAlertPath(id), nil)
}

// UpdateCostAlert replaces the content of a cost alert via
// PUT /cost-alerts/{id}. A nil tagIDs leaves the tags alone.
func (c *Client) UpdateCostAlert(ctx context.Context, id string, definition CostAlertDefinition, tagIDs *[]string) (*CostAlert, error) {
	return c.sendCostAlert(ctx, http.MethodPut, costAlertPath(id), costAlertRequest(definition, tagIDs))
}

// ArchiveCostAlert archives a cost alert via DELETE /cost-alerts/{id}.
func (c *Client) ArchiveCostAlert(ctx context.Context, id string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, costAlertPath(id), nil)
	if err != nil {
		return err
	}
	if statusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return unexpectedStatusError(statusCode, body)
	}
	return nil
}

func costAlertPath(id string) string {
	return routeCostAlertsBase + "/" + url.PathEscape(id)
}

func costAlertRequest(definition CostAlertDefinition, tagIDs *[]string) costAlertAPIRequest {
	request := costAlertAPIRequest{CostAlertDefinition: definition}
	if tagIDs != nil {
		sorted := append([]string{}, sortedStringCopy(*tagIDs)...)
		request.TagIDs = &sorted
	}
	return request
}

func (c *Client) sendCostAlert(ctx context.Context, method, path string, payload any) (*CostAlert, error) {
	body, statusCode, err := c.doJSON(ctx, method, path, payload)
	if err != nil {
		return nil, err
	}
	// A create or an update also answers 404 for a missing tag.
	if statusCode == http.StatusNotFound && method == http.MethodGet {
		return nil, ErrNotFound
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}
	var out costAlertAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode cost alert response: %w", err)
	}
	if out.ID == "" {
		return nil, errors.New("the cost alert response did not include an id")
	}
	alert := &CostAlert{
		CostAlertDefinition: out.CostAlertDefinition,
		ID:                  out.ID,
		TagIDs:              make([]string, len(out.Tags)),
		Unsupported:         out.Unsupported,
		Access:              out.Access.objectAccess(),
	}
	for i, tag := range out.Tags {
		alert.TagIDs[i] = tag.ID
	}
	return alert, nil
}
