// Package propertygroup implements the hubspot_property_group resource.
//
// A property group is a logical grouping of properties on a HubSpot object
// type (contacts, companies, deals, tickets, or a custom object type ID).
//
// Identity & immutability:
//   - object_type and the HubSpot name form the identity. The HubSpot name is
//     `name`, plus "_v<version>" when `version` is set (see package naming).
//     A change to either forces replacement.
//   - The resource ID is "<object_type>/<hubspot_name>".
//
// Mutable fields: label, display_order.
//
// Destroy: property groups CAN be deleted (unlike properties), provided no
// properties live in them. If properties remain, HubSpot returns 409; we
// surface that error rather than cascading.
package propertygroup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/naming"
)

// Ensure interface compliance at compile time.
var (
	_ resource.Resource                   = &Resource{}
	_ resource.ResourceWithConfigure      = &Resource{}
	_ resource.ResourceWithImportState    = &Resource{}
	_ resource.ResourceWithValidateConfig = &Resource{}
	_ resource.ResourceWithModifyPlan     = &Resource{}
)

// Resource implements hubspot_property_group.
type Resource struct {
	client *client.Client
}

// NewResource is the factory used by the provider's Resources() list.
func NewResource() resource.Resource {
	return &Resource{}
}

// model is the in-memory state representation. Tags match the schema.
type model struct {
	ID           types.String `tfsdk:"id"`
	ObjectType   types.String `tfsdk:"object_type"`
	Name         types.String `tfsdk:"name"`
	Version      types.Int64  `tfsdk:"version"`
	Unversioned  types.Bool   `tfsdk:"unversioned"`
	HubspotName  types.String `tfsdk:"hubspot_name"`
	Label        types.String `tfsdk:"label"`
	DisplayOrder types.Int64  `tfsdk:"display_order"`
	Archived     types.Bool   `tfsdk:"archived"`
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_property_group"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a HubSpot property group on a given object type.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Composite ID: \"<object_type>/<hubspot_name>\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"object_type": schema.StringAttribute{
				Required: true,
				Description: "Object type the group lives on. " +
					"One of: contacts, companies, deals, tickets, a standard object type ID (\"0-<n>\") or a custom object type ID (\"2-<n>\").",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: objectTypeValidators(),
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "Internal name of the group: lowercase letters, digits and underscores, " +
					"starting with a letter. HubSpot stores it as written, or as " +
					"\"<name>_v<version>\" when `version` is set; see `hubspot_name`. A change to " +
					"the stored name forces replacement.",
				Validators: nameValidators(),
			},
			"version": schema.Int64Attribute{
				Optional: true,
				Description: "Optional version, appended to `name` as \"_v<version>\". HubSpot does " +
					"not delete a group that has held properties, archived ones included. To start " +
					"again with an empty group, raise the version. A change to the stored name " +
					"forces replacement.",
				Validators: versionValidators(),
			},
			"unversioned": schema.BoolAttribute{
				Optional: true,
				Description: "Deprecated. Leave `version` unset instead. `true` means that the " +
					"HubSpot name is `name` with no suffix.",
				DeprecationMessage: naming.UnversionedDeprecation,
			},
			"hubspot_name": schema.StringAttribute{
				Computed: true,
				Description: "Name of the group as HubSpot stores it: `name`, or " +
					"\"<name>_v<version>\" when `version` is set. Use this value, not `name`, " +
					"for `hubspot_property.group_name`.",
			},
			"label": schema.StringAttribute{
				Required:    true,
				Description: "Human-readable label shown in the HubSpot UI.",
				Validators:  labelValidators(),
			},
			"display_order": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Description: "Order in the UI. HubSpot assigns -1 (last) if unset.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseNonNullStateForUnknown(),
				},
				Validators: displayOrderValidators(),
			},
			"archived": schema.BoolAttribute{
				Computed:    true,
				Description: "True when archived in HubSpot. Read-only.",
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

// ValidateConfig checks that the deprecated `unversioned` agrees with
// `version`. See naming.ValidateConfig.
func (r *Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg model
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(naming.ValidateConfig(cfg.Version, cfg.Unversioned)...)
}

// ModifyPlan puts hubspot_name into the plan and replaces the group when the
// HubSpot name changes. See naming.ModifyPlan.
func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	naming.ModifyPlan(ctx, req, resp)
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hubspotName := naming.Compose(plan.Name.ValueString(), plan.Version)
	plan.HubspotName = types.StringValue(hubspotName)

	in := client.PropertyGroupCreate{
		Name:         hubspotName,
		Label:        plan.Label.ValueString(),
		DisplayOrder: plan.DisplayOrder.ValueInt64(),
	}
	if plan.DisplayOrder.IsNull() || plan.DisplayOrder.IsUnknown() {
		in.DisplayOrder = -1
	}

	out, err := r.client.CreatePropertyGroup(ctx, plan.ObjectType.ValueString(), in)
	if err != nil {
		// Adopt-on-create: a group with this name already exists (typically an
		// orphan from a partial apply). Bring it under management instead of
		// failing.
		if client.IsConflict(err) {
			existing, getErr := r.client.GetPropertyGroup(ctx, plan.ObjectType.ValueString(), in.Name)
			if getErr != nil {
				resp.Diagnostics.AddError("Failed to create property group", err.Error()+
					"\n\nAttempted to adopt the existing group but: "+getErr.Error())
				return
			}
			out = existing
			resp.Diagnostics.AddWarning(
				"Adopted existing property group",
				fmt.Sprintf(
					"Property group %q on object_type %q already existed and has been adopted into state "+
						"instead of failing. Review the next plan; mutable differences reconcile via update.",
					in.Name, plan.ObjectType.ValueString(),
				),
			)
		} else {
			resp.Diagnostics.AddError("Failed to create property group", err.Error())
			return
		}
	}

	// The create echo is not reliably complete. A production portal
	// answered every group POST of an apply without a
	// `displayOrder` field, which decodes to 0 and - recorded as-is -
	// contradicts a config-pinned display_order. OpenTofu calls that an
	// inconsistent result, taints the resource, and the next apply archives a
	// group HubSpot had in fact created correctly. Build state from a GET
	// instead: the read-back is authoritative where the echo is best-effort.
	if settled, getErr := r.client.GetPropertyGroup(ctx, plan.ObjectType.ValueString(), in.Name); getErr == nil {
		out = settled
	} else if out.Name == "" {
		resp.Diagnostics.AddError(
			"Property group created but could not be read back",
			fmt.Sprintf(
				"HubSpot accepted the create for %q on object_type %q but returned an unusable body, "+
					"and the read-back failed: %s\n\nThe group most likely exists in the portal. Confirm, "+
					"then \"terraform import\" it rather than re-applying.",
				in.Name, plan.ObjectType.ValueString(), getErr.Error(),
			),
		)
		return
	}

	applyRemote(&plan, out, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// applyRemote folds a server-side group into the plan without contradicting
// what the configuration pinned.
//
// OpenTofu treats any post-apply divergence from the planned value as a
// provider bug: it errors and taints, and a tainted property group's next
// apply archives a live group and recreates it. So a pinned value always
// stands; where the server genuinely disagrees we keep the plan and warn,
// leaving the difference for the next refresh to surface as an ordinary diff
// that Update can reconcile. Only genuinely-computed attributes are filled
// from the response.
func applyRemote(plan *model, out *client.PropertyGroup, diags *diag.Diagnostics) {
	plan.HubspotName = types.StringValue(out.Name)
	plan.ID = types.StringValue(plan.ObjectType.ValueString() + "/" + out.Name)
	plan.Archived = types.BoolValue(out.Archived)

	// display_order is Optional+Computed: take HubSpot's number only when the
	// config left it unset (the -1 "last" case), never over a pinned one.
	if plan.DisplayOrder.IsNull() || plan.DisplayOrder.IsUnknown() {
		plan.DisplayOrder = types.Int64Value(out.DisplayOrder)
		return
	}
	if out.DisplayOrder != plan.DisplayOrder.ValueInt64() {
		diags.AddWarning(
			"Property group display_order differs from configuration",
			fmt.Sprintf(
				"Configured display_order %d for %q on object_type %q; HubSpot reports %d. Keeping the "+
					"configured value in state - the next plan will show the difference and reconcile it "+
					"via update. This is expected when adopting a pre-existing group.",
				plan.DisplayOrder.ValueInt64(), out.Name, plan.ObjectType.ValueString(), out.DisplayOrder,
			),
		)
	}
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hubspotName := state.HubspotName.ValueString()
	if hubspotName == "" {
		// Defensive: a state written by a previous schema version may not carry
		// hubspot_name. Recompose so Read still works rather than wedging.
		hubspotName = naming.Compose(state.Name.ValueString(), state.Version)
	}

	out, err := r.client.GetPropertyGroup(ctx, state.ObjectType.ValueString(), hubspotName)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read property group", err.Error())
		return
	}

	// HubSpot does not normalise names server-side as of writing, but if a
	// future change does normalise (e.g. case-fold) we must not silently
	// accept the divergence - refuse rather than risk operating on a
	// different group than the user declared. Compare against hubspot_name
	// (the value we sent), not the user-facing base `name`.
	if out.Name != hubspotName {
		resp.Diagnostics.AddError(
			"Property group name diverged from configuration",
			fmt.Sprintf(
				"Configured HubSpot name %q does not match HubSpot's stored name %q for object_type %q. "+
					"Remove the resource from state and re-import with the correct name; do not let Terraform reconcile silently.",
				hubspotName, out.Name, state.ObjectType.ValueString(),
			),
		)
		return
	}

	state.HubspotName = types.StringValue(out.Name)
	state.Label = types.StringValue(out.Label)
	state.DisplayOrder = types.Int64Value(out.DisplayOrder)
	state.Archived = types.BoolValue(out.Archived)
	state.ID = types.StringValue(state.ObjectType.ValueString() + "/" + out.Name)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	label := plan.Label.ValueString()
	order := plan.DisplayOrder.ValueInt64()
	in := client.PropertyGroupUpdate{
		Label:        &label,
		DisplayOrder: &order,
	}
	// name, version, unversioned are all ForceNew so plan and state must agree
	// on hubspot_name during Update. Recompose from plan.
	hubspotName := naming.Compose(plan.Name.ValueString(), plan.Version)
	plan.HubspotName = types.StringValue(hubspotName)

	out, err := r.client.UpdatePropertyGroup(ctx, plan.ObjectType.ValueString(), hubspotName, in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update property group", err.Error())
		return
	}

	// Same contract as Create - and the same read-back, so applyRemote judges
	// the pinned values against what HubSpot actually stored rather than
	// against a patch echo that may not carry them (a thin echo would
	// otherwise warn about a display_order we had just set correctly).
	if settled, getErr := r.client.GetPropertyGroup(ctx, plan.ObjectType.ValueString(), hubspotName); getErr == nil {
		out = settled
	} else if out.Name == "" {
		out.Name = hubspotName
	}

	applyRemote(&plan, out, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	hubspotName := state.HubspotName.ValueString()
	if hubspotName == "" {
		hubspotName = naming.Compose(state.Name.ValueString(), state.Version)
	}

	err := r.client.DeletePropertyGroup(ctx, state.ObjectType.ValueString(), hubspotName)
	if err == nil || client.IsNotFound(err) {
		return
	}

	// HubSpot refuses to delete a non-empty group. The response shape varies
	// - observed both 409 and 400 with subCategory
	// "PropertyGroupError.GROUP_WITH_ACTIVE_PROPERTIES" - so match by
	// subCategory when present and fall back to status. We deliberately do
	// NOT cascade-delete the contained properties: that would archive user
	// data without consent and burn the names permanently.
	var apiErr *client.APIError
	if errors.As(err, &apiErr) &&
		(apiErr.SubCategory == "PropertyGroupError.GROUP_WITH_ACTIVE_PROPERTIES" ||
			apiErr.StatusCode == http.StatusConflict) {
		detail := fmt.Sprintf(
			"HubSpot refused to delete property group %q on %q because it still contains "+
				"properties.\n\n"+
				"Important: HubSpot appears to count properties whose names have ever lived "+
				"in this group (including archived ones) toward this check, and archived "+
				"properties cannot be hard-deleted via the public API. Once a property has "+
				"existed in a group, the group may be effectively un-deletable from this portal.\n\n"+
				"Options:\n"+
				"  - Leave the group in place (harmless beyond UI clutter) and "+
				"`terraform state rm` to detach.\n"+
				"  - Move any remaining live properties to a different group in the HubSpot UI, "+
				"then re-run terraform destroy.\n"+
				"  - Bump this group's `version` to abandon the polluted group and get a fresh "+
				"one under the same logical name.\n\n"+
				"Underlying API message: %s",
			hubspotName, state.ObjectType.ValueString(), apiErr.Message,
		)
		if len(apiErr.Errors) > 0 {
			detail += "\nReported errors:"
			for _, issue := range apiErr.Errors {
				detail += "\n  - " + issue.Message
			}
		}
		resp.Diagnostics.AddError("Property group is not empty", detail)
		return
	}

	resp.Diagnostics.AddError("Failed to delete property group", err.Error())
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Reject anything other than exactly one slash to avoid silently accepting
	// names that contain "/" - HubSpot internal names never contain slashes,
	// so this is always a malformed input.
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf(
				"Expected exactly one \"/\" separating object_type and name, "+
					"e.g. \"contacts/sales_metadata\". Got %q.",
				req.ID,
			),
		)
		return
	}

	objectType, hubspotName := parts[0], parts[1]

	// Re-apply the same lexical rules used by the schema so importing cannot
	// bypass validation.
	if !isValidObjectType(objectType) {
		resp.Diagnostics.AddError(
			"Invalid object_type in import ID",
			fmt.Sprintf(
				"object_type %q is not one of contacts, companies, deals, tickets, or a custom \"2-<digits>\" id.",
				objectType,
			),
		)
		return
	}
	if !nameRegex.MatchString(hubspotName) {
		resp.Diagnostics.AddError(
			"Invalid name in import ID",
			fmt.Sprintf(
				"name %q must start with a lowercase letter and contain only lowercase letters, digits, and underscores (max 100 chars).",
				hubspotName,
			),
		)
		return
	}

	// A name that ends in "_v<n>" imports as name + version, the form that
	// the versioning feature writes. Any other name, such as the built-in
	// `contactinformation`, imports as `name` with no version.
	baseName, version, versioned := naming.Split(hubspotName)

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("object_type"), objectType)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), baseName)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("hubspot_name"), hubspotName)...)
	if versioned {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("version"), version)...)
	}
}

// isValidObjectType mirrors objectTypeValidators() for use outside the
// schema validation path (notably, import).
func isValidObjectType(s string) bool {
	for _, std := range standardObjectTypes {
		if s == std {
			return true
		}
	}
	return objectTypeIDRegex.MatchString(s)
}
