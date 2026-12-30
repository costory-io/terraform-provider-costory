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
