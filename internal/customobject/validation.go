package customobject

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// nameRegex constrains the schema internal name to the same lexical rule used
// for properties and groups: lowercase letters, digits, underscores, leading
// letter, up to 100 chars. HubSpot does not document the exact cap for schema
// names but the property/group cap is a safe upper bound.
var nameRegex = regexp.MustCompile(`^[a-z][a-z0-9_]{0,99}$`)

// objectTypeIDRegex matches the "2-<digits>" identifier HubSpot assigns to
// custom object schemas. Used for import + cross-resource references.
var objectTypeIDRegex = regexp.MustCompile(`^2-\d+$`)

// propertyNameRegex matches the documented property internal-name rule.
// Reused for primary_display_property, secondary_display_properties, required,
// searchable. We keep the cap consistent with the property resource.
var propertyNameRegex = regexp.MustCompile(`^[a-z][a-z0-9_]{0,99}$`)

func nameValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(
			nameRegex,
			`must start with a lowercase letter and contain only lowercase letters, digits, and underscores (max 100 chars)`,
		),
	}
}

func labelValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtLeast(1),
		stringvalidator.RegexMatches(
			regexp.MustCompile(`\S`),
			`must not be empty or whitespace-only`,
		),
		stringvalidator.LengthAtMost(255),
	}
}

func propertyNameValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(
			propertyNameRegex,
			`must reference a property internal name (lowercase letters, digits, underscores; leading letter)`,
		),
	}
}

func objectTypeIDValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(
			objectTypeIDRegex,
			`must be a HubSpot object type id of the form "2-<digits>"`,
		),
	}
}
