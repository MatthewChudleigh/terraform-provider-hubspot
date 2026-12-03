resource "hubspot_custom_object_schema" "project" {
  name           = "project"
  label_singular = "Project"
  label_plural   = "Projects"

  primary_display_property = "project_name"
  searchable_properties    = ["project_name"]

  # HubSpot needs at least one property when it creates a schema.
  initial_properties = [
    {
      name       = "project_name"
      label      = "Project Name"
      type       = "string"
      field_type = "text"
    },
  ]

  associations = [
    { to_object_type_id = "0-2" }, # Companies
    { to_object_type_id = "0-1" }, # Contacts
  ]
}

# HubSpot assigns an object_type_id of the form "2-<digits>". Use it for the
# properties, property groups and pipelines that live on the object.
resource "hubspot_pipeline" "delivery" {
  object_type = hubspot_custom_object_schema.project.object_type_id
  label       = "Delivery"
}

resource "hubspot_pipeline_stage" "delivery_planned" {
  object_type   = hubspot_custom_object_schema.project.object_type_id
  pipeline_id   = hubspot_pipeline.delivery.pipeline_id
  label         = "Planned"
  display_order = 0
}
