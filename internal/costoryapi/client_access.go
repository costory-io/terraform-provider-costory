package costoryapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

const routeAccessBase = "/access"

// Kinds of objects in the /access routes.
const (
	AccessResourceBudget    = "budget"
	AccessResourceDashboard = "dashboard"
	AccessResourceReport    = "report"
	AccessResourceCostAlert = "costAlert"
)

// Principal types of an access grant.
const (
	AccessPrincipalUser         = "USER"
	AccessPrincipalTeam         = "TEAM"
	AccessPrincipalOrganization = "ORGANIZATION"
)

// ErrAccessKeyNotAllowed is returned when the API key is limited by scopes:
// only full-access keys can use the /access routes.
var ErrAccessKeyNotAllowed = errors.New("the API key cannot manage permissions")

// AccessGrant gives one principal a role on an object. UserID is set for a
// USER, TeamID for a TEAM.
type AccessGrant struct {
	PrincipalType string `json:"principalType"`
	Role          string `json:"role"`
	UserID        string `json:"userId,omitempty"`
	TeamID        string `json:"teamId,omitempty"`
}

// ObjectAccess holds the organization and team roles on an object. The API does
// not list the people who have access individually here.
type ObjectAccess struct {
	// OrganizationRole is empty when the organization has no access.
	OrganizationRole string
	// TeamRoles is keyed by team ID.
	TeamRoles map[string]string
}

// accessSummaryAPI is the access summary returned with an object.
type accessSummaryAPI struct {
	OrganizationRole *string `json:"organizationRole"`
	TeamGrants       []struct {
		TeamID string `json:"teamId"`
		Role   string `json:"role"`
	} `json:"teamGrants"`
}

// objectAccess returns nil when the API does not return the summary.
func (a *accessSummaryAPI) objectAccess() *ObjectAccess {
	if a == nil {
		return nil
	}
	out := &ObjectAccess{TeamRoles: make(map[string]string, len(a.TeamGrants))}
	if a.OrganizationRole != nil {
		out.OrganizationRole = *a.OrganizationRole
	}
	for _, grant := range a.TeamGrants {
		out.TeamRoles[grant.TeamID] = grant.Role
	}
	return out
}

type accessGrantsPayload struct {
	Grants []AccessGrant `json:"grants"`
}

// GetAccessGrants returns every grant on an object via GET /access/{kind}/{id}.
func (c *Client) GetAccessGrants(ctx context.Context, kind, id string) ([]AccessGrant, error) {
	body, statusCode, err := c.doJSON(ctx, http.MethodGet, accessPath(kind, id), nil)
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if statusCode != http.StatusOK {
		return nil, accessStatusError(statusCode, body)
	}
	var out accessGrantsPayload
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode access response: %w", err)
	}
	return out.Grants, nil
}

// SetAccessGrants replaces every grant on an object via
// PUT /access/{kind}/{id}/grants. Principals left out lose their access.
func (c *Client) SetAccessGrants(ctx context.Context, kind, id string, grants []AccessGrant) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodPut, accessPath(kind, id)+"/grants", accessGrantsPayload{Grants: grants})
	if err != nil {
		return err
	}
	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return accessStatusError(statusCode, body)
	}
	return nil
}

// CheckAccessManagement returns ErrAccessKeyNotAllowed when the API key cannot
// use the /access routes. It asks for an object that does not exist: the API
// refuses a limited key before it looks for the object.
func (c *Client) CheckAccessManagement(ctx context.Context, kind string) error {
	_, err := c.GetAccessGrants(ctx, kind, "terraform-access-check")
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func accessPath(kind, id string) string {
	return routeAccessBase + "/" + url.PathEscape(kind) + "/" + url.PathEscape(id)
}

func accessStatusError(statusCode int, body []byte) error {
	var apiErr apiErrorResponse
	if statusCode == http.StatusForbidden && json.Unmarshal(body, &apiErr) == nil && apiErr.Error == "MISSING_SCOPE" {
		return ErrAccessKeyNotAllowed
	}
	return unexpectedStatusError(statusCode, body)
}
