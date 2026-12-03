resource "hubspot_pipeline" "enterprise_sales" {
  object_type   = "deals"
  label         = "Enterprise Sales"
  display_order = 1
}
