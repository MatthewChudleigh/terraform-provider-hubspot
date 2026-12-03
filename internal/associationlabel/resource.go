// Package associationlabel implements the hubspot_association_label resource.
//
// An association label is a custom, user-defined label on the association
// between two HubSpot object types (e.g. a "role" label on Company↔Contact).
// Setting inverse_label creates an asymmetric pair (e.g. "Manager" /
// "Reports to"); omitting it creates a symmetric label.
//
// The resource optionally manages the association type's cardinality through
// max_to_object_ids (the configurations API): max_to_object_ids = 1 enforces
// the single-"primary" constraint; unset means unlimited.
//
// Identity & immutability:
//   - from_object_type, to_object_type, and name form the identity; all are
//     ForceNew (there is no endpoint to migrate or rename a label pair).
//   - The server assigns type_id on create; the resource ID is
//     "<from_object_type>/<to_object_type>/<type_id>".
//
// Read-back limitations (API, not provider): the labels list endpoint returns
// only category/typeId/label, so `name` and `inverse_label` cannot be read
// back from HubSpot. They are preserved from configuration/state and drift in
// them is undetectable. This is also why import requires the name in the
// import ID: "<from>/<to>/<type_id>/<name>".
package associationlabel

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
)

var (
	_ resource.Resource                = &Resource{}
	_ resource.ResourceWithConfigure   = &Resource{}
	_ resource.ResourceWithImportState = &Resource{}
)

// Resource implements hubspot_association_label.
type Resource struct {
	client *client.Client
}

// NewResource is the factory used by the provider's Resources() list.
func NewResource() resource.Resource {
	return &Resource{}
}

// model is the in-memory state representation. Tags match the schema.
type model struct {
	ID             types.String `tfsdk:"id"`
	FromObjectType types.String `tfsdk:"from_object_type"`
	ToObjectType   types.String `tfsdk:"to_object_type"`
	Name           types.String `tfsdk:"name"`
	Label          types.String `tfsdk:"label"`
	InverseLabel   types.String `tfsdk:"inverse_label"`
	MaxToObjectIDs types.Int64  `tfsdk:"max_to_object_ids"`
	TypeID         types.Int64  `tfsdk:"type_id"`
	Category       types.String `tfsdk:"category"`
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_association_label"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a custom association label (and optional cardinality limit) between two HubSpot object types.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Composite ID: \"<from_object_type>/<to_object_type>/<type_id>\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"from_object_type": schema.StringAttribute{
				Required: true,
				Description: "Source object type of the association, by name (\"contacts\", \"companies\", ...) " +
					"or type id (\"0-162\", \"2-xxxxx\"). Immutable.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: objectTypeValidators(),
			},
			"to_object_type": schema.StringAttribute{
				Required:    true,
				Description: "Target object type of the association. Immutable.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: objectTypeValidators(),
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "Internal identifier for the label pair, sent to HubSpot on create. " +
					"HubSpot never returns it, so it cannot be verified after create and must be " +
					"supplied on import. Immutable.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: nameValidators(),
			},
			"label": schema.StringAttribute{
				Required:    true,
				Description: "Display label for the association (the from→to direction).",
				Validators:  labelValidators(),
			},
			"inverse_label": schema.StringAttribute{
				Optional: true,
				Description: "Display label for the reverse (to→from) direction. Setting it makes the pair " +
					"asymmetric (e.g. \"Manager\" / \"Reports to\"); omit for a symmetric label. " +
					"Like `name`, HubSpot never returns it, so drift is undetectable.",
				Validators: labelValidators(),
			},
			"max_to_object_ids": schema.Int64Attribute{
				Optional: true,
				Description: "Maximum number of target records one source record may carry this label to. " +
					"Set 1 to enforce a single-\"primary\" constraint. Unset means unlimited. " +
					"Managed via the association configurations API; removing it purges the limit.",
				Validators: maxToObjectIDsValidators(),
			},
			"type_id": schema.Int64Attribute{
				Computed:    true,
				Description: "Server-assigned association type id for the from→to direction. Read-only.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseNonNullStateForUnknown(),
				},
			},
			"category": schema.StringAttribute{
				Computed:    true,
				Description: "Association category; \"USER_DEFINED\" for labels created by this resource. Read-only.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
		},
	}
}

