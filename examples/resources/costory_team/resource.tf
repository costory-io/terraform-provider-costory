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

# Public team
resource "costory_team" "engineering" {
  name        = "Engineering"
  description = "All engineering members"
  visibility  = "PUBLIC"
}

# Team with its costs, its Slack channel and its default cost metric
resource "costory_team" "platform" {
  name       = "Platform"
  visibility = "PUBLIC"

  # The costs this team looks at. Single quotes avoid escaping.
  scope = "cos_team == 'platform'"

  # Where reports for this team are sent. Exactly one of slack_channel_id,
  # teams_channel_id, emails or all_team_members.
  destination = {
    slack_channel_id = "C0123456789"
  }

  # The cost metric its members see first
  default_cost_type = "effective_cost"
}
