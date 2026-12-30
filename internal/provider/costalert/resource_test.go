package costalert

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func with(base, extra object) object {
	out := object{}
	for _, source := range []object{base, extra} {
		for name, value := range source {
			out[name] = value
		}
	}
	return out
}

func cost(extra object) object {
	return with(object{"type": "cost", "name": "a"}, extra)
}

func config(extra object) object {
	return with(object{
		"name":         "EC2 spend",
		"queries":      []any{cost(object{"filter": "cos_service_name  ==  \"AmazonEC2\""})},
		"condition":    "rollingSum(a, 7, DAY) > 1000",
		"dedup":        object{"kind": "CALENDAR", "calendar_unit": "WEEK"},
		"notification": object{"channel": "SLACK", "slack_channel_id": "C1"},
	}, extra)
}

func TestAlertIsSentInTheContractOfTheAPI(t *testing.T) {
	h := newHarness(t)
	full := config(object{
		"description": "Weekly check",
		"scope_id":    "scope-1",
		"queries": []any{
			cost(object{"cost_type": "contracted_cost", "group_by": []any{"cos_region"}, "filter": "a  ==  \"b\"", "color_palette": "PIYG"}),
			object{"type": "budget", "name": "b", "budget_version_id": "ver-1", "color_index": 3},
			object{"type": "externalMetric", "name": "c", "provider": "datadog", "integration_id": "i1", "metric_name": "hits", "aggregator": "SUM"},
		},
		"condition": "a > 1\n  and (\n    b > 2\n  )\n",
		"dedup":     object{"kind": "ROLLING", "window_days": 10},
		"tag_ids":   []any{"t2", "t1"},
	})
	h.apply(full)
	h.expectWrites("POST")
	expect(t, "request", h.api.lastBody, object{
		"name": "EC2 spend", "description": "Weekly check", "scopeId": "scope-1",
		"queries": []any{
			object{"type": "cost", "name": "a", "metricId": "contracted_cost", "groupBy": []any{"cos_region"}, "filterCel": "a  ==  \"b\"", "colorPalette": "PIYG"},
			object{"type": "budget", "name": "b", "budgetId": "ver-1", "colorIndex": 3},
			object{"type": "externalMetric", "name": "c", "provider": "datadog", "integrationId": "i1", "metricName": "hits", "aggregator": "SUM"},
		},
		"condition":           "a > 1 and ( b > 2 )",
		"dedup":               object{"kind": "ROLLING", "windowDays": 10},
		"notificationChannel": "SLACK", "slackChannelId": "C1",
		"tagIds": []any{"t1", "t2"},
	})
	h.expectChange(full, false, "the API completed and formatted the alert")
	h.expectChange(full, false, "a second refresh")
	expect(t, "condition", h.current()["condition"], full["condition"])
}

func TestNoDedup(t *testing.T) {
	// An alert with no dedup notifies every time it fires. The request says so
	// explicitly, so a PUT never keeps the dedup that is persisted.
	none := with(config(nil), object{"dedup": nil})
	sent := func(h *harness) {
		if _, ok := h.api.lastBody["dedup"]; !ok {
			t.Fatalf("the request does not carry the dedup: %v", h.api.lastBody)
		}
	}

	h := newHarness(t)
	h.apply(none)
	h.expectWrites("POST")
	sent(h)
	expect(t, "dedup", h.api.lastBody["dedup"], nil)
	h.expectChange(none, false, "an alert that notifies every time it fires")

	h.apply(config(nil))
	h.expectWrites("PUT")
	sent(h)
	expect(t, "dedup", h.api.lastBody["dedup"], object{"kind": "CALENDAR", "calendarUnit": "WEEK"})
	h.expectChange(config(nil), false, "after adding a dedup")

	h.apply(none)
	h.expectWrites("PUT")
	sent(h)
	expect(t, "dedup", h.api.lastBody["dedup"], nil)
	h.expectChange(none, false, "after removing the dedup")

	// An import of an alert with none writes no block.
	other := newHarness(t)
	other.apply(none)
	if err := other.tryImport(); err != nil {
		t.Fatal(err)
	}
	imported := other.current()
	if _, has := imported["dedup"]; has {
		t.Fatalf("the imported state has a dedup: %v", imported)
	}
	delete(imported, "id")
	other.expectChange(imported, false, "after an import")
}

