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

const routeBudgetsBase = "/budgets"

// BudgetLineInput is a single budget line sent to create or update a budget version.
type BudgetLineInput struct {
	Value       string  `json:"value"`
	Allocations []int64 `json:"allocations"`
	OwnerID     *string `json:"ownerId,omitempty"`
	OwnerEmail  *string `json:"ownerEmail,omitempty"`
}

// BudgetVersionCreateRequest is the input used to create a budget family or add a version.
type BudgetVersionCreateRequest struct {
	ParentBudgetID string
	Name           string
	VersionName    string
	Status         string
	GroupBy        string
	Year           int
	Month          int
	Currency       string
	CostType       string
	ExcludedValues []string
	// FilterCel is the cost filter as CEL. Empty means no filter.
	FilterCel string
	// TagIDs are the budget's tags. Nil leaves them to the API: none on a new
	// budget, the budget's current tags on a new version.
	TagIDs []string
	Lines  []BudgetLineInput
}

// BudgetVersionUpdateRequest is the input used to replace a single budget version.
type BudgetVersionUpdateRequest struct {
	Name           string
	VersionName    string
	Status         string
	GroupBy        string
	CostType       string
	ExcludedValues []string
	// FilterCel is the cost filter as CEL. Empty removes the filter.
	FilterCel string
	Lines     []BudgetLineInput
}

// BudgetVersionWriteResponse is the scalar payload returned by POST /budgets and PUT /budgets/{id}/versions/{versionId}.
type BudgetVersionWriteResponse struct {
	ParentBudgetID     string   `json:"parentBudgetId"`
	VersionID          string   `json:"versionId"`
	Name               string   `json:"name"`
	VersionName        string   `json:"versionName"`
	Status             string   `json:"status"`
	GroupBy            string   `json:"groupBy"`
	VirtualDimensionID *string  `json:"virtualDimensionId"`
	CostType           string   `json:"costType"`
	Year               int      `json:"year"`
	StartMonth         int      `json:"startMonth"`
	Currency           string   `json:"currency"`
	ExcludedValues     []string `json:"excludedValues"`
	FilterCel          *string  `json:"filterCel"`
	Unchanged          bool     `json:"unchanged,omitempty"`
}

// BudgetLineOwner is the resolved owner returned on a budget line.
type BudgetLineOwner struct {
	ID      string `json:"id"`
	EmailID string `json:"emailId"`
}

// BudgetLine is a single line returned by GET /budgets/{id}.
type BudgetLine struct {
	ID                string           `json:"id"`
	Value             string           `json:"value"`
	Allocations       []int64          `json:"allocations"`
	OwnerID           *string          `json:"ownerId"`
	Owner             *BudgetLineOwner `json:"owner"`
	PendingOwnerEmail *string          `json:"pendingOwnerEmail"`
}

// BudgetVersionDetail is one version returned by GET /budgets/{id}.
type BudgetVersionDetail struct {
	ParentBudgetID string
	VersionID      string
	Name           string
	VersionName    string
	Status         string
	GroupBy        string
	CostType       string
	Year           int
	StartMonth     int
	Currency       string
	ExcludedValues []string
	FilterCel      *string
	TagIDs         []string
	Lines          []BudgetLine
}

// BudgetDetail is the normalized response from GET /budgets/{id}?includeFormData=false.
type BudgetDetail struct {
	Versions []BudgetVersionDetail
	// Access is nil when the API does not return it.
	Access *ObjectAccess
}

type budgetVersionCreateAPIRequest struct {
	ParentBudgetID string            `json:"parentBudgetId,omitempty"`
	Name           string            `json:"name"`
	VersionName    string            `json:"versionName"`
	Status         string            `json:"status"`
	GroupBy        string            `json:"groupBy"`
	Year           int               `json:"year"`
	Month          int               `json:"month"`
	Currency       string            `json:"currency"`
	CostType       string            `json:"costType"`
	ExcludedValues []string          `json:"excludedValues"`
	FilterCel      string            `json:"filterCel"`
	TagIDs         *[]string         `json:"tagIds,omitempty"`
	Lines          []BudgetLineInput `json:"lines"`
}

