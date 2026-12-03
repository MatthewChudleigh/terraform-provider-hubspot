// Package customobject implements the hubspot_custom_object_schema resource.
//
// A custom object schema defines a new CRM object type in a HubSpot portal.
// Once created HubSpot assigns a durable `objectTypeId` of the form
// "2-<digits>" which is the identity referenced by every other resource that
// lives "on" the custom object (properties, property groups, pipelines).
//
// Identity & immutability:
//   - `name` and `labels` are ForceNew. HubSpot does not support clean rename
//     of either post-create.
//   - `primary_display_property` and `secondary_display_properties` are
//     ForceNew. Mutating them on a live schema produces inconsistent UI
//     behavior in HubSpot and is not safe to reconcile silently.
//   - `initial_properties` is ForceNew and represents the seed set of
//     properties required at create time (HubSpot rejects schemas with no
//     properties). After create, manage properties via `hubspot_property`
//     referencing `object_type_id`.
//   - The resource ID is the `object_type_id` returned by HubSpot.
//
// Mutable fields: `required_properties`, `searchable_properties`, and
// `associations`. The first two are sent via PATCH /schemas/{id}; associations
// use the dedicated add/remove endpoints because the schema PATCH cannot
// express removals.
//
// Destroy semantics: DELETE archives the schema; HubSpot retains the
// objectTypeId. We then issue the dedicated `purge` call to hard-delete so
// terraform destroy is final. Purge requires the schema to be archived first;
// we do both. If purge fails (e.g. existing records on the object), surface
// the error rather than silently leaving an archived schema behind.
//
// API: /crm-object-schemas/2026-03/schemas[/{objectType}]
package customobject

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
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

// Resource implements hubspot_custom_object_schema.
type Resource struct {
	client *client.Client
	// settleDelays is the read-back schedule waitForSchemaSettled polls on
	// after a schema create or update. Empty means defaultSettleDelays; tests
	// pass zeros so a fake portal that answers instantly does not slow the
	// suite down (same shape as client.Config.PurgeVerifyDelays).
	settleDelays []time.Duration
}

// defaultSettleDelays is the wait before each re-read once the first read
// after a schema write disagrees with the request: ~20s in total, which is
// well past the lag observed on live portals (a few seconds at most).
var defaultSettleDelays = []time.Duration{
	500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second,
	4 * time.Second, 4 * time.Second, 4 * time.Second,
}

// NewResource is the factory used by the provider's Resources() list.
func NewResource() resource.Resource {
	return &Resource{}
}

// model is the in-memory state representation.
type model struct {
	ID                         types.String `tfsdk:"id"`
	Name                       types.String `tfsdk:"name"`
	ObjectTypeID               types.String `tfsdk:"object_type_id"`
	FullyQualifiedName         types.String `tfsdk:"fully_qualified_name"`
	LabelSingular              types.String `tfsdk:"label_singular"`
	LabelPlural                types.String `tfsdk:"label_plural"`
	PrimaryDisplayProperty     types.String `tfsdk:"primary_display_property"`
	SecondaryDisplayProperties types.List   `tfsdk:"secondary_display_properties"`
	RequiredProperties         types.Set    `tfsdk:"required_properties"`
	SearchableProperties       types.Set    `tfsdk:"searchable_properties"`
	InitialProperties          types.List   `tfsdk:"initial_properties"`
	Associations               types.Set    `tfsdk:"associations"`
	Archived                   types.Bool   `tfsdk:"archived"`
}

// initialPropertyModel is the create-time-only seed property shape. Kept
// deliberately small (no options, description, etc.) because users who want
// the full property surface should manage properties via `hubspot_property`
// once the schema exists.
type initialPropertyModel struct {
	Name      types.String `tfsdk:"name"`
	Label     types.String `tfsdk:"label"`
	Type      types.String `tfsdk:"type"`
	FieldType types.String `tfsdk:"field_type"`
	GroupName types.String `tfsdk:"group_name"`
}

func initialPropertyAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"name":       types.StringType,
		"label":      types.StringType,
		"type":       types.StringType,
		"field_type": types.StringType,
		"group_name": types.StringType,
	}
}

// associationModel matches the SchemaAssociation client struct, minus the
// from-side (which is always this schema's objectTypeId).
type associationModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	ToObjectTypeID types.String `tfsdk:"to_object_type_id"`
}

func associationAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"id":                types.StringType,
		"name":              types.StringType,
		"to_object_type_id": types.StringType,
	}
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_custom_object_schema"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a HubSpot custom object schema. The returned `object_type_id` is the durable " +
			"identifier referenced by `hubspot_property` and other resources that live on this object type.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "HubSpot-assigned object type id (\"2-<digits>\"). Identical to `object_type_id`.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Internal name of the schema. Immutable.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: nameValidators(),
			},
			"object_type_id": schema.StringAttribute{
				Computed:    true,
				Description: "HubSpot-assigned id of the form \"2-<digits>\". Stable for the life of the schema.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"fully_qualified_name": schema.StringAttribute{
				Computed:    true,
				Description: "Fully qualified name (\"p<portalId>_<name>\") as reported by HubSpot.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"label_singular": schema.StringAttribute{
				Required:    true,
				Description: "Singular label shown in the HubSpot UI. Immutable.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: labelValidators(),
			},
			"label_plural": schema.StringAttribute{
				Required:    true,
				Description: "Plural label shown in the HubSpot UI. Immutable.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: labelValidators(),
			},
			"primary_display_property": schema.StringAttribute{
				Required: true,
				Description: "Internal name of the property used as the record's primary display. Must reference " +
					"one of the entries in `initial_properties`. Immutable; changes force replacement.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: propertyNameValidators(),
			},
			"secondary_display_properties": schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "Ordered list of property names used as secondary displays. Immutable; changes force " +
					"replacement, except a change between null and an empty list.",
				PlanModifiers: []planmodifier.List{
					// ForceNew on a real change, but NOT between null and an
					// empty list. Both mean "no secondary display properties".
					// ImportState records an empty API list as null, while a
					// config can spell "none" as []. An unconditional
					// RequiresReplace read that as a change and planned to
					// replace (archive + purge) several schemas on a freshly
					// recreated sandbox portal. The in-place update it plans
					// instead is a no-op: Update never sends this field, and
					// mergeFromAPI keeps the planned value.
					listplanmodifier.RequiresReplaceIf(
						func(_ context.Context, req planmodifier.ListRequest, resp *listplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = !isEmptyList(req.StateValue) || !isEmptyList(req.PlanValue)
						},
						"If the secondary display properties change, the schema is replaced. A change between null and an empty list is not a change.",
						"If the secondary display properties change, the schema is replaced. A change between null and an empty list is not a change.",
					),
				},
			},
			"required_properties": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "Set of property names that must be supplied when creating a record. Mutable.",
			},
			"searchable_properties": schema.SetAttribute{
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Description: "Set of property names searchable from the HubSpot UI. Mutable.",
			},
			"initial_properties": schema.ListNestedAttribute{
				Required: true,
				Description: "Seed property definitions sent at create time. HubSpot requires at least one " +
					"property at schema creation. Manage subsequent properties via `hubspot_property` " +
					"referencing `object_type_id`. This block is ForceNew, except on import (the seed " +
					"is not readable back from HubSpot, so an imported schema has no recorded value to " +
					"compare against).",
				PlanModifiers: []planmodifier.List{
					// ForceNew on a real seed change, but NOT when there is no
					// prior value. The seed is a create-time-only construct that
					// HubSpot does not return on read, so Read never populates
					// it: after an import, state is null while config holds the
					// seed. An unconditional RequiresReplace reads that as a
					// change and plans to replace the schema - which for this
					// resource means archive + purge, destroying the very object
					// (and its records) the import was meant to adopt. Adopting
					// a pre-existing schema in a sandbox portal hit exactly that.
					listplanmodifier.RequiresReplaceIf(
						func(_ context.Context, req planmodifier.ListRequest, resp *listplanmodifier.RequiresReplaceIfFuncResponse) {
							resp.RequiresReplace = !req.StateValue.IsNull()
						},
						"If the seed property set is changed after create, the schema is replaced.",
						"If the seed property set is changed after create, the schema is replaced.",
					),
				},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name": schema.StringAttribute{
							Required:    true,
							Description: "Property internal name.",
							Validators:  propertyNameValidators(),
						},
						"label": schema.StringAttribute{
							Required:    true,
							Description: "Property label shown in the UI.",
							Validators:  labelValidators(),
						},
						"type": schema.StringAttribute{
							Required:    true,
							Description: "Property data type (string, number, date, datetime, enumeration, bool).",
						},
						"field_type": schema.StringAttribute{
							Required:    true,
							Description: "Property field type (text, textarea, number, select, ...).",
						},
						"group_name": schema.StringAttribute{
							Optional:    true,
							Description: "Property group internal name. Optional at schema create; HubSpot will assign a default group.",
						},
					},
				},
			},
			"associations": schema.SetNestedAttribute{
				Optional: true,
				Computed: true,
				Description: "Schema-level association definitions to other object types. Managed inline " +
					"here so the schema owns the full set; do not edit via a separate resource.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							Computed:    true,
							Description: "HubSpot-assigned association id.",
						},
						"name": schema.StringAttribute{
							Optional:    true,
							Computed:    true,
							Description: "Optional association name.",
						},
						"to_object_type_id": schema.StringAttribute{
							Required:    true,
							Description: "Object type id (\"2-<digits>\" or a standard type name) on the other side of the association.",
						},
					},
				},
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

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	initProps, diags := decodeInitialProperties(ctx, plan.InitialProperties)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Refuse to send a primary_display_property that isn't in initial_properties.
	// HubSpot would reject it server-side with a less specific message; failing
	// at the boundary gives a clearer signal.
	primary := plan.PrimaryDisplayProperty.ValueString()
	foundPrimary := false
	for _, p := range initProps {
		if p.Name == primary {
			foundPrimary = true
			break
		}
	}
	if !foundPrimary {
		resp.Diagnostics.AddAttributeError(
			path.Root("primary_display_property"),
			"primary_display_property must be declared in initial_properties",
			fmt.Sprintf(
				"primary_display_property %q does not match any `initial_properties[*].name`. "+
					"HubSpot requires the primary display property to exist at schema create time.",
				primary,
			),
		)
		return
	}

	secondary, diags := decodeStringList(ctx, plan.SecondaryDisplayProperties)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	required, diags := decodeStringSet(ctx, plan.RequiredProperties)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	searchable, diags := decodeStringSet(ctx, plan.SearchableProperties)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// `requiredProperties` must include the primary display per HubSpot's
	// create contract. Inject it silently rather than 500-ing the user.
	required = ensureContains(required, primary)

	in := client.CustomObjectSchemaCreate{
		Name:                       plan.Name.ValueString(),
		Labels:                     client.SchemaLabels{Singular: plan.LabelSingular.ValueString(), Plural: plan.LabelPlural.ValueString()},
		PrimaryDisplayProperty:     primary,
		SecondaryDisplayProperties: secondary,
		RequiredProperties:         required,
		SearchableProperties:       searchable,
		Properties:                 initProps,
	}

	out, err := r.client.CreateCustomObjectSchema(ctx, in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create custom object schema", err.Error())
		return
	}

	// Add associations after create so each gets a server-assigned id we can
	// track. The schema endpoint accepts an `associatedObjects` array of names
	// at create time, but that path doesn't return association ids - go through
	// the dedicated endpoint so we always have the id for later deletes.
	assocPlan, diags := decodeAssociations(ctx, plan.Associations)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	createdAssocs := make([]client.SchemaAssociation, 0, len(assocPlan))
	for _, a := range assocPlan {
		created, err := r.client.CreateSchemaAssociation(ctx, out.ObjectTypeID, client.SchemaAssociation{
			Name:             a.Name,
			FromObjectTypeID: out.ObjectTypeID,
			ToObjectTypeID:   a.ToObjectTypeID,
		})
		if err != nil && client.IsConflict(err) {
			adopted, adoptErr := r.adoptSchemaAssociation(ctx, out.ObjectTypeID, a.ToObjectTypeID)
			if adoptErr != nil {
				resp.Diagnostics.AddError("Failed to create schema association", adoptErr.Error())
				return
			}
			resp.Diagnostics.AddWarning(
				"Adopted an existing schema association",
				fmt.Sprintf("The association %s -> %s already existed and has been adopted (id %s) instead of created.",
					out.ObjectTypeID, a.ToObjectTypeID, adopted.ID),
			)
			created = adopted
		} else if err != nil {
			resp.Diagnostics.AddError("Failed to create schema association", err.Error())
			return
		}
		createdAssocs = append(createdAssocs, *created)
	}

	// Re-read so computed fields (required_properties echo, etc.) reflect
	// HubSpot's view. Creation is eventually consistent: a GET fired straight
	// after the POST can return defaults (primaryDisplayProperty of
	// hs_object_id, empty required/searchable sets) that contradict the plan
	// and fail the apply, tainting a schema that converges moments later.
	// Poll until the schema reflects the create request.
	final, err := r.waitForSchemaSettled(ctx, out.ObjectTypeID, in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read custom object schema after create", err.Error())
		return
	}

	// Track exactly the associations we created, by their server-assigned ids.
	// Two kinds of associations we must NOT absorb appear in the schema GET:
	//   - HubSpot's auto-created engagement associations (email, call, note, ...)
	//     present on every custom object, and
	//   - association *labels* (hubspot_association_label), which add further
	//     associations to object types this schema already links (e.g. several
	//     more to Contact 0-1).
	// Filtering by to-object-type-id can't separate the latter from this schema's
	// own Contact association, so id-tracking is required to avoid perpetual diffs.
	state, diags := mergeFromAPI(ctx, plan, final, createdAssocs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.GetCustomObjectSchema(ctx, state.ObjectTypeID.ValueString())
	if err != nil {
		// 404, or HubSpot's 400 for a purged/unknown object type id, both mean
		// the schema is gone: drop it from state so the next apply re-creates it
		// instead of wedging every plan on a dead id.
		if client.IsNotFound(err) || client.IsInvalidObjectType(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read custom object schema", err.Error())
		return
	}

	// Refuse to silently reconcile a name divergence. Same reasoning as the
	// property / property_group resources: better to surface than reconcile.
	//
	// Skip it on import. ImportState records only object_type_id (the import ID
	// can't carry the name, unlike property's "<object_type>/<name>"), so this
	// Read is what first populates `name` - a null name means "not read yet",
	// not "renamed server-side". Comparing anyway comes out as
	// `"" != "events"` and wedges the import before it can start. The guard
	// exists to catch a rename of an ALREADY-managed schema, which needs a
	// previously recorded name to be meaningful.
	if !state.Name.IsNull() && !state.Name.IsUnknown() && out.Name != state.Name.ValueString() {
		resp.Diagnostics.AddError(
			"Custom object schema name diverged from state",
			fmt.Sprintf(
				"Recorded name %q does not match HubSpot's stored name %q for object_type_id %q. "+
					"Remove the resource from state and re-import with the correct id; do not let Terraform reconcile silently.",
				state.Name.ValueString(), out.Name, state.ObjectTypeID.ValueString(),
			),
		)
		return
	}

	// Only reconcile the associations we own, matched by their server-assigned
	// ids (see Create). This ignores HubSpot's auto engagement associations and,
	// crucially, association-label associations to the same object types. Drift
	// in an owned association is still detected: a server-removed one drops out
	// of the GET and thus out of the filtered set.
	stateAssocs, diags := decodeAssociations(ctx, state.Associations)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	tracked := filterAssociationsByID(out.Associations, associationIDSet(stateAssocs))

	newState, diags := mergeFromAPI(ctx, state, out, tracked)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	objectTypeID := state.ObjectTypeID.ValueString()

	required, diags := decodeStringSet(ctx, plan.RequiredProperties)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	required = ensureContains(required, plan.PrimaryDisplayProperty.ValueString())

	searchable, diags := decodeStringSet(ctx, plan.SearchableProperties)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.client.UpdateCustomObjectSchema(ctx, objectTypeID, client.CustomObjectSchemaUpdate{
		RequiredProperties:   required,
		SearchableProperties: searchable,
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to update custom object schema", err.Error())
		return
	}

	// Diff associations. HubSpot's schema PATCH cannot express removals, so we
	// reconcile through the dedicated add/remove endpoints. Identity for the
	// diff is the `to_object_type_id` because the user-facing config doesn't
	// know server-assigned ids on first apply.
	planAssocs, diags := decodeAssociations(ctx, plan.Associations)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	stateAssocs, diags := decodeAssociations(ctx, state.Associations)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	wantedTo := map[string]associationModelDecoded{}
	for _, a := range planAssocs {
		wantedTo[a.ToObjectTypeID] = a
	}
	haveTo := map[string]associationModelDecoded{}
	for _, a := range stateAssocs {
		haveTo[a.ToObjectTypeID] = a
	}

	// Collect the associations this resource owns afterward, tracked by id so the
	// post-update state can't absorb engagement / association-label associations
	// (see Create / Read).
	owned := make([]client.SchemaAssociation, 0, len(wantedTo))

	// Remove what's no longer wanted; keep the rest.
	for to, have := range haveTo {
		if _, keep := wantedTo[to]; !keep {
			if have.ID != "" {
				if err := r.client.DeleteSchemaAssociation(ctx, objectTypeID, have.ID); err != nil && !client.IsNotFound(err) {
					resp.Diagnostics.AddError("Failed to delete schema association", err.Error())
					return
				}
			}
			continue
		}
		owned = append(owned, client.SchemaAssociation{
			ID:               have.ID,
			Name:             have.Name,
			FromObjectTypeID: objectTypeID,
			ToObjectTypeID:   to,
		})
	}
	// Add what's newly wanted.
	for to, want := range wantedTo {
		if _, exists := haveTo[to]; exists {
			continue
		}
		created, err := r.client.CreateSchemaAssociation(ctx, objectTypeID, client.SchemaAssociation{
			Name:             want.Name,
			FromObjectTypeID: objectTypeID,
			ToObjectTypeID:   to,
		})
		if err != nil && client.IsConflict(err) {
			adopted, adoptErr := r.adoptSchemaAssociation(ctx, objectTypeID, to)
			if adoptErr != nil {
				resp.Diagnostics.AddError("Failed to create schema association", adoptErr.Error())
				return
			}
			resp.Diagnostics.AddWarning(
				"Adopted an existing schema association",
				fmt.Sprintf("The association %s -> %s already existed and has been adopted (id %s) instead of created. "+
					"This is expected on the first apply after importing a schema.",
					objectTypeID, to, adopted.ID),
			)
			created = adopted
		} else if err != nil {
			resp.Diagnostics.AddError("Failed to create schema association", err.Error())
			return
		}
		owned = append(owned, *created)
	}

	// The schema PATCH is eventually consistent, exactly like the create: a GET
	// fired straight after it can still return the pre-PATCH required /
	// searchable sets. Recording that stale read as the new state contradicts
	// the plan and fails the apply with "Provider produced inconsistent result
	// after apply" - even though the PATCH landed (first observed adding a
	// property to a schema's searchable_properties).
	// Poll until HubSpot reflects the request, then fall back to the accepted
	// request values, the same contract as Create.
	final, err := r.waitForSchemaSettled(ctx, objectTypeID, client.CustomObjectSchemaCreate{
		PrimaryDisplayProperty: state.PrimaryDisplayProperty.ValueString(),
		RequiredProperties:     required,
		SearchableProperties:   searchable,
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to read custom object schema after update", err.Error())
		return
	}

	newState, diags := mergeFromAPI(ctx, plan, final, owned)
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

	objectTypeID := state.ObjectTypeID.ValueString()

	// Archive first - required precondition for purge. HubSpot returns 405 if
	// you try to purge a non-archived schema.
	err := r.client.DeleteCustomObjectSchema(ctx, objectTypeID)
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to archive custom object schema", err.Error())
		return
	}

	// Hard-delete so terraform destroy is final. If the schema has records or
	// association definitions, HubSpot refuses; surface that rather than leaving
	// an archived schema behind silently.
	//
	// No IsNotFound exemption here: PurgeCustomObjectSchema already treats a
	// genuinely-absent schema as success and reads the schema back to confirm
	// the purge landed, so anything it returns is a real failure. Swallowing 404
	// at this layer is what let a purge against a retired route look like a
	// clean destroy.
	if err := r.client.PurgeCustomObjectSchema(ctx, objectTypeID); err != nil {
		resp.Diagnostics.AddError(
			"Failed to purge custom object schema",
			fmt.Sprintf(
				"HubSpot archived schema %q but the subsequent purge failed: %s\n\n"+
					"Common cause: the schema still has live records. Delete the records and re-run "+
					"`terraform destroy`, or run `terraform state rm` to detach.",
				objectTypeID, err.Error(),
			),
		)
		return
	}
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Import by object_type_id ("2-<digits>"); the rest of the state is
	// populated by the next Read.
	if !objectTypeIDRegex.MatchString(req.ID) {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf(
				"Expected a HubSpot object type id of the form \"2-<digits>\", e.g. \"2-12345\". Got %q.",
				req.ID,
			),
		)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("object_type_id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// secondary_display_properties must be seeded HERE rather than left to Read.
	// It is Optional-not-Computed and ForceNew, and mergeFromAPI deliberately
	// does NOT re-derive it from the API (see the note there: doing so coerces a
	// configured empty list to null and trips "inconsistent result after
	// apply"). On import there is no prior value for that rule to preserve, so
	// it would stay null and the first plan would read null-vs-config as a
	// change to an immutable field - replacing the schema, which for this
	// resource means archive + purge of the very object the import was adopting.
	//
	// Read can't fix this: a null there is ambiguous between "not imported yet"
	// and "config omitted it", and overwriting the latter from the server would
	// plan a replace too. Import is the one place that knows which it is.
	//
	// An empty API list is recorded as null. The attribute's plan modifier
	// treats null and [] as equal, so a config that omits the list and a config
	// that spells it [] both import without a replace.
	out, err := r.client.GetCustomObjectSchema(ctx, req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read custom object schema for import", err.Error())
		return
	}
	secondary := types.ListNull(types.StringType)
	if len(out.SecondaryDisplayProperties) > 0 {
		v, diags := types.ListValueFrom(ctx, types.StringType, out.SecondaryDisplayProperties)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		secondary = v
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("secondary_display_properties"), secondary)...)
}

// --- decode / encode helpers ---

// isEmptyList reports whether a list holds no elements: null, or known and
// empty. An unknown list is not empty, because its elements are not known yet.
func isEmptyList(v types.List) bool {
	if v.IsNull() {
		return true
	}
	return !v.IsUnknown() && len(v.Elements()) == 0
}

func decodeInitialProperties(ctx context.Context, list types.List) ([]client.PropertyCreate, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	var raws []initialPropertyModel
	if diags := list.ElementsAs(ctx, &raws, false); diags.HasError() {
		return nil, diags
	}
	out := make([]client.PropertyCreate, 0, len(raws))
	for _, p := range raws {
		out = append(out, client.PropertyCreate{
			Name:      p.Name.ValueString(),
			Label:     p.Label.ValueString(),
			Type:      p.Type.ValueString(),
			FieldType: p.FieldType.ValueString(),
			GroupName: p.GroupName.ValueString(),
		})
	}
	return out, nil
}

func decodeStringList(ctx context.Context, list types.List) ([]string, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	var out []string
	if diags := list.ElementsAs(ctx, &out, false); diags.HasError() {
		return nil, diags
	}
	return out, nil
}

func decodeStringSet(ctx context.Context, set types.Set) ([]string, diag.Diagnostics) {
	if set.IsNull() || set.IsUnknown() {
		return nil, nil
	}
	var out []string
	if diags := set.ElementsAs(ctx, &out, false); diags.HasError() {
		return nil, diags
	}
	return out, nil
}

// associationModelDecoded is the post-decode shape (plain strings).
type associationModelDecoded struct {
	ID             string
	Name           string
	ToObjectTypeID string
}

func decodeAssociations(ctx context.Context, set types.Set) ([]associationModelDecoded, diag.Diagnostics) {
	if set.IsNull() || set.IsUnknown() {
		return nil, nil
	}
	var raws []associationModel
	if diags := set.ElementsAs(ctx, &raws, false); diags.HasError() {
		return nil, diags
	}
	out := make([]associationModelDecoded, 0, len(raws))
	for _, a := range raws {
		out = append(out, associationModelDecoded{
			ID:             a.ID.ValueString(),
			Name:           a.Name.ValueString(),
			ToObjectTypeID: a.ToObjectTypeID.ValueString(),
		})
	}
	return out, nil
}

// associationIDSet collects the server-assigned ids from a decoded association
// slice. Used to restrict the associations the provider tracks to the exact
// ones this resource created, ignoring HubSpot's auto-created engagement
// associations and association-label associations to the same object types.
func associationIDSet(assocs []associationModelDecoded) map[string]struct{} {
	out := make(map[string]struct{}, len(assocs))
	for _, a := range assocs {
		if a.ID != "" {
			out[a.ID] = struct{}{}
		}
	}
	return out
}

// adoptSchemaAssociation resolves an association definition that already exists
// server-side, after CreateSchemaAssociation collided with it.
//
// The collision this exists for: a schema adopted via `terraform import` carries
// no associations in state. ImportState cannot seed them (it has no config, so
// it could only seed *every* association the API reports - including HubSpot's
// native engagement edges, which Update would then see as unwanted and delete),
// and Read deliberately tracks by id, which on import is the empty set. So the
// object's real, pre-existing associations are invisible to state and Update
// re-POSTs them, drawing `400 ... association definition label "" already
// exists`. Adopting mirrors the adopt-on-create behaviour of property /
// property_group / pipeline_stage.
//
// Direction matters: schemas report associations from both sides (see
// encodeAssociations), so an inbound edge from the same pair must not be
// adopted as if it were ours.
//
// Association labels share the pair too. The schema lists each label as one
// more outbound definition, so a pair that carries labels (for example a
// custom object -> contacts pair with three labels) looks ambiguous. The schema's own association is the
// one definition with no label: the labels endpoint reports it with a null
// label, and each hubspot_association_label with its text. So the labelled
// definitions are dropped before the match. Without this, the first apply on
// a freshly recreated sandbox portal failed.
func (r *Resource) adoptSchemaAssociation(ctx context.Context, objectTypeID, toObjectTypeID string) (*client.SchemaAssociation, error) {
	out, err := r.client.GetCustomObjectSchema(ctx, objectTypeID)
	if err != nil {
		return nil, fmt.Errorf("re-reading schema %s to adopt the existing association: %w", objectTypeID, err)
	}
	labels, err := r.client.ListAssociationLabels(ctx, objectTypeID, toObjectTypeID)
	if err != nil {
		return nil, fmt.Errorf("listing the %s -> %s association labels to adopt the existing association: %w", objectTypeID, toObjectTypeID, err)
	}
	labelled := make(map[string]bool, len(labels))
	for _, l := range labels {
		if l.Label != "" {
			labelled[strconv.FormatInt(l.TypeID, 10)] = true
		}
	}
	matches := make([]client.SchemaAssociation, 0, 1)
	for _, a := range out.Associations {
		if a.FromObjectTypeID != "" && a.FromObjectTypeID != objectTypeID {
			continue // inbound
		}
		if a.ToObjectTypeID == toObjectTypeID && !labelled[a.ID] {
			matches = append(matches, a)
		}
	}
	switch len(matches) {
	case 1:
		got := matches[0]
		got.FromObjectTypeID = objectTypeID
		return &got, nil
	case 0:
		return nil, fmt.Errorf(
			"HubSpot rejected the association %s -> %s as already existing, but no such outbound association is present on the schema. "+
				"It may be an inbound-only definition or an association label; resolve it in HubSpot before retrying",
			objectTypeID, toObjectTypeID,
		)
	default:
		return nil, fmt.Errorf(
			"cannot adopt the association %s -> %s: %d unlabelled outbound definitions exist for that pair, so the matching one is ambiguous. "+
				"Association labels are already excluded; remove the duplicate in HubSpot or manage it explicitly",
			objectTypeID, toObjectTypeID, len(matches),
		)
	}
}

// filterAssociationsByID keeps only the associations whose id is in keep. An
// empty keep set yields an empty result (nothing tracked).
func filterAssociationsByID(assocs []client.SchemaAssociation, keep map[string]struct{}) []client.SchemaAssociation {
	out := make([]client.SchemaAssociation, 0, len(assocs))
	for _, a := range assocs {
		if _, ok := keep[a.ID]; ok {
			out = append(out, a)
		}
	}
	return out
}

func encodeAssociations(ctx context.Context, fromObjectTypeID string, assocs []client.SchemaAssociation) (types.Set, diag.Diagnostics) {
	elemType := types.ObjectType{AttrTypes: associationAttrTypes()}
	if len(assocs) == 0 {
		return types.SetNull(elemType), nil
	}
	models := make([]associationModel, 0, len(assocs))
	for _, a := range assocs {
		// Schemas report associations from both sides; only include outbound
		// ones so set comparisons line up with what the user configured.
		if a.FromObjectTypeID != "" && a.FromObjectTypeID != fromObjectTypeID {
			continue
		}
		models = append(models, associationModel{
			ID:             types.StringValue(a.ID),
			Name:           types.StringValue(a.Name),
			ToObjectTypeID: types.StringValue(a.ToObjectTypeID),
		})
	}
	if len(models) == 0 {
		return types.SetNull(elemType), nil
	}
	return types.SetValueFrom(ctx, elemType, models)
}

func encodeStringSet(ctx context.Context, vals []string) (types.Set, diag.Diagnostics) {
	if len(vals) == 0 {
		return types.SetNull(types.StringType), nil
	}
	return types.SetValueFrom(ctx, types.StringType, vals)
}

func ensureContains(vals []string, want string) []string {
	if want == "" {
		return vals
	}
	for _, v := range vals {
		if v == want {
			return vals
		}
	}
	return append(vals, want)
}

// waitForSchemaSettled re-reads a just-created schema until HubSpot reflects
// the create request. If it still hasn't settled after the poll budget, the
// lagging fields are overlaid with the requested values: the create call
// accepted them, and a genuine divergence would surface as drift on the next
// Read rather than tainting the resource now.
func (r *Resource) waitForSchemaSettled(ctx context.Context, objectTypeID string, want client.CustomObjectSchemaCreate) (*client.CustomObjectSchema, error) {
	var out *client.CustomObjectSchema
	var err error
	delays := r.settleDelays
	if len(delays) == 0 {
		delays = defaultSettleDelays
	}
	// One read up front, then one per scheduled delay.
	for attempt := 0; attempt <= len(delays); attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delays[attempt-1]):
			}
		}
		out, err = r.client.GetCustomObjectSchema(ctx, objectTypeID)
		if err != nil {
			return nil, err
		}
		if schemaSettled(out, want) {
			return out, nil
		}
	}
	out.PrimaryDisplayProperty = want.PrimaryDisplayProperty
	out.RequiredProperties = want.RequiredProperties
	out.SearchableProperties = want.SearchableProperties
	return out, nil
}

