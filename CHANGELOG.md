## 0.1.0 (December 3, 2026)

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
* resource/hubspot_pipeline: HubSpot does not create a pipeline without a stage, so the provider creates each pipeline with a stage labelled "New" at `display_order` 0. Declare a `hubspot_pipeline_stage` labelled "New" to manage that stage: it adopts the stage and updates it to match the config. Give the other stages display orders from 1.
* resource/hubspot_pipeline_stage: HubSpot does not delete the last stage of a pipeline. A delete of that stage leaves it in HubSpot, removes it from the state and shows a warning. The delete of the pipeline removes the stage.
