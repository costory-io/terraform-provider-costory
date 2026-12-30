---
page_title: "costory_report Resource - costory"
subcategory: ""
description: |-
  Manages a Costory report: its schedule, its widgets, who receives it, and optionally its tags and who can access it. An apply never sends the report. Destroying it archives the report. Changes made in the Costory UI are overwritten on the next apply, including widgets and destinations added there.
---

# costory_report (Resource)

Manages a Costory report: its schedule, its widgets, who receives it, and optionally its tags and who can access it. An apply never sends the report. Destroying it archives the report. Changes made in the Costory UI are overwritten on the next apply, including widgets and destinations added there.

## Example Usage

```terraform
terraform {
  required_providers {
    costory = {
      source  = "costory-io/costory"
      version = ">= 0.1.0"
    }
  }
}

variable "costory_api_token" {
  type        = string
  description = "Costory API token."
  sensitive   = true
}

provider "costory" {
  token = var.costory_api_token
}

resource "costory_report" "weekly_gcp" {
  name     = "Weekly GCP costs"
  schedule = { period = "WEEKLY", weekday = 1 } # 0 = Sunday, 1 = Monday

  # Widgets follow these settings unless they set their own.
  report_context = {
    date_preset = "LAST_WEEK"
    group_by    = "cos_service_name"
    filter      = "cos_provider == 'GCP'"
    currency    = "EUR"
  }

  # Sent in this order.
  widgets = [
    {
      type = "TEXT"
      # Or file("${path.module}/intro.md")
      content_markdown = "Costs of the last week, in euros."
    },
    {
      type    = "DIGEST"
      title   = "What changed"
      agg_by  = "Week"
      queries = [{ type = "cost", name = "a" }]
    },
    {
      type        = "GRAPH_SNAPSHOT"
      title       = "Daily cost by region"
      date_preset = "TRAILING_30_DAYS"
      agg_by      = "Day"
      queries     = [{ type = "cost", name = "a", group_by = ["cos_region"] }]
    },
  ]

  destinations = [
    { channel = "SLACK", slack_channel_id = "C0123456789" },
    { channel = "EMAIL", emails = ["ada@example.com", "grace@example.com"] },
  ]
}
```

## One copy per team or per filter

```terraform
# Each team receives its own costs, where it is notified.
resource "costory_report" "per_team" {
  name = "Monthly team costs"

  schedule = {
    period       = "MONTHLY"
    first_run_at = "2027-02-03" # a monthly report goes out on the 3rd
  }

  report_context = {
    date_preset = "LAST_MONTH"
    group_by    = "cos_service_name"
  }

  widgets = [
    {
      type    = "TOP_FLOP"
      title   = "Biggest moves"
      cut_off = 50 # leaves out changes below 50
      queries = [{ type = "cost", name = "a" }]
    },
  ]

  team_copies = {
    mode     = "ONLY"
    team_ids = ["your-team-id", "another-team-id"]
  }

  # And one copy per filter, each with its own channel.
  filter_copies = [
    {
      label       = "Europe"
      filter      = "cos_region.startsWith('eu-')"
      destination = { channel = "SLACK", slack_channel_id = "C0EUROPE000" }
    },
  ]
}
```

## Other settings for one destination

```terraform
# One report, with other settings for some of its destinations.
resource "costory_report" "overview" {
  name     = "Daily overview"
  schedule = { period = "WEEKDAYS" }

  report_context = {
    date_preset = "TRAILING_7_DAYS"
    group_by    = "cos_service_name"
  }

  widgets = [
    {
      type    = "GRAPH_SNAPSHOT"
      title   = "Share by service"
      queries = [{ type = "cost", name = "a", chart_type = "DONUT", color_palette = "PIYG" }]
    },
    { type = "DIVIDER" },
    { type = "DASHBOARD_PDF", title = "FinOps overview", dashboard_id = "your-dashboard-id" },
  ]

  destinations = [
    { channel = "SLACK", slack_channel_id = "C0123456789" },
    {
      channel          = "SLACK"
      slack_channel_id = "C0EUROPE000"
      report_context   = { filter = "cos_region.startsWith('eu-')", date_preset = "LAST_MONTH" }
    },
    { channel = "EMAIL", all_users = true }, # every active user
    { team_id = "your-team-id" },            # where the team is notified
  ]
}
```

## Good to know

