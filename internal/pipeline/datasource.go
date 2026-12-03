package pipeline

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
)

var (
	_ datasource.DataSource              = &DataSource{}
	_ datasource.DataSourceWithConfigure = &DataSource{}
)

type DataSource struct {
	client *client.Client
}

func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

func (d *DataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pipeline"
}

func (d *DataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads a HubSpot pipeline by object type and pipeline_id.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Composite ID: \"<object_type>/<pipeline_id>\".",
			},
			"object_type": schema.StringAttribute{
				Required:    true,
				Description: "Object type (deals, tickets, a standard-object ID like \"0-420\", or a custom-object ID like \"2-12345\").",
				Validators:  objectTypeValidators(),
			},
			"pipeline_id": schema.StringAttribute{
				Required:    true,
				Description: "HubSpot-assigned pipeline identifier.",
			},
			"label": schema.StringAttribute{
				Computed:    true,
				Description: "Human-readable label.",
			},
			"display_order": schema.Int64Attribute{
				Computed:    true,
				Description: "Display order in the HubSpot UI.",
			},
			"archived": schema.BoolAttribute{
				Computed:    true,
				Description: "True when archived in HubSpot.",
			},
		},
	}
}

func (d *DataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data type",
			fmt.Sprintf("Expected *client.Client, got %T", req.ProviderData),
		)
		return
	}
	d.client = c
}

func (d *DataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state model
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := d.client.GetPipeline(ctx, state.ObjectType.ValueString(), state.PipelineID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Pipeline not found",
				fmt.Sprintf(
					"No pipeline with id %q exists on object_type %q.",
					state.PipelineID.ValueString(), state.ObjectType.ValueString(),
				),
			)
			return
		}
		resp.Diagnostics.AddError("Failed to read pipeline", err.Error())
		return
	}

	state.ID = types.StringValue(state.ObjectType.ValueString() + "/" + out.ID)
	state.PipelineID = types.StringValue(out.ID)
	state.Label = types.StringValue(out.Label)
	state.DisplayOrder = types.Int64Value(out.DisplayOrder)
	state.Archived = types.BoolValue(out.Archived)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
