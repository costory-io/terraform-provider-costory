resource "costory_virtual_dimension" "all" {
  for_each = fileset("${path.module}/dimensions", "*.yaml")

  content = file("${path.module}/dimensions/${each.value}")

  # The dimension of a deleted file is then deleted after everything that used
  # it is updated.
  lifecycle {
    create_before_destroy = true
  }
}

# Publishes the drafts, with one refresh.
resource "costory_virtual_dimensions_publish" "all" {
  virtual_dimensions = { for d in costory_virtual_dimension.all : d.column => d.content_sha256 }
  refresh_window     = "current_month"
}

# Take the column from the publish resource: Terraform then publishes the
# dimension before it creates the budget.
resource "costory_budget" "products" {
  name        = "Products 2027"
  group_by    = costory_virtual_dimensions_publish.all.columns.virtual_product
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
