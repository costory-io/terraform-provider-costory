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
