package propertygroup

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// HubSpot's documented internal-name rule for property groups: lowercase
// letters, digits, and underscores. We additionally require a leading letter
// to keep names unambiguous and to avoid silent normalisation by the API.
//
// HubSpot caps internal names at 100 characters.
var nameRegex = regexp.MustCompile(`^[a-z][a-z0-9_]{0,99}$`)

// Object-type ids in "<n>-<digits>" form. HubSpot uses the "0-<digits>"
// prefix for built-in non-CRM standard objects (e.g. Service is "0-162") and
// "2-<digits>" for portal-defined custom objects. We accept both: the Service
// object is a first-class part of the target model, and it is addressed by id
// rather than by a friendly alias.
var objectTypeIDRegex = regexp.MustCompile(`^[02]-\d+$`)

var standardObjectTypes = []string{"contacts", "companies", "deals", "tickets"}

// objectTypeValidators returns the validator chain for object_type.
func objectTypeValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtLeast(1),
		stringvalidator.Any(
			stringvalidator.OneOf(standardObjectTypes...),
			stringvalidator.RegexMatches(
				objectTypeIDRegex,
				`must be one of "contacts", "companies", "deals", "tickets", a standard object id of the form "0-<digits>" (e.g. "0-162" for Service), or a custom object id of the form "2-<digits>"`,
			),
		),
	}
}

// nameValidators returns the validator chain for the property group name.
func nameValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(
			nameRegex,
			`must start with a lowercase letter and contain only lowercase letters, digits, and underscores (max 100 chars)`,
		),
	}
}

// labelValidators returns the validator chain for label.
func labelValidators() []validator.String {
	return []validator.String{
		// Reject empty and whitespace-only labels.
		stringvalidator.LengthAtLeast(1),
		stringvalidator.RegexMatches(
			regexp.MustCompile(`\S`),
			`must not be empty or whitespace-only`,
		),
		stringvalidator.LengthAtMost(255),
	}
}

// displayOrderValidators returns the validator chain for display_order.
// HubSpot uses -1 as "unset / last"; any other negative is meaningless.
func displayOrderValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(-1),
	}
}

// versionValidators constrains the user-supplied version. Same shape as the
// property resource's version: positive integer, used as the "_v<n>" suffix
// appended to the group name when sent to HubSpot.
func versionValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(1),
	}
}
