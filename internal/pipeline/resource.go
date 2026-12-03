// Package pipeline implements the hubspot_pipeline resource.
//
// A pipeline groups a sequence of stages for deals, tickets, certain standard
// objects addressed by ID (e.g. Listings "0-420"), or portal-defined custom
// objects addressed by ID (e.g. "2-12345"). Object-type-specific stage
// metadata applies only to deals and tickets; other object types carry no
// special stage metadata.
// Stages themselves are managed by the separate hubspot_pipeline_stage
// resource to avoid the nested-set churn problem on reorders.
//
// Identity & immutability:
//   - object_type is ForceNew. A pipeline cannot move between object types.
//   - pipeline_id is server-assigned at create time and is the durable identity.
//   - The Terraform resource ID is "<object_type>/<pipeline_id>".
//
// Mutable fields: label, display_order.
//
// Destroy: HubSpot ships a default pipeline per object type (id "default")
// that cannot be deleted. If the API refuses, we surface the error rather
// than silently dropping state.
//
// API: /crm/pipelines/2026-03/{objectType}[/{pipelineId}]
package pipeline

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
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

// Resource implements hubspot_pipeline.
type Resource struct {
	client *client.Client
}

// NewResource is the factory used by the provider's Resources() list.
func NewResource() resource.Resource {
	return &Resource{}
}

