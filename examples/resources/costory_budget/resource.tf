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

locals {
  budget_data = yamldecode(file("${path.module}/budgets/platform-2027.yaml"))
}

resource "costory_team" "platform" {
  name       = "Platform"
  visibility = "PUBLIC"
}

resource "costory_budget" "platform_2027" {
  name            = "Platform 2027"
  group_by        = "budget_line"
  start_month     = "2027-01"
  currency        = "EUR"
  cost_type       = "cost"
  excluded_values = ["Unlabelled"]
  tag_ids         = ["your-tag-id"]

  # Requires a full-access API key.
  access = {
    organization = "READER"
    teams = {
      (costory_team.platform.id) = "EDITOR"
    }
  }

  versions = {
    "Initial" = {
      status = "VALIDATED"
      filter = "cos_provider == \"GCP\""
      lines = {
        for line_name, line in local.budget_data.lines : line_name => {
          owner_email = try(line.owner, null)
          monthly     = line.monthly
        }
      }
    }
  }
}
