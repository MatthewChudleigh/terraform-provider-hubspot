// Package property implements the hubspot_property resource.
//
// A property is a field on a HubSpot CRM object type (contacts, companies,
// deals, tickets, or a custom object type).
//
// Identity & immutability:
//   - object_type and the HubSpot name form the identity. The HubSpot name is
//     `name`, plus "_v<version>" when `version` is set (see package naming).
//     A change to either forces replacement.
//   - type, field_type and has_unique_value cannot be changed in place
//     without recreate, so they are ForceNew too.
//   - The resource ID is "<object_type>/<hubspot_name>".
//
// Mutable fields: label, group_name, description, display_order, hidden,
// form_field, options.
//
// Destroy semantics: HubSpot's DELETE archives the property rather than
// hard-deleting it. The provider's destroy_behavior flag controls our
// reaction:
//   - "archive" (default): call DELETE, emit a warning making the archival
//     visible in plan output.
//   - "error": refuse to destroy with an actionable diagnostic so the user
//     must explicitly archive out-of-band.
//
// Read semantics: if HubSpot reports archived=true we surface a diagnostic
// rather than removing from state. HubSpot retains archived properties and
// refuses (409) to re-create one with the same name, so silently dropping
// state would set up the next apply to fail. The user must restore the
// property in the HubSpot UI, rename it, or `terraform state rm` to detach.
package property

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/naming"
)

var (
	_ resource.Resource                   = &Resource{}
	_ resource.ResourceWithConfigure      = &Resource{}
	_ resource.ResourceWithImportState    = &Resource{}
	_ resource.ResourceWithValidateConfig = &Resource{}
	_ resource.ResourceWithModifyPlan     = &Resource{}
)

// Resource implements hubspot_property.
type Resource struct {
	client *client.Client
}

// NewResource is the factory used by the provider's Resources() list.
func NewResource() resource.Resource {
	return &Resource{}
}

// model is the in-memory state representation. Tags match the schema.
type model struct {
	ID                 types.String `tfsdk:"id"`
	ObjectType         types.String `tfsdk:"object_type"`
	Name               types.String `tfsdk:"name"`
	Version            types.Int64  `tfsdk:"version"`
	Unversioned        types.Bool   `tfsdk:"unversioned"`
	HubspotName        types.String `tfsdk:"hubspot_name"`
	Label              types.String `tfsdk:"label"`
	Type               types.String `tfsdk:"type"`
	FieldType          types.String `tfsdk:"field_type"`
	GroupName          types.String `tfsdk:"group_name"`
	Description        types.String `tfsdk:"description"`
	DisplayOrder       types.Int64  `tfsdk:"display_order"`
	HasUniqueValue     types.Bool   `tfsdk:"has_unique_value"`
	Hidden             types.Bool   `tfsdk:"hidden"`
	FormField          types.Bool   `tfsdk:"form_field"`
	Options            types.List   `tfsdk:"options"`
	Archived           types.Bool   `tfsdk:"archived"`
	CalculationFormula types.String `tfsdk:"calculation_formula"`
	Calculated         types.Bool   `tfsdk:"calculated"`
}

type optionModel struct {
	Label        types.String `tfsdk:"label"`
	Value        types.String `tfsdk:"value"`
	Description  types.String `tfsdk:"description"`
	DisplayOrder types.Int64  `tfsdk:"display_order"`
	Hidden       types.Bool   `tfsdk:"hidden"`
}

