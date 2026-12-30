---
page_title: "costory_cost_alert Resource - costory"
subcategory: ""
description: |-
  Manages a Costory cost alert: the series it watches, the condition that fires it, and where it is sent. Destroying it archives the alert, which can be restored in the Costory UI for 30 days. For an alert on a budget, use costory_budget_alert.
---

# costory_cost_alert (Resource)

Manages a Costory cost alert: the series it watches, the condition that fires it, and where it is sent. Destroying it archives the alert, which can be restored in the Costory UI for 30 days. For an alert on a budget, use `costory_budget_alert`.

## Example Usage

```terraform
# Watches every GCP service, and fires for those above 1,000 EUR a week that jump by over 20%.
resource "costory_cost_alert" "gcp_weekly_jump" {
  name = "GCP weekly jump"

  queries = [
    {
      type     = "cost"
      name     = "a"
      filter   = "cos_provider == 'GCP'"
      group_by = ["cos_service_name"]
      currency = "EUR"
    },
  ]

  condition = <<-EOT
    rollingSum(a, 7, DAY) > 1000
    and rollingSum(a, 7, DAY) > 1.2 * timeShift(rollingSum(a, 7, DAY), 7, DAY)
  EOT

  dedup        = { kind = "CALENDAR", calendar_unit = "WEEK" }
  notification = { channel = "SLACK", slack_channel_id = "C0123456789" }
}
```

## An alert for a team

```terraform
# One alert per team, on the costs of the team and in its own channel.
resource "costory_team" "platform" {
  name       = "Platform"
  visibility = "PUBLIC"

  scope       = "cos_team == 'platform'"
  destination = { slack_channel_id = "C0123456789" }
}

resource "costory_cost_alert" "platform_daily_cap" {
  name      = "Platform daily cap"
  scope_id  = costory_team.platform.scope_id
  queries   = [{ type = "cost", name = "a" }]
  condition = "a > 5000"

  dedup = { kind = "CALENDAR", calendar_unit = "WEEK" }
  notification = {
    channel          = "SLACK"
    slack_channel_id = costory_team.platform.destination.slack_channel_id
  }
  access = { teams = { (costory_team.platform.id) = "EDITOR" } }

  # A team with no scope, or with several, has a null scope_id. The alert would
  # then watch the whole organization.
  lifecycle {
    precondition {
      condition     = costory_team.platform.scope_id != null
      error_message = "The Platform team needs exactly one scope."
    }
  }
}
```

## Ratios and external metrics

```terraform
# The share of a cost in another one.
locals {
  ec2_usage = "cos_service_name == 'AmazonEC2' && cos_charge_category == 'Usage'"
}

resource "costory_cost_alert" "savings_plan_coverage" {
  name = "Savings Plan coverage under 80%"

  queries = [
    {
      type      = "cost"
      name      = "a"
      alias     = "Covered by Savings Plans"
      cost_type = "contracted_cost"
      filter    = "${local.ec2_usage} && cos_pricing_model == 'Savings Plan'"
    },
    {
      type      = "cost"
      name      = "b"
      alias     = "All EC2 usage"
      cost_type = "contracted_cost"
      filter    = local.ec2_usage
    },
  ]
  condition = "a / b < 0.8"

  dedup        = { kind = "ROLLING", window_days = 14 }
  notification = { channel = "EMAIL", emails = ["finops@example.com"] }
}

# A cost compared with requests counted by Datadog.
resource "costory_cost_alert" "cost_per_request" {
  name = "API cost per 1,000 requests"

  queries = [
    {
      type   = "cost"
      name   = "a"
      filter = "cos_service_name == 'AmazonECS'"
    },
    {
      type           = "externalMetric"
      name           = "b"
      alias          = "API requests"
      provider       = "datadog"
      integration_id = "your-datadog-integration-id"
      metric_name    = "trace.http.request.hits"
      aggregator     = "SUM"
    },
  ]
  condition = "rollingSum(a, 7, DAY) / rollingSum(b, 7, DAY) * 1000 > 0.02"

  dedup        = { kind = "CALENDAR", calendar_unit = "WEEK" }
  notification = { channel = "SLACK", slack_channel_id = "C0123456789" }
}
```

## Condition

The condition is the formula of the Costory UI, so it can be copied both ways. It reads each series by its `name`.

- Operators: `+ - * /`, `> >= < <= == !=`, `and`, `or`, `not`, `abs()` and parentheses.
- Windows: `rollingSum(a, 7, DAY)`, `weekToDateSum(a)`, `monthToDateSum(a)`, `lastWeekSum(a)`, `lastWeekAvg(a)`, `lastMonthSum(a)`, `lastMonthAvg(a)`.
- `timeShift(a, 7, DAY)` reads an earlier value, in `DAY` or `WEEK`. It can wrap a window. It does not work on a budget, a formula or an external metric.
- `neverSeen(a) > 0` fires when costs appear on a new value of the split. It needs a `cost` or `usage` series with one `group_by` column.

A mistake in the condition, a series or a column is found at apply, and nothing is saved.

