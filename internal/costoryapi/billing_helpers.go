package costoryapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

func (c *Client) validateBillingDatasource(ctx context.Context, request any) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodPost, routeBillingDatasourceValidate, request)
	if err != nil {
		return err
	}

	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		return nil
	}

	return unexpectedStatusError(statusCode, body)
}

func (c *Client) createBillingDatasource(ctx context.Context, request any, dest any) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodPost, routeBillingDatasourceBase, request)
	if err != nil {
		return err
	}

	if statusCode < http.StatusOK || statusCode >= http.StatusMultipleChoices {
		return unexpectedStatusError(statusCode, body)
	}

	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("decode response body: %w", err)
	}

	return nil
}

func (c *Client) getBillingDatasource(ctx context.Context, datasourceID string, dest any) error {
	body, statusCode, err := c.doJSON(ctx, http.MethodGet, routeBillingDatasourceByID(datasourceID), nil)
	if err != nil {
		return err
	}

	if statusCode == http.StatusNotFound {
		return ErrNotFound
	}

	if statusCode != http.StatusOK {
		return unexpectedStatusError(statusCode, body)
	}

	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("decode response body: %w", err)
	}

	return nil
}

// UpdatedBillingDatasource holds the fields shared by all datasource types.
type UpdatedBillingDatasource struct {
	Status     *string `json:"status"`
	BQTableURI *string `json:"bqTableUri"`
}

// UpdateBillingDatasourceCredentials replaces the credentials of a datasource
// and keeps its data. The keys of credentials are the API field names. A nil
// value removes an optional credential.
func (c *Client) UpdateBillingDatasourceCredentials(
	ctx context.Context,
	datasourceID string,
	datasourceType string,
	credentials map[string]*string,
) (*UpdatedBillingDatasource, error) {
	request := map[string]any{"type": datasourceType}
	for field, value := range credentials {
		request[field] = value
	}

	body, statusCode, err := c.doJSON(ctx, http.MethodPatch, routeBillingDatasourceByID(datasourceID), request)
	if err != nil {
		return nil, err
	}

	if statusCode != http.StatusOK {
		return nil, unexpectedStatusError(statusCode, body)
	}

	var updated UpdatedBillingDatasource
	if err := json.Unmarshal(body, &updated); err != nil {
		return nil, fmt.Errorf("decode response body: %w", err)
	}

	return &updated, nil
}