// optionAttrTypes is the canonical attr.Type map for one option. Kept in one
// place so the schema, model decoding, and re-encoding stay in lockstep.
func optionAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"label":         types.StringType,
		"value":         types.StringType,
		"description":   types.StringType,
		"display_order": types.Int64Type,
		"hidden":        types.BoolType,
	}
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_property"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a HubSpot property on a given object type.",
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
				Description: "Object type the property lives on. " +
					"One of: contacts, companies, deals, tickets, a standard object type ID (\"0-<n>\") or a custom object type ID (\"2-<n>\").",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: objectTypeValidators(),
			},
			"name": schema.StringAttribute{
				Required: true,
				Description: "Internal name of the property: lowercase letters, digits and underscores, " +
					"starting with a letter. HubSpot stores it as written, or as " +
					"\"<name>_v<version>\" when `version` is set; see `hubspot_name`. A change to " +
					"the stored name forces replacement.",
				Validators: nameValidators(),
			},
			"version": schema.Int64Attribute{
				Optional: true,
				Description: "Optional version, appended to `name` as \"_v<version>\". HubSpot keeps " +
					"the name of an archived property, so a new property cannot reuse it. To change " +
					"`type`, `field_type` or `has_unique_value`, raise the version: the provider " +
					"creates a new property and archives the old one. A change to the stored name " +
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
				Description: "Name of the property as HubSpot stores it: `name`, or " +
					"\"<name>_v<version>\" when `version` is set. Use this value in workflows, " +
					"reports and API calls.",
			},
			"label": schema.StringAttribute{
				Required:    true,
				Description: "Human-readable label shown in the HubSpot UI.",
				Validators:  labelValidators(),
			},
			"type": schema.StringAttribute{
				Required: true,
				Description: "Data type. One of: string, number, date, datetime, enumeration, bool. " +
					"Immutable; changes force replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: typeValidators(),
			},
			"field_type": schema.StringAttribute{
				Required: true,
				Description: "Field type (controls UI rendering). One of: text, textarea, date, file, number, " +
					"select, radio, checkbox, booleancheckbox, calculation_equation, html, phonenumber. " +
					"Immutable; changes force replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: fieldTypeValidators(),
			},
			"group_name": schema.StringAttribute{
				Required:    true,
				Description: "Internal name of the property group this property belongs to.",
				Validators:  groupNameValidators(),
			},
			"description": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional description shown in the UI.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
				Validators: descriptionValidators(),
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
			"has_unique_value": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				Description: "Whether the property must have a unique value across records. " +
					"Immutable; changes force replacement.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.RequiresReplace(),
					boolplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"hidden": schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
				Description: "Whether the property is hidden in the UI.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"form_field": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				// Deliberately no static Default: a default would force an unset
				// form_field to false on every plan, which silently tries to flip
				// stock/read-only properties (e.g. dealtype is formField=true) and
				// gets a 400 "read-only definition" on update. With only
				// UseNonNullStateForUnknown, an unset value resolves to the existing
				// server value instead, so we leave it alone unless explicitly set.
				// New properties still create as false (unknown -> ValueBool()).
				Description: "Whether the property may be used in HubSpot forms. " +
					"If unset, the existing HubSpot value is preserved (defaults to false on create).",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"options": schema.ListNestedAttribute{
				Optional: true,
				Description: "Enumeration options. Required when type=\"enumeration\"; must be empty " +
					"otherwise. Order is preserved and is user-visible in the UI.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"label": schema.StringAttribute{
							Required:    true,
							Description: "Display label for the option.",
							Validators:  optionLabelValidators(),
						},
						"value": schema.StringAttribute{
							Required:    true,
							Description: "Stored value for the option.",
							Validators:  optionValueValidators(),
						},
						"description": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Description: "Optional per-option description.",
							PlanModifiers: []planmodifier.String{
								stringplanmodifier.UseNonNullStateForUnknown(),
							},
						},
						"display_order": schema.Int64Attribute{
							Optional:    true,
							Computed:    true,
							Description: "Per-option display order. Defaults to position in the list.",
							PlanModifiers: []planmodifier.Int64{
								int64planmodifier.UseNonNullStateForUnknown(),
							},
							Validators: displayOrderValidators(),
						},
						"hidden": schema.BoolAttribute{
							Optional:    true,
							Computed:    true,
							Default:     booldefault.StaticBool(false),
							Description: "Whether the option is hidden in the UI.",
							PlanModifiers: []planmodifier.Bool{
								boolplanmodifier.UseNonNullStateForUnknown(),
							},
						},
					},
				},
			},
			"calculation_formula": schema.StringAttribute{
				Optional: true,
				Description: "Formula for a calculated property. Required when " +
					"field_type=\"calculation_equation\"; must be unset otherwise. The formula DSL is " +
					"HubSpot's calculated-property expression language; correctness is only checked " +
					"server-side at apply time. HubSpot canonicalises the stored formula (adds outer " +
					"parentheses, normalises whitespace and operator grouping); a semantic-equality " +
					"plan modifier suppresses diffs against that canonical form, so the config need " +
					"not match it character-for-character.",
				Validators: calculationFormulaValidators(),
				PlanModifiers: []planmodifier.String{
					calcFormulaSemanticEquals{},
				},
			},
			"calculated": schema.BoolAttribute{
				Computed:    true,
				Description: "True when HubSpot reports the property as computed. Read-only.",
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"archived": schema.BoolAttribute{
				Computed:    true,
				Description: "True when archived in HubSpot. Read-only.",
				// UseNonNullStateForUnknown so a bare-computed attribute doesn't show as
				// "known after apply" (and a spurious diff) every time the resource
				// changes for some other reason.
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseNonNullStateForUnknown(),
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

// ValidateConfig enforces the cross-field rule between `type` and `options`
// at plan time rather than letting HubSpot reject it on apply. This catches
// the common mistake of forgetting options on an enumeration (or leaving
// stale options on a type change).
func (r *Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg model
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// calculation_formula ↔ field_type cross-check: a calculated property
	// must carry a formula, and a formula is meaningless on any other field
	// type. Checked independently of `type` so it still runs when type is
	// unknown. Skip while either side is unknown - the framework re-runs
	// validation once values resolve.
	if !cfg.FieldType.IsUnknown() && !cfg.FieldType.IsNull() && !cfg.CalculationFormula.IsUnknown() {
		isCalc := cfg.FieldType.ValueString() == "calculation_equation"
		hasFormula := !cfg.CalculationFormula.IsNull()

		if isCalc && !hasFormula {
			resp.Diagnostics.AddAttributeError(
				path.Root("calculation_formula"),
				"calculation_formula required for calculation_equation",
				"field_type=\"calculation_equation\" requires `calculation_formula` to be set.",
			)
		}
		if !isCalc && hasFormula {
			resp.Diagnostics.AddAttributeError(
				path.Root("calculation_formula"),
				"calculation_formula only valid for calculation_equation",
				fmt.Sprintf("`calculation_formula` is only valid when field_type=\"calculation_equation\"; got field_type=%q.", cfg.FieldType.ValueString()),
			)
		}
	}

	// Skip if type is unknown - can't decide yet, and the framework will
	// re-run validation once known.
	if cfg.Type.IsUnknown() || cfg.Type.IsNull() {
		return
	}
	isEnum := cfg.Type.ValueString() == "enumeration"
	hasOptions := !cfg.Options.IsNull() && !cfg.Options.IsUnknown() && len(cfg.Options.Elements()) > 0

	if isEnum && !hasOptions {
		resp.Diagnostics.AddAttributeError(
			path.Root("options"),
			"options required for enumeration",
			"type=\"enumeration\" requires at least one element in `options`.",
		)
	}
	if !isEnum && hasOptions {
		resp.Diagnostics.AddAttributeError(
			path.Root("options"),
			"options only valid for enumeration",
			fmt.Sprintf("`options` is only valid when type=\"enumeration\"; got type=%q.", cfg.Type.ValueString()),
		)
	}

	resp.Diagnostics.Append(naming.ValidateConfig(cfg.Version, cfg.Unversioned)...)
}

// ModifyPlan puts hubspot_name into the plan and replaces the property when
// the HubSpot name changes. See naming.ModifyPlan.
func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	naming.ModifyPlan(ctx, req, resp)
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	opts, diags := decodeOptions(ctx, plan.Options)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Type.ValueString() == "bool" && len(opts) == 0 {
		opts = boolOptions()
	}

	hubspotName := naming.Compose(plan.Name.ValueString(), plan.Version)
	plan.HubspotName = types.StringValue(hubspotName)

	in := client.PropertyCreate{
		Name:               hubspotName,
		Label:              plan.Label.ValueString(),
		Type:               plan.Type.ValueString(),
		FieldType:          plan.FieldType.ValueString(),
		GroupName:          plan.GroupName.ValueString(),
		Description:        plan.Description.ValueString(),
		DisplayOrder:       plan.DisplayOrder.ValueInt64(),
		HasUniqueValue:     plan.HasUniqueValue.ValueBool(),
		Hidden:             plan.Hidden.ValueBool(),
		FormField:          plan.FormField.ValueBool(),
		Options:            opts,
		CalculationFormula: plan.CalculationFormula.ValueString(),
	}
	if plan.DisplayOrder.IsNull() || plan.DisplayOrder.IsUnknown() {
		in.DisplayOrder = -1
	}

	out, err := r.client.CreateProperty(ctx, plan.ObjectType.ValueString(), in)
	if err != nil {
		// Adopt-on-create: HubSpot reserves property names permanently, so a
		// create can collide (409) with a property left by a partial apply or a
		// prior archive. Where it is safe, adopt the existing property instead
		// of failing forever.
		if client.IsConflict(err) {
			_, adoptErr := r.adoptExisting(ctx, plan, in)
			if adoptErr != nil {
				resp.Diagnostics.AddError("Failed to create property", err.Error()+
					"\n\nAttempted to adopt the existing property but: "+adoptErr.Error())
				return
			}
			// Converge the adopted property to the plan in this same apply.
			// Recording the existing values as-is would contradict the plan's
			// known values ("Provider produced inconsistent result"), tainting
			// the resource - and the taint's destroy+create would archive a
			// possibly-stock property. Patch only fields the config pins;
			// unknown/null values are computed and round-trip from the server.
			reconciled, patchErr := r.reconcileAdopted(ctx, plan, hubspotName, opts)
			if patchErr != nil {
				resp.Diagnostics.AddError("Failed to create property", err.Error()+
					"\n\nAdopted the existing property but failed to update it to match the "+
					"configuration: "+patchErr.Error()+
					"\n\nIf this property is a stock HubSpot property, some fields (e.g. "+
					"description, form_field) may be read-only - omit them from the config "+
					"so the server value round-trips.")
				return
			}
			out = reconciled
			resp.Diagnostics.AddWarning(
				"Adopted existing property",
				fmt.Sprintf(
					"Property %q on object_type %q already existed; it has been adopted into state "+
						"and its config-pinned mutable fields patched to match the plan. This usually "+
						"means a prior apply created it without recording it, or it is a stock HubSpot "+
						"property being brought under management.",
					in.Name, plan.ObjectType.ValueString(),
				),
			)
		} else {
			resp.Diagnostics.AddError("Failed to create property", err.Error())
			return
		}
	}

	// The create echo is not reliably complete, and mergeFromAPI is shared with
	// Read - where taking the server's word is right - so it has no way to tell
	// a thin body from a real one. A production portal answered
	// creates thinly enough to zero config-pinned fields, which
	// OpenTofu rejects as an inconsistent result and taints; a tainted
	// property's replace ARCHIVES it, and HubSpot reserves an archived name
	// permanently, so the recreate cannot succeed. Re-read before merging so
	// the merge is fed an authoritative body.
	if settled, getErr := r.client.GetProperty(ctx, plan.ObjectType.ValueString(), hubspotName); getErr == nil {
		out = settled
	} else if out.Name == "" {
		resp.Diagnostics.AddError(
			"Property created but could not be read back",
			fmt.Sprintf(
				"HubSpot accepted the create for %q on object_type %q but returned an unusable body, "+
					"and the read-back failed: %s\n\nThe property most likely exists in the portal; a "+
					"re-apply will adopt it by name rather than duplicate it.",
				hubspotName, plan.ObjectType.ValueString(), getErr.Error(),
			),
		)
		return
	}

	state, diags := mergeFromAPI(ctx, plan, out)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// adoptExisting fetches the property that caused a create conflict and decides
// whether it is safe to bring under management. It refuses to adopt when:
//
//   - the property is archived - it cannot be adopted or patched in place (there
//     is no unarchive API), and the user's path forward is to re-create it with
//     the declared config (which restores the name on custom objects) or to bump
//     `version` / pick a new name; or
//   - an immutable field (type, field_type, has_unique_value) differs from the
//     config - adopting would make the very next plan force a destructive
//     replace (which archives the live property), so we'd rather stop and let
//     the user reconcile deliberately.
//
// In every refusal case we return an explanatory error; the caller appends it
// to the original create error.
func (r *Resource) adoptExisting(ctx context.Context, plan model, in client.PropertyCreate) (*client.Property, error) {
	existing, err := r.client.GetProperty(ctx, plan.ObjectType.ValueString(), in.Name)
	if err != nil {
		return nil, fmt.Errorf("looking up the existing property: %w", err)
	}
	if existing.Archived {
		return nil, fmt.Errorf(
			"property %q exists but is archived in HubSpot; an archived property cannot be adopted or "+
				"mutated in place (there is no unarchive API). Re-create it with the declared config - "+
				"on custom objects a POST with the archived name returns 200 and restores it, "+
				"so re-create IS the restore path. Stock objects may "+
				"still reserve the name; there, restore it in the HubSpot UI or bump `version` "+
				"(or choose a new base name)",
			in.Name)
	}
	if existing.Type != in.Type || existing.FieldType != in.FieldType || existing.HasUniqueValue != in.HasUniqueValue {
		return nil, fmt.Errorf(
			"property %q already exists with an incompatible definition (live type=%q field_type=%q has_unique_value=%v; "+
				"config type=%q field_type=%q has_unique_value=%v). Adopting it would force a destructive replace. "+
				"Reconcile the config to match, import it explicitly, or bump `version`",
			in.Name, existing.Type, existing.FieldType, existing.HasUniqueValue,
			in.Type, in.FieldType, in.HasUniqueValue)
	}
	return existing, nil
}

// reconcileAdopted patches an adopted property so its mutable fields match the
// plan, and returns HubSpot's view after the patch. Only fields the config
// pins (known, non-null in the plan) are sent: Optional+Computed fields left
// unset in config are planned as unknown and must round-trip from the server
// - on stock properties some of them (description, form_field, display_order)
// are read-only or server-managed, and sending them would either 400 or set
// up a perpetual diff.
func (r *Resource) reconcileAdopted(ctx context.Context, plan model, hubspotName string, opts []client.PropertyOption) (*client.Property, error) {
	upd := client.PropertyUpdate{}
	if v := plan.Label; !v.IsNull() && !v.IsUnknown() {
		s := v.ValueString()
		upd.Label = &s
	}
	if v := plan.GroupName; !v.IsNull() && !v.IsUnknown() {
		s := v.ValueString()
		upd.GroupName = &s
	}
	if v := plan.Description; !v.IsNull() && !v.IsUnknown() {
		s := v.ValueString()
		upd.Description = &s
	}
	if v := plan.DisplayOrder; !v.IsNull() && !v.IsUnknown() {
		n := v.ValueInt64()
		upd.DisplayOrder = &n
	}
	if v := plan.Hidden; !v.IsNull() && !v.IsUnknown() {
		b := v.ValueBool()
		upd.Hidden = &b
	}
	if v := plan.FormField; !v.IsNull() && !v.IsUnknown() {
		b := v.ValueBool()
		upd.FormField = &b
	}
	if len(opts) > 0 {
		upd.Options = opts
	}
	if v := plan.CalculationFormula; !v.IsNull() && !v.IsUnknown() {
		s := v.ValueString()
		upd.CalculationFormula = &s
	}
	return r.client.UpdateProperty(ctx, plan.ObjectType.ValueString(), hubspotName, upd)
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

	out, err := r.client.GetProperty(ctx, state.ObjectType.ValueString(), hubspotName)
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read property", err.Error())
		return
	}

	// Refuse to silently drop archived properties from state: RemoveResource
	// would hide a live-portal fact behind a clean plan. Name the property by
	// its HubSpot name (the string the portal actually holds), not the
	// user-facing base name, so the operator searches for something that
	// exists.
	if out.Archived {
		resp.Diagnostics.AddError(
			"Property is archived in HubSpot",
			fmt.Sprintf(
				"Property %q (base name %q) on object_type %q is archived in HubSpot. To recover: "+
					"re-create the property with the declared config - on custom objects a POST with the "+
					"archived name returns 200 and restores it; "+
					"there is no unarchive API, so re-create IS the restore path. Stock objects may still "+
					"reserve the name, in which case restore it in the HubSpot UI, rename the resource "+
					"(bump `version` or pick a new base name), or run `terraform state rm` to stop "+
					"managing it.",
				hubspotName, state.Name.ValueString(), state.ObjectType.ValueString(),
			),
		)
		return
	}

	// Refuse to silently reconcile name divergence; same rationale as
	// [[propertygroup-resource-name-drift]]. Compare against hubspot_name
	// (the value we actually sent), not the user-facing base `name`.
	if out.Name != hubspotName {
		resp.Diagnostics.AddError(
			"Property name diverged from configuration",
			fmt.Sprintf(
				"Configured HubSpot name %q does not match HubSpot's stored name %q for object_type %q. "+
					"Remove the resource from state and re-import with the correct name; do not let Terraform reconcile silently.",
				hubspotName, out.Name, state.ObjectType.ValueString(),
			),
		)
		return
	}

	newState, diags := mergeFromAPI(ctx, state, out)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	opts, diags := decodeOptions(ctx, plan.Options)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Type.ValueString() == "bool" && len(opts) == 0 {
		opts = boolOptions()
	}

	label := plan.Label.ValueString()
	group := plan.GroupName.ValueString()
	desc := plan.Description.ValueString()
	order := plan.DisplayOrder.ValueInt64()
	hidden := plan.Hidden.ValueBool()
	formField := plan.FormField.ValueBool()

	in := client.PropertyUpdate{
		Label:        &label,
		GroupName:    &group,
		Description:  &desc,
		DisplayOrder: &order,
		Hidden:       &hidden,
		FormField:    &formField,
		Options:      opts,
	}
	// Only send calculationFormula when set: field_type is ForceNew, so a
	// calculated property always carries one and other properties never do -
	// sending an empty string to a non-calculated property would be rejected.
	if !plan.CalculationFormula.IsNull() {
		formula := plan.CalculationFormula.ValueString()
		in.CalculationFormula = &formula
	}

	// `name`, `version`, and `unversioned` are all ForceNew, so plan and prior
	// state must agree on hubspot_name during Update. Recompose from plan to
	// keep this independent of whether the framework has populated
	// plan.HubspotName yet.
	hubspotName := naming.Compose(plan.Name.ValueString(), plan.Version)
	plan.HubspotName = types.StringValue(hubspotName)

	out, err := r.client.UpdateProperty(ctx, plan.ObjectType.ValueString(), hubspotName, in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update property", err.Error())
		return
	}

	newState, diags := mergeFromAPI(ctx, plan, out)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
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

	// destroy_behavior is configured at the provider level. "error" means the
	// user wants destroys to be a no-op so they can archive out-of-band.
	if r.client != nil && r.client.DestroyBehavior == client.DestroyError {
		resp.Diagnostics.AddError(
			"Refusing to destroy property",
			fmt.Sprintf(
				"Provider destroy_behavior=\"error\": destroying property %q on %q would archive it in HubSpot. "+
					"Archive it manually (or set destroy_behavior=\"archive\") and re-run.",
				hubspotName, state.ObjectType.ValueString(),
			),
		)
		return
	}

	err := r.client.DeleteProperty(ctx, state.ObjectType.ValueString(), hubspotName)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete (archive) property", err.Error())
		return
	}
	// Successful archive - surface what actually happened in plan output. The
	// warning is intentional: HubSpot does not hard-delete properties, and the
	// name stays occupied by the archived definition until it is re-created.
	resp.Diagnostics.AddWarning(
		"Property archived, not deleted",
		fmt.Sprintf(
			"HubSpot archived property %q on %q. Historical values on existing records remain queryable. "+
				"The name %q stays occupied by the archived definition; on custom objects re-creating the "+
				"property with the same name restores it, but on "+
				"stock objects the name may be reserved - there, bump `version` (or pick a new base name).",
			hubspotName, state.ObjectType.ValueString(), hubspotName,
		),
	)
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf(
				"Expected exactly one \"/\" separating object_type and the HubSpot property name, "+
					"e.g. \"contacts/lead_score_v1\" or \"contacts/legacy_field\". Got %q.",
				req.ID,
			),
		)
		return
	}
	objectType, hubspotName := parts[0], parts[1]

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
	// the versioning feature writes. Any other name imports as `name` with no
	// version. If the config writes the same HubSpot name the other way, the
	// first plan shows an in-place update that changes nothing in HubSpot.
	baseName, version, versioned := naming.Split(hubspotName)

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("object_type"), objectType)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), baseName)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("hubspot_name"), hubspotName)...)
	if versioned {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("version"), version)...)
	}
}

