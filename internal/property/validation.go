package property

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// HubSpot's documented internal-name rule for properties matches that for
// property groups: lowercase letters, digits, and underscores. We require a
// leading letter for the same reasons as in [[propertygroup-name]] - to keep
// names unambiguous and avoid silent normalisation.
//
// HubSpot caps property internal names at 100 characters.
var nameRegex = regexp.MustCompile(`^[a-z][a-z0-9_]{0,99}$`)

// Object-type ids in "<n>-<digits>" form. HubSpot uses the "0-<digits>"
// prefix for built-in non-CRM standard objects (e.g. Service is "0-162") and
// "2-<digits>" for portal-defined custom objects. We accept both: the Service
// object is a first-class part of the target model, and it is addressed by id
// rather than by a friendly alias.
var objectTypeIDRegex = regexp.MustCompile(`^[02]-\d+$`)

var standardObjectTypes = []string{"contacts", "companies", "deals", "tickets"}

// HubSpot's documented property type values. See
// https://developers.hubspot.com/docs/api/crm/properties.
var validTypes = []string{
	"string",
	"number",
	"date",
	"datetime",
	"enumeration",
	"bool",
}

// HubSpot's documented field types. Constrained to the documented set so that
// typos surface at plan time rather than as opaque API errors.
var validFieldTypes = []string{
	"text",
	"textarea",
	"date",
	"file",
	"number",
	"select",
	"radio",
	"checkbox",
	"booleancheckbox",
	"calculation_equation",
	"html",
	"phonenumber",
}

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

func typeValidators() []validator.String {
	return []validator.String{
		stringvalidator.OneOf(validTypes...),
	}
}

func fieldTypeValidators() []validator.String {
	return []validator.String{
		stringvalidator.OneOf(validFieldTypes...),
	}
}

func groupNameValidators() []validator.String {
	// group_name is the internal name of a property group; same lexical rules
	// as a property name.
	return []validator.String{
		stringvalidator.RegexMatches(
			nameRegex,
			`must reference an existing property group's internal name (lowercase letters, digits, underscores; leading letter)`,
		),
	}
}

// calculationFormulaValidators only guards against the degenerate empty /
// whitespace-only string; HubSpot's formula DSL is validated server-side at
// apply time. The cross-field rule (required iff
// field_type="calculation_equation") lives in ValidateConfig.
func calculationFormulaValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(
			regexp.MustCompile(`\S`),
			`must not be empty or whitespace-only`,
		),
	}
}

func descriptionValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtMost(2000),
	}
}

// displayOrderValidators mirrors the propertygroup rule: HubSpot uses -1 as
// "unset / last".
func displayOrderValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(-1),
	}
}

// versionValidators constrains the user-supplied version. Version is a
// monotonically-increasing positive integer; we reject 0 and negatives so the
// "_v0" suffix never appears (it would be ambiguous with an un-versioned
// property whose base name happens to end in "_v0").
func versionValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(1),
	}
}

// optionValueValidators / optionLabelValidators apply per-option.
func optionValueValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtLeast(1),
		stringvalidator.LengthAtMost(255),
	}
}

func optionLabelValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtLeast(1),
		stringvalidator.RegexMatches(
			regexp.MustCompile(`\S`),
			`option label must not be empty or whitespace-only`,
		),
		stringvalidator.LengthAtMost(255),
	}
}

// isValidObjectType mirrors objectTypeValidators() for use outside the
// schema validation path (notably, import).
func isValidObjectType(s string) bool {
	for _, std := range standardObjectTypes {
		if s == std {
			return true
		}
	}
	return objectTypeIDRegex.MatchString(s)
}
