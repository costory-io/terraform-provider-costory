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
	routeDashboardsBase = "/dashboards"
	// The tags of a dashboard are only written with the route of the app.
	routeDashboardMetadata = "/dashboard-v2/%s/metadata"
)

// DashboardDefinition is the content of a dashboard. The context and the
// widgets keep the JSON names of the API contract.
type DashboardDefinition struct {
	Name             string           `json:"name"`
	Description      string           `json:"description"`
	DashboardContext map[string]any   `json:"dashboardContext"`
	Widgets          []map[string]any `json:"widgets"`
}

// DashboardUnsupported names the settings of a widget that the API cannot write.
type DashboardUnsupported struct {
	WidgetID string   `json:"widgetId"`
	Title    string   `json:"title"`
	Settings []string `json:"settings"`
}

// Dashboard is a dashboard returned by the API.
type Dashboard struct {
	DashboardDefinition
	ID          string
	TagIDs      []string
	Unsupported []DashboardUnsupported
	// Access is nil when the API does not return it.
	Access *ObjectAccess
}

type dashboardCreateAPIRequest struct {
	DashboardDefinition
	TagIDs []string `json:"tagIds,omitempty"`
}

type dashboardAPIResponse struct {
	DashboardDefinition
	ID   string `json:"id"`
	Tags []struct {
		ID string `json:"id"`
	} `json:"tags"`
	Unsupported []DashboardUnsupported `json:"unsupported"`
	Access      *accessSummaryAPI      `json:"access"`
}

// CreateDashboard creates a dashboard via POST /dashboards. The widgets come
// back in the order of the request.
func (c *Client) CreateDashboard(ctx context.Context, definition DashboardDefinition, tagIDs []string) (*Dashboard, error) {
	return c.sendDashboard(ctx, http.MethodPost, routeDashboardsBase,
		dashboardCreateAPIRequest{DashboardDefinition: definition, TagIDs: sortedStringCopy(tagIDs)})
}

// GetDashboard reads a dashboard via GET /dashboards/{id}.
func (c *Client) GetDashboard(ctx context.Context, id string) (*Dashboard, error) {
	return c.sendDashboard(ctx, http.MethodGet, dashboardPath(id), nil)
}

// UpdateDashboard replaces the content of a dashboard via PUT /dashboards/{id}.
// The widgets come back in the order of the request.
func (c *Client) UpdateDashboard(ctx context.Context, id string, definition DashboardDefinition) (*Dashboard, error) {
	return c.sendDashboard(ctx, http.MethodPut, dashboardPath(id), definition)
}

// SetDashboardTags replaces the tags of a dashboard.
func (c *Client) SetDashboardTags(ctx context.Context, id string, tagIDs []string) error {
	payload := map[string][]string{"tagIds": sortedStringCopy(tagIDs)}
	body, statusCode, err := c.doJSON(ctx, http.MethodPatch, fmt.Sprintf(routeDashboardMetadata, url.PathEscape(id)), payload)
	if err != nil {
		return err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return unexpectedStatusError(statusCode, body)
	}
	return nil
}

// DeleteDashboard deletes a dashboard via DELETE /dashboards/{id}.
func (c *Client) DeleteDashboard(ctx context.Context, id string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, dashboardPath(id), nil)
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

func dashboardPath(id string) string {
	return routeDashboardsBase + "/" + url.PathEscape(id)
}

func (c *Client) sendDashboard(ctx context.Context, method, path string, payload any) (*Dashboard, error) {
	body, statusCode, err := c.doJSON(ctx, method, path, payload)
	if err != nil {
		return nil, err
	}
	// A create or an update also answers 404 for a missing scope or tag.
	if statusCode == http.StatusNotFound && method == http.MethodGet {
		return nil, ErrNotFound
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}
	var out dashboardAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode dashboard response: %w", err)
	}
	if out.ID == "" {
		return nil, errors.New("the dashboard response did not include an id")
	}
	dashboard := &Dashboard{
		DashboardDefinition: out.DashboardDefinition,
		ID:                  out.ID,
		TagIDs:              make([]string, len(out.Tags)),
		Unsupported:         out.Unsupported,
		Access:              out.Access.objectAccess(),
	}
	for i, tag := range out.Tags {
		dashboard.TagIDs[i] = tag.ID
	}
	return dashboard, nil
}
