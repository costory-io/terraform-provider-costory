package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// The app writes reports with another route, whose payload has IDs and rule
// trees.
const routeReportsBase = "/report-definitions"

// Values of a report destination that do not name a channel or an address.
const (
	ReportDefaultSlackChannel = "__costory_default"
	ReportAllActiveUsers      = "__costory_all_active_users"
	// ReportTeamPrefix comes before the ID of a team.
	ReportTeamPrefix = "__costory_team:"
)

// ReportRecipients are channels of one kind, or addresses.
type ReportRecipients struct {
	DestinationType   string   `json:"destinationType"`
	DestinationValues []string `json:"destinationValues"`
}

// ReportDestination receives the report. ReportContext replaces some settings of
// the report, and is nil when it replaces none.
type ReportDestination struct {
	ReportRecipients
	ReportContext map[string]any `json:"reportContext"`
}

// ReportFilterCopy is a copy of the report with its own filter.
type ReportFilterCopy struct {
	Label         string  `json:"label"`
	ScopeID       *string `json:"scopeId"`
	ConditionsCel *string `json:"conditionsCel"`
	ReportRecipients
}

// ReportSchedule is when a report is sent. Weekday is only for a weekly one.
type ReportSchedule struct {
	Period     string  `json:"period"`
	Weekday    *int64  `json:"weekday"`
	FirstRunAt *string `json:"firstRunAt"`
}

// ReportTeamCopies picks the teams that receive a copy.
type ReportTeamCopies struct {
	Mode    string   `json:"mode"`
	TeamIDs []string `json:"teamIds"`
}

// ReportDefinition is the content of a report. The contexts and the widgets keep
// the JSON names of the API contract.
type ReportDefinition struct {
	Name          string              `json:"name"`
	Description   string              `json:"description"`
	Status        string              `json:"status"`
	Schedule      *ReportSchedule     `json:"schedule"`
	Scout         *string             `json:"scout"`
	ReportContext map[string]any      `json:"reportContext"`
	Widgets       []map[string]any    `json:"widgets"`
	Destinations  []ReportDestination `json:"destinations"`
	TeamCopies    *ReportTeamCopies   `json:"teamCopies"`
	FilterCopies  []ReportFilterCopy  `json:"filterCopies"`
}

// ReportUnsupported names the settings that the API cannot write. Location is the
// element that has them, such as a widget.
type ReportUnsupported struct {
	Location string   `json:"location"`
	Settings []string `json:"settings"`
}

// Report is a report returned by the API.
type Report struct {
	ReportDefinition
	ID          string
	TagIDs      []string
	Unsupported []ReportUnsupported
	// Access is nil when the API does not return it.
	Access *ObjectAccess
}

type reportAPIRequest struct {
	ReportDefinition
	// TagIDs is nil to leave the tags alone.
	TagIDs *[]string `json:"tagIds,omitempty"`
}

type reportAPIResponse struct {
	ReportDefinition
	ID   string `json:"id"`
	Tags []struct {
		ID string `json:"id"`
	} `json:"tags"`
	Unsupported []ReportUnsupported `json:"unsupported"`
	Access      *accessSummaryAPI   `json:"access"`
}

func reportRequest(definition ReportDefinition, tagIDs []string) reportAPIRequest {
	request := reportAPIRequest{ReportDefinition: definition}
	if tagIDs != nil {
		sorted := sortedStringCopy(tagIDs)
		request.TagIDs = &sorted
	}
	return request
}

// CreateReport creates a report via POST /report-definitions. It sends nothing.
// The widgets come back in the order of the request.
func (c *Client) CreateReport(ctx context.Context, definition ReportDefinition, tagIDs []string) (*Report, error) {
	return c.sendReport(ctx, http.MethodPost, routeReportsBase, reportRequest(definition, tagIDs))
}

// GetReport reads a report via GET /report-definitions/{id}. An archived report
// is not found.
func (c *Client) GetReport(ctx context.Context, id string) (*Report, error) {
	return c.sendReport(ctx, http.MethodGet, reportPath(id), nil)
}

// UpdateReport replaces the content of a report via PUT
// /report-definitions/{id}. A nil tagIDs leaves the tags alone. The API finds
// the saved widgets, destinations and copies again, so that they keep their
// history. The widgets come back in the order of the request.
func (c *Client) UpdateReport(ctx context.Context, id string, definition ReportDefinition, tagIDs []string) (*Report, error) {
	return c.sendReport(ctx, http.MethodPut, reportPath(id), reportRequest(definition, tagIDs))
}

// ArchiveReport stops a report via DELETE /report-definitions/{id}.
func (c *Client) ArchiveReport(ctx context.Context, id string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, reportPath(id), nil)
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

func reportPath(id string) string {
	return routeReportsBase + "/" + url.PathEscape(id)
}

func (c *Client) sendReport(ctx context.Context, method, path string, payload any) (*Report, error) {
	body, statusCode, err := c.doJSON(ctx, method, path, payload)
	if err != nil {
		return nil, err
	}
	// A create or an update also answers 404 for a missing scout or tag.
	if statusCode == http.StatusNotFound && method == http.MethodGet {
		return nil, ErrNotFound
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}
	var out reportAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode report response: %w", err)
	}
	if out.ID == "" {
		return nil, errors.New("the report response did not include an id")
	}
	report := &Report{
		ReportDefinition: out.ReportDefinition,
		ID:               out.ID,
		TagIDs:           make([]string, len(out.Tags)),
		Unsupported:      out.Unsupported,
		Access:           out.Access.objectAccess(),
	}
	for i, tag := range out.Tags {
		report.TagIDs[i] = tag.ID
	}
	return report, nil
}
