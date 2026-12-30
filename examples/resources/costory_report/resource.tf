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