// model is the in-memory state representation.
type model struct {
	ID           types.String `tfsdk:"id"`
	ObjectType   types.String `tfsdk:"object_type"`
	PipelineID   types.String `tfsdk:"pipeline_id"`
	Label        types.String `tfsdk:"label"`
	DisplayOrder types.Int64  `tfsdk:"display_order"`
	Archived     types.Bool   `tfsdk:"archived"`
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pipeline"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a HubSpot pipeline on deals, tickets, a standard " +
			"object, or a custom object. Stages are managed separately via " +
			"hubspot_pipeline_stage.\n\n" +
			"HubSpot does not create a pipeline without a stage, so the provider " +
			"creates the pipeline with one stage labelled \"New\" at display_order 0. " +
			"To manage that stage, declare a hubspot_pipeline_stage labelled \"New\": " +
			"it adopts the existing stage and updates it to match the config. Give the " +
			"other stages display orders from 1. HubSpot keeps the \"New\" stage at " +
			"position 0 and moves another stage at that position down, so that stage " +
			"shows a change on every plan.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Composite ID: \"<object_type>/<pipeline_id>\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"object_type": schema.StringAttribute{
				Required: true,
				Description: "Object type the pipeline lives on. One of: deals, tickets, " +
					"a standard-object ID of the form \"0-<digits>\" (e.g. \"0-420\" Listings), " +
					"or a custom-object ID of the form \"2-<digits>\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: objectTypeValidators(),
			},
			"pipeline_id": schema.StringAttribute{
				Computed:    true,
				Description: "HubSpot-assigned pipeline identifier. Stable for the life of the pipeline.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"label": schema.StringAttribute{
				Required:    true,
				Description: "Human-readable label shown in the HubSpot UI.",
				Validators:  labelValidators(),
			},
			"display_order": schema.Int64Attribute{
				Optional:    true,
				Computed:    true,
				Description: "Order in the UI. HubSpot assigns one when unset.",
				PlanModifiers: []planmodifier.Int64{
					int64planmodifier.UseNonNullStateForUnknown(),
				},
				Validators: displayOrderValidators(),
			},
			"archived": schema.BoolAttribute{
				Computed:    true,
				Description: "True when archived in HubSpot. Read-only.",
				// Keep the known value in the plan, so that an update does
				// not show it as "known after apply".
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

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// HubSpot rejects pipeline creates without at least one stage, and the
	// stage's metadata must carry object-type-specific required fields:
	// deals need "probability" (0.0-1.0 as a string); tickets need
	// "ticketState" (OPEN/CLOSED). Ticket pipelines additionally must have at
	// least one CLOSED stage at create time, so the placeholder is marked
	// CLOSED - an OPEN placeholder is rejected with "must have at least one
	// closed stage". We insert a placeholder so create succeeds; the user is
	// expected to manage real stages via hubspot_pipeline_stage resources,
	// which will reconcile against it.
	//
	// Other object types (e.g. Listings "0-420" or custom objects "2-<n>") have no object-type-specific
	// required stage metadata, so the placeholder stage gets an empty (but
	// non-nil) metadata map, which PipelineStub serialises as "{}".
	stageMeta := map[string]string{}
	switch plan.ObjectType.ValueString() {
	case "deals":
		stageMeta["probability"] = "0.0"
	case "tickets":
		stageMeta["ticketState"] = "CLOSED"
	}
	in := client.PipelineCreate{
		Label:        plan.Label.ValueString(),
		DisplayOrder: plan.DisplayOrder.ValueInt64(),
		Stages: []client.PipelineStub{{
			Label:        "New",
			DisplayOrder: 0,
			Metadata:     stageMeta,
		}},
	}

	out, err := r.client.CreatePipeline(ctx, plan.ObjectType.ValueString(), in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create pipeline", err.Error())
		return
	}

	// The create echo is not reliably complete. On a production portal
	// the POST for a pipeline on a custom object type created
	// earlier in the same apply came back 2xx with an empty body: no id, no
	// label. Recorded as-is that yields `id = "<object_type>/"` and an empty
	// label, which contradicts the plan - OpenTofu calls it an inconsistent
	// result and taints, and the tainted replace then issues a delete against
	// an empty pipeline id while the real pipeline is orphaned outside state.
	// The label is the only handle left, and HubSpot enforces it as unique
	// among active pipelines on an object type, so recovery is well-defined.
	if out.ID == "" {
		recovered, findErr := r.findPipelineByLabel(ctx, plan.ObjectType.ValueString(), in.Label)
		if findErr != nil {
			resp.Diagnostics.AddError(
				"Pipeline created but could not be identified",
				fmt.Sprintf(
					"HubSpot accepted the create for label %q on object_type %q but returned no id, and "+
						"recovering it by label failed: %s\n\nThe pipeline most likely exists in the portal. "+
						"Find its id and \"terraform import\" it as \"%s/<pipeline_id>\" rather than "+
						"re-applying, which would create a second one.",
					in.Label, plan.ObjectType.ValueString(), findErr.Error(), plan.ObjectType.ValueString(),
				),
			)
			return
		}
		out = recovered
	}

	applyRemote(&plan, out, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// findPipelineByLabel resolves a pipeline that the create call declined to
// identify. HubSpot rejects a duplicate label among *active* pipelines on an
// object type (probed live), so exactly one match is the expected
// outcome; archived pipelines do not reserve their label and are skipped.
// Anything other than a single match is refused rather than guessed at -
// binding state to the wrong pipeline is worse than failing the apply.
func (r *Resource) findPipelineByLabel(ctx context.Context, objectType, label string) (*client.Pipeline, error) {
	all, err := r.client.ListPipelines(ctx, objectType)
	if err != nil {
		return nil, err
	}
	var matches []client.Pipeline
	for _, p := range all {
		if p.Label == label && !p.Archived {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 1:
		return &matches[0], nil
	case 0:
		return nil, fmt.Errorf("no active pipeline on object_type %s carries label %q", objectType, label)
	default:
		return nil, fmt.Errorf(
			"%d active pipelines on object_type %s carry label %q; refusing to guess which one was just created",
			len(matches), objectType, label,
		)
	}
}

// applyRemote folds a server-side pipeline into the plan without contradicting
// what the configuration pinned.
//
// `label` is Required and `display_order` may be pinned; OpenTofu treats any
// post-apply divergence from the planned value as a provider bug and taints
// the resource. So neither is ever taken from the response - Read() re-reads
// both on the next refresh, which surfaces real drift as an ordinary diff that
// Update can reconcile, instead of failing the apply outright.
func applyRemote(plan *model, out *client.Pipeline, diags *diag.Diagnostics) {
	// A thin patch echo carries no id; keep the one already in state.
	id := out.ID
	if id == "" {
		id = plan.PipelineID.ValueString()
	}
	plan.PipelineID = types.StringValue(id)
	plan.ID = types.StringValue(plan.ObjectType.ValueString() + "/" + id)
	plan.Archived = types.BoolValue(out.Archived)

	if plan.DisplayOrder.IsNull() || plan.DisplayOrder.IsUnknown() {
		plan.DisplayOrder = types.Int64Value(out.DisplayOrder)
		return
	}
	if out.ID != "" && out.DisplayOrder != plan.DisplayOrder.ValueInt64() {
		diags.AddWarning(
			"Pipeline display_order differs from configuration",
			fmt.Sprintf(
				"Configured display_order %d for pipeline %q on object_type %q; HubSpot reports %d. "+
					"Keeping the configured value in state - the next plan will show the difference and "+
					"reconcile it via update.",
				plan.DisplayOrder.ValueInt64(), out.Label, plan.ObjectType.ValueString(), out.DisplayOrder,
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

	out, err := r.client.GetPipeline(ctx, state.ObjectType.ValueString(), state.PipelineID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read pipeline", err.Error())
		return
	}

	// If HubSpot ever starts renaming pipeline IDs, refuse to silently switch
	// identity in state rather than acting on what might be a different
	// pipeline than the user declared.
	if out.ID != state.PipelineID.ValueString() {
		resp.Diagnostics.AddError(
			"Pipeline id diverged from state",
			fmt.Sprintf(
				"Recorded pipeline_id %q does not match HubSpot's returned id %q for object_type %q. "+
					"Remove the resource from state and re-import with the correct id; do not let Terraform reconcile silently.",
				state.PipelineID.ValueString(), out.ID, state.ObjectType.ValueString(),
			),
		)
		return
	}

	state.Label = types.StringValue(out.Label)
	state.DisplayOrder = types.Int64Value(out.DisplayOrder)
	state.Archived = types.BoolValue(out.Archived)
	state.ID = types.StringValue(state.ObjectType.ValueString() + "/" + out.ID)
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
	in := client.PipelineUpdate{
		Label:        &label,
		DisplayOrder: &order,
	}
	out, err := r.client.UpdatePipeline(ctx, plan.ObjectType.ValueString(), plan.PipelineID.ValueString(), in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update pipeline", err.Error())
		return
	}

	// Same contract as Create - and the same read-back, so applyRemote judges
	// the pinned values against what HubSpot actually stored rather than
	// against a patch echo that may not carry them (a thin echo would
	// otherwise warn about a display_order we had just set correctly).
	if settled, getErr := r.client.GetPipeline(ctx, plan.ObjectType.ValueString(), plan.PipelineID.ValueString()); getErr == nil {
		out = settled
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

	// HubSpot's built-in default pipeline (id "default") is non-deletable.
	// Refuse early with a clear message rather than relying on the API's
	// less-specific 4xx response.
	if state.PipelineID.ValueString() == "default" {
		resp.Diagnostics.AddError(
			"Default pipeline cannot be deleted",
			fmt.Sprintf(
				"Pipeline %q on object_type %q is HubSpot's built-in default and cannot be removed. "+
					"Use \"terraform state rm\" to drop it from state if you no longer wish to manage it.",
				state.PipelineID.ValueString(), state.ObjectType.ValueString(),
			),
		)
		return
	}

	err := r.client.DeletePipeline(ctx, state.ObjectType.ValueString(), state.PipelineID.ValueString())
	if err == nil || client.IsNotFound(err) {
		return
	}
	resp.Diagnostics.AddError("Failed to delete pipeline", err.Error())
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf(
				"Expected exactly one \"/\" separating object_type and pipeline_id, "+
					"e.g. \"deals/12345678\". Got %q.",
				req.ID,
			),
		)
		return
	}

	objectType, pipelineID := parts[0], parts[1]

	if !isValidObjectType(objectType) {
		resp.Diagnostics.AddError(
			"Invalid object_type in import ID",
			fmt.Sprintf("object_type %q is not deals, tickets, a standard-object ID of the form \"0-<digits>\", or a custom-object ID of the form \"2-<digits>\".", objectType),
		)
		return
	}
	if !pipelineIDRegex.MatchString(pipelineID) {
		resp.Diagnostics.AddError(
			"Invalid pipeline_id in import ID",
			fmt.Sprintf(
				"pipeline_id %q must be 1-64 chars of letters, digits, underscores, or hyphens.",
				pipelineID,
			),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("object_type"), objectType)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("pipeline_id"), pipelineID)...)
}