- A new report can go out on the day it is created, when that day matches the schedule. `schedule.first_run_at` picks the day of the first send instead, so choose a day of the schedule: the 3rd for `MONTHLY`. It has no effect after the first send.
- `status = "INACTIVE"` pauses the report. A report with no `schedule` is only sent from the app.
- Destinations and copies keep their past sends when others are added or removed. A destination is found by its channel or address, and a copy by its `label`.
- A team that has no scope or no destination receives no copy. `costory_team` sets both.
- A copy filters costs and usage. Saved and external metrics are the same in every copy. A budget with no `budget_line_value` is filtered only when the copy matches one of its lines, else every recipient sees the whole budget. The same goes for an attached dashboard. The plan warns about them.
- `extend_dashboard_conditions = false` ignores the `filter` of the report. The `scope_id` of the report still applies, unless the widget has its own.
- Terraform compares lists by position. A widget added at the top shows the next ones as changed in the plan, but they stay the same widgets in Costory.
- Costory does not check a channel ID before the first send.
- `terraform destroy` archives the report. Applying again creates a new one.
- A team with no scope, or with several, has a null `scope_id`, and the report would show all costs. Add this to the resource of the report to stop there:

```terraform
lifecycle {
  precondition {
    condition     = costory_team.platform.scope_id != null
    error_message = "The Platform team needs exactly one scope."
  }
}
```

<!-- schema generated by tfplugindocs -->
## Schema

### Required

