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
