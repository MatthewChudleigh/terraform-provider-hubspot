// Package pipelinestage implements the hubspot_pipeline_stage resource.
//
// A stage belongs to a single pipeline on deals, tickets, certain standard
// objects addressed by ID (e.g. Listings "0-420"), or portal-defined custom
// objects addressed by ID (e.g. "2-12345"). Stages carry an
// object-type-dependent metadata payload:
//
//   - deals:        probability (0.0..1.0) and is_closed.
//   - tickets:      ticket_state (OPEN | CLOSED).
//   - other (0-<n> / 2-<n>): no *writable* object-type-specific metadata;
//     probability, is_closed, and ticket_state must be unset in config.
//
// is_closed is nonetheless read back for every object type. HubSpot reports it
// on all three shapes - canonical for deals, derived from ticket_state on
// tickets and from the "state" key on 0-<n>/2-<n>, both of which an admin owns
// via the pipeline Configure tab's per-stage STATUS dropdown. Config keeps its
// hands off it off-deals (see ValidateConfig) while state records the truth;
// buildMetadata deliberately emits nothing for those object types so a PATCH
// carries no metadata at all and cannot clobber the admin's setting.
//
// Stages are managed separately from pipelines to avoid the nested-set churn
// problem: editing a single stage in a pipeline with many stages would
// otherwise force a full re-diff of every sibling.
//
// Identity & immutability:
//   - object_type and pipeline_id are ForceNew (a stage cannot migrate
//     between pipelines or object types - HubSpot has no such endpoint).
//   - stage_id is server-assigned at create time.
//   - The Terraform resource ID is "<object_type>/<pipeline_id>/<stage_id>".
//
// Mutable fields: label, display_order, probability, is_closed, ticket_state.
//
// API: /crm/pipelines/2026-03/{objectType}/{pipelineId}/stages[/{stageId}]
package pipelinestage

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
)

var (
	_ resource.Resource                   = &Resource{}
	_ resource.ResourceWithConfigure      = &Resource{}
	_ resource.ResourceWithImportState    = &Resource{}
	_ resource.ResourceWithValidateConfig = &Resource{}
)

// Resource implements hubspot_pipeline_stage.
type Resource struct {
	client *client.Client
}

// NewResource is the factory used by the provider's Resources() list.
func NewResource() resource.Resource {
	return &Resource{}
}