func schemaSettled(got *client.CustomObjectSchema, want client.CustomObjectSchemaCreate) bool {
	if want.PrimaryDisplayProperty != "" && got.PrimaryDisplayProperty != want.PrimaryDisplayProperty {
		return false
	}
	return sameStringSet(got.RequiredProperties, want.RequiredProperties) &&
		sameStringSet(got.SearchableProperties, want.SearchableProperties)
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]struct{}, len(a))
	for _, v := range a {
		set[v] = struct{}{}
	}
	for _, v := range b {
		if _, ok := set[v]; !ok {
			return false
		}
	}
	return true
}

// mergeFromAPI copies API output back into the model, preserving immutable /
// configure-only fields from the base. `initial_properties` is never refreshed
// from the API: it's a create-time seed and the live property set is owned by
// hubspot_property after that.
func mergeFromAPI(ctx context.Context, base model, out *client.CustomObjectSchema, assocs []client.SchemaAssociation) (model, diag.Diagnostics) {
	// secondary_display_properties is Optional (not Computed) and ForceNew, so
	// Terraform requires the applied value to equal config exactly. Re-deriving
	// it from the API coerces a configured empty list ([]) to null and trips
	// "produced an inconsistent result after apply". The field is immutable, so
	// preserve the configured/prior value (carried in base) instead.
	required, diags := encodeStringSet(ctx, out.RequiredProperties)
	if diags.HasError() {
		return base, diags
	}
	searchable, diags := encodeStringSet(ctx, out.SearchableProperties)
	if diags.HasError() {
		return base, diags
	}
	associations, diags := encodeAssociations(ctx, out.ObjectTypeID, assocs)
	if diags.HasError() {
		return base, diags
	}

	base.ID = types.StringValue(out.ObjectTypeID)
	base.ObjectTypeID = types.StringValue(out.ObjectTypeID)
	base.FullyQualifiedName = types.StringValue(out.FullyQualifiedName)
	base.Name = types.StringValue(out.Name)
	base.LabelSingular = types.StringValue(out.Labels.Singular)
	base.LabelPlural = types.StringValue(out.Labels.Plural)
	if out.PrimaryDisplayProperty != "" {
		base.PrimaryDisplayProperty = types.StringValue(out.PrimaryDisplayProperty)
	}
	// base.SecondaryDisplayProperties intentionally left as-is (see above).
	base.RequiredProperties = required
	base.SearchableProperties = searchable
	base.Associations = associations
	base.Archived = types.BoolValue(out.Archived)
	return base, nil
}