// boolOptions is the canonical two-option set HubSpot requires for boolean
// properties: exactly one option with value "true" and one with "false". The
// resource injects these for type="bool" because ValidateConfig forbids
// callers from supplying `options` on non-enumeration types, yet HubSpot
// rejects a boolean create/update whose options are empty.
func boolOptions() []client.PropertyOption {
	return []client.PropertyOption{
		{Label: "Yes", Value: "true", DisplayOrder: 0},
		{Label: "No", Value: "false", DisplayOrder: 1},
	}
}

// decodeOptions turns the tf list value into the client struct slice. Returns
// nil (not empty slice) when the list is null/unknown so the JSON payload
// omits the field entirely - important for non-enumeration types where the
// API rejects an empty array.
func decodeOptions(ctx context.Context, list types.List) ([]client.PropertyOption, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	var raws []optionModel
	if diags := list.ElementsAs(ctx, &raws, false); diags.HasError() {
		return nil, diags
	}
	out := make([]client.PropertyOption, 0, len(raws))
	for i, o := range raws {
		order := o.DisplayOrder.ValueInt64()
		if o.DisplayOrder.IsNull() || o.DisplayOrder.IsUnknown() {
			order = int64(i)
		}
		out = append(out, client.PropertyOption{
			Label:        o.Label.ValueString(),
			Value:        o.Value.ValueString(),
			Description:  o.Description.ValueString(),
			DisplayOrder: order,
			Hidden:       o.Hidden.ValueBool(),
		})
	}
	return out, nil
}

