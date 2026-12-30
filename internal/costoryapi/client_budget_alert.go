package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
)

const routeBudgetAlertsBase = "/alerts-v2/budgetAlerts"

// BudgetAlertThresholdInput is a threshold entry sent when creating or updating a budget alert.
type BudgetAlertThresholdInput struct {
	SeverityLevel string  `json:"severityLevel"`
	ConditionType string  `json:"conditionType"`
	Value         float64 `json:"value"`
}

// BudgetAlertNotificationInput configures where a budget alert sends notifications.
type BudgetAlertNotificationInput struct {
	NotificationChannel    string   `json:"notificationChannel"`
	SlackChannelID         *string  `json:"slackChannelId,omitempty"`
	TeamsChannelID         *string  `json:"teamsChannelId,omitempty"`
	Emails                 []string `json:"emails"`
	ShouldNotifyLineOwners bool     `json:"shouldNotifyLineOwners"`
}

// BudgetAlertRequest is the input used to create or update a budget alert.
type BudgetAlertRequest struct {
	Name           string
	ParentBudgetID string
	SelectedValues []string
	Thresholds     []BudgetAlertThresholdInput
	Notification   BudgetAlertNotificationInput
}

// BudgetAlertThreshold is a threshold entry returned by GET /alerts-v2/budgetAlerts/{id}.
type BudgetAlertThreshold struct {
	ID            string  `json:"id"`
	SeverityLevel string  `json:"severityLevel"`
	ConditionType string  `json:"conditionType"`
	Value         float64 `json:"value"`
}

// BudgetAlert is the normalized budget alert payload returned by the Costory API.
type BudgetAlert struct {
	ID                     string
	ParentBudgetID         string
	Name                   string
	ArchivedAt             *string
	SelectedValues         []string
	NotificationChannel    string
	SlackChannelID         *string
	TeamsChannelID         *string
	Emails                 []string
	ShouldNotifyLineOwners bool
	ConditionType          string
	Thresholds             []BudgetAlertThreshold
}

type budgetAlertAPIRequest struct {
	Name           string                       `json:"name"`
	ParentBudgetID string                       `json:"parentBudgetId"`
	SelectedValues []string                     `json:"selectedValues"`
	Thresholds     []BudgetAlertThresholdInput  `json:"thresholds"`
	Notification   BudgetAlertNotificationInput `json:"notification"`
}

type budgetAlertThresholdAPIResponse struct {
	ID            string  `json:"id"`
	SeverityLevel string  `json:"severityLevel"`
	ConditionType *string `json:"conditionType"`
	Value         float64 `json:"value"`
}

type budgetAlertAPIResponse struct {
	ID                     string                            `json:"id"`
	ParentBudgetID         string                            `json:"parentBudgetId"`
	Name                   string                            `json:"name"`
	ArchivedAt             *string                           `json:"archivedAt"`
	SelectedValues         []string                          `json:"selectedValues"`
	NotificationChannel    string                            `json:"notificationChannel"`
	SlackChannelID         *string                           `json:"slackChannelId"`
	TeamsChannelID         *string                           `json:"teamsChannelId"`
	Emails                 []string                          `json:"emails"`
	ShouldNotifyLineOwners bool                              `json:"shouldNotifyLineOwners"`
	ConditionType          string                            `json:"conditionType"`
	Thresholds             []budgetAlertThresholdAPIResponse `json:"thresholds"`
}

// CreateBudgetAlert creates a budget alert via POST /alerts-v2/budgetAlerts.
func (c *Client) CreateBudgetAlert(ctx context.Context, req BudgetAlertRequest) (*BudgetAlert, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodPost, routeBudgetAlertsBase, req.toAPIRequest())
	if err != nil {
		return nil, err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var out budgetAlertAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode budget alert create response: %w", err)
	}
	normalized := out.toBudgetAlert()
	if normalized.ID == "" {
		return nil, errors.New("create budget alert response did not include id")
	}
	return normalized, nil
}

// GetBudgetAlert fetches a single budget alert via GET /alerts-v2/budgetAlerts/{id}.
func (c *Client) GetBudgetAlert(ctx context.Context, alertID string) (*BudgetAlert, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodGet, budgetAlertPath(alertID), nil)
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if statusCode != http.StatusOK {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var out budgetAlertAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode budget alert response: %w", err)
	}
	normalized := out.toBudgetAlert()
	if normalized.ID == "" {
		normalized.ID = alertID
	}
	return normalized, nil
}

