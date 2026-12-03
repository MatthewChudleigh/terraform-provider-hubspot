package pipeline

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// Pipelines exist on deals, tickets, certain standard objects addressed by ID
// in the "0-<n>" form (e.g. "0-420" for Listings), and portal-defined custom
// objects addressed in the "2-<n>" form. Contacts and companies do not have
// pipelines, so we reject those at plan time rather than letting the API 400
// at apply time.
var pipelineObjectTypes = []string{"deals", "tickets"}

// objectTypeIDRegex matches HubSpot object-type IDs in the "<n>-<digits>" form.
// HubSpot uses the "0-<digits>" prefix for built-in standard objects (e.g.
// "0-420" Listings) and "2-<digits>" for portal-defined custom objects; both
// can carry pipelines, so we accept both. This mirrors the property /
// property_group / association_label resources.
var objectTypeIDRegex = regexp.MustCompile(`^[02]-\d+$`)

// HubSpot-assigned pipeline IDs are short alphanumeric tokens (e.g. "default"
// for the built-in pipeline, or numeric strings for user-created ones). We
// accept the conservative shape used across the API: non-empty, no slashes,
// no whitespace.
var pipelineIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// objectTypeValidators returns the validator chain for object_type.
func objectTypeValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtLeast(1),
		stringvalidator.Any(
			stringvalidator.OneOf(pipelineObjectTypes...),
			stringvalidator.RegexMatches(
				objectTypeIDRegex,
				`must be "deals", "tickets", a standard-object ID of the form "0-<digits>" (e.g. "0-420" Listings), or a custom-object ID of the form "2-<digits>"`,
			),
		),
	}
}

// labelValidators returns the validator chain for label. HubSpot caps
// pipeline labels at 255 chars; we additionally reject empty/whitespace.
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

// displayOrderValidators returns the validator chain for display_order.
// Unlike property groups (which use -1 as "unset / last"), pipelines have
// no documented sentinel - display_order is a plain non-negative integer.
func displayOrderValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(0),
	}
}

// isValidObjectType mirrors objectTypeValidators() for use outside the
// schema validation path (notably, import).
func isValidObjectType(s string) bool {
	for _, std := range pipelineObjectTypes {
		if s == std {
			return true
		}
	}
	return objectTypeIDRegex.MatchString(s)
}
