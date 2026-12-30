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