// encodeOptions turns the client struct slice into a tf list value. Returns a
// null list when the API returns no options so plans round-trip cleanly for
// non-enumeration properties.
func encodeOptions(ctx context.Context, opts []client.PropertyOption) (types.List, diag.Diagnostics) {
	elemType := types.ObjectType{AttrTypes: optionAttrTypes()}
	if len(opts) == 0 {
		return types.ListNull(elemType), nil
	}
	models := make([]optionModel, len(opts))
	for i, o := range opts {
		models[i] = optionModel{
			Label:        types.StringValue(o.Label),
			Value:        types.StringValue(o.Value),
			Description:  types.StringValue(o.Description),
			DisplayOrder: types.Int64Value(o.DisplayOrder),
			Hidden:       types.BoolValue(o.Hidden),
		}
	}
	return types.ListValueFrom(ctx, elemType, models)
}

// mergeFromAPI copies API output back into the model, preserving immutable
// fields the caller passed in (object_type, name). Used by Create / Read /
// Update so the assignment logic lives in one place.
func mergeFromAPI(ctx context.Context, base model, out *client.Property) (model, diag.Diagnostics) {
	opts, diags := encodeOptions(ctx, out.Options)
	if diags.HasError() {
		return base, diags
	}
	// Boolean properties carry provider-injected true/false options (see
	// boolOptions) that are not user-managed. Keep them out of state as a null
	// list so the config - which must omit `options` for non-enumeration types
	// - doesn't perpetually diff against the server-returned pair.
	if out.Type == "bool" {
		opts = types.ListNull(types.ObjectType{AttrTypes: optionAttrTypes()})
	}
	base.HubspotName = types.StringValue(out.Name)
	base.ID = types.StringValue(base.ObjectType.ValueString() + "/" + out.Name)
	base.Label = types.StringValue(out.Label)
	base.Type = types.StringValue(out.Type)
	base.FieldType = types.StringValue(out.FieldType)
	base.GroupName = types.StringValue(out.GroupName)
	base.Description = types.StringValue(out.Description)
	base.DisplayOrder = types.Int64Value(out.DisplayOrder)
	base.HasUniqueValue = types.BoolValue(out.HasUniqueValue)
	base.Hidden = types.BoolValue(out.Hidden)
	base.FormField = types.BoolValue(out.FormField)
	base.Options = opts
	base.Archived = types.BoolValue(out.Archived)
	// Map the API's empty string back to null so non-calculated properties
	// (whose config must omit the attribute) round-trip without a diff.
	//
	// Keep the base formula (the plan on Create/Update, the prior state on
	// Read) when HubSpot's text computes the same value. HubSpot re-renders a
	// stored formula, so its text can differ from what we sent. On Create and
	// Update, taking the server's text then contradicts the plan, and OpenTofu
	// fails the apply with "inconsistent result" and taints the property. A
	// tainted property's replace archives it. The calcFormulaSemanticEquals
	// plan modifier only compares config with state, so it cannot help on the
	// apply itself. Seen adopting a calculated property on a
	// sandbox portal ("86400000" stored as "86400000.0").
	switch {
	case out.CalculationFormula == "":
		base.CalculationFormula = types.StringNull()
	case !base.CalculationFormula.IsNull() && !base.CalculationFormula.IsUnknown() &&
		formulasEquivalent(base.CalculationFormula.ValueString(), out.CalculationFormula):
		// Same computation: keep the base text.
	default:
		base.CalculationFormula = types.StringValue(out.CalculationFormula)
	}
	base.Calculated = types.BoolValue(out.Calculated)
	return base, nil
}