func (r *Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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
	r.client = c
}

func composeID(from, to string, typeID int64) string {
	return fmt.Sprintf("%s/%s/%d", from, to, typeID)
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	from := plan.FromObjectType.ValueString()
	to := plan.ToObjectType.ValueString()

	in := client.AssociationLabelCreate{
		Name:         plan.Name.ValueString(),
		Label:        plan.Label.ValueString(),
		InverseLabel: plan.InverseLabel.ValueString(),
	}

	results, err := r.client.CreateAssociationLabel(ctx, from, to, in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create association label", err.Error())
		return
	}

	// HubSpot returns one spec per direction (forward from→to and inverse
	// to→from). For a SYMMETRIC label both specs carry the same Label, and the
	// response order is NOT stable - the inverse spec can come first - so we
	// cannot identify the forward (from→to) direction by label or by position.
	// Picking the inverse typeId here is silently wrong: Read looks the label up
	// via ListAssociationLabels(from, to), which only returns forward-direction
	// type ids, so it would never find an inverse typeId and would drop the
	// resource from state, producing a perpetual "to add" diff.
	//
	// Resolve the forward typeId authoritatively the same way Read does: the
	// forward direction is, by definition, whichever just-created typeId the
	// from→to label listing returns.
	createdIDs := make(map[int64]bool, len(results))
	for _, s := range results {
		createdIDs[s.TypeID] = true
	}
	labels, err := r.client.ListAssociationLabels(ctx, from, to)
	if err != nil {
		resp.Diagnostics.AddError(
			"Association label created, but resolving its forward type id failed",
			fmt.Sprintf(
				"The label was created, but listing %s→%s labels to find its forward type id failed: %s\n\n"+
					"Import it manually with ID \"%s/%s/<type_id>/%s\".",
				from, to, err.Error(), from, to, in.Name,
			),
		)
		return
	}
	var created *client.AssociationLabel
	for i := range labels {
		if createdIDs[labels[i].TypeID] {
			created = &labels[i]
			break
		}
	}
	if created == nil {
		resp.Diagnostics.AddError(
			"Unexpected create response",
			fmt.Sprintf(
				"HubSpot created the association label but its forward (%s→%s) type id could not be resolved "+
					"from the label listing (create returned %d spec(s)). "+
					"Import the label manually with ID \"%s/%s/<type_id>/%s\".",
				from, to, len(results), from, to, in.Name,
			),
		)
		return
	}

	plan.TypeID = types.Int64Value(created.TypeID)
	plan.Category = types.StringValue(created.Category)
	plan.ID = types.StringValue(composeID(from, to, created.TypeID))

	// Persist state before attempting the cardinality call so a failure
	// there doesn't orphan the (already created) label.
	wantMax := plan.MaxToObjectIDs
	plan.MaxToObjectIDs = types.Int64Null()
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !wantMax.IsNull() {
		err := r.client.CreateAssociationConfigurations(ctx, from, to, []client.AssociationConfigurationWrite{{
			TypeID:         created.TypeID,
			Category:       created.Category,
			MaxToObjectIDs: wantMax.ValueInt64(),
		}})
		if err != nil {
			resp.Diagnostics.AddError(
				"Association label created, but cardinality configuration failed",
				fmt.Sprintf(
					"The label (type_id %d) was created and recorded in state, but setting max_to_object_ids=%d failed: %s\n\n"+
						"Re-run apply to retry the configuration.",
					created.TypeID, wantMax.ValueInt64(), err.Error(),
				),
			)
			return
		}
		plan.MaxToObjectIDs = wantMax
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	from := state.FromObjectType.ValueString()
	to := state.ToObjectType.ValueString()
	typeID := state.TypeID.ValueInt64()

	labels, err := r.client.ListAssociationLabels(ctx, from, to)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read association labels", err.Error())
		return
	}
	var found *client.AssociationLabel
	for i := range labels {
		if labels[i].TypeID == typeID && labels[i].Category == state.Category.ValueString() {
			found = &labels[i]
			break
		}
	}
	if found == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.Label = types.StringValue(found.Label)
	state.Category = types.StringValue(found.Category)
	// `name` and `inverse_label` are not returned by the API; preserved from
	// prior state (see package comment).

	configs, err := r.client.ListAssociationConfigurations(ctx, from, to)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read association configurations", err.Error())
		return
	}
	state.MaxToObjectIDs = types.Int64Null()
	for _, cfg := range configs {
		if cfg.TypeID == typeID && cfg.Category == found.Category {
			state.MaxToObjectIDs = types.Int64Value(cfg.UserEnforcedMaxToObjectIDs)
			break
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	from := plan.FromObjectType.ValueString()
	to := plan.ToObjectType.ValueString()
	typeID := state.TypeID.ValueInt64()
	category := state.Category.ValueString()

	if plan.Label.ValueString() != state.Label.ValueString() ||
		plan.InverseLabel.ValueString() != state.InverseLabel.ValueString() {
		err := r.client.UpdateAssociationLabel(ctx, from, to, client.AssociationLabelUpdate{
			AssociationTypeID: typeID,
			Label:             plan.Label.ValueString(),
			InverseLabel:      plan.InverseLabel.ValueString(),
		})
		if err != nil {
			resp.Diagnostics.AddError("Failed to update association label", err.Error())
			return
		}
	}

	// Cardinality transitions. The configurations API distinguishes
	// create/update/purge, so pick the call from the state→plan delta.
	planMax, stateMax := plan.MaxToObjectIDs, state.MaxToObjectIDs
	switch {
	case planMax.IsNull() && !stateMax.IsNull():
		err := r.client.PurgeAssociationConfigurations(ctx, from, to, []client.AssociationSpec{{
			Category: category, TypeID: typeID,
		}})
		if err != nil {
			resp.Diagnostics.AddError("Failed to remove association cardinality limit", err.Error())
			return
		}
	case !planMax.IsNull() && stateMax.IsNull():
		err := r.client.CreateAssociationConfigurations(ctx, from, to, []client.AssociationConfigurationWrite{{
			TypeID: typeID, Category: category, MaxToObjectIDs: planMax.ValueInt64(),
		}})
		if err != nil {
			resp.Diagnostics.AddError("Failed to set association cardinality limit", err.Error())
			return
		}
	case !planMax.IsNull() && planMax.ValueInt64() != stateMax.ValueInt64():
		err := r.client.UpdateAssociationConfigurations(ctx, from, to, []client.AssociationConfigurationWrite{{
			TypeID: typeID, Category: category, MaxToObjectIDs: planMax.ValueInt64(),
		}})
		if err != nil {
			resp.Diagnostics.AddError("Failed to change association cardinality limit", err.Error())
			return
		}
	}

	plan.TypeID = state.TypeID
	plan.Category = state.Category
	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteAssociationLabel(
		ctx,
		state.FromObjectType.ValueString(),
		state.ToObjectType.ValueString(),
		state.TypeID.ValueInt64(),
	)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete association label", err.Error())
		return
	}
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" || parts[3] == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf(
				"Expected \"<from_object_type>/<to_object_type>/<type_id>/<name>\", e.g. "+
					"\"companies/contacts/42/company_contact_role\". The name segment is required because "+
					"HubSpot's API never returns it. Got %q.",
				req.ID,
			),
		)
		return
	}
	from, to, typeIDStr, name := parts[0], parts[1], parts[2], parts[3]

	if !isValidObjectType(from) || !isValidObjectType(to) {
		resp.Diagnostics.AddError(
			"Invalid object type in import ID",
			fmt.Sprintf("from/to object types %q / %q must be object type names or \"0-<digits>\" / \"2-<digits>\" ids.", from, to),
		)
		return
	}
	typeID, err := strconv.ParseInt(typeIDStr, 10, 64)
	if err != nil || typeID <= 0 {
		resp.Diagnostics.AddError(
			"Invalid type_id in import ID",
			fmt.Sprintf("type_id %q must be a positive integer.", typeIDStr),
		)
		return
	}
	if !nameRegex.MatchString(name) {
		resp.Diagnostics.AddError(
			"Invalid name in import ID",
			fmt.Sprintf("name %q must start with a letter and contain only letters, digits, and underscores.", name),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("from_object_type"), from)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("to_object_type"), to)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("type_id"), typeID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), name)...)
	// Imported labels are necessarily user-defined; Read verifies against the
	// live category before trusting state.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("category"), "USER_DEFINED")...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), composeID(from, to, typeID))...)
}
