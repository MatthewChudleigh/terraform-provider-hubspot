// Package provider implements the terraform-provider-hubspot top-level provider.
package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/associationlabel"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/customobject"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/pipeline"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/pipelinestage"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/property"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/propertygroup"
)

// envAccessToken is the environment variable consulted when access_token
// is not set on the provider block.
const envAccessToken = "HUBSPOT_ACCESS_TOKEN"

type hubspotProvider struct {
	version string
}

// New returns a constructor for the provider, called by main.go.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &hubspotProvider{version: version}
	}
}

type providerModel struct {
	AccessToken     types.String `tfsdk:"access_token"`
	DestroyBehavior types.String `tfsdk:"destroy_behavior"`
	BaseURL         types.String `tfsdk:"base_url"`
}

func (p *hubspotProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "hubspot"
	resp.Version = p.version
}

func (p *hubspotProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manage HubSpot CRM configuration (properties, pipelines, custom objects) via Terraform.",
		Attributes: map[string]schema.Attribute{
			"access_token": schema.StringAttribute{
				Description: "Private app access token. Defaults to the HUBSPOT_ACCESS_TOKEN environment variable.",
				Optional:    true,
				Sensitive:   true,
			},
			"destroy_behavior": schema.StringAttribute{
				Description: "Behavior for archive-only resources on destroy. " +
					"\"archive\" (default) archives the object and logs a warning. " +
					"\"error\" fails the destroy with an explanatory message.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.OneOf("archive", "error"),
				},
			},
			"base_url": schema.StringAttribute{
				Description: "Override the API base URL. Useful for testing.",
				Optional:    true,
			},
		},
	}
}

func (p *hubspotProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	token := cfg.AccessToken.ValueString()
	if token == "" {
		token = os.Getenv(envAccessToken)
	}
	if token == "" {
		resp.Diagnostics.AddAttributeError(
			path.Root("access_token"),
			"Missing HubSpot access token",
			fmt.Sprintf("Set the access_token argument or the %s environment variable.", envAccessToken),
		)
		return
	}

	db := client.DestroyArchive
	if v := cfg.DestroyBehavior.ValueString(); v != "" {
		db = client.DestroyBehavior(v)
	}

	c := client.New(client.Config{
		AccessToken:     token,
		BaseURL:         cfg.BaseURL.ValueString(),
		DestroyBehavior: db,
		UserAgent:       "terraform-provider-hubspot/" + p.version,
	})

	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *hubspotProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		propertygroup.NewResource,
		pipeline.NewResource,
		pipelinestage.NewResource,
		property.NewResource,
		customobject.NewResource,
		associationlabel.NewResource,
	}
}

func (p *hubspotProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		propertygroup.NewDataSource,
		pipeline.NewDataSource,
	}
}
