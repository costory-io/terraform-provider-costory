package costalert

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/apivalue"
	"github.com/costory-io/costory-terraform/internal/provider/series"
)

type model struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	ScopeID      types.String `tfsdk:"scope_id"`
	Queries      types.List   `tfsdk:"queries"`
	Condition    types.String `tfsdk:"condition"`
	Dedup        types.Object `tfsdk:"dedup"`
	Notification types.Object `tfsdk:"notification"`
	TagIDs       types.Set    `tfsdk:"tag_ids"`
	Access       types.Object `tfsdk:"access"`
}

// sameContent reports whether both hold the same content, leaving out the
// access, which has its own route.
func (m model) sameContent(other model) bool {
	return m.Name.Equal(other.Name) && m.Description.Equal(other.Description) && m.ScopeID.Equal(other.ScopeID) &&
		m.Queries.Equal(other.Queries) && m.Condition.Equal(other.Condition) && m.Dedup.Equal(other.Dedup) &&
		m.Notification.Equal(other.Notification) && m.TagIDs.Equal(other.TagIDs)
}

// definition returns the request for the API.
func (m model) definition() (costoryapi.CostAlertDefinition, error) {
	definition := costoryapi.CostAlertDefinition{
		Name:        m.Name.ValueString(),
		Description: m.Description.ValueString(),
		ScopeID:     m.ScopeID.ValueStringPointer(),
		// The API reads each line as an expression of its own. Like
		// `collapseSpaces` in the app's costAlertDedupReset.ts, every run of
		// whitespace becomes one space, so a reformatted condition stays equal
		// and does not make the alert notify again. The condition grammar has
		// no string literal, so no whitespace is significant.
		Condition: strings.Join(strings.Fields(m.Condition.ValueString()), " "),
	}
	dedup, err := apivalue.Encode(m.Dedup)
	if err != nil {
		return definition, fmt.Errorf("dedup: %w", err)
	}
	definition.Dedup, _ = dedup.(map[string]any)

	for i, element := range m.Queries.Elements() {
		encoded, err := apivalue.Encode(element)
		if err != nil {
			return definition, fmt.Errorf("series %d: %w", i+1, err)
		}
		query, ok := encoded.(map[string]any)
		if !ok {
			return definition, fmt.Errorf("series %d: the value is not set", i+1)
		}
		series.ToAPI(query)
		definition.Queries = append(definition.Queries, query)
	}

	notification := m.Notification.Attributes()
	definition.NotificationChannel = text(notification["channel"])
	definition.SlackChannelID = text(notification["slack_channel_id"])
	definition.TeamsChannelID = text(notification["teams_channel_id"])
	if emails, ok := notification["emails"].(types.Set); ok {
		for _, email := range emails.Elements() {
			definition.Emails = append(definition.Emails, text(email))
		}
	}
	return definition, nil
}

func text(value attr.Value) string {
	typed, _ := value.(types.String)
	return typed.ValueString()
}

func optional(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

// decodeAnswer returns the content sent by the API as attribute values.
func decodeAnswer(ctx context.Context, received costoryapi.CostAlertDefinition) (model, diag.Diagnostics) {
	var out model
	// The conversion renames fields, so it works on a copy.
	var definition costoryapi.CostAlertDefinition
	raw, err := json.Marshal(received)
	if err == nil {
		err = json.Unmarshal(raw, &definition)
	}
	if err != nil {
		return out, diag.Diagnostics{diag.NewErrorDiagnostic("Unable to read the cost alert", err.Error())}
	}

	out.Name = types.StringValue(definition.Name)
	out.Description = optional(definition.Description)
	out.ScopeID = types.StringPointerValue(definition.ScopeID)
	out.Condition = optional(definition.Condition)

	queries := make([]any, len(definition.Queries))
	for i, query := range definition.Queries {
		series.FromAPI(query)
		queries[i] = query
	}
	value, diags := apivalue.Decode(ctx, queriesType(), queries)
	if diags.HasError() {
		return out, diags
	}
	out.Queries = value.(types.List)

	var dedup any
	if definition.Dedup != nil {
		dedup = definition.Dedup
	}
	value, diags = apivalue.Decode(ctx, dedupType(), dedup)
	if diags.HasError() {
		return out, diags
	}
	out.Dedup = value.(types.Object)

	// An alert can keep the destination of a channel it no longer uses.
	notification := map[string]any{"channel": definition.NotificationChannel}
	switch definition.NotificationChannel {
	case channelSlack:
		notification["slackChannelId"] = definition.SlackChannelID
	case channelTeams:
		notification["teamsChannelId"] = definition.TeamsChannelID
	case channelEmail:
		emails := make([]any, len(definition.Emails))
		for i, email := range definition.Emails {
			emails[i] = email
		}
		notification["emails"] = emails
	}
	value, diags = apivalue.Decode(ctx, notificationType(), notification)
	if diags.HasError() {
		return out, diags
	}
	out.Notification = value.(types.Object)
	return out, nil
}

// refresh returns the content to keep in state after a read. before is the
// previous answer of the API, or nil when there is none, as for an import.
func (m model) refresh(before *model, now model) model {
	next := m
	if before == nil {
		next.Name, next.Description, next.ScopeID, next.Queries = now.Name, now.Description, now.ScopeID, now.Queries
		next.Condition, next.Dedup, next.Notification = now.Condition, now.Dedup, now.Notification
		return next
	}
	next.Name = apivalue.Merge(m.Name, before.Name, now.Name).(types.String)
	next.Description = apivalue.Merge(m.Description, before.Description, now.Description).(types.String)
	next.ScopeID = apivalue.Merge(m.ScopeID, before.ScopeID, now.ScopeID).(types.String)
	next.Queries = apivalue.Merge(m.Queries, before.Queries, now.Queries).(types.List)
	next.Condition = apivalue.Merge(m.Condition, before.Condition, now.Condition).(types.String)
	next.Dedup = apivalue.Merge(m.Dedup, before.Dedup, now.Dedup).(types.Object)
	next.Notification = apivalue.Merge(m.Notification, before.Notification, now.Notification).(types.Object)
	return next
}
