package propertygroup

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

// dsModel is the datasource's own struct, decoupled from the resource's
// `model`. The datasource takes `name` as the literal HubSpot name (the
// thing actually stored in HubSpot, including any version suffix), so it
// doesn't need the version / unversioned / hubspot_name dance.
type dsModel struct {
	ID           types.String `tfsdk:"id"`
	ObjectType   types.String `tfsdk:"object_type"`
	Name         types.String `tfsdk:"name"`
	Label        types.String `tfsdk:"label"`
	DisplayOrder types.Int64  `tfsdk:"display_order"`
	Archived     types.Bool   `tfsdk:"archived"`
}

func NewDataSource() datasource.DataSource {
	return &DataSource{}
}

func (d *DataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_property_group"
}

func (d *DataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads a HubSpot property group by object type and name.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Composite ID: \"<object_type>/<name>\".",
			},
			"object_type": schema.StringAttribute{
				Required:    true,
				Description: "Object type (contacts, companies, deals, tickets, or custom \"2-xxxxx\").",
				Validators:  objectTypeValidators(),
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Internal name of the property group.",
				Validators:  nameValidators(),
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
	var state dsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := d.client.GetPropertyGroup(ctx, state.ObjectType.ValueString(), state.Name.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.Diagnostics.AddError(
				"Property group not found",
				fmt.Sprintf(
					"No property group named %q exists on object_type %q.",
					state.Name.ValueString(), state.ObjectType.ValueString(),
				),
			)
			return
		}
		resp.Diagnostics.AddError("Failed to read property group", err.Error())
		return
	}

	state.ID = types.StringValue(state.ObjectType.ValueString() + "/" + out.Name)
	state.Name = types.StringValue(out.Name)
	state.Label = types.StringValue(out.Label)
	state.DisplayOrder = types.Int64Value(out.DisplayOrder)
	state.Archived = types.BoolValue(out.Archived)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
