resource "costory_enrichment" "all" {
  for_each = fileset("${path.module}/enrichments", "*.yaml")

  name    = trimsuffix(each.value, ".yaml")
  content = file("${path.module}/enrichments/${each.value}")
}

# Publishes every draft in one transaction after the enrichments are written,
# and removes the enrichments whose file was deleted.
# refresh_window is quota-gated (shared with virtual dimension publishes).
# Use the smallest window that covers the months you need to rewrite.
resource "costory_enrichments_publish" "this" {
  enrichments    = { for enrichment in costory_enrichment.all : enrichment.name => enrichment.content_sha256 }
  refresh_window = "current_month"
}
