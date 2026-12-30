resource "costory_enrichment" "all" {
  for_each = fileset("${path.module}/enrichments", "*.yaml")

  name    = trimsuffix(each.value, ".yaml")
  content = file("${path.module}/enrichments/${each.value}")
}

# Publishes these drafts in one transaction after the enrichments are written,
# and removes the enrichments whose file was deleted.
# refresh_window is quota-gated (shared with virtual dimension publishes).
# Use the smallest window that covers the months you need to rewrite.
resource "costory_enrichments_publish" "this" {
  enrichments    = { for enrichment in costory_enrichment.all : enrichment.name => enrichment.content_sha256 }
  columns        = merge([for enrichment in costory_enrichment.all : enrichment.columns]...)
  refresh_window = "current_month"
}

# Take the column from the publish resource: Terraform then publishes the
# enrichments before it creates the budget.
resource "costory_budget" "owners" {
  name        = "Owners 2027"
  group_by    = costory_enrichments_publish.this.columns.owner_org
  start_month = "2027-01"
  versions = {
    main = {
      status = "VALIDATED"
      lines = {
        Payments = { monthly = [for month in range(12) : 5000] }
      }
    }
  }
}
