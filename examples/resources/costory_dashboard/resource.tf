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
