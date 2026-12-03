package main

import (
	"context"
	"flag"
	"log"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/provider"
)

// Generate the registry docs in docs/ from the schema, examples/ and templates/.
// The generator builds the provider and calls the terraform CLI on PATH.
//go:generate go tool tfplugindocs generate --provider-name hubspot --rendered-provider-name HubSpot

// version is set at build time by GoReleaser.
var version = "dev"

func main() {
	var debug bool
	flag.BoolVar(&debug, "debug", false, "set to true to run the provider with support for debuggers")
	flag.Parse()

	opts := providerserver.ServeOpts{
		Address: "registry.terraform.io/matthewchudleigh/hubspot",
		Debug:   debug,
	}

	if err := providerserver.Serve(context.Background(), provider.New(version), opts); err != nil {
		log.Fatal(err.Error())
	}
}