type budgetVersionUpdateAPIRequest struct {
	Name           string            `json:"name"`
	VersionName    string            `json:"versionName"`
	Status         string            `json:"status"`
	GroupBy        string            `json:"groupBy"`
	CostType       string            `json:"costType"`
	ExcludedValues []string          `json:"excludedValues"`
	FilterCel      string            `json:"filterCel"`
	Lines          []BudgetLineInput `json:"lines"`
}

type budgetMetadataAPIRequest struct {
	TagIDs []string `json:"tagIds"`
}

type budgetTagAPI struct {
	ID string `json:"id"`
}

type budgetVirtualDimensionAPI struct {
	BQName string `json:"bqName"`
}

type budgetVersionDetailAPI struct {
	ParentBudgetID   string                     `json:"parentBudgetId"`
	VersionID        string                     `json:"versionId"`
	Name             string                     `json:"name"`
	VersionName      string                     `json:"versionName"`
	Status           string                     `json:"status"`
	GroupBy          string                     `json:"groupBy"`
	VirtualDimension *budgetVirtualDimensionAPI `json:"virtualDimension"`
	CostType         string                     `json:"costType"`
	Year             int                        `json:"year"`
	StartMonth       int                        `json:"startMonth"`
	Currency         string                     `json:"currency"`
	ExcludedValues   []string                   `json:"excludedValues"`
	FilterCel        *string                    `json:"filterCel"`
	Tags             []budgetTagAPI             `json:"tags"`
	Lines            []BudgetLine               `json:"lines"`
}

type budgetDetailAPIResponse struct {
	Versions []budgetVersionDetailAPI `json:"versions"`
	Access   *accessSummaryAPI        `json:"access"`
}

// CreateBudgetVersion creates a budget family (when ParentBudgetID is empty) or
// adds a new version to an existing family via POST /budgets.
func (c *Client) CreateBudgetVersion(ctx context.Context, req BudgetVersionCreateRequest) (*BudgetVersionWriteResponse, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodPost, routeBudgetsBase, req.toAPIRequest())
	if err != nil {
		return nil, err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var out BudgetVersionWriteResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode budget create response: %w", err)
	}
	if out.ParentBudgetID == "" || out.VersionID == "" {
		return nil, errors.New("create budget response did not include parentBudgetId and versionId")
	}
	if out.ExcludedValues == nil {
		out.ExcludedValues = []string{}
	}
	return &out, nil
}

// GetBudget fetches a budget family and all its versions via GET /budgets/{id}?includeFormData=false.
// Returns ErrNotFound on HTTP 404 and on HTTP 200 with an empty versions list.
func (c *Client) GetBudget(ctx context.Context, budgetID string) (*BudgetDetail, error) {
	path := budgetPath(budgetID) + "?includeFormData=false"
	body, statusCode, err := c.doJSON(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if statusCode != http.StatusOK {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var out budgetDetailAPIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode budget detail response: %w", err)
	}
	if len(out.Versions) == 0 {
		return nil, ErrNotFound
	}

	versions := make([]BudgetVersionDetail, len(out.Versions))
	for i, v := range out.Versions {
		groupBy := v.GroupBy
		if groupBy == "" && v.VirtualDimension != nil {
			groupBy = v.VirtualDimension.BQName
		}

		excluded := v.ExcludedValues
		if excluded == nil {
			excluded = []string{}
		}

		lines := make([]BudgetLine, len(v.Lines))
		for j, line := range v.Lines {
			allocations := line.Allocations
			if allocations == nil {
				allocations = []int64{}
			}
			line.Allocations = allocations
			lines[j] = line
		}

		tagIDs := make([]string, len(v.Tags))
		for j, tag := range v.Tags {
			tagIDs[j] = tag.ID
		}

		versions[i] = BudgetVersionDetail{
			ParentBudgetID: v.ParentBudgetID,
			VersionID:      v.VersionID,
			Name:           v.Name,
			VersionName:    v.VersionName,
			Status:         v.Status,
			GroupBy:        groupBy,
			CostType:       v.CostType,
			Year:           v.Year,
			StartMonth:     v.StartMonth,
			Currency:       v.Currency,
			ExcludedValues: excluded,
			FilterCel:      v.FilterCel,
			TagIDs:         tagIDs,
			Lines:          lines,
		}
	}

	return &BudgetDetail{Versions: versions, Access: out.Access.objectAccess()}, nil
}

// UpdateBudgetVersion replaces one version via PUT /budgets/{id}/versions/{versionId}.
func (c *Client) UpdateBudgetVersion(ctx context.Context, budgetID, versionID string, req BudgetVersionUpdateRequest) (*BudgetVersionWriteResponse, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodPut, budgetVersionPath(budgetID, versionID), req.toAPIRequest())
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var out BudgetVersionWriteResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode budget update response: %w", err)
	}
	if out.ParentBudgetID == "" {
		out.ParentBudgetID = budgetID
	}
	if out.VersionID == "" {
		out.VersionID = versionID
	}
	if out.ExcludedValues == nil {
		out.ExcludedValues = []string{}
	}
	return &out, nil
}

