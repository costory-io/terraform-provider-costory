package report

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/costory-io/costory-terraform/internal/costoryapi"
	"github.com/costory-io/costory-terraform/internal/provider/apivalue"
	"github.com/costory-io/costory-terraform/internal/provider/widgetattr"
)

type model struct {
	ID           types.String `tfsdk:"id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	Status       types.String `tfsdk:"status"`
	Schedule     types.Object `tfsdk:"schedule"`
	Scout        types.String `tfsdk:"scout"`
	Context      types.Object `tfsdk:"report_context"`
	Widgets      types.List   `tfsdk:"widgets"`
	Destinations types.List   `tfsdk:"destinations"`
	TeamCopies   types.Object `tfsdk:"team_copies"`
	FilterCopies types.List   `tfsdk:"filter_copies"`
	TagIDs       types.Set    `tfsdk:"tag_ids"`
	Access       types.Object `tfsdk:"access"`
}

// sameContent reports whether both hold the same content, leaving out the
// access, which has its own route.
func (m model) sameContent(other model) bool {
	return m.Name.Equal(other.Name) && m.Description.Equal(other.Description) && m.Status.Equal(other.Status) &&
		m.Schedule.Equal(other.Schedule) && m.Scout.Equal(other.Scout) && m.Context.Equal(other.Context) &&
		m.Widgets.Equal(other.Widgets) && m.Destinations.Equal(other.Destinations) && m.TeamCopies.Equal(other.TeamCopies) &&
		m.FilterCopies.Equal(other.FilterCopies) && m.TagIDs.Equal(other.TagIDs)
}

func isTrue(object types.Object, name string) bool {
	value, _ := object.Attributes()[name].(types.Bool)
	return value.ValueBool()
}

func optionalText(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func strs(set attr.Value) []string {
	values := []string{}
	elements, _ := set.(types.Set)
	for _, element := range elements.Elements() {
		text, _ := element.(types.String)
		values = append(values, text.ValueString())
	}
	return values
}

// ---------------------------------------------------------------------------
// To the API
// ---------------------------------------------------------------------------

func encodeRecipients(object types.Object) costoryapi.ReportRecipients {
	text := func(name string) string { return widgetattr.Text(object, name) }
	if teamID := text("team_id"); teamID != "" {
		return costoryapi.ReportRecipients{DestinationType: channelEmail, DestinationValues: []string{costoryapi.ReportTeamPrefix + teamID}}
	}
	out := costoryapi.ReportRecipients{DestinationType: text("channel")}
	switch {
	case isTrue(object, "default_channel"):
		out.DestinationValues = []string{costoryapi.ReportDefaultSlackChannel}
	case isTrue(object, "all_users"):
		out.DestinationValues = []string{costoryapi.ReportAllActiveUsers}
	case out.DestinationType == channelSlack:
		out.DestinationValues = []string{text("slack_channel_id")}
	case out.DestinationType == channelTeams:
		out.DestinationValues = []string{text("teams_channel_id")}
	default:
		out.DestinationValues = strs(object.Attributes()["emails"])
	}
	return out
}

func encodeFilterCopy(object types.Object) costoryapi.ReportFilterCopy {
	attributes := object.Attributes()
	filter, _ := attributes["filter"].(types.String)
	scopeID, _ := attributes["scope_id"].(types.String)
	out := costoryapi.ReportFilterCopy{
		Label:         widgetattr.Text(object, "label"),
		ScopeID:       scopeID.ValueStringPointer(),
		ConditionsCel: filter.ValueStringPointer(),
	}
	for _, recipient := range copyRecipients(object) {
		encoded := encodeRecipients(recipient)
		out.DestinationType = encoded.DestinationType
		out.DestinationValues = append(out.DestinationValues, encoded.DestinationValues...)
	}
	return out
}

// copyRecipients returns `destination` or the items of `destinations`.
func copyRecipients(filterCopy types.Object) []types.Object {
	if one, ok := filterCopy.Attributes()["destination"].(types.Object); ok && !one.IsNull() {
		return []types.Object{one}
	}
	several, _ := filterCopy.Attributes()["destinations"].(types.List)
	return widgetattr.Objects(several)
}

// definition returns the request for the API. Every setting is sent, so that one
// removed from the configuration is cleared.
func (m model) definition() (costoryapi.ReportDefinition, error) {
	definition := costoryapi.ReportDefinition{
		Name:          m.Name.ValueString(),
		Description:   m.Description.ValueString(),
		Status:        statusActive,
		Scout:         m.Scout.ValueStringPointer(),
		ReportContext: map[string]any{},
		Widgets:       []map[string]any{},
		Destinations:  []costoryapi.ReportDestination{},
		FilterCopies:  []costoryapi.ReportFilterCopy{},
	}
	if !m.Status.IsNull() {
		definition.Status = m.Status.ValueString()
	}
	if !m.Schedule.IsNull() {
		weekday, _ := m.Schedule.Attributes()["weekday"].(types.Int64)
		firstRunAt, _ := m.Schedule.Attributes()["first_run_at"].(types.String)
		definition.Schedule = &costoryapi.ReportSchedule{
			Period:     widgetattr.Text(m.Schedule, "period"),
			Weekday:    weekday.ValueInt64Pointer(),
			FirstRunAt: firstRunAt.ValueStringPointer(),
		}
	}
	if !m.Context.IsNull() {
		encoded, err := widgetattr.EncodeContext(m.Context)
		if err != nil {
			return definition, fmt.Errorf("report_context: %w", err)
		}
		definition.ReportContext = encoded
	}
	for i, widget := range widgetattr.Objects(m.Widgets) {
		encoded, err := widgetattr.EncodeWidget(widget)
		if err != nil {
			return definition, fmt.Errorf("widget %d: %w", i+1, err)
		}
		definition.Widgets = append(definition.Widgets, encoded)
	}
	for i, object := range widgetattr.Objects(m.Destinations) {
		destination := costoryapi.ReportDestination{ReportRecipients: encodeRecipients(object)}
		if own, ok := object.Attributes()["report_context"].(types.Object); ok && !own.IsNull() {
			encoded, err := widgetattr.EncodeContext(own)
			if err != nil {
				return definition, fmt.Errorf("destination %d: report_context: %w", i+1, err)
			}
			destination.ReportContext = encoded
		}
		definition.Destinations = append(definition.Destinations, destination)
	}
	if !m.TeamCopies.IsNull() {
		definition.TeamCopies = &costoryapi.ReportTeamCopies{
			Mode:    widgetattr.Text(m.TeamCopies, "mode"),
			TeamIDs: strs(m.TeamCopies.Attributes()["team_ids"]),
		}
	}
	for _, object := range widgetattr.Objects(m.FilterCopies) {
		definition.FilterCopies = append(definition.FilterCopies, encodeFilterCopy(object))
	}
	return definition, nil
}

// ---------------------------------------------------------------------------
// From the API
// ---------------------------------------------------------------------------

// answer is a definition returned by the API, as attribute values. The API
// groups destinations its own way, so they are compared as it sends them.
type answer struct {
	*widgetattr.Answer
	Name        types.String
	Description types.String
	Status      types.String
	Schedule    types.Object
	Scout       types.String
	Context     types.Object
	TeamCopies  types.Object

	Destinations []costoryapi.ReportDestination
	FilterCopies []costoryapi.ReportFilterCopy
}

func decodeAnswer(ctx context.Context, received costoryapi.ReportDefinition) (*answer, diag.Diagnostics) {
	out := &answer{
		Name:         types.StringValue(received.Name),
		Description:  optionalText(received.Description),
		Scout:        types.StringPointerValue(received.Scout),
		Destinations: received.Destinations,
		FilterCopies: received.FilterCopies,
	}
	// A new configuration does not need the default.
	if received.Status != statusActive {
		out.Status = optionalText(received.Status)
	}

	scheduleType := attributeType(scheduleAttribute())
	out.Schedule = types.ObjectNull(scheduleType.AttrTypes)
	if schedule := received.Schedule; schedule != nil {
		out.Schedule = types.ObjectValueMust(scheduleType.AttrTypes, map[string]attr.Value{
			"period":       types.StringValue(schedule.Period),
			"weekday":      types.Int64PointerValue(schedule.Weekday),
			"first_run_at": types.StringPointerValue(schedule.FirstRunAt),
		})
	}
	teamCopiesType := attributeType(teamCopiesAttribute())
	out.TeamCopies = types.ObjectNull(teamCopiesType.AttrTypes)
	if copies := received.TeamCopies; copies != nil {
		out.TeamCopies = types.ObjectValueMust(teamCopiesType.AttrTypes, map[string]attr.Value{
			"mode":     types.StringValue(copies.Mode),
			"team_ids": textSet(copies.TeamIDs),
		})
	}

	var diags diag.Diagnostics
	if out.Context, diags = widgetattr.DecodeContext(ctx, attributeType(contextAttribute()), received.ReportContext); diags.HasError() {
		return nil, diags
	}
	if out.Answer, diags = widgetattr.Decode(ctx, objectType(widgetObject()), received.Widgets); diags.HasError() {
		return nil, diags
	}
	return out, nil
}

func textSet(values []string) types.Set {
	elements := make([]attr.Value, len(values))
	for i, value := range values {
		elements[i] = types.StringValue(value)
	}
	return types.SetValueMust(types.StringType, elements)
}

// decodeRecipients writes a row of the API as one item for each channel, and one
// for all the addresses. extra are the attributes that every item has.
func decodeRecipients(ctx context.Context, t types.ObjectType, row costoryapi.ReportRecipients, extra map[string]attr.Value) ([]types.Object, diag.Diagnostics) {
	var items []map[string]attr.Value
	channel, emails := types.StringValue(row.DestinationType), []string{}
	for _, value := range row.DestinationValues {
		teamID, isTeam := strings.CutPrefix(value, costoryapi.ReportTeamPrefix)
		switch {
		case isTeam:
			items = append(items, map[string]attr.Value{"team_id": types.StringValue(teamID)})
		case value == costoryapi.ReportAllActiveUsers:
			items = append(items, map[string]attr.Value{"channel": channel, "all_users": types.BoolValue(true)})
		case value == costoryapi.ReportDefaultSlackChannel:
			items = append(items, map[string]attr.Value{"channel": channel, "default_channel": types.BoolValue(true)})
		case row.DestinationType == channelSlack:
			items = append(items, map[string]attr.Value{"channel": channel, "slack_channel_id": types.StringValue(value)})
		case row.DestinationType == channelTeams:
			items = append(items, map[string]attr.Value{"channel": channel, "teams_channel_id": types.StringValue(value)})
		default:
			emails = append(emails, value)
		}
	}
	if len(emails) > 0 {
		items = append(items, map[string]attr.Value{"channel": channel, "emails": textSet(emails)})
	}

	objects := make([]types.Object, len(items))
	for i, item := range items {
		for name, value := range extra {
			item[name] = value
		}
		object, diags := withNulls(ctx, t, item)
		if diags.HasError() {
			return nil, diags
		}
		objects[i] = object
	}
	return objects, nil
}

// withNulls builds an object whose other attributes are null.
func withNulls(ctx context.Context, t types.ObjectType, attributes map[string]attr.Value) (types.Object, diag.Diagnostics) {
	value, diags := apivalue.Decode(ctx, t, map[string]any{})
	if diags.HasError() {
		return types.ObjectNull(t.AttrTypes), diags
	}
	all := value.(types.Object).Attributes()
	for name, attribute := range attributes {
		all[name] = attribute
	}
	return types.ObjectValue(t.AttrTypes, all)
}

func decodeDestinations(ctx context.Context, rows []costoryapi.ReportDestination) (types.List, diag.Diagnostics) {
	t := objectType(destinationObject())
	if len(rows) == 0 {
		return types.ListNull(t), nil
	}
	var all []types.Object
	for _, row := range rows {
		own, diags := widgetattr.DecodeContext(ctx, t.AttrTypes["report_context"].(types.ObjectType), row.ReportContext)
		if diags.HasError() {
			return types.ListNull(t), diags
		}
		items, diags := decodeRecipients(ctx, t, row.ReportRecipients, map[string]attr.Value{"report_context": own})
		if diags.HasError() {
			return types.ListNull(t), diags
		}
		all = append(all, items...)
	}
	return widgetattr.List(t, all)
}

// refreshDestinations keeps, as written, the destinations that did not change,
// and puts what changed in the places of the others.
func refreshDestinations(ctx context.Context, prior types.List, before, now []costoryapi.ReportDestination) (types.List, diag.Diagnostics) {
	if reflect.DeepEqual(before, now) {
		return prior, nil
	}
	has := func(row costoryapi.ReportDestination, wanted costoryapi.ReportRecipients) bool {
		return row.DestinationType == wanted.DestinationType && !slices.ContainsFunc(wanted.DestinationValues, func(value string) bool {
			return !slices.Contains(row.DestinationValues, value)
		})
	}
	left := slices.Clone(now)
	kept := widgetattr.Objects(prior)
	isKept := make([]bool, len(kept))
	for i, written := range kept {
		wanted := encodeRecipients(written)
		var saved []costoryapi.ReportDestination
		for _, row := range before {
			if has(row, wanted) {
				saved = append(saved, row)
			}
		}
		// With several, the settings of this one are not known.
		if len(saved) != 1 {
			continue
		}
		j := slices.IndexFunc(left, func(row costoryapi.ReportDestination) bool {
			return has(row, wanted) && reflect.DeepEqual(row.ReportContext, saved[0].ReportContext)
		})
		if j < 0 {
			continue
		}
		isKept[i] = true
		left[j].DestinationValues = slices.DeleteFunc(slices.Clone(left[j].DestinationValues), func(value string) bool {
			return slices.Contains(wanted.DestinationValues, value)
		})
	}

	changed, diags := decodeDestinations(ctx, left)
	if diags.HasError() {
		return prior, diags
	}
	added := widgetattr.Objects(changed)
	var all []types.Object
	for i, written := range kept {
		if isKept[i] {
			all = append(all, written)
		} else if len(added) > 0 {
			all, added = append(all, added[0]), added[1:]
		}
	}
	t := objectType(destinationObject())
	if all = append(all, added...); len(all) == 0 {
		return types.ListNull(t), nil
	}
	return widgetattr.List(t, all)
}

func decodeFilterCopy(ctx context.Context, row costoryapi.ReportFilterCopy) (types.Object, diag.Diagnostics) {
	t := objectType(filterCopyObject())
	recipientType := objectType(recipientObject())
	recipients, diags := decodeRecipients(ctx, recipientType, row.ReportRecipients, nil)
	if diags.HasError() {
		return types.ObjectNull(t.AttrTypes), diags
	}
	attributes := map[string]attr.Value{
		"label":    types.StringValue(row.Label),
		"scope_id": types.StringPointerValue(row.ScopeID),
		"filter":   types.StringPointerValue(row.ConditionsCel),
	}
	if len(recipients) == 1 {
		attributes["destination"] = recipients[0]
	} else {
		list, diags := widgetattr.List(recipientType, recipients)
		if diags.HasError() {
			return types.ObjectNull(t.AttrTypes), diags
		}
		attributes["destinations"] = list
	}
	return withNulls(ctx, t, attributes)
}

// refreshFilterCopies keeps, as written, the copies that did not change. A copy
// is found by its label.
func refreshFilterCopies(ctx context.Context, prior types.List, before, now []costoryapi.ReportFilterCopy) (types.List, diag.Diagnostics) {
	if reflect.DeepEqual(before, now) {
		return prior, nil
	}
	t := objectType(filterCopyObject())
	if len(now) == 0 {
		return types.ListNull(t), nil
	}
	find := func(rows []costoryapi.ReportFilterCopy, label string) int {
		return slices.IndexFunc(rows, func(row costoryapi.ReportFilterCopy) bool {
			return strings.EqualFold(row.Label, strings.TrimSpace(label))
		})
	}
	var copies []types.Object
	seen := make([]bool, len(now))
	add := func(row costoryapi.ReportFilterCopy) diag.Diagnostics {
		decoded, diags := decodeFilterCopy(ctx, row)
		copies = append(copies, decoded)
		return diags
	}
	for _, written := range widgetattr.Objects(prior) {
		label := widgetattr.Text(written, "label")
		i, j := find(before, label), find(now, label)
		if i < 0 || j < 0 {
			continue
		}
		seen[j] = true
		if reflect.DeepEqual(before[i], now[j]) {
			copies = append(copies, written)
		} else if diags := add(now[j]); diags.HasError() {
			return prior, diags
		}
	}
	for j, row := range now {
		if seen[j] {
			continue
		}
		if diags := add(row); diags.HasError() {
			return prior, diags
		}
	}
	return widgetattr.List(t, copies)
}

// refresh returns the state after a read. before is the previous answer of the
// API, or nil when there is none, as for an import.
func (m model) refresh(ctx context.Context, before, now *answer) (model, diag.Diagnostics) {
	var diags, more diag.Diagnostics
	prior, widgetType := widgetattr.Objects(m.Widgets), objectType(widgetObject())
	if before == nil || len(before.Widgets) != len(prior) {
		m.Name, m.Description, m.Status, m.Schedule = now.Name, now.Description, now.Status, now.Schedule
		m.Scout, m.Context, m.TeamCopies = now.Scout, now.Context, now.TeamCopies
		m.Widgets, diags = widgetattr.List(widgetType, now.Widgets)
		m.Destinations, more = decodeDestinations(ctx, now.Destinations)
		diags.Append(more...)
		m.FilterCopies, more = refreshFilterCopies(ctx, types.ListNull(objectType(filterCopyObject())), nil, now.FilterCopies)
		diags.Append(more...)
		return m, diags
	}
	m.Name = apivalue.Merge(m.Name, before.Name, now.Name).(types.String)
	m.Description = apivalue.Merge(m.Description, before.Description, now.Description).(types.String)
	m.Status = apivalue.Merge(m.Status, before.Status, now.Status).(types.String)
	m.Schedule = apivalue.Merge(m.Schedule, before.Schedule, now.Schedule).(types.Object)
	m.Scout = apivalue.Merge(m.Scout, before.Scout, now.Scout).(types.String)
	m.Context = apivalue.Merge(m.Context, before.Context, now.Context).(types.Object)
	m.TeamCopies = apivalue.Merge(m.TeamCopies, before.TeamCopies, now.TeamCopies).(types.Object)

	m.Widgets, diags = widgetattr.List(widgetType, widgetattr.RefreshInOrder(prior, before.Answer, now.Answer))
	m.Destinations, more = refreshDestinations(ctx, m.Destinations, before.Destinations, now.Destinations)
	diags.Append(more...)
	m.FilterCopies, more = refreshFilterCopies(ctx, m.FilterCopies, before.FilterCopies, now.FilterCopies)
	diags.Append(more...)
	return m, diags
}
