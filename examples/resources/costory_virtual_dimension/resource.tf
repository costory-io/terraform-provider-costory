# One resource per YAML file in ./dimensions. Applying saves drafts;
# costory_virtual_dimensions_publish makes them live.
resource "costory_virtual_dimension" "all" {
  for_each = fileset("${path.module}/dimensions", "*.yaml")

  content = file("${path.module}/dimensions/${each.value}")

  # The dimension of a deleted file is then deleted after everything that used
  # it is updated.
  lifecycle {
    create_before_destroy = true
  }
}

resource "costory_virtual_dimensions_publish" "all" {
  virtual_dimensions = { for d in costory_virtual_dimension.all : d.column => d.content_sha256 }
}