func TestConditionSpacingFollowsTheAPI(t *testing.T) {
	// Every run of whitespace, tabs and line breaks included, becomes one
	// space, like the app's own comparison of the condition.
	h := newHarness(t)
	tabbed := config(object{"condition": "\ta > 1\tand  ( b > 2 )\r\n"})
	h.apply(tabbed)
	expect(t, "condition", h.api.lastBody["condition"], "a > 1 and ( b > 2 )")
	expect(t, "condition", h.current()["condition"], tabbed["condition"])
	h.expectChange(tabbed, false, "after the create")
}

func TestChangesMadeInTheApp(t *testing.T) {
	cases := map[string]struct {
		change func(alert object, api *fakeAPI)
		at     string
		want   any
	}{
		"name":        {func(alert object, _ *fakeAPI) { alert["name"] = "New" }, "name", "New"},
		"description": {func(alert object, _ *fakeAPI) { alert["description"] = "New" }, "description", "New"},
		"scope":       {func(alert object, _ *fakeAPI) { alert["scopeId"] = "scope-2" }, "scope_id", "scope-2"},
		"condition":   {func(alert object, _ *fakeAPI) { alert["condition"] = "a > 5" }, "condition", "a > 5"},
		"dedup": {func(alert object, _ *fakeAPI) { alert["dedup"] = object{"kind": "ROLLING", "windowDays": 3} },
			"dedup", object{"kind": "ROLLING", "window_days": 3}},
		"no dedup": {func(alert object, _ *fakeAPI) { alert["dedup"] = nil }, "dedup", nil},
		"channel": {func(alert object, _ *fakeAPI) {
			alert["notificationChannel"], alert["emails"] = "EMAIL", []any{"a@acme.com"}
		}, "notification", object{"channel": "EMAIL", "emails": []any{"a@acme.com"}}},
		"filter": {func(_ object, api *fakeAPI) { api.query(0)["filterCel"] = "x == \"y\"" },
			"queries", []any{cost(object{"filter": "x == \"y\""})}},
		"currency": {func(_ object, api *fakeAPI) { api.query(0)["currency"] = "EUR" },
			"queries", []any{cost(object{"filter": "cos_service_name  ==  \"AmazonEC2\"", "currency": "EUR"})}},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.apply(config(nil))
			test.change(h.api.alert, h.api)
			h.expectChange(config(nil), true, "after the change")
			expect(t, test.at, h.current()[test.at], test.want)
			h.apply(config(nil))
			h.expectWrites("POST", "PUT")
			h.expectChange(config(nil), false, "after the apply")
		})
	}
}

func TestChangingTheChannelSendsOnlyItsDestination(t *testing.T) {
	h := newHarness(t)
	h.apply(config(nil))
	email := config(object{"notification": object{"channel": "EMAIL", "emails": []any{"b@acme.com", "a@acme.com"}}})
	h.apply(email)
	if _, sent := h.api.lastBody["slackChannelId"]; sent {
		t.Fatalf("the old channel was sent: %v", h.api.lastBody)
	}
	h.expectChange(email, false, "after the update")
	// The app can keep the destination of a channel that is not used.
	h.api.alert["slackChannelId"] = "C1"
	h.expectChange(email, false, "with an unused destination")
}

