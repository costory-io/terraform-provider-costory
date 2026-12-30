# The share of a cost in another one.
locals {
  ec2_usage = "cos_service_name == 'AmazonEC2' && cos_charge_category == 'Usage'"
}

resource "costory_cost_alert" "savings_plan_coverage" {
  name = "Savings Plan coverage under 80%"

  queries = [
    {
      type      = "cost"
      name      = "a"
      alias     = "Covered by Savings Plans"
      cost_type = "contracted_cost"
      filter    = "${local.ec2_usage} && cos_pricing_model == 'Savings Plan'"
    },
    {
      type      = "cost"
      name      = "b"
      alias     = "All EC2 usage"
      cost_type = "contracted_cost"
      filter    = local.ec2_usage
    },
  ]
  condition = "a / b < 0.8"

  dedup        = { kind = "ROLLING", window_days = 14 }
  notification = { channel = "EMAIL", emails = ["finops@example.com"] }
}

# A cost compared with requests counted by Datadog.
resource "costory_cost_alert" "cost_per_request" {
  name = "API cost per 1,000 requests"

  queries = [
    {
      type   = "cost"
      name   = "a"
      filter = "cos_service_name == 'AmazonECS'"
    },
    {
      type           = "externalMetric"
      name           = "b"
      alias          = "API requests"
      provider       = "datadog"
      integration_id = "your-datadog-integration-id"
      metric_name    = "trace.http.request.hits"
      aggregator     = "SUM"
    },
  ]
  condition = "rollingSum(a, 7, DAY) / rollingSum(b, 7, DAY) * 1000 > 0.02"

  dedup        = { kind = "CALENDAR", calendar_unit = "WEEK" }
  notification = { channel = "SLACK", slack_channel_id = "C0123456789" }
}
