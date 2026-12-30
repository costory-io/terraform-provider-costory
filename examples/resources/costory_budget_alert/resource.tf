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

resource "costory_budget" "platform_2027" {
  name        = "Platform 2027"
  group_by    = "budget_line"
  start_month = "2027-01"

  versions = {
    "Initial" = {
      status = "VALIDATED"
      lines = {
        compute = {
          owner_email = "ada@example.com"
          monthly     = [12000, 12000, 12500, 12500, 13000, 13000, 13500, 13500, 14000, 14000, 14500, 14500]
        }
        storage = {
          monthly = [4000, 4100, 4200, 4300, 4400, 4500, 4600, 4700, 4800, 4900, 5000, 5100]
        }
      }
    }
  }
}

resource "costory_budget_alert" "platform_2027" {
  budget_id      = costory_budget.platform_2027.id
  name           = "Platform 2027 monthly burn"
  selected_lines = keys(costory_budget.platform_2027.versions["Initial"].lines)

  thresholds = [
    {
      severity       = "WARNING"
      value          = 80
      condition_type = "ACTUAL_SPEND"
    },
    {
      severity       = "RED"
      value          = 100
      condition_type = "ACTUAL_SPEND"
    },
  ]

  notification = {
    channel                   = "SLACK"
    slack_channel_id          = "C0123456789"
    emails                    = ["finops@example.com"]
    should_notify_line_owners = true
  }
}
