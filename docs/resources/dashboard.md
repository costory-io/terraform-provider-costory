---
page_title: "costory_dashboard Resource - costory"
subcategory: ""
description: |-
  Manages a Costory dashboard: its settings, its widgets, and optionally its tags and who can access it. Changes made in the Costory UI are overwritten on the next apply, including widgets added there.
---

# costory_dashboard (Resource)

Manages a Costory dashboard: its settings, its widgets, and optionally its tags and who can access it. Changes made in the Costory UI are overwritten on the next apply, including widgets added there.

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

resource "costory_dashboard" "finops" {
  name        = "FinOps overview"
  description = "Where the money goes"

  # Charts follow these settings unless they set their own.
  dashboard_context = {
    date_preset = "LAST_3_MONTHS"
    group_by    = ["cos_provider"]
  }

  # Widgets fill the page in order, on 12 columns.
  widgets = [
    {
      type  = "text"
      title = "Notes"
      w     = 4
      # Or file("${path.module}/notes.md")
      text_content = <<-EOT
        ## How to read this dashboard

        Costs are shown in USD and split by cloud provider.
      EOT
    },

    # A KPI: one tile per series, compared with the previous period.
    {
      type    = "chart"
      title   = "Total cost"
      w       = 8
      compare = { chart_type = "KPI_BREAKDOWN" }
      queries = [
        { type = "cost", name = "a", alias = "All clouds", group_by = [] },
        { type = "cost", name = "b", alias = "AWS", group_by = [], filter = "cos_provider == \"AWS\"" },
      ]
      display_options = {
        kpi = {
          queries = {
            a = { good_when = "down" }
            b = { good_when = "down" }
          }
        }
      }
    },

    # Follows the split of the dashboard.
    {
      type   = "chart"
      title  = "Cost by month"
      w      = 12
      h      = 3
      agg_by = "Month"
      queries = [
        { type = "cost", name = "a", chart_type = "BAR", color_palette = "CLASSIC" },
      ]
    },

    {
      type    = "chart"
      title   = "Share of each provider"
      w       = 6
      queries = [{ type = "cost", name = "a", chart_type = "DONUT" }]
    },

    {
      type   = "chart"
      title  = "Top services"
      w      = 6
      agg_by = "Period"
      queries = [
        { type = "cost", name = "a", chart_type = "TABLE", group_by = ["cos_service_name"] },
      ]
      display_options = {
        top_n      = 10
        show_total = true
        sort       = { by = "current", direction = "DESC" }
      }
    },
  ]
}
```

## Unit cost and budget

```terraform
# A usage metric read from Datadog, a unit cost, and the budget next to the cost.
resource "costory_dashboard" "platform" {
  name = "Platform"

  dashboard_context = {
    date_preset = "CURRENT_YEAR"
    filter      = "cos_provider == \"AWS\""
  }

  widgets = [
    {
      type  = "chart"
      title = "Cost per request"
      w     = 6
      queries = [
        { type = "cost", name = "cost", visible = false },
        {
          type           = "externalMetric"
          name           = "requests"
          visible        = false
          provider       = "datadog"
          integration_id = "your-datadog-integration-id"
          query          = "sum:trace.http.request.hits{env:prod}.as_count().rollup(sum, daily)"
        },
        { type = "formula", name = "unit_cost", formula = "cost / requests", unit_override = "USD", color_index = 2 },
      ]
    },

    {
      type  = "chart"
      title = "Cost and budget"
      w     = 6
      queries = [
        { type = "cost", name = "a", alias = "Cost", chart_type = "BAR" },
        { type = "budget", name = "b", alias = "Budget", chart_type = "LINE", budget_version_id = "your-budget-version-id" },
      ]
    },
  ]
}
```

## Good to know

- Widgets fill the page in order. Set `w` and `h` for their size, and `x` and `y` only for an exact position.
- Terraform compares lists by position. A widget added at the top shows the next ones as changed in the plan, but they stay the same widgets in Costory: each is found by its content, then by its title, then by its position.
- A cost, usage or saved metric series with no `group_by` follows the split of the dashboard. Set it to `[]` for no split. A budget series never follows it.
- `DONUT`, `GAUGE` and `TREEMAP` show one value for the whole period, so they take no `compare`.
- Event markers are not managed by Terraform. Add them in the app: an update keeps them.
- A team with no scope, or with several, has a null `scope_id`, and the dashboard would show all costs. Add a `precondition` to stop there:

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

- `name` (String) Name of the dashboard.
- `widgets` (Attributes List) Widgets, in order. Those with no `x` and `y` fill the page from left to right, then from top to bottom, below the ones that have them. In each row, they grow to fill the 12 columns and share the tallest height. (see [below for nested schema](#nestedatt--widgets))

### Optional

- `access` (Attributes) Who can access the dashboard. Requires a full-access API key. Teams and the organization lose access when they are not listed. People who have access individually keep it and are not shown. A new dashboard is open to the organization as Editor until Terraform sets `access`, right after creating it. When never set, Terraform leaves the permissions alone. Removing it after it was set also leaves them as they are. (see [below for nested schema](#nestedatt--access))
- `dashboard_context` (Attributes) Settings that every chart follows unless it sets its own. (see [below for nested schema](#nestedatt--dashboard_context))
- `description` (String) Description of the dashboard.
- `tag_ids` (Set of String) IDs of the tags on the dashboard. When never set, Terraform leaves the tags alone. Removing it after it was set removes the tags.

### Read-Only

- `id` (String) Dashboard ID.

<a id="nestedatt--widgets"></a>
### Nested Schema for `widgets`

Required:

- `title` (String) Title of the widget.
- `type` (String) Kind of widget. One of: `text`, `chart`.

Optional:

- `agg_by` (String) Step of a chart. `Period` gives one value for the whole period. Defaults to `Period` for `DONUT`, `GAUGE` and `TREEMAP`, else to `Month`. One of: `Hour`, `Day`, `Week`, `Month`, `Period`.
- `compare` (Attributes) Compares the period with another one. Use `{}` for the previous period as a waterfall. (see [below for nested schema](#nestedatt--widgets--compare))
- `date_preset` (String) Period of this chart, in place of the one of the dashboard. One of: `TRAILING_1_DAYS`, `TRAILING_3_DAYS`, `TRAILING_7_DAYS`, `TRAILING_30_DAYS`, `TRAILING_45_DAYS`, `TRAILING_90_DAYS`, `TRAILING_14_WEEKS`, `MTD`, `QTD`, `YTD`, `CURRENT_MONTH`, `CURRENT_QUARTER`, `CURRENT_YEAR`, `LAST_WEEK`, `LAST_MONTH`, `LAST_3_MONTHS`, `LAST_6_MONTHS`, `LAST_12_MONTHS`, `LAST_4_YEARS`, `LAST_INVOICE_MONTH`.
- `description` (String) Description of the widget.
- `display_options` (Attributes) How a table, a KPI or a gauge is shown. (see [below for nested schema](#nestedatt--widgets--display_options))
- `extend_dashboard_conditions` (Boolean) Set to `false` to ignore the `filter` and the `scope_id` of the dashboard.
- `forecast_days` (Number) Days to forecast after the period. For the end of the current month, quarter or year, use a `CURRENT_*` `date_preset` instead.
- `from` (String) First day of a fixed period, as `YYYY-MM-DD`.
- `h` (Number) Height, in grid rows. Defaults to a height that fits the chart.
- `limit` (Number) Number of groups drawn before the rest is summed as Others. Defaults to a number that fits the chart. For a table, set `display_options.top_n` instead.
- `queries` (Attributes List) Series of a chart, from 1 to 26. (see [below for nested schema](#nestedatt--widgets--queries))
- `scope_id` (String) ID of a team scope for this chart alone, such as `costory_team.platform.scope_id`. It filters the cost and usage series, and needs `extend_dashboard_conditions = false`.
- `text_content` (String) Markdown of a `text` widget. `file("notes.md")` works well here.
- `to` (String) Last day of a fixed period, as `YYYY-MM-DD`.
- `w` (Number) Width, from 1 to 12 columns. Defaults to a width that fits the chart.
- `x` (Number) Column of the left edge, from 0. Set it with `y` for an exact position.
- `y` (Number) Grid row of the top edge, from 0. Set it with `x`.

<a id="nestedatt--widgets--compare"></a>
### Nested Schema for `widgets.compare`

Optional:

- `chart_type` (String) How the comparison is drawn. Defaults to `WATERFALL`. One of: `WATERFALL`, `TABLE`, `KPI_BREAKDOWN`.
- `from` (String) First day to compare with, as `YYYY-MM-DD`. Defaults to the previous period.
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
- `chart_type` (String) How the series is drawn. One of: `LINE`, `BAR`, `AREA`, `DONUT`, `TABLE`, `WATERFALL`, `GAUGE`, `TREEMAP`. Defaults to `LINE`. `DONUT`, `GAUGE` and `TREEMAP` cover the whole widget: set them on every visible series, with no `compare`. A `compare` replaces the chart type.
- `color_index` (Number) Position of the color in the palette, from 0, for a series with no split. Defaults to the position of the series in `queries`.
- `color_palette` (String) Colors of a series split by columns. Defaults to `DEFAULT`. Only for `cost`, `usage`, `metric`, `budget`, `externalMetric`. One of: `DEFAULT`, `PIYG`, `RDYLBU`, `CLASSIC`.
- `conditions` (String) Filter, in the syntax of the provider. Only for `externalMetric`.
- `cost_type` (String) Cost metric. Defaults to the one of the dashboard. Only for `cost`. One of: `amortized_cost`, `contracted_cost`, `cost`, `cost_without_promotions`, `effective_cost`, `list_cost`, `net_amortized_cost`, `net_unblended_cost`, `unblended_cost`.
- `currency` (String) Currency of the costs. Defaults to the one of the dashboard. Only for `cost`. One of: `USD`, `EUR`, `GBP`, `CNY`, `KRW`.
- `date_column` (String) Date column, for a metric read from a table. Only for `externalMetric`.
- `exclude_group_by_value` (Attributes) Leaves out the values that already had costs before the period, to show only the new ones. Needs one `group_by` column. Only for `cost`, `usage`. (see [below for nested schema](#nestedatt--widgets--queries--exclude_group_by_value))
- `extend_dashboard_conditions` (Boolean) For this series alone: whether it follows the `filter` and the `scope_id` of the dashboard. Defaults to the one of the widget. Only for `cost`, `usage`.
- `filter` (String) Cost filter as a CEL expression, for example `cos_service_name == "AmazonEC2"`. Only for `cost`, `usage`.
- `formula` (String) Formula over the names of other series, for example `a / b`. Only for `formula`.
- `gap_filling_method` (String) How days with no value are filled. Needed for a metric read from a table. Only for `externalMetric`. One of: `ZERO`, `FORWARD_FILL`, `LINEAR_INTERPOLATION`, `SPREAD`.
- `group_by` (List of String) Columns that split the series, in order. Defaults to those of the dashboard; use `[]` for no split. A `budget` series never takes them by default and accepts one column. All split series of a chart need the same columns. Only for `cost`, `usage`, `metric`, `budget`.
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


<a id="nestedatt--dashboard_context"></a>
### Nested Schema for `dashboard_context`

Optional:

- `cost_type` (String) Cost metric. Defaults to `cost`. One of: `amortized_cost`, `contracted_cost`, `cost`, `cost_without_promotions`, `effective_cost`, `list_cost`, `net_amortized_cost`, `net_unblended_cost`, `unblended_cost`.
- `currency` (String) Currency of the costs. Defaults to `USD`. One of: `USD`, `EUR`, `GBP`, `CNY`, `KRW`.
- `date_preset` (String) Period of the charts, relative to today. Set either this or `start_date` and `end_date`. One of: `TRAILING_1_DAYS`, `TRAILING_3_DAYS`, `TRAILING_7_DAYS`, `TRAILING_30_DAYS`, `TRAILING_45_DAYS`, `TRAILING_90_DAYS`, `TRAILING_14_WEEKS`, `MTD`, `QTD`, `YTD`, `CURRENT_MONTH`, `CURRENT_QUARTER`, `CURRENT_YEAR`, `LAST_WEEK`, `LAST_MONTH`, `LAST_3_MONTHS`, `LAST_6_MONTHS`, `LAST_12_MONTHS`, `LAST_4_YEARS`, `LAST_INVOICE_MONTH`.
- `end_date` (String) Last day of a fixed period, as `YYYY-MM-DD`.
- `filter` (String) Cost filter as a CEL expression, for example `cos_provider == "AWS"`. It applies to the cost and usage series, on top of their own.
- `group_by` (List of String) Columns that split the cost, usage and saved metric series, in order.
- `scope_id` (String) ID of a team scope, such as `costory_team.platform.scope_id`. Its filter applies to every chart that does not set `extend_dashboard_conditions = false`.
- `start_date` (String) First day of a fixed period, as `YYYY-MM-DD`.

## Import

Write an `import` block, then let Terraform write the configuration with
`terraform plan -generate-config-out=dashboard.tf`:

```terraform
import {
  to = costory_dashboard.finops
  id = "your-dashboard-id"
}
```

The generated configuration has the exact position of each widget. Remove every `x` and `y` to let the widgets follow the order of the list.

The import stops when a chart has something that the app cannot draw either, such as a budget line that was deleted, and names it.