// model is the in-memory state representation.
type model struct {
	ID           types.String  `tfsdk:"id"`
	ObjectType   types.String  `tfsdk:"object_type"`
	PipelineID   types.String  `tfsdk:"pipeline_id"`
	StageID      types.String  `tfsdk:"stage_id"`
	Label        types.String  `tfsdk:"label"`
	DisplayOrder types.Int64   `tfsdk:"display_order"`
	Probability  types.Float64 `tfsdk:"probability"`
	IsClosed     types.Bool    `tfsdk:"is_closed"`
	TicketState  types.String  `tfsdk:"ticket_state"`
	Archived     types.Bool    `tfsdk:"archived"`
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_pipeline_stage"
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a stage within a HubSpot pipeline. Use with hubspot_pipeline.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Composite ID: \"<object_type>/<pipeline_id>/<stage_id>\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseNonNullStateForUnknown(),
				},
			},
			"object_type": schema.StringAttribute{
				Required: true,
				Description: "Object type the parent pipeline lives on. One of: deals, tickets, " +
					"a standard-object ID of the form \"0-<digits>\" (e.g. \"0-420\" Listings), " +
					"or a custom-object ID of the form \"2-<digits>\".",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: objectTypeValidators(),
			},
			"pipeline_id": schema.StringAttribute{
				Required:    true,
				Description: "ID of the parent pipeline. Use hubspot_pipeline.pipeline_id.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"stage_id": schema.StringAttribute{
				Computed:    true,
				Description: "HubSpot-assigned stage identifier.",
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
			"probability": schema.Float64Attribute{
				Optional: true,
				Description: "Win probability (0.0..1.0). Required when object_type is \"deals\"; " +
					"must not be set for tickets.",
				Validators: []validator.Float64{
					float64validator.Between(0.0, 1.0),
				},
			},
			"is_closed": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Description: "Whether this stage is a closed (terminal) stage. Settable only when " +
					"object_type is \"deals\"; must not be set for tickets or other object types, " +
					"where HubSpot derives it from the stage's own OPEN/CLOSED status " +
					"(ticket_state for tickets, the Configure tab's per-stage STATUS dropdown " +
					"for \"0-<n>\"/\"2-<n>\" objects) and Terraform only reads it back. " +
					"False when HubSpot reports no closed marker.",
			},
			"ticket_state": schema.StringAttribute{
				Optional: true,
				Description: "Ticket state for this stage. One of: OPEN, CLOSED. Required when " +
					"object_type is \"tickets\"; must not be set for deals.",
				Validators: ticketStateValidators(),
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

// ValidateConfig enforces that metadata attributes match object_type. We
// can't express this purely in the schema because the rules cross attributes.
func (r *Resource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg model
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if cfg.ObjectType.IsUnknown() || cfg.ObjectType.IsNull() {
		return
	}

	switch cfg.ObjectType.ValueString() {
	case "deals":
		if !cfg.Probability.IsUnknown() && cfg.Probability.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("probability"),
				"probability is required for deals stages",
				"Set probability to a value between 0.0 and 1.0.",
			)
		}
		if !cfg.TicketState.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("ticket_state"),
				"ticket_state is only valid for tickets stages",
				"Remove ticket_state when object_type is \"deals\".",
			)
		}
	case "tickets":
		if !cfg.TicketState.IsUnknown() && cfg.TicketState.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("ticket_state"),
				"ticket_state is required for tickets stages",
				"Set ticket_state to \"OPEN\" or \"CLOSED\".",
			)
		}
		if !cfg.Probability.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("probability"),
				"probability is only valid for deals stages",
				"Remove probability when object_type is \"tickets\".",
			)
		}
		if !cfg.IsClosed.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("is_closed"),
				"is_closed is only valid for deals stages",
				"Remove is_closed when object_type is \"tickets\". For tickets, use ticket_state.",
			)
		}
	default:
		// Other object types (e.g. Listings "0-420" or custom objects "2-<n>")
		// carry no object-type-specific stage metadata. Reject deals/tickets-only
		// fields rather than silently dropping them.
		if !cfg.Probability.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("probability"),
				"probability is only valid for deals stages",
				fmt.Sprintf("Remove probability when object_type is %q.", cfg.ObjectType.ValueString()),
			)
		}
		if !cfg.TicketState.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("ticket_state"),
				"ticket_state is only valid for tickets stages",
				fmt.Sprintf("Remove ticket_state when object_type is %q.", cfg.ObjectType.ValueString()),
			)
		}
		if !cfg.IsClosed.IsNull() {
			resp.Diagnostics.AddAttributeError(
				path.Root("is_closed"),
				"is_closed is only valid for deals stages",
				fmt.Sprintf("Remove is_closed when object_type is %q.", cfg.ObjectType.ValueString()),
			)
		}
	}
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan model
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	in := client.PipelineStageCreate{
		Label:        plan.Label.ValueString(),
		DisplayOrder: plan.DisplayOrder.ValueInt64(),
		Metadata:     buildMetadata(plan),
	}

	out, err := r.client.CreatePipelineStage(ctx,
		plan.ObjectType.ValueString(), plan.PipelineID.ValueString(), in)
	if err != nil {
		// Adopt-on-create: a stage with this label already exists on the
		// pipeline (typically an orphan from a partially-applied run that never
		// persisted to state). HubSpot reports this as a 400 "... already
		// exists". Rather than failing the apply forever, find the existing
		// stage by label and bring it under management; the next plan reconciles
		// any drift (display_order, metadata) via Update.
		if client.IsConflict(err) {
			adopted, adoptErr := r.findByLabel(ctx, plan)
			if adoptErr != nil {
				resp.Diagnostics.AddError("Failed to create pipeline stage", err.Error()+
					"\n\nAttempted to adopt the existing stage but: "+adoptErr.Error()+
					" - the collision may be on a different field")
				return
			}

			// Reconcile the adopted stage to the plan. adoptByLabel matched on
			// label, but the live stage's display_order and object-type metadata
			// (ticket_state / probability / is_closed) can differ from config -
			// on an align-to-live apply the pre-existing stage frequently does.
			// Recording those live values unchanged would contradict the plan's
			// known values and fail the apply with "provider produced inconsistent
			// result after apply", tainting the resource; a replace would then
			// delete a stage we meant to keep. PATCH the config-pinned mutable
			// fields so state matches the plan (mirrors hubspot_property's
			// reconcile-at-adopt behaviour). display_order is only re-asserted when
			// the plan pins it (Optional+Computed leaves it unknown when unset).
			label := plan.Label.ValueString()
			reconcile := client.PipelineStageUpdate{
				Label:    &label,
				Metadata: buildMetadata(plan),
			}
			if !plan.DisplayOrder.IsUnknown() && !plan.DisplayOrder.IsNull() {
				order := plan.DisplayOrder.ValueInt64()
				reconcile.DisplayOrder = &order
			}
			reconciled, recErr := r.client.UpdatePipelineStage(ctx,
				plan.ObjectType.ValueString(), plan.PipelineID.ValueString(), adopted.ID, reconcile)
			if recErr != nil {
				resp.Diagnostics.AddError("Failed to reconcile adopted pipeline stage",
					fmt.Sprintf("Adopted the existing stage labelled %q (%s) as stage_id %q, but could not "+
						"reconcile it to config: %s",
						plan.Label.ValueString(), plan.ObjectType.ValueString(), adopted.ID, recErr.Error()))
				return
			}
			out = reconciled
			resp.Diagnostics.AddWarning(
				"Adopted existing pipeline stage",
				fmt.Sprintf(
					"A stage labelled %q already existed on pipeline %q (%s); it has been adopted "+
						"into state as stage_id %q instead of failing. This usually means a prior apply "+
						"created it but did not record it. Review the next plan: any difference between "+
						"config and the live stage will be reconciled by an in-place update.",
					plan.Label.ValueString(), plan.PipelineID.ValueString(),
					plan.ObjectType.ValueString(), out.ID,
				),
			)
		} else {
			resp.Diagnostics.AddError("Failed to create pipeline stage", err.Error())
			return
		}
	}

	// The create echo is not reliably complete. A production portal
	// answered stage POSTs with an empty body, which decodes to
	// a zero-valued struct: no id, no label, display_order 0. Left alone that
	// sends the re-assert below to ".../stages/" - a collection URL - for a
	// 405, and would otherwise record an empty label over the configured one.
	// The stage's identity is fixed by the path, so its label uniquely
	// identifies it within the pipeline; re-read it the same way adoption does.
	if out.ID == "" {
		recovered, findErr := r.findByLabel(ctx, plan)
		if findErr != nil {
			resp.Diagnostics.AddError(
				"Pipeline stage created but could not be identified",
				fmt.Sprintf(
					"HubSpot accepted the create for stage %q on pipeline %q (%s) but returned no id, "+
						"and recovering it by label failed: %s\n\nThe stage most likely exists on the "+
						"pipeline. Re-applying will adopt it by label rather than duplicate it.",
					plan.Label.ValueString(), plan.PipelineID.ValueString(),
					plan.ObjectType.ValueString(), findErr.Error(),
				),
			)
			return
		}
		out = recovered
	}

	// Re-assert display_order when HubSpot shifted it on create. This happens
	// during a batch apply that creates new stages while concurrently destroying
	// old ones: a new stage's requested displayOrder transiently collides with a
	// sibling that has not finished deleting yet, so HubSpot bumps the new stage
	// to the next free slot. The plan carries the requested order as a known
	// value, so the shifted result would otherwise fail with "Provider produced
	// inconsistent result after apply". A follow-up PATCH re-asserts the
	// requested order (the collision window has usually closed by now; if not, a
	// clean re-apply with no concurrent destroys reconciles it via Update).
	if !plan.DisplayOrder.IsUnknown() && !plan.DisplayOrder.IsNull() &&
		out.DisplayOrder != plan.DisplayOrder.ValueInt64() {
		want := plan.DisplayOrder.ValueInt64()
		reordered, reErr := r.client.UpdatePipelineStage(ctx,
			plan.ObjectType.ValueString(), plan.PipelineID.ValueString(), out.ID,
			client.PipelineStageUpdate{DisplayOrder: &want})
		if reErr != nil {
			resp.Diagnostics.AddError("Failed to set pipeline stage display_order",
				fmt.Sprintf("Stage %q was created but HubSpot assigned display_order %d instead of "+
					"the requested %d, and re-asserting it failed: %s",
					out.ID, out.DisplayOrder, want, reErr.Error()))
			return
		}
		out = reordered
	}

	applyRemote(&plan, out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// findByLabel locates a stage on the planned pipeline whose label matches the
// plan. The stage's identity (object_type, pipeline_id) is fixed by the path,
// so a label match uniquely identifies it. Two callers: adopting the stage
// HubSpot refused to duplicate on a create conflict, and recovering the id of
// a stage whose create returned no body.
func (r *Resource) findByLabel(ctx context.Context, plan model) (*client.PipelineStage, error) {
	stages, err := r.client.ListPipelineStages(ctx,
		plan.ObjectType.ValueString(), plan.PipelineID.ValueString())
	if err != nil {
		return nil, fmt.Errorf("listing existing stages: %w", err)
	}
	want := plan.Label.ValueString()
	for i := range stages {
		if stages[i].Label == want {
			return &stages[i], nil
		}
	}
	return nil, fmt.Errorf("no stage labelled %q found on pipeline %q",
		want, plan.PipelineID.ValueString())
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	out, err := r.client.GetPipelineStage(ctx,
		state.ObjectType.ValueString(),
		state.PipelineID.ValueString(),
		state.StageID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read pipeline stage", err.Error())
		return
	}

	// Refuse to silently switch identity if the API hands back a different id.
	if out.ID != state.StageID.ValueString() {
		resp.Diagnostics.AddError(
			"Stage id diverged from state",
			fmt.Sprintf(
				"Recorded stage_id %q does not match HubSpot's returned id %q for pipeline %q on object_type %q. "+
					"Remove the resource from state and re-import with the correct id; do not let Terraform reconcile silently.",
				state.StageID.ValueString(), out.ID,
				state.PipelineID.ValueString(), state.ObjectType.ValueString(),
			),
		)
		return
	}

	applyRemote(&state, out)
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
	in := client.PipelineStageUpdate{
		Label:        &label,
		DisplayOrder: &order,
		Metadata:     buildMetadata(plan),
	}
	out, err := r.client.UpdatePipelineStage(ctx,
		plan.ObjectType.ValueString(),
		plan.PipelineID.ValueString(),
		plan.StageID.ValueString(), in)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update pipeline stage", err.Error())
		return
	}

	applyRemote(&plan, out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state model
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	kept, err := r.client.DeletePipelineStageUnlessLast(ctx,
		state.ObjectType.ValueString(),
		state.PipelineID.ValueString(),
		state.StageID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete pipeline stage", err.Error())
		return
	}
	if kept {
		resp.Diagnostics.AddWarning(
			"Last pipeline stage left in HubSpot",
			fmt.Sprintf(
				"Stage %q (%s) is the last stage of pipeline %q on %s. HubSpot does not allow a "+
					"pipeline without a stage, so the stage stays in HubSpot and is removed from the "+
					"state. A delete of the pipeline also deletes the stage. To keep the pipeline, "+
					"keep at least one hubspot_pipeline_stage for it.",
				state.Label.ValueString(), state.StageID.ValueString(),
				state.PipelineID.ValueString(), state.ObjectType.ValueString()),
		)
	}
}

func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf(
				"Expected exactly two \"/\" separators forming \"<object_type>/<pipeline_id>/<stage_id>\", "+
					"e.g. \"deals/12345678/87654321\". Got %q.",
				req.ID,
			),
		)
		return
	}

	objectType, pipelineID, stageID := parts[0], parts[1], parts[2]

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
	if !stageIDRegex.MatchString(stageID) {
		resp.Diagnostics.AddError(
			"Invalid stage_id in import ID",
			fmt.Sprintf(
				"stage_id %q must be 1-64 chars of letters, digits, underscores, or hyphens.",
				stageID,
			),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("object_type"), objectType)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("pipeline_id"), pipelineID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("stage_id"), stageID)...)
}

