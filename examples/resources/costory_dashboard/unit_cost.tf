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
