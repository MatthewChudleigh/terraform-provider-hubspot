resource "hubspot_pipeline" "enterprise_sales" {
  object_type = "deals"
  label       = "Enterprise Sales"
}

# A deal stage needs probability and is_closed.
resource "hubspot_pipeline_stage" "qualified" {
  object_type   = hubspot_pipeline.enterprise_sales.object_type
  pipeline_id   = hubspot_pipeline.enterprise_sales.pipeline_id
  label         = "Qualified"
  display_order = 0
  probability   = 0.2
  is_closed     = false
}

resource "hubspot_pipeline_stage" "won" {
  object_type   = hubspot_pipeline.enterprise_sales.object_type
  pipeline_id   = hubspot_pipeline.enterprise_sales.pipeline_id
  label         = "Won"
  display_order = 1
  probability   = 1.0
  is_closed     = true
}

# A ticket stage needs ticket_state.
resource "hubspot_pipeline" "support" {
  object_type = "tickets"
  label       = "Support"
}

resource "hubspot_pipeline_stage" "new_ticket" {
  object_type   = hubspot_pipeline.support.object_type
  pipeline_id   = hubspot_pipeline.support.pipeline_id
  label         = "New"
  display_order = 0
  ticket_state  = "OPEN"
}
