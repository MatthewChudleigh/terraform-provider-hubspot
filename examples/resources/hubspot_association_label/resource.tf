# A label with a limit: each company has at most one primary contact.
resource "hubspot_association_label" "primary_contact" {
  from_object_type  = "companies"
  to_object_type    = "contacts"
  name              = "primary_contact"
  label             = "Primary contact"
  max_to_object_ids = 1
}

# A pair of labels that read differently from each side.
resource "hubspot_association_label" "manager" {
  from_object_type = "contacts"
  to_object_type   = "contacts"
  name             = "manager"
  label            = "Manager"
  inverse_label    = "Reports to"
}
