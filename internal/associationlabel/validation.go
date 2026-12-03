package associationlabel

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// The associations API addresses object types by friendly name ("contacts",
// "companies", ...) or by type id. Unlike the properties API we keep the
// name form permissive (any lowercase word) because the association
// endpoints accept both singular and plural spellings, and standard non-CRM
// objects (e.g. Service) are addressed as "0-<digits>".
var objectTypeNameRegex = regexp.MustCompile(`^[a-z][a-z_]*$`)
var objectTypeIDRegex = regexp.MustCompile(`^[02]-\d+$`)

// name is HubSpot's internal identifier for the label pair. HubSpot's UI
// derives these from the label ("Manager" -> "manager"); we accept letters,
// digits and underscores with a leading letter, in either case, since the
// server stores what we send and never returns it for verification.
var nameRegex = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,99}$`)

func objectTypeValidators() []validator.String {
	return []validator.String{
		stringvalidator.Any(
			stringvalidator.RegexMatches(
				objectTypeNameRegex,
				`must be an object type name (e.g. "contacts", "companies") or a type id of the form "0-<digits>" / "2-<digits>"`,
			),
			stringvalidator.RegexMatches(
				objectTypeIDRegex,
				`must be an object type name (e.g. "contacts", "companies") or a type id of the form "0-<digits>" / "2-<digits>"`,
			),
		),
	}
}

func nameValidators() []validator.String {
	return []validator.String{
		stringvalidator.RegexMatches(
			nameRegex,
			`must start with a letter and contain only letters, digits, and underscores (max 100 chars)`,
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

// maxToObjectIDsValidators: 1 is the useful minimum (the single-`primary`
// constraint); 0 would forbid the association entirely.
func maxToObjectIDsValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(1),
	}
}

// isValidObjectType mirrors objectTypeValidators() for use outside the
// schema validation path (notably, import).
func isValidObjectType(s string) bool {
	return objectTypeNameRegex.MatchString(s) || objectTypeIDRegex.MatchString(s)
}