// buildMetadata serialises the typed metadata fields into the
// string-keyed map HubSpot expects.
//
// Emitting nothing for object types other than deals/tickets is load-bearing,
// not an omission: an empty map trips `json:"metadata,omitempty"` on
// PipelineStageUpdate, so the PATCH carries no metadata key and HubSpot leaves
// the stage's admin-owned OPEN/CLOSED status alone. Verified against a sandbox
// portal - a label-only PATCH left a stage that had been set
// CLOSED reporting {"isClosed": "true", "state": "CLOSED"}. Adding a "state"
// key here would hand Terraform the power to revert an admin's dropdown on
// every apply.
func buildMetadata(m model) map[string]string {
	meta := map[string]string{}
	switch m.ObjectType.ValueString() {
	case "deals":
		// FormatFloat with -1 precision picks the shortest exact representation,
		// so 0.5 stays "0.5" rather than "0.5000000000".
		meta["probability"] = strconv.FormatFloat(m.Probability.ValueFloat64(), 'f', -1, 64)
		meta["isClosed"] = strconv.FormatBool(m.IsClosed.ValueBool())
	case "tickets":
		meta["ticketState"] = m.TicketState.ValueString()
	}
	return meta
}

// applyRemote copies server-returned values into the model. Metadata keys
// vary by object_type; unknown keys are ignored so a future HubSpot addition
// doesn't break Read.
func applyRemote(m *model, out *client.PipelineStage) {
	m.StageID = types.StringValue(out.ID)
	m.ID = types.StringValue(
		m.ObjectType.ValueString() + "/" + m.PipelineID.ValueString() + "/" + out.ID)
	m.Label = types.StringValue(out.Label)
	m.DisplayOrder = types.Int64Value(out.DisplayOrder)
	m.Archived = types.BoolValue(out.Archived)

	// is_closed is Computed, so it MUST resolve to a known value after apply for
	// every object_type - leaving it unset leaves the planned-unknown value
	// unresolved, which OpenTofu rejects ("Provider returned invalid result
	// object after apply ... unknown value for is_closed"). It used to be
	// hardcoded to false for everything but deals; see remoteIsClosed for why
	// that was wrong.
	m.IsClosed = types.BoolValue(remoteIsClosed(m.ObjectType.ValueString(), out.Metadata))

	switch m.ObjectType.ValueString() {
	case "deals":
		if v, ok := out.Metadata["probability"]; ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				m.Probability = types.Float64Value(f)
			}
		}
	case "tickets":
		if v, ok := out.Metadata["ticketState"]; ok {
			m.TicketState = types.StringValue(v)
		}
	}
}