## Good to know

- An apply never sends a message. An alert whose condition is already true sends one at its next check.
- Changing the condition, the scope, `dedup` or what a series measures makes the alert notify again about a group it already notified. Changing a name, an alias, a chart type or a color does not.
- Put the main cost series first: the chart of the message shows it.
- `scope_id` filters the cost and usage series, not the other ones.
- An external metric read from a table also needs `date_column`, `metric_column` and `gap_filling_method`.
- The snooze, the layout of the message and the scout are not managed by Terraform. An update keeps them. A new alert gets the default message.
- An alert archived or deleted in the Costory UI is created again by the next apply.

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `condition` (String) When the alert fires, as a formula over the names of the series, for example `rollingSum(a, 7, DAY) > 1000`. It is checked every day, and can be written on several lines.
- `name` (String) Name of the alert.
- `notification` (Attributes) Where the alert is sent. Costory does not check the destination before the alert fires. (see [below for nested schema](#nestedatt--notification))
- `queries` (Attributes List) Series that the condition reads, by their `name`. At most 26. (see [below for nested schema](#nestedatt--queries))

### Optional

- `access` (Attributes) Who can access the alert. Requires a full-access API key. Teams and the organization lose access when they are not listed. People who have access individually keep it and are not shown. A new alert is open to the organization as Editor until Terraform sets `access`, right after creating it. When never set, Terraform leaves the permissions alone. Removing it after it was set also leaves them as they are. (see [below for nested schema](#nestedatt--access))
- `dedup` (Attributes) How often the alert can notify about the same group. Left out: the alert notifies every time it fires. (see [below for nested schema](#nestedatt--dedup))
- `description` (String) Description of the alert.
- `scope_id` (String) ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies to the `cost` and `usage` series. Omit it to watch the whole organization.
- `tag_ids` (Set of String) IDs of the tags on the alert. When never set, Terraform leaves the tags alone. Removing it after it was set removes the tags.

### Read-Only

- `id` (String) Cost alert ID.

<a id="nestedatt--notification"></a>
### Nested Schema for `notification`

Required:

- `channel` (String) Notification channel. One of: `SLACK`, `TEAMS`, `EMAIL`.

Optional:

- `emails` (Set of String) Email recipients. Required (at least one) when `channel` is `EMAIL`; must be unset otherwise.
- `slack_channel_id` (String) Slack channel ID. Required when `channel` is `SLACK`; must be unset otherwise.
- `teams_channel_id` (String) Microsoft Teams channel ID. Required when `channel` is `TEAMS`; must be unset otherwise.


<a id="nestedatt--queries"></a>
### Nested Schema for `queries`

Required:

- `name` (String) Short name used in formulas, such as `a`: letters, digits and underscores. Put the label in `alias`.
- `type` (String) What the series measures. One of: `cost`, `usage`, `metric`, `formula`, `budget`, `externalMetric`.

Optional:

- `aggregator` (String) How values are combined over each step. Defaults to `SUM`; an `externalMetric` with no `query` has no default. Only for `cost`, `usage`, `metric`, `externalMetric`. One of: `SUM`, `AVG`, `MAX`, `MIN`.
- `alias` (String) Label shown in the chart, at most 50 characters.
- `budget_line_value` (String) Draws one line of the budget, by its value. Omit it for the whole budget. Only for `budget`.
- `budget_version_id` (String) ID of a budget version, such as `costory_budget.aws.version_ids["Initial"]`. Only for `budget`.
- `chart_type` (String) How the series is drawn. One of: `LINE`, `BAR`, `AREA`, `TABLE`, `WATERFALL`. It only changes the chart in the Costory UI, not when the alert fires.
- `color_index` (Number) Position of the color in the palette, from 0, for a series with no split. Defaults to the position of the series in `queries`.
- `color_palette` (String) Colors of a series split by columns. Defaults to `DEFAULT`. Only for `cost`, `usage`, `metric`, `budget`, `externalMetric`. One of: `DEFAULT`, `PIYG`, `RDYLBU`, `CLASSIC`.
- `conditions` (String) Filter, in the syntax of the provider. Only for `externalMetric`.
- `cost_type` (String) Cost metric. One of: `amortized_cost`, `contracted_cost`, `cost`, `cost_without_promotions`, `effective_cost`, `list_cost`, `net_amortized_cost`, `net_unblended_cost`, `unblended_cost`. Defaults to `cost`. Only for `cost`.
- `currency` (String) Currency of the costs. One of: `USD`, `EUR`, `GBP`, `CNY`, `KRW`. Defaults to `USD`. Only for `cost`.
- `date_column` (String) Date column, for a metric read from a table. Only for `externalMetric`.
- `exclude_group_by_value` (Attributes) Leaves out the values that already had costs before the period, to show only the new ones. Needs one `group_by` column. Only for `cost`, `usage`. (see [below for nested schema](#nestedatt--queries--exclude_group_by_value))
- `filter` (String) Cost filter as a CEL expression, for example `cos_service_name == "AmazonEC2"`. Only for `cost`, `usage`.
- `formula` (String) Formula over the names of other series, for example `a / b`. Only for `formula`.
- `gap_filling_method` (String) How days with no value are filled. Needed for a metric read from a table. Only for `externalMetric`. One of: `ZERO`, `FORWARD_FILL`, `LINEAR_INTERPOLATION`, `SPREAD`.
- `group_by` (List of String) Columns that split the series, in order. The condition is then checked for each group, and one message lists the groups that fire. A `budget` series accepts one column. All split series of an alert need the same columns. Only for `cost`, `usage`, `metric`, `budget`.
- `group_by_fields` (List of String) Fields of the provider that split the series, at most 7. Only for `externalMetric`.
- `integration_id` (String) ID of the integration that reads the metric. Only for `externalMetric`.
- `metric_column` (String) Value column, for a metric read from a table. Only for `externalMetric`.
- `metric_id` (String) ID of the usage metric or of the saved metric. Only for `usage`, `metric`.
- `metric_name` (String) Name of the metric at the provider, or of the table. Only for `externalMetric`.
- `provider` (String) Provider of the metric. It must match the integration. Only for `externalMetric`. One of: `amplitude`, `azurestorage`, `bigquery`, `cloudmonitoring`, `cloudwatch`, `datadog`, `push`, `s3`, `snowflake`, `tsuga`.
- `query` (String) Datadog query, sent as is. When it is set, `metric_name`, `aggregator`, `group_by_fields` and `conditions` have no effect. Only for `externalMetric`.
- `raw_metric` (String) Name of the metric in its source, when `metric_id` does not hold it. Only for `metric`.
- `reducer` (String) How the steps are combined into the total. Only for `cost`, `usage`, `metric`. One of: `SUM`, `AVG`, `MAX`, `MIN`.
- `rolling_aggregation` (Attributes) Combines each step with the ones before it. The condition only sees it through a `formula` series: where it reads the series by name, use a window such as `monthToDateSum(a)` instead. (see [below for nested schema](#nestedatt--queries--rolling_aggregation))
- `shift_amount` (Number) Moves the series in time by this many `shift_unit`, for example `1` to draw the month before. Only for `cost`, `usage`, `metric`, `formula`.
- `shift_unit` (String) Unit of `shift_amount`. Only for `cost`, `usage`, `metric`, `formula`. One of: `DAY`, `WEEK`, `MONTH`.
- `unit_override` (String) Unit shown with the values, for example `%` or `USD`. Only for `metric`, `formula`, `externalMetric`.
- `visible` (Boolean) Set to `false` to hide the series. Formulas can still use it.

<a id="nestedatt--queries--exclude_group_by_value"></a>
### Nested Schema for `queries.exclude_group_by_value`

Required:

- `source` (Attributes) Where the known values come from. (see [below for nested schema](#nestedatt--queries--exclude_group_by_value--source))

<a id="nestedatt--queries--exclude_group_by_value--source"></a>
### Nested Schema for `queries.exclude_group_by_value.source`

Required:

- `type` (String) `indexation`.



<a id="nestedatt--queries--rolling_aggregation"></a>
### Nested Schema for `queries.rolling_aggregation`

Required:

- `aggregator` (String) One of: `SUM`, `AVG`, `MAX`, `MIN`.
- `window` (Attributes) Steps to combine. Set exactly one attribute. (see [below for nested schema](#nestedatt--queries--rolling_aggregation--window))

<a id="nestedatt--queries--rolling_aggregation--window"></a>
### Nested Schema for `queries.rolling_aggregation.window`

Optional:

- `preset` (String) Since the start of the week or month. One of: `WEEK`, `MONTH`.
- `previous_preset` (String) The whole previous week or month. One of: `WEEK`, `MONTH`.
- `relative_days` (Number) This many days back.




<a id="nestedatt--access"></a>
### Nested Schema for `access`

Optional:

- `organization` (String) Role of everyone in the organization. One of: `READER`, `EDITOR`. Omit it to give the organization no access.
- `teams` (Map of String) Role of each team, keyed by team ID. One of: `READER`, `EDITOR`, `ADMIN` ("Can manage" in the Costory UI).


<a id="nestedatt--dedup"></a>
### Nested Schema for `dedup`

Required:

- `kind` (String) `CALENDAR` notifies once per week or month. `ROLLING` notifies once every `window_days` days.

Optional:

- `calendar_unit` (String) One of: `WEEK`, `MONTH`. Required when `kind` is `CALENDAR`; must be unset otherwise.
- `window_days` (Number) Number of days. Required when `kind` is `ROLLING`; must be unset otherwise.

## Import

Write an `import` block, then let Terraform write the configuration with
`terraform plan -generate-config-out=alert.tf`:

```terraform
import {
  to = costory_cost_alert.gcp_weekly_jump
  id = "your-alert-id"
}
```

An older alert that fires on thresholds has no condition, and cannot be imported. The error names the reason.
An alert that notifies every time it fires has no `dedup`: the generated configuration leaves the block out, and the alert keeps notifying every time.