// UpdateBudgetAlert replaces a budget alert via PUT /alerts-v2/budgetAlerts/{id}.
func (c *Client) UpdateBudgetAlert(ctx context.Context, alertID string, req BudgetAlertRequest) (*BudgetAlert, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodPut, budgetAlertPath(alertID), req.toAPIRequest())
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var out budgetAlertAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode budget alert update response: %w", err)
	}
	normalized := out.toBudgetAlert()
	if normalized.ID == "" {
		normalized.ID = alertID
	}
	return normalized, nil
}

// DeleteBudgetAlert hard-deletes a budget alert via DELETE /alerts-v2/budgetAlerts/{id}.
func (c *Client) DeleteBudgetAlert(ctx context.Context, alertID string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, budgetAlertPath(alertID), nil)
	if err != nil {
		return err
	}
	if statusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		return nil
	}
	return unexpectedStatusError(statusCode, body)
}

func budgetAlertPath(alertID string) string {
	return routeBudgetAlertsBase + "/" + url.PathEscape(alertID)
}

func (r BudgetAlertRequest) toAPIRequest() budgetAlertAPIRequest {
	notification := BudgetAlertNotificationInput{
		NotificationChannel:    r.Notification.NotificationChannel,
		Emails:                 sortedStringCopy(r.Notification.Emails),
		ShouldNotifyLineOwners: r.Notification.ShouldNotifyLineOwners,
	}
	switch r.Notification.NotificationChannel {
	case "SLACK":
		notification.SlackChannelID = r.Notification.SlackChannelID
	case "TEAMS":
		notification.TeamsChannelID = r.Notification.TeamsChannelID
	}

	return budgetAlertAPIRequest{
		Name:           r.Name,
		ParentBudgetID: r.ParentBudgetID,
		SelectedValues: sortedStringCopy(r.SelectedValues),
		Thresholds:     sortedAlertThresholdsCopy(r.Thresholds),
		Notification:   notification,
	}
}

func (r budgetAlertAPIResponse) toBudgetAlert() *BudgetAlert {
	selected := r.SelectedValues
	if selected == nil {
		selected = []string{}
	}
	emails := r.Emails
	if emails == nil {
		emails = []string{}
	}
	fallbackCondition := r.ConditionType
	if fallbackCondition == "" {
		fallbackCondition = "ACTUAL_SPEND"
	}

	thresholds := make([]BudgetAlertThreshold, len(r.Thresholds))
	for i, t := range r.Thresholds {
		cond := fallbackCondition
		if t.ConditionType != nil && *t.ConditionType != "" {
			cond = *t.ConditionType
		}
		thresholds[i] = BudgetAlertThreshold{
			ID:            t.ID,
			SeverityLevel: t.SeverityLevel,
			ConditionType: cond,
			Value:         t.Value,
		}
	}

	return &BudgetAlert{
		ID:                     r.ID,
		ParentBudgetID:         r.ParentBudgetID,
		Name:                   r.Name,
		ArchivedAt:             r.ArchivedAt,
		SelectedValues:         selected,
		NotificationChannel:    r.NotificationChannel,
		SlackChannelID:         r.SlackChannelID,
		TeamsChannelID:         r.TeamsChannelID,
		Emails:                 emails,
		ShouldNotifyLineOwners: r.ShouldNotifyLineOwners,
		ConditionType:          r.ConditionType,
		Thresholds:             thresholds,
	}
}

func alertSeverityRank(severity string) int {
	switch severity {
	case "RED":
		return 3
	case "WARNING":
		return 2
	case "INFO":
		return 1
	default:
		return 0
	}
}

func sortedAlertThresholdsCopy(thresholds []BudgetAlertThresholdInput) []BudgetAlertThresholdInput {
	if len(thresholds) == 0 {
		return []BudgetAlertThresholdInput{}
	}
	out := append([]BudgetAlertThresholdInput(nil), thresholds...)
	sort.Slice(out, func(i, j int) bool {
		ri, rj := alertSeverityRank(out[i].SeverityLevel), alertSeverityRank(out[j].SeverityLevel)
		if ri != rj {
			return ri > rj
		}
		if out[i].ConditionType != out[j].ConditionType {
			return out[i].ConditionType < out[j].ConditionType
		}
		return out[i].Value > out[j].Value
	})
	return out
}
