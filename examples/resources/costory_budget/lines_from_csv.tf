# One row per budget line, one column per month. Month columns must be named
# YYYY-MM and cover the 12 months that start at start_month.
resource "costory_budget" "platform_2027_csv" {
  name        = "Platform 2027 from CSV"
  group_by    = "budget_line"
  start_month = "2027-01"
  currency    = "EUR"

  versions = {
    "Initial" = {
      status = "VALIDATED"
      lines = {
        for row in csvdecode(file("${path.module}/budgets/platform-2027.csv")) : row.line => {
          owner_email = row.owner_email != "" ? row.owner_email : null
          monthly     = [for column, amount in row : amount if startswith(column, "20")]
        }
      }
    }
  }
}
