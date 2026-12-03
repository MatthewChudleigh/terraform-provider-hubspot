# The ID is "<from_object_type>/<to_object_type>/<type_id>/<name>". The name is
# part of the ID because the HubSpot API never returns it.
terraform import hubspot_association_label.primary_contact companies/contacts/42/primary_contact
