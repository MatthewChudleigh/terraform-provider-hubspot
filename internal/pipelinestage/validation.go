package pipelinestage

import (
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// Stages, like pipelines, exist on deals, tickets, certain standard objects
// addressed by ID in the "0-<n>" form (e.g. "0-420" Listings), and
// portal-defined custom objects addressed in the "2-<n>" form.
var stageObjectTypes = []string{"deals", "tickets"}

// objectTypeIDRegex matches HubSpot object-type IDs in the "<n>-<digits>" form:
// "0-<digits>" for built-in standard objects (e.g. "0-420" Listings) and
// "2-<digits>" for portal-defined custom objects. Both can carry pipeline
// stages. Mirrors the pipeline resource.
var objectTypeIDRegex = regexp.MustCompile(`^[02]-\d+$`)

// pipelineIDRegex matches HubSpot pipeline ids (mirrors pipeline package).
var pipelineIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// stageIDRegex matches HubSpot stage ids. Same conservative shape as
// pipeline ids.
var stageIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ticketStates are the values HubSpot accepts for tickets metadata.
var ticketStates = []string{"OPEN", "CLOSED"}

func objectTypeValidators() []validator.String {
	return []validator.String{
		stringvalidator.LengthAtLeast(1),
		stringvalidator.Any(
			stringvalidator.OneOf(stageObjectTypes...),
			stringvalidator.RegexMatches(
				objectTypeIDRegex,
				`must be "deals", "tickets", a standard-object ID of the form "0-<digits>" (e.g. "0-420" Listings), or a custom-object ID of the form "2-<digits>"`,
			),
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

func displayOrderValidators() []validator.Int64 {
	return []validator.Int64{
		int64validator.AtLeast(0),
	}
}

func ticketStateValidators() []validator.String {
	return []validator.String{
		stringvalidator.OneOf(ticketStates...),
	}
}

func isValidObjectType(s string) bool {
	for _, std := range stageObjectTypes {
		if s == std {
			return true
		}
	}
	return objectTypeIDRegex.MatchString(s)
}