- `name` (String) Name of the report.
- `widgets` (Attributes List) Widgets, in the order they are sent. (see [below for nested schema](#nestedatt--widgets))

### Optional

- `access` (Attributes) Who can access the report. Requires a full-access API key. Teams and the organization lose access when they are not listed. People who have access individually keep it and are not shown. A new report is open to the organization as Editor until Terraform sets `access`, right after creating it. When never set, Terraform leaves the permissions alone. Removing it after it was set also leaves them as they are. (see [below for nested schema](#nestedatt--access))
- `description` (String) Description of the report.
- `destinations` (Attributes List) Who receives the report: one entry per channel or group of emails. Required unless the report has copies. (see [below for nested schema](#nestedatt--destinations))
- `filter_copies` (Attributes List) One copy per entry, each with its own filter and destination. At most 50. (see [below for nested schema](#nestedatt--filter_copies))
- `report_context` (Attributes) Settings that every widget follows unless it sets its own. (see [below for nested schema](#nestedatt--report_context))
- `schedule` (Attributes) When the report is sent, once the cost data of the day is there. Omit it for a report that is only sent from the app. (see [below for nested schema](#nestedatt--schedule))
- `scout` (String) Name or ID of the scout that writes about the report.
- `status` (String) `INACTIVE` pauses the report. Defaults to `ACTIVE`. One of: `ACTIVE`, `INACTIVE`.
- `tag_ids` (Set of String) IDs of the tags on the report. When never set, Terraform leaves the tags alone. Removing it after it was set removes the tags.
- `team_copies` (Attributes) One copy per team, with the costs of its scopes, sent where the team is notified. A team with no scope or no destination is skipped. (see [below for nested schema](#nestedatt--team_copies))

### Read-Only

- `id` (String) Report ID.

<a id="nestedatt--widgets"></a>
### Nested Schema for `widgets`

Required:

- `type` (String) Kind of widget. A `DIVIDER` sends what follows it in the Slack thread; a report has at most one. One of: `GRAPH_SNAPSHOT`, `DIGEST`, `TOP_FLOP`, `TEXT`, `DASHBOARD_PDF`, `DIVIDER`.

Optional:

- `additional_group_by` (List of String) Columns that add deeper levels, in order. Only for `DIGEST`.
- `agg_by` (String) Step of the series. `Period` gives one value for the whole period. Defaults to `Period` for `DONUT`, `GAUGE` and `TREEMAP`, else to `Month`. One of: `Hour`, `Day`, `Week`, `Month`, `Period`.
- `compare` (Attributes) Compares the period with another one. Use `{}` for the previous period as a waterfall. A digest always compares: set this for another period. Only for `GRAPH_SNAPSHOT`, `DIGEST`. (see [below for nested schema](#nestedatt--widgets--compare))
- `comparison` (Attributes) What the period is compared with. Defaults to the previous period. Only for `TOP_FLOP`, `TEXT`. (see [below for nested schema](#nestedatt--widgets--comparison))
- `content_markdown` (String) Markdown text, with Liquid templates. `file("intro.md")` works well here. Only for `TEXT`.
- `cut_off` (Number) Leaves out the changes below this amount. Defaults to 10, also for `0`. Only for `TOP_FLOP`.
- `dashboard_id` (String) ID of the dashboard to attach as a PDF. Only for `DASHBOARD_PDF`.
- `date_preset` (String) Period of this widget, in place of the one of the report. One of: `TRAILING_1_DAYS`, `TRAILING_3_DAYS`, `TRAILING_7_DAYS`, `TRAILING_30_DAYS`, `TRAILING_45_DAYS`, `TRAILING_90_DAYS`, `TRAILING_14_WEEKS`, `MTD`, `QTD`, `YTD`, `CURRENT_MONTH`, `CURRENT_QUARTER`, `CURRENT_YEAR`, `LAST_WEEK`, `LAST_MONTH`, `LAST_3_MONTHS`, `LAST_6_MONTHS`, `LAST_12_MONTHS`, `LAST_4_YEARS`, `LAST_INVOICE_MONTH`.
- `description` (String) Description of the widget.
- `display` (String) How the changes are shown. Defaults to `tree`. Only for `DIGEST`. One of: `tree`, `table`, `summary`.
- `display_options` (Attributes) How a table, a KPI or a gauge is shown. Only for `GRAPH_SNAPSHOT`. (see [below for nested schema](#nestedatt--widgets--display_options))
- `enable_ai_investigation` (Boolean) Set to `true` to have the AI investigate the largest changes. The report waits for its answer. Only for `DIGEST`.
- `extend_dashboard_conditions` (Boolean) Set to `false` to ignore the `filter` of the report.
- `flop_n` (Number) Number of largest decreases, from 0 to 100. Defaults to 5. Only for `TOP_FLOP`.
- `forecast_days` (Number) Days to forecast after the period. For the end of the current month, quarter or year, use a `CURRENT_*` `date_preset` instead.
- `from` (String) First day of a fixed period, as `YYYY-MM-DD`.
- `limit` (Number) Number of groups drawn before the rest is summed as Others. Defaults to a number that fits the chart. For a table, set `display_options.top_n` instead. Only for `GRAPH_SNAPSHOT`.
- `min_absolute_diff` (Number) Leaves out the changes below this amount. Defaults to 100. Only for `DIGEST`.
- `min_relative_diff` (Number) Leaves out the changes below this percentage. Defaults to 5. Only for `DIGEST`.
- `queries` (Attributes List) Series of the widget, from 1 to 26. A `TEXT` uses them in its Liquid template, and reads the cost of the report by default. Only for `GRAPH_SNAPSHOT`, `DIGEST`, `TOP_FLOP`, `TEXT`. (see [below for nested schema](#nestedatt--widgets--queries))
- `scope_id` (String) ID of a team scope for this widget, in place of the one of the report.
- `show_delta` (Boolean) Shows the change as an amount. Defaults to `true`. Only for `DIGEST`.
- `show_relative_delta` (Boolean) Shows the change in percent. Defaults to `true`. Only for `DIGEST`.
- `show_value` (Boolean) Shows the cost of each row. Defaults to `true`. Only for `DIGEST`.
- `title` (String) Title of the widget.
- `to` (String) Last day of a fixed period, as `YYYY-MM-DD`.
- `top_largest_absolute_change` (Number) Number of largest changes shown at each level, from 1 to 100. Defaults to 20. Only for `DIGEST`.
- `top_n` (Number) Number of largest increases, from 0 to 100. Defaults to 5. Only for `TOP_FLOP`.
- `use_dashboard_group_by` (Boolean) Set to `false` to leave out the column of the report. `additional_group_by` then gives the first level. Only for `DIGEST`.

<a id="nestedatt--widgets--compare"></a>
### Nested Schema for `widgets.compare`

Optional:

- `chart_type` (String) How the comparison is drawn. Defaults to `WATERFALL`. One of: `WATERFALL`, `TABLE`, `KPI_BREAKDOWN`.
- `from` (String) First day to compare with, as `YYYY-MM-DD`. Defaults to the previous period.
- `to` (String) Last day to compare with, as `YYYY-MM-DD`.


<a id="nestedatt--widgets--comparison"></a>
### Nested Schema for `widgets.comparison`

Required:

- `kind` (String) `CUSTOM` needs `from` and `to`. One of: `PREVIOUS_PERIOD`, `CUSTOM`.

Optional:

- `from` (String) First day to compare with, as `YYYY-MM-DD`.
- `to` (String) Last day to compare with, as `YYYY-MM-DD`.


<a id="nestedatt--widgets--display_options"></a>
### Nested Schema for `widgets.display_options`

Optional:

- `gauge` (Attributes) Options of a `GAUGE`. (see [below for nested schema](#nestedatt--widgets--display_options--gauge))
- `hide_empty_rows` (Boolean) Hides the rows of a table that are close to zero.
- `kpi` (Attributes) Options of a KPI: a `compare` with `chart_type = "KPI_BREAKDOWN"`. (see [below for nested schema](#nestedatt--widgets--display_options--kpi))
- `pivot` (Attributes) What the rows and columns of a table are. Each axis is used once. (see [below for nested schema](#nestedatt--widgets--display_options--pivot))
- `precision` (Number) Number of decimals, from 0 to 6.
- `series` (Attributes Map) How each series is shown in a table, keyed by the name of the series. (see [below for nested schema](#nestedatt--widgets--display_options--series))
- `show_total` (Boolean) Shows a total in a table.
- `sort` (Attributes) Order of the rows of a table. (see [below for nested schema](#nestedatt--widgets--display_options--sort))
- `top_n` (Number) Number of rows of a table, from 1 to 100.

<a id="nestedatt--widgets--display_options--gauge"></a>
### Nested Schema for `widgets.display_options.gauge`

Optional:

- `color_by` (String) What picks the color. Defaults to `forecast` when there is one. One of: `forecast`, `actual`.
- `empty_text` (String) Text shown when the maximum is missing.
- `max` (Attributes) What a full gauge is. (see [below for nested schema](#nestedatt--widgets--display_options--gauge--max))
- `show` (Attributes) What the gauge shows. Everything by default. (see [below for nested schema](#nestedatt--widgets--display_options--gauge--show))
- `thresholds` (Attributes) Colors by percentage of the maximum. (see [below for nested schema](#nestedatt--widgets--display_options--gauge--thresholds))
- `value` (String) Name of the series that fills the gauge.

<a id="nestedatt--widgets--display_options--gauge--max"></a>
### Nested Schema for `widgets.display_options.gauge.max`

Required:

- `kind` (String) Where the maximum comes from. One of: `query`, `fixed`.

Optional:

- `query` (String) Name of the series, usually a budget. For the kind `query`.
- `value` (Number) Number, where 1 is 100% for a series in `%`. For the kind `fixed`.


<a id="nestedatt--widgets--display_options--gauge--show"></a>
### Nested Schema for `widgets.display_options.gauge.show`

Optional:

- `amount` (Boolean) Shows the amount.
- `forecast` (Boolean) Shows the forecast.
- `status` (Boolean) Shows the status.


<a id="nestedatt--widgets--display_options--gauge--thresholds"></a>
### Nested Schema for `widgets.display_options.gauge.thresholds`

Required:

- `base` (Attributes) Color and label below the first step. (see [below for nested schema](#nestedatt--widgets--display_options--gauge--thresholds--base))
- `steps` (Attributes List) Steps of the color, where `from` is a percentage: 80 is 80%. The highest one reached applies. (see [below for nested schema](#nestedatt--widgets--display_options--gauge--thresholds--steps))

<a id="nestedatt--widgets--display_options--gauge--thresholds--base"></a>
### Nested Schema for `widgets.display_options.gauge.thresholds.base`

Required:

- `label` (String) Word shown with the color.
- `status` (String) Color. One of: `good`, `bad`, `warning`, `neutral`.


<a id="nestedatt--widgets--display_options--gauge--thresholds--steps"></a>
### Nested Schema for `widgets.display_options.gauge.thresholds.steps`

Required:

- `from` (Number) Value from which the step applies.
- `label` (String) Word shown with the color.
- `status` (String) Color of the step. One of: `good`, `bad`, `warning`, `neutral`.

Optional:

- `forecast_label` (String) Replaces `label` when only the forecast reaches the step.




<a id="nestedatt--widgets--display_options--kpi"></a>
### Nested Schema for `widgets.display_options.kpi`

Optional:

- `align` (String) Position of the text. One of: `left`, `center`.
- `color_mode` (String) What takes the color. One of: `badge`, `value`, `background`.
- `empty_text` (String) Text shown when there is no data.
- `queries` (Attributes Map) Colors of each tile, keyed by the name of the series. (see [below for nested schema](#nestedatt--widgets--display_options--kpi--queries))
- `show` (Attributes) What the tile shows. Everything by default. (see [below for nested schema](#nestedatt--widgets--display_options--kpi--show))

<a id="nestedatt--widgets--display_options--kpi--queries"></a>
### Nested Schema for `widgets.display_options.kpi.queries`

Optional:

- `good_when` (String) Direction that is good. One of: `down`, `up`, `neutral`.
- `thresholds` (Attributes) Colors by value. They replace `good_when`. (see [below for nested schema](#nestedatt--widgets--display_options--kpi--queries--thresholds))

<a id="nestedatt--widgets--display_options--kpi--queries--thresholds"></a>
### Nested Schema for `widgets.display_options.kpi.queries.thresholds`

Required:

- `base` (String) Color below the first step. One of: `good`, `bad`, `warning`, `neutral`.
- `on` (String) What the steps apply to. One of: `changePct`, `value`.
- `steps` (Attributes List) Steps of the color. The highest one reached applies. (see [below for nested schema](#nestedatt--widgets--display_options--kpi--queries--thresholds--steps))

<a id="nestedatt--widgets--display_options--kpi--queries--thresholds--steps"></a>
### Nested Schema for `widgets.display_options.kpi.queries.thresholds.steps`

Required:

- `from` (Number) Value from which the step applies.
- `status` (String) Color of the step. One of: `good`, `bad`, `warning`, `neutral`.




<a id="nestedatt--widgets--display_options--kpi--show"></a>
### Nested Schema for `widgets.display_options.kpi.show`

Optional:

- `change_amount` (Boolean) Shows the change as an amount.
- `change_pct` (Boolean) Shows the change in percent.
- `previous` (Boolean) Shows the previous value.



<a id="nestedatt--widgets--display_options--pivot"></a>
### Nested Schema for `widgets.display_options.pivot`

Required:

- `columns` (List of String) Axes on the columns. Any of: `groupBy`, `query`, `time`, outer first.
- `rows` (List of String) Axes on the rows. Any of: `groupBy`, `query`, `time`, outer first.


<a id="nestedatt--widgets--display_options--series"></a>
### Nested Schema for `widgets.display_options.series`

Optional:

- `cell_style` (String) Defaults to `number`. One of: `number`, `bar`, `progress`.
- `comparison_columns` (List of String) Columns of a comparison table, in order. Any of: `previous`, `current`, `change`, `changePercent`.


<a id="nestedatt--widgets--display_options--sort"></a>
### Nested Schema for `widgets.display_options.sort`

Required:

- `by` (String) `groupBy`, `current`, `previous`, `change`, `absChange`, `changePercent` or the name of a series.

Optional:

- `direction` (String) Defaults to `DESC`. One of: `ASC`, `DESC`.
- `query` (String) Name of the series that `by` applies to.



<a id="nestedatt--widgets--queries"></a>
### Nested Schema for `widgets.queries`

Required:

- `name` (String) Short name used in formulas, such as `a`: letters, digits and underscores. Put the label in `alias`.
- `type` (String) What the series measures. One of: `cost`, `usage`, `metric`, `formula`, `budget`, `externalMetric`.

Optional:

- `aggregator` (String) How values are combined over each step. Defaults to `SUM`; an `externalMetric` with no `query` has no default. Only for `cost`, `usage`, `metric`, `externalMetric`. One of: `SUM`, `AVG`, `MAX`, `MIN`.
- `alias` (String) Label shown in the chart, at most 50 characters.
- `budget_line_value` (String) Draws one line of the budget, by its value. Omit it for the whole budget. Only for `budget`.
- `budget_version_id` (String) ID of a budget version, such as `costory_budget.aws.version_ids["Initial"]`. Only for `budget`.
- `chart_type` (String) How the series is drawn. One of: `LINE`, `BAR`, `AREA`, `DONUT`, `TABLE`, `WATERFALL`, `GAUGE`, `TREEMAP`. Defaults to `LINE`. `DONUT`, `GAUGE` and `TREEMAP` cover the whole widget: set them on every visible series, with no `compare`. Only for a `GRAPH_SNAPSHOT`, as `color_palette` and `color_index`.
- `color_index` (Number) Position of the color in the palette, from 0, for a series with no split. Defaults to the position of the series in `queries`.
- `color_palette` (String) Colors of a series split by columns. Defaults to `DEFAULT`. Only for `cost`, `usage`, `metric`, `budget`, `externalMetric`. One of: `DEFAULT`, `PIYG`, `RDYLBU`, `CLASSIC`.
- `conditions` (String) Filter, in the syntax of the provider. Only for `externalMetric`.
- `cost_type` (String) Cost metric. Defaults to the one of the report. Only for `cost`. One of: `amortized_cost`, `contracted_cost`, `cost`, `cost_without_promotions`, `effective_cost`, `list_cost`, `net_amortized_cost`, `net_unblended_cost`, `unblended_cost`.
- `currency` (String) Currency of the costs. Defaults to the one of the report. Only for `cost`. One of: `USD`, `EUR`, `GBP`, `CNY`, `KRW`.
- `date_column` (String) Date column, for a metric read from a table. Only for `externalMetric`.
- `exclude_group_by_value` (Attributes) Leaves out the values that already had costs before the period, to show only the new ones. Needs one `group_by` column. Only for `cost`, `usage`. (see [below for nested schema](#nestedatt--widgets--queries--exclude_group_by_value))
- `extend_dashboard_conditions` (Boolean) For this series alone: whether it follows the `filter` of the report. Defaults to the one of the widget. Only for `cost`, `usage`.
- `filter` (String) Cost filter as a CEL expression, for example `cos_service_name == "AmazonEC2"`. Only for `cost`, `usage`.
- `formula` (String) Formula over the names of other series, for example `a / b`. Only for `formula`.
- `gap_filling_method` (String) How days with no value are filled. Needed for a metric read from a table. Only for `externalMetric`. One of: `ZERO`, `FORWARD_FILL`, `LINEAR_INTERPOLATION`, `SPREAD`.
- `group_by` (List of String) Columns that split the series, in order. A `cost` series defaults to the column of the report; use `[]` for no split. The other types have no split by default, and a `budget` accepts one column. All split series of a widget need the same columns. Only for `cost`, `usage`, `metric`, `budget`.
- `group_by_fields` (List of String) Fields of the provider that split the series, at most 7. Only for `externalMetric`.
- `integration_id` (String) ID of the integration that reads the metric. Only for `externalMetric`.
- `metric_column` (String) Value column, for a metric read from a table. Only for `externalMetric`.
- `metric_id` (String) ID of the usage metric or of the saved metric. Only for `usage`, `metric`.
- `metric_name` (String) Name of the metric at the provider, or of the table. Only for `externalMetric`.
- `provider` (String) Provider of the metric. It must match the integration. Only for `externalMetric`. One of: `amplitude`, `azurestorage`, `bigquery`, `cloudmonitoring`, `cloudwatch`, `datadog`, `push`, `s3`, `snowflake`, `tsuga`.
- `query` (String) Datadog query, sent as is. When it is set, `metric_name`, `aggregator`, `group_by_fields` and `conditions` have no effect. Only for `externalMetric`.
- `raw_metric` (String) Name of the metric in its source, when `metric_id` does not hold it. Only for `metric`.
- `reducer` (String) How the steps are combined into the total. Only for `cost`, `usage`, `metric`. One of: `SUM`, `AVG`, `MAX`, `MIN`.
- `rolling_aggregation` (Attributes) Combines each step with the ones before it, for example for a cumulative sum. (see [below for nested schema](#nestedatt--widgets--queries--rolling_aggregation))
- `shift_amount` (Number) Moves the series in time by this many `shift_unit`, for example `1` to draw the month before. Only for `cost`, `usage`, `metric`, `formula`.
- `shift_unit` (String) Unit of `shift_amount`. Only for `cost`, `usage`, `metric`, `formula`. One of: `DAY`, `WEEK`, `MONTH`.
- `unit_override` (String) Unit shown with the values, for example `%` or `USD`. Only for `metric`, `formula`, `externalMetric`.
- `visible` (Boolean) Set to `false` to hide the series. Formulas can still use it.

<a id="nestedatt--widgets--queries--exclude_group_by_value"></a>
### Nested Schema for `widgets.queries.exclude_group_by_value`

Required:

- `source` (Attributes) Where the known values come from. (see [below for nested schema](#nestedatt--widgets--queries--exclude_group_by_value--source))

<a id="nestedatt--widgets--queries--exclude_group_by_value--source"></a>
### Nested Schema for `widgets.queries.exclude_group_by_value.source`

Required:

- `type` (String) `indexation`.



<a id="nestedatt--widgets--queries--rolling_aggregation"></a>
### Nested Schema for `widgets.queries.rolling_aggregation`

Required:

- `aggregator` (String) One of: `SUM`, `AVG`, `MAX`, `MIN`.
- `window` (Attributes) Steps to combine. Set exactly one attribute. (see [below for nested schema](#nestedatt--widgets--queries--rolling_aggregation--window))

<a id="nestedatt--widgets--queries--rolling_aggregation--window"></a>
### Nested Schema for `widgets.queries.rolling_aggregation.window`

Optional:

- `preset` (String) Since the start of the week or month. One of: `WEEK`, `MONTH`.
- `previous_preset` (String) The whole previous week or month. One of: `WEEK`, `MONTH`.
- `relative_days` (Number) This many days back.





<a id="nestedatt--access"></a>
### Nested Schema for `access`

Optional:

- `organization` (String) Role of everyone in the organization. One of: `READER`, `EDITOR`. Omit it to give the organization no access.
- `teams` (Map of String) Role of each team, keyed by team ID. One of: `READER`, `EDITOR`, `ADMIN` ("Can manage" in the Costory UI).


<a id="nestedatt--destinations"></a>
### Nested Schema for `destinations`

Optional:

- `all_users` (Boolean) Set to `true` to email every active user of the organization, in place of `emails`.
- `channel` (String) Kind of channel. Required unless `team_id` is set. One of: `SLACK`, `TEAMS`, `EMAIL`.
- `default_channel` (Boolean) Set to `true` for the shared Slack channel that Costory manages for the organization, in place of `slack_channel_id`.
- `emails` (Set of String) Email recipients, for `EMAIL`. At most 20.
- `report_context` (Attributes) Settings that replace those of the report, for this destination only. (see [below for nested schema](#nestedatt--destinations--report_context))
- `slack_channel_id` (String) Slack channel ID, for `SLACK`.
- `team_id` (String) ID of a Costory team, in place of `channel`. The report goes where the team is notified at that time.
- `teams_channel_id` (String) Microsoft Teams channel ID, for `TEAMS`.

<a id="nestedatt--destinations--report_context"></a>
### Nested Schema for `destinations.report_context`

Optional:

- `cost_type` (String) Cost metric. One of: `amortized_cost`, `contracted_cost`, `cost`, `cost_without_promotions`, `effective_cost`, `list_cost`, `net_amortized_cost`, `net_unblended_cost`, `unblended_cost`.
- `currency` (String) Currency of the costs. One of: `USD`, `EUR`, `GBP`, `CNY`, `KRW`.
- `date_preset` (String) Period, in place of the one of the report. Set either this or `start_date` and `end_date`. One of: `TRAILING_1_DAYS`, `TRAILING_3_DAYS`, `TRAILING_7_DAYS`, `TRAILING_30_DAYS`, `TRAILING_45_DAYS`, `TRAILING_90_DAYS`, `TRAILING_14_WEEKS`, `MTD`, `QTD`, `YTD`, `CURRENT_MONTH`, `CURRENT_QUARTER`, `CURRENT_YEAR`, `LAST_WEEK`, `LAST_MONTH`, `LAST_3_MONTHS`, `LAST_6_MONTHS`, `LAST_12_MONTHS`, `LAST_4_YEARS`, `LAST_INVOICE_MONTH`.
- `end_date` (String) Last day of a fixed period, as `YYYY-MM-DD`.
- `filter` (String) Cost filter as a CEL expression, in place of the one of the report.
- `group_by` (String) Column that splits the cost series, in place of the one of the report.
- `scope_id` (String) ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies on top of `filter`.
- `start_date` (String) First day of a fixed period, as `YYYY-MM-DD`.



<a id="nestedatt--filter_copies"></a>
### Nested Schema for `filter_copies`

Required:

- `label` (String) Name of the copy, shown in the message. It is unique in the report: renaming a copy keeps its history only when its filter stays the same.

Optional:

- `destination` (Attributes) Who receives the copy. (see [below for nested schema](#nestedatt--filter_copies--destination))
- `destinations` (Attributes List) Several channels of the same kind that receive the copy, in place of `destination`. (see [below for nested schema](#nestedatt--filter_copies--destinations))
- `filter` (String) Cost filter of the copy as a CEL expression, on top of the one of the report. Set this, `scope_id`, or both.
- `scope_id` (String) ID of a team scope whose filter applies to the copy.

<a id="nestedatt--filter_copies--destination"></a>
### Nested Schema for `filter_copies.destination`

Optional:

- `all_users` (Boolean) Set to `true` to email every active user of the organization, in place of `emails`.
- `channel` (String) Kind of channel. Required unless `team_id` is set. One of: `SLACK`, `TEAMS`, `EMAIL`.
- `default_channel` (Boolean) Set to `true` for the shared Slack channel that Costory manages for the organization, in place of `slack_channel_id`.
- `emails` (Set of String) Email recipients, for `EMAIL`. At most 20.
- `slack_channel_id` (String) Slack channel ID, for `SLACK`.
- `team_id` (String) ID of a Costory team, in place of `channel`. The report goes where the team is notified at that time.
- `teams_channel_id` (String) Microsoft Teams channel ID, for `TEAMS`.


<a id="nestedatt--filter_copies--destinations"></a>
### Nested Schema for `filter_copies.destinations`

Optional:

- `all_users` (Boolean) Set to `true` to email every active user of the organization, in place of `emails`.
- `channel` (String) Kind of channel. Required unless `team_id` is set. One of: `SLACK`, `TEAMS`, `EMAIL`.
- `default_channel` (Boolean) Set to `true` for the shared Slack channel that Costory manages for the organization, in place of `slack_channel_id`.
- `emails` (Set of String) Email recipients, for `EMAIL`. At most 20.
- `slack_channel_id` (String) Slack channel ID, for `SLACK`.
- `team_id` (String) ID of a Costory team, in place of `channel`. The report goes where the team is notified at that time.
- `teams_channel_id` (String) Microsoft Teams channel ID, for `TEAMS`.



<a id="nestedatt--report_context"></a>
### Nested Schema for `report_context`

Optional:

- `cost_type` (String) Cost metric. One of: `amortized_cost`, `contracted_cost`, `cost`, `cost_without_promotions`, `effective_cost`, `list_cost`, `net_amortized_cost`, `net_unblended_cost`, `unblended_cost`.
- `currency` (String) Currency of the costs. One of: `USD`, `EUR`, `GBP`, `CNY`, `KRW`.
- `date_preset` (String) Period of the widgets, relative to the day of the send. Set either this or `start_date` and `end_date`. One of: `TRAILING_1_DAYS`, `TRAILING_3_DAYS`, `TRAILING_7_DAYS`, `TRAILING_30_DAYS`, `TRAILING_45_DAYS`, `TRAILING_90_DAYS`, `TRAILING_14_WEEKS`, `MTD`, `QTD`, `YTD`, `CURRENT_MONTH`, `CURRENT_QUARTER`, `CURRENT_YEAR`, `LAST_WEEK`, `LAST_MONTH`, `LAST_3_MONTHS`, `LAST_6_MONTHS`, `LAST_12_MONTHS`, `LAST_4_YEARS`, `LAST_INVOICE_MONTH`.
- `end_date` (String) Last day of a fixed period, as `YYYY-MM-DD`.
- `filter` (String) Cost filter as a CEL expression, for example `cos_provider == "AWS"`. It applies to the cost and usage series, on top of their own.
- `group_by` (String) Column that splits the cost series. A report has only one: a digest adds deeper levels with `additional_group_by`.
- `scope_id` (String) ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies on top of `filter`.
- `start_date` (String) First day of a fixed period, as `YYYY-MM-DD`.


<a id="nestedatt--schedule"></a>
### Nested Schema for `schedule`

Required:

- `period` (String) How often the report is sent. `MONTHLY` is on the 3rd of the month, once the costs of the month before are complete. One of: `DAILY`, `WEEKDAYS`, `WEEKLY`, `MONTHLY`.

Optional:

- `first_run_at` (String) Day of the first send, as `YYYY-MM-DD`, even when it is not a day of the schedule. A past day sends at the next run. Without it, a new report can go out on the day it is created. It has no effect after the first send.
- `weekday` (Number) Day of a `WEEKLY` report, from 0 for Sunday to 6 for Saturday. Required for `WEEKLY`; must be unset otherwise.


<a id="nestedatt--team_copies"></a>
### Nested Schema for `team_copies`

Required:

- `mode` (String) `ONLY` sends to the listed teams. `ALL_EXCEPT` sends to every other team, including the ones created later, and needs the key of an organization admin. One of: `ONLY`, `ALL_EXCEPT`.
- `team_ids` (Set of String) IDs of the teams, at most 50 with `ONLY`.

## Import

Write an `import` block, then let Terraform write the configuration with
`terraform plan -generate-config-out=report.tf`:

```terraform
import {
  to = costory_report.weekly_gcp
  id = "your-report-id"
}
```

The import stops when the report has something that is already broken in the app, such as a deleted budget, or a filter that cannot be written in CEL, and names it.
