resource "hubspot_property_group" "sales_metadata" {
  object_type   = "contacts"
  name          = "sales_metadata"
  label         = "Sales Metadata"
  display_order = 10
}
