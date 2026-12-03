resource "hubspot_property_group" "sales_metadata" {
  object_type = "contacts"
  name        = "sales_metadata"
  label       = "Sales Metadata"
}

# A number property. HubSpot stores it as "lead_score".
resource "hubspot_property" "lead_score" {
  object_type = "contacts"
  name        = "lead_score"
  label       = "Lead Score"
  type        = "number"
  field_type  = "number"
  group_name  = hubspot_property_group.sales_metadata.hubspot_name
  description = "Computed lead score, 0-100."
}

# An enumeration property. The order of the options is the order in the UI.
resource "hubspot_property" "lead_tier" {
  object_type = "contacts"
  name        = "lead_tier"
  label       = "Lead Tier"
  type        = "enumeration"
  field_type  = "select"
  group_name  = hubspot_property_group.sales_metadata.hubspot_name

  options = [
    { label = "Cold", value = "cold" },
    { label = "Warm", value = "warm" },
    { label = "Hot", value = "hot" },
  ]
}

# A versioned property. HubSpot stores it as "region_v2". HubSpot keeps the
# name of an archived property, so to change type or field_type, raise the
# version: the provider creates "region_v3" and archives "region_v2".
resource "hubspot_property" "region" {
  object_type = "companies"
  name        = "region"
  version     = 2
  label       = "Region"
  type        = "string"
  field_type  = "text"
  group_name  = "companyinformation"
}

# A calculated property. HubSpot rewrites the formula when it stores it (it
# adds parentheses, for example). The provider compares formulas by meaning,
# so the rewrite does not show as a change.
resource "hubspot_property" "days_since_contact" {
  object_type         = "contacts"
  name                = "days_since_contact"
  label               = "Days Since Contact"
  type                = "number"
  field_type          = "calculation_equation"
  group_name          = hubspot_property_group.sales_metadata.hubspot_name
  calculation_formula = "(NOW - notes_last_contacted) / 86400000"
}