func TestTags(t *testing.T) {
	h := newHarness(t)
	h.apply(config(nil))
	if _, sent := h.api.lastBody["tagIds"]; sent {
		t.Fatal("tags were sent though they are not managed")
	}
	h.api.alert["tags"] = []any{object{"id": "from-app"}}
	h.expectChange(config(nil), false, "a tag added in the app")
	h.apply(config(object{"name": "New"}))
	expect(t, "tags", h.api.alert["tags"], []any{object{"id": "from-app"}})

	tagged := config(object{"tag_ids": []any{"t1"}})
	h.apply(tagged)
	h.expectChange(tagged, false, "after setting tags")
	h.apply(config(nil))
	expect(t, "tags", h.api.alert["tags"], []any{})
	h.expectChange(config(nil), false, "after removing tags")
}

func TestArchivedAlertIsCreatedAgain(t *testing.T) {
	h := newHarness(t)
	h.apply(config(nil))
	h.api.alert = nil
	h.refresh()
	if !h.state.IsNull() {
		t.Fatalf("state = %v, want none", h.current())
	}
	h.apply(config(nil))
	h.expectWrites("POST", "POST")
}

func (h *harness) destroy() error {
	h.t.Helper()
	resp, err := h.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "costory_cost_alert", PriorState: h.encode(h.state), PlannedPrivate: h.private,
		PlannedState: h.encode(tftypes.NewValue(h.schemaType, nil)), Config: h.encode(tftypes.NewValue(h.schemaType, nil)),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.errorOf(resp.Diagnostics)
}

func TestDestroyArchives(t *testing.T) {
	h := newHarness(t)
	h.apply(config(nil))
	if err := h.destroy(); err != nil {
		t.Fatal(err)
	}
	h.expectWrites("POST", "DELETE")
	if err := h.destroy(); err != nil {
		t.Fatalf("an alert already archived: %v", err)
	}
}

func TestImport(t *testing.T) {
	h := newHarness(t)
	h.apply(config(object{"tag_ids": []any{"t1"}}))
	if err := h.tryImport(); err != nil {
		t.Fatal(err)
	}
	imported := h.current()
	expect(t, "queries", imported["queries"], []any{object{
		"type": "cost", "name": "a", "chart_type": "LINE", "cost_type": "cost", "currency": "USD", "group_by": []any{},
		"filter": "cos_service_name == \"AmazonEC2\"",
	}})
	expect(t, "tags", imported["tag_ids"], []any{"t1"})
	delete(imported, "id")
	h.expectChange(imported, false, "after an import")
}

func TestUnsupportedAlert(t *testing.T) {
	h := newHarness(t)
	h.apply(config(nil))
	h.api.alert["condition"] = nil
	h.api.alert["unsupported"] = []any{"thresholds of an older alert, which has no condition"}
	if err := h.tryImport(); err == nil || !strings.Contains(err.Error(), "thresholds of an older alert") {
		t.Fatalf("import error = %v", err)
	}
}

func TestLosingTheScopeWarns(t *testing.T) {
	h := newHarness(t)
	scoped := config(object{"scope_id": "scope-1"})
	h.apply(scoped)
	h.plan(with(scoped, object{"scope_id": tftypes.UnknownValue}))
	h.plan(with(scoped, object{"scope_id": "scope-2"}))
	if len(h.warnings) > 0 {
		t.Fatalf("warnings = %q", h.warnings)
	}
	h.plan(config(nil))
	if len(h.warnings) != 1 || !strings.Contains(h.warnings[0], "whole organization") {
		t.Fatalf("warnings = %q", h.warnings)
	}
}

