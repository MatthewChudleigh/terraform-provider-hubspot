## 0.1.0 (Unreleased)

The first public release.

FEATURES:

* **New Resource:** `hubspot_property_group`
* **New Resource:** `hubspot_property`, including enumeration options and calculated properties
* **New Resource:** `hubspot_pipeline`, for deals, tickets, standard objects (`0-<n>`) and custom objects (`2-<n>`)
* **New Resource:** `hubspot_pipeline_stage`
* **New Resource:** `hubspot_custom_object_schema`, including its associations
* **New Resource:** `hubspot_association_label`
* **New Data Source:** `hubspot_pipeline`
* **New Data Source:** `hubspot_property_group`

NOTES:

* resource/hubspot_property, resource/hubspot_property_group: `version` is optional. Without `version`, HubSpot stores `name` as written. With `version`, HubSpot stores `<name>_v<version>`. Earlier builds required one of `version` or `unversioned = true`.
* resource/hubspot_property, resource/hubspot_property_group: `unversioned` is deprecated. Leave `version` unset instead.
* resource/hubspot_property, resource/hubspot_property_group: a change to `name` or `version` forces replacement only when the stored HubSpot name changes. The plan shows `hubspot_name`.
* resource/hubspot_property: a destroy archives the property, because HubSpot has no hard delete for properties. Set the provider's `destroy_behavior = "error"` to refuse the destroy.