// closedStateKey names the OPEN/CLOSED metadata key a stage's object type
// carries, or "" for object types that have none.
//
// This is the key HubSpot's pipeline Configure tab edits as the per-stage
// STATUS dropdown. deals are the exception: they have no OPEN/CLOSED key and
// write isClosed directly.
func closedStateKey(objectType string) string {
	switch objectType {
	case "deals":
		return ""
	case "tickets":
		return "ticketState"
	default:
		// Standard objects addressed by ID ("0-<n>") and custom objects
		// ("2-<n>") use the shorter "state".
		return "state"
	}
}

// remoteIsClosed resolves the closed marker HubSpot reports for a stage.
//
// Every stage shape reports isClosed, but it is only the *writable* key for
// deals. On tickets it is derived from ticketState, and on standard/custom
// object types ("0-<n>" / "2-<n>") from state - both of which the HubSpot UI
// exposes as a per-stage Open/Closed dropdown, so an admin can close a stage
// the provider never wrote metadata for.
//
// Probed live on a sandbox portal, on a custom object pipeline:
//   - the whole portal's custom-object stages report {"isClosed": "false",
//     "state": "OPEN"} - so isClosed is populated off-deals, not absent as the
//     old hardcode assumed;
//   - PATCH {"metadata":{"state":"CLOSED"}} flips the read-back to
//     {"isClosed": "true", "state": "CLOSED"};
//   - PATCH {"metadata":{"isClosed":"true"}} alone is accepted with a "true"
//     echo and then silently discarded - the read-back is "false" again;
//   - PATCH {"metadata":{"isClosed":"false","state":"CLOSED"}} resolves to
//     closed, i.e. the canonical key wins outright.
//
// Hence the ordering below. The canonical key is preferred because a write
// echo carries the derived isClosed from *before* that write (the "CLOSED"
// PATCH above echoed "isClosed": "false" and only the subsequent GET showed
// "true"); trusting isClosed alone would record a stale bool on the Update
// path. Falling back to isClosed covers deals, which have no canonical key,
// and any object type whose payload omits one.
//
// Defaults to false when HubSpot reports neither, which is what a
// freshly-created stage is.
func remoteIsClosed(objectType string, meta map[string]string) bool {
	if key := closedStateKey(objectType); key != "" {
		if v, ok := meta[key]; ok {
			return strings.EqualFold(v, "CLOSED")
		}
	}
	if v, ok := meta["isClosed"]; ok {
		// HubSpot returns "true"/"false" as strings. ParseBool also accepts
		// "1"/"0" defensively.
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return false
}
