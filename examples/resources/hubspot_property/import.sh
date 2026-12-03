# The ID is "<object_type>/<property name as HubSpot stores it>". A name that
# ends in "_v<n>" imports as name + version.
terraform import hubspot_property.lead_score contacts/lead_score
terraform import hubspot_property.region companies/region_v2
