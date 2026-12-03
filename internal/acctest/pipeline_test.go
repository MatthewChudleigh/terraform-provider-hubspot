package acctest

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// A deal pipeline with three stages. The stages of one pipeline are written
// one at a time (HubSpot loses parallel stage writes), so the stages also
// cover that lock.
//
// hubspot_pipeline creates the pipeline with a placeholder stage labelled
// "New" at display_order 0, because HubSpot does not create a pipeline
// without a stage. The "new" stage adopts it, which also covers
// adopt-on-create. Without it, HubSpot keeps the placeholder at position 0
// and moves the other stages down, and the plan after the apply is not empty.
func TestAccPipeline_dealsWithStages(t *testing.T) {
	label := randomLabel("TF acceptance")
	const pipeline = "hubspot_pipeline.test"
	const won = "hubspot_pipeline_stage.won"

	config := func(wonLabel string) string {
		return fmt.Sprintf(`
resource "hubspot_pipeline" "test" {
  object_type = "deals"
  label       = %q
}

resource "hubspot_pipeline_stage" "new" {
  object_type   = hubspot_pipeline.test.object_type
  pipeline_id   = hubspot_pipeline.test.pipeline_id
  label         = "New"
  display_order = 0
  probability   = 0.1
  is_closed     = false
}

resource "hubspot_pipeline_stage" "open" {
  object_type   = hubspot_pipeline.test.object_type
  pipeline_id   = hubspot_pipeline.test.pipeline_id
  label         = "Open"
  display_order = 1
  probability   = 0.2
  is_closed     = false
}

resource "hubspot_pipeline_stage" "won" {
  object_type   = hubspot_pipeline.test.object_type
  pipeline_id   = hubspot_pipeline.test.pipeline_id
  label         = %q
  display_order = 2
  probability   = 1.0
  is_closed     = true
}
`, label, wonLabel)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("Won"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(pipeline, "label", label),
					resource.TestCheckResourceAttrSet(pipeline, "pipeline_id"),
					resource.TestCheckResourceAttr(won, "is_closed", "true"),
					// The adopted placeholder takes the config's probability.
					resource.TestCheckResourceAttr("hubspot_pipeline_stage.new", "probability", "0.1"),
				),
			},
			{
				Config: config("Closed won"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(won, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr(won, "label", "Closed won"),
			},
			{
				ResourceName:      pipeline,
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:      won,
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// The import ID of an association label carries its name, because the
// HubSpot API never returns the name.
func TestAccAssociationLabel_basic(t *testing.T) {
	name := randomName("tfacc_label")
	const addr = "hubspot_association_label.test"

	config := func(label string) string {
		return fmt.Sprintf(`
resource "hubspot_association_label" "test" {
  from_object_type = "companies"
  to_object_type   = "contacts"
  name             = %q
  label            = %q
}
`, name, label)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: protoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("TF acceptance label"),
				Check:  resource.TestCheckResourceAttrSet(addr, "type_id"),
			},
			{
				Config: config("TF acceptance label, renamed"),
				Check:  resource.TestCheckResourceAttr(addr, "label", "TF acceptance label, renamed"),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(s *terraform.State) (string, error) {
					rs, ok := s.RootModule().Resources[addr]
					if !ok {
						return "", fmt.Errorf("%s is not in the state", addr)
					}
					return rs.Primary.ID + "/" + rs.Primary.Attributes["name"], nil
				},
			},
		},
	})
}