// SetBudgetTags replaces the tags of every version of a budget via PATCH /budgets/{id}/metadata.
func (c *Client) SetBudgetTags(ctx context.Context, budgetID string, tagIDs []string) error {
	payload := budgetMetadataAPIRequest{TagIDs: sortedStringCopy(tagIDs)}
	body, statusCode, err := c.doJSON(ctx, http.MethodPatch, budgetPath(budgetID)+"/metadata", payload)
	if err != nil {
		return err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return unexpectedStatusError(statusCode, body)
	}
	return nil
}

// DeleteBudgetVersion deletes a single budget version via DELETE /budgets/{id}/versions/{versionId}.
func (c *Client) DeleteBudgetVersion(ctx context.Context, budgetID, versionID string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, budgetVersionPath(budgetID, versionID), nil)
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

// DeleteBudget deletes an entire budget family via DELETE /budgets/{id}.
func (c *Client) DeleteBudget(ctx context.Context, budgetID string) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodDelete, budgetPath(budgetID), nil)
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

func budgetPath(budgetID string) string {
	return routeBudgetsBase + "/" + url.PathEscape(budgetID)
}

func budgetVersionPath(budgetID, versionID string) string {
	return budgetPath(budgetID) + "/versions/" + url.PathEscape(versionID)
}

func (r BudgetVersionCreateRequest) toAPIRequest() budgetVersionCreateAPIRequest {
	var tagIDs *[]string
	if r.TagIDs != nil {
		sorted := sortedStringCopy(r.TagIDs)
		tagIDs = &sorted
	}
	return budgetVersionCreateAPIRequest{
		ParentBudgetID: r.ParentBudgetID,
		Name:           r.Name,
		VersionName:    r.VersionName,
		Status:         r.Status,
		GroupBy:        r.GroupBy,
		Year:           r.Year,
		Month:          r.Month,
		Currency:       r.Currency,
		CostType:       r.CostType,
		ExcludedValues: sortedStringCopy(r.ExcludedValues),
		FilterCel:      r.FilterCel,
		TagIDs:         tagIDs,
		Lines:          sortedBudgetLinesCopy(r.Lines),
	}
}

func (r BudgetVersionUpdateRequest) toAPIRequest() budgetVersionUpdateAPIRequest {
	return budgetVersionUpdateAPIRequest{
		Name:           r.Name,
		VersionName:    r.VersionName,
		Status:         r.Status,
		GroupBy:        r.GroupBy,
		CostType:       r.CostType,
		ExcludedValues: sortedStringCopy(r.ExcludedValues),
		FilterCel:      r.FilterCel,
		Lines:          sortedBudgetLinesCopy(r.Lines),
	}
}

func sortedStringCopy(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

func sortedBudgetLinesCopy(lines []BudgetLineInput) []BudgetLineInput {
	if len(lines) == 0 {
		return []BudgetLineInput{}
	}
	out := make([]BudgetLineInput, len(lines))
	for i, line := range lines {
		allocations := make([]int64, len(line.Allocations))
		copy(allocations, line.Allocations)
		out[i] = BudgetLineInput{
			Value:       line.Value,
			Allocations: allocations,
			OwnerID:     line.OwnerID,
			OwnerEmail:  line.OwnerEmail,
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Value < out[j].Value
	})
	return out
}