func TestAccess(t *testing.T) {
	shared := config(object{"access": object{"organization": "READER", "teams": object{"team-1": "ADMIN"}}})

	h := newHarness(t)
	h.apply(shared)
	h.expectWrites("POST", "PUT access")
	h.expectChange(shared, false, "after the create")
	changed := with(shared, object{"access": object{"teams": object{"team-1": "ADMIN"}}})
	h.apply(changed)
	h.expectWrites("PUT access")
	h.expectChange(changed, false, "after changing the access")

	h = newHarness(t)
	h.api.limitedKey = true
	if err := h.tryApply(shared); err == nil {
		t.Fatal("a limited key set the access")
	}
	h.expectWrites()

	h = newHarness(t)
	h.api.rejectAccess = true
	if err := h.tryApply(shared); err == nil {
		t.Fatal("no error when the access was refused")
	}
	if h.current()["id"] != "alert-1" {
		t.Fatalf("the created alert is not in state: %v", h.current())
	}
}

func TestFailedUpdateKeepsTheState(t *testing.T) {
	h := newHarness(t)
	h.apply(config(nil))
	h.api.refusal = "INVALID_CONDITION"
	err := h.tryApply(config(object{"condition": "b > 1"}))
	if err == nil || !strings.Contains(err.Error(), "INVALID_CONDITION") {
		t.Fatalf("error = %v", err)
	}
	expect(t, "condition", h.current()["condition"], "rollingSum(a, 7, DAY) > 1000")
}

func TestValidate(t *testing.T) {
	notification := func(extra object) object { return config(object{"notification": extra}) }
	dedup := func(extra object) object { return config(object{"dedup": extra}) }
	cases := map[string]struct {
		config object
		want   string
	}{
		"valid":                 {config(nil), ""},
		"unknown destination":   {notification(object{"channel": "SLACK", "slack_channel_id": tftypes.UnknownValue}), ""},
		"unknown channel":       {notification(object{"channel": tftypes.UnknownValue, "slack_channel_id": "C1"}), ""},
		"unknown emails":        {notification(object{"channel": "EMAIL", "emails": tftypes.UnknownValue}), ""},
		"unknown email":         {notification(object{"channel": "EMAIL", "emails": []any{tftypes.UnknownValue}}), ""},
		"unknown blocks":        {config(object{"notification": tftypes.UnknownValue, "dedup": tftypes.UnknownValue, "queries": tftypes.UnknownValue}), ""},
		"no dedup":              {config(object{"dedup": nil}), ""},
		"no name":               {config(object{"name": " "}), "name"},
		"no condition":          {config(object{"condition": " "}), "condition"},
		"no series":             {config(object{"queries": []any{}}), "Invalid number of series"},
		"same name twice":       {config(object{"queries": []any{cost(nil), cost(nil)}}), "Duplicate series name"},
		"donut":                 {config(object{"queries": []any{cost(object{"chart_type": "DONUT"})}}), "chart_type"},
		"gauge":                 {config(object{"queries": []any{cost(object{"chart_type": "GAUGE"})}}), "chart_type"},
		"invalid channel":       {notification(object{"channel": "SMS"}), "channel"},
		"missing slack channel": {notification(object{"channel": "SLACK"}), "slack_channel_id is required when channel is SLACK"},
		"missing teams channel": {notification(object{"channel": "TEAMS"}), "teams_channel_id is required when channel is TEAMS"},
		"no email":              {notification(object{"channel": "EMAIL", "emails": []any{}}), "emails is required when channel is EMAIL"},
		"invalid email":         {notification(object{"channel": "EMAIL", "emails": []any{"nope"}}), "not an email address"},
		"other destination":     {notification(object{"channel": "SLACK", "slack_channel_id": "C1", "emails": []any{"a@acme.com"}}), "emails must not be set when channel is SLACK"},
		"calendar with days":    {dedup(object{"kind": "CALENDAR", "calendar_unit": "WEEK", "window_days": 3}), "window_days must not be set when kind is CALENDAR"},
		"rolling with no days":  {dedup(object{"kind": "ROLLING"}), "window_days is required when kind is ROLLING"},
		"zero days":             {dedup(object{"kind": "ROLLING", "window_days": 0}), "window_days"},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			err := newHarness(t).validate(test.config)
			if test.want == "" && err != nil {
				t.Fatal(err)
			}
			if test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}
