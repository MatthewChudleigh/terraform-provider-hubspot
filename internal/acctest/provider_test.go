// Package acctest holds the acceptance tests. They create, change and destroy
// real objects in a HubSpot portal, so they run only when TF_ACC is set:
//
//	TF_ACC=1 HUBSPOT_ACCESS_TOKEN=<token> go test -v -count=1 ./internal/acctest/...
//
// Use the token of a HubSpot developer test account, never of a portal that
// people use. A destroy archives a property, and HubSpot keeps the name of an
// archived property, so every run uses new random names. The archived test
// properties stay in the portal.
//
// The tests need the terraform CLI on PATH, or TF_ACC_TERRAFORM_PATH.
package acctest

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	sdkacctest "github.com/hashicorp/terraform-plugin-testing/helper/acctest"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/provider"
)

// protoV6ProviderFactories serves the provider in process, so the tests run
// the code in this tree, not a released binary.
var protoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"hubspot": providerserver.NewProtocol6WithError(provider.New("acctest")()),
}

func preCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("HUBSPOT_ACCESS_TOKEN") == "" {
		t.Fatal("HUBSPOT_ACCESS_TOKEN must be set for the acceptance tests")
	}
}

// randomName returns a new HubSpot internal name that starts with prefix.
func randomName(prefix string) string {
	return prefix + "_" + sdkacctest.RandStringFromCharSet(8, sdkacctest.CharSetAlphaNum)
}

// randomLabel returns a label that no other run uses. HubSpot refuses a
// second active pipeline with the same label.
func randomLabel(prefix string) string {
	return fmt.Sprintf("%s %s", prefix, sdkacctest.RandStringFromCharSet(6, sdkacctest.CharSetAlphaNum))
}
