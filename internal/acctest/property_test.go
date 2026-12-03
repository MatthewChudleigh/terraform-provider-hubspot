package acctest

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// An empty group can be deleted. The property tests use the built-in groups,
// because HubSpot does not delete a group that has held properties.
func TestAccPropertyGroup_basic(t *testing.T) {
	name := randomName("tfacc_group")
	const addr = "hubspot_property_group.test"

	config := func(label string) string {
		return fmt.Sprintf(`
resource "hubspot_property_group" "test" {
  object_type = "contacts"
  name        = %q
  label       = %q
}
`, name, label)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("TF acceptance group"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "hubspot_name", name),
					resource.TestCheckResourceAttr(addr, "id", "contacts/"+name),
					resource.TestCheckResourceAttr(addr, "label", "TF acceptance group"),
				),
			},
			{
				Config: config("TF acceptance group, renamed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr(addr, "label", "TF acceptance group, renamed"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccProperty_basic(t *testing.T) {
	name := randomName("tfacc_number")
	const addr = "hubspot_property.test"

	config := func(label string) string {
		return fmt.Sprintf(`
resource "hubspot_property" "test" {
  object_type = "contacts"
  name        = %q
  label       = %q
  type        = "number"
  field_type  = "number"
  group_name  = "contactinformation"
  description = "Created by the terraform-provider-hubspot acceptance tests."
}
`, name, label)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("TF acceptance number"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "hubspot_name", name),
					resource.TestCheckResourceAttr(addr, "archived", "false"),
				),
			},
			{
				Config: config("TF acceptance number, renamed"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr(addr, "label", "TF acceptance number, renamed"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccProperty_enumeration(t *testing.T) {
	name := randomName("tfacc_enum")
	const addr = "hubspot_property.test"

	config := func(options string) string {
		return fmt.Sprintf(`
resource "hubspot_property" "test" {
  object_type = "contacts"
  name        = %q
  label       = "TF acceptance enumeration"
  type        = "enumeration"
  field_type  = "select"
  group_name  = "contactinformation"
  options     = %s
}
`, name, options)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`[
    { label = "Cold", value = "cold" },
    { label = "Warm", value = "warm" },
  ]`),
				Check: resource.TestCheckResourceAttr(addr, "options.#", "2"),
			},
			{
				Config: config(`[
    { label = "Cold", value = "cold" },
    { label = "Warm", value = "warm" },
    { label = "Hot", value = "hot" },
  ]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "options.#", "3"),
					resource.TestCheckResourceAttr(addr, "options.2.value", "hot"),
				),
			},
		},
	})
}

// Raising the version replaces the property under a new HubSpot name.
// Writing the same HubSpot name another way changes nothing in HubSpot.
func TestAccProperty_versioning(t *testing.T) {
	name := randomName("tfacc_ver")
	const addr = "hubspot_property.test"

	config := func(nameAndVersion string) string {
		return fmt.Sprintf(`
resource "hubspot_property" "test" {
  object_type = "contacts"
  %s
  label       = "TF acceptance versioned"
  type        = "string"
  field_type  = "text"
  group_name  = "contactinformation"
}
`, nameAndVersion)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf("name = %q\n  version = 1", name)),
				Check:  resource.TestCheckResourceAttr(addr, "hubspot_name", name+"_v1"),
			},
			{
				Config: config(fmt.Sprintf("name = %q\n  version = 2", name)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("hubspot_name"), knownvalue.StringExact(name+"_v2")),
					},
				},
				Check: resource.TestCheckResourceAttr(addr, "hubspot_name", name+"_v2"),
			},
			{
				Config: config(fmt.Sprintf("name = %q", name+"_v2")),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "hubspot_name", name+"_v2"),
					resource.TestCheckNoResourceAttr(addr, "version"),
				),
			},
		},
	})
}

// HubSpot rewrites a stored formula. The test framework fails a step whose
// apply leaves a non-empty plan, so this test fails if the rewrite shows as
// a change.
func TestAccProperty_calculated(t *testing.T) {
	name := randomName("tfacc_calc")
	const addr = "hubspot_property.test"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "hubspot_property" "test" {
  object_type         = "companies"
  name                = %q
  label               = "TF acceptance calculated"
  type                = "number"
  field_type          = "calculation_equation"
  group_name          = "companyinformation"
  calculation_formula = "(NOW - notes_last_contacted) / 86400000"
}
`, name),
				Check: resource.TestCheckResourceAttr(addr, "hubspot_name", name),
			},
		},
	})
}
