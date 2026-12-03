package pipelinestage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rsschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
)

// ---------------------------------------------------------------------------
// Validator unit tests
// ---------------------------------------------------------------------------

func runStringValidators(t *testing.T, vs []validator.String, in string) (errCount int, summary string) {
	t.Helper()
	req := validator.StringRequest{
		Path:        path.Root("test"),
		ConfigValue: types.StringValue(in),
	}
	for _, v := range vs {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), req, resp)
		if resp.Diagnostics.HasError() {
			errCount += resp.Diagnostics.ErrorsCount()
			if summary == "" {
				summary = resp.Diagnostics.Errors()[0].Summary() + ": " + resp.Diagnostics.Errors()[0].Detail()
			}
		}
	}
	return
}

func runInt64Validators(t *testing.T, vs []validator.Int64, in int64) int {
	t.Helper()
	req := validator.Int64Request{
		Path:        path.Root("test"),
		ConfigValue: types.Int64Value(in),
	}
	count := 0
	for _, v := range vs {
		resp := &validator.Int64Response{}
		v.ValidateInt64(context.Background(), req, resp)
		count += resp.Diagnostics.ErrorsCount()
	}
	return count
}

func TestValidate_ObjectType(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"deals", true},
		{"tickets", true},
		{"0-420", true},
		{"0-1", true},
		// Custom objects ("2-<digits>") carry pipelines and are accepted.
		{"2-12345", true},
		{"2-1", true},
		{"contacts", false},
		{"companies", false},
		{"", false},
		{"Deals", false},
		{"2-", false},
		{"2-abc", false},
	}
	vs := objectTypeValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, summary := runStringValidators(t, vs, tc.in)
			gotValid := errs == 0
			if gotValid != tc.valid {
				t.Fatalf("object_type=%q: expected valid=%v, got valid=%v (errs=%d, first=%q)",
					tc.in, tc.valid, gotValid, errs, summary)
			}
		})
	}
}

func TestValidate_Label(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"Closed Won", true},
		{"X", true},
		{"", false},
		{"   ", false},
		{strings.Repeat("L", 256), false},
	}
	vs := labelValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			gotValid := errs == 0
			if gotValid != tc.valid {
				t.Fatalf("label=%q: expected valid=%v, got valid=%v (errs=%d)",
					tc.in, tc.valid, gotValid, errs)
			}
		})
	}
}

func TestValidate_DisplayOrder(t *testing.T) {
	cases := []struct {
		in    int64
		valid bool
	}{
		{0, true},
		{1, true},
		{100, true},
		{-1, false},
	}
	vs := displayOrderValidators()
	for _, tc := range cases {
		errs := runInt64Validators(t, vs, tc.in)
		gotValid := errs == 0
		if gotValid != tc.valid {
			t.Fatalf("display_order=%d: expected valid=%v, got valid=%v (errs=%d)",
				tc.in, tc.valid, gotValid, errs)
		}
	}
}

func TestValidate_TicketState(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"OPEN", true},
		{"CLOSED", true},
		{"open", false},
		{"PENDING", false},
		{"", false},
	}
	vs := ticketStateValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			gotValid := errs == 0
			if gotValid != tc.valid {
				t.Fatalf("ticket_state=%q: expected valid=%v, got valid=%v (errs=%d)",
					tc.in, tc.valid, gotValid, errs)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Schema shape
// ---------------------------------------------------------------------------

func TestSchema_Shape(t *testing.T) {
	r := &Resource{}
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema produced diagnostics: %v", resp.Diagnostics)
	}

	get := func(name string) rsschema.Attribute {
		a, ok := resp.Schema.Attributes[name]
		if !ok {
			t.Fatalf("missing attribute %q", name)
		}
		return a
	}

	if a, ok := get("object_type").(rsschema.StringAttribute); !ok {
		t.Fatalf("object_type wrong type")
	} else {
		if !a.Required {
			t.Errorf("object_type should be Required")
		}
		if len(a.PlanModifiers) == 0 {
			t.Errorf("object_type should carry RequiresReplace")
		}
	}
	if a, ok := get("pipeline_id").(rsschema.StringAttribute); !ok || !a.Required {
		t.Errorf("pipeline_id must be Required string")
	} else if len(a.PlanModifiers) == 0 {
		t.Errorf("pipeline_id should carry RequiresReplace")
	}
	if a, ok := get("stage_id").(rsschema.StringAttribute); !ok || !a.Computed {
		t.Errorf("stage_id must be Computed string")
	}
	if a, ok := get("label").(rsschema.StringAttribute); !ok || !a.Required {
		t.Errorf("label must be Required string")
	}
	if a, ok := get("probability").(rsschema.Float64Attribute); !ok || !a.Optional {
		t.Errorf("probability must be Optional float64")
	}
	if a, ok := get("is_closed").(rsschema.BoolAttribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("is_closed must be Optional+Computed bool")
	}
	if a, ok := get("ticket_state").(rsschema.StringAttribute); !ok || !a.Optional {
		t.Errorf("ticket_state must be Optional string")
	}
	if a, ok := get("archived").(rsschema.BoolAttribute); !ok || !a.Computed {
		t.Errorf("archived must be Computed bool")
	}
	if a, ok := get("id").(rsschema.StringAttribute); !ok || !a.Computed {
		t.Errorf("id must be Computed string")
	}
}

// ---------------------------------------------------------------------------
// ValidateConfig - object_type-dependent metadata rules
// ---------------------------------------------------------------------------

func runValidateConfig(t *testing.T, m model) []string {
	t.Helper()
	sr := schemaResponse(t)
	// tfsdk.Config has no Set helper; build a Plan (which does), then reuse
	// its Raw value to assemble the Config.
	plan := buildPlan(t, sr, m)
	cfg := tfsdk.Config{Schema: sr.Schema, Raw: plan.Raw}
	r := &Resource{}
	resp := &resource.ValidateConfigResponse{}
	r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: cfg}, resp)
	out := []string{}
	for _, e := range resp.Diagnostics.Errors() {
		out = append(out, e.Summary())
	}
	return out
}

func TestValidateConfig_Deals(t *testing.T) {
	// probability is required.
	errs := runValidateConfig(t, model{
		ObjectType: types.StringValue("deals"),
		Label:      types.StringValue("Closed Won"),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "probability is required") {
		t.Errorf("expected single probability-required error, got %v", errs)
	}

	// ticket_state forbidden.
	errs = runValidateConfig(t, model{
		ObjectType:  types.StringValue("deals"),
		Label:       types.StringValue("X"),
		Probability: types.Float64Value(0.5),
		TicketState: types.StringValue("OPEN"),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "ticket_state is only valid for tickets") {
		t.Errorf("expected ticket_state-forbidden error, got %v", errs)
	}

	// Valid deals stage produces no errors.
	errs = runValidateConfig(t, model{
		ObjectType:  types.StringValue("deals"),
		Label:       types.StringValue("X"),
		Probability: types.Float64Value(0.5),
		IsClosed:    types.BoolValue(false),
	})
	if len(errs) != 0 {
		t.Errorf("expected no errors for valid deals config, got %v", errs)
	}
}

func TestValidateConfig_Tickets(t *testing.T) {
	// ticket_state required.
	errs := runValidateConfig(t, model{
		ObjectType: types.StringValue("tickets"),
		Label:      types.StringValue("Open"),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "ticket_state is required") {
		t.Errorf("expected single ticket_state-required error, got %v", errs)
	}

	// probability forbidden.
	errs = runValidateConfig(t, model{
		ObjectType:  types.StringValue("tickets"),
		Label:       types.StringValue("X"),
		TicketState: types.StringValue("OPEN"),
		Probability: types.Float64Value(0.5),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "probability is only valid for deals") {
		t.Errorf("expected probability-forbidden error, got %v", errs)
	}

	// is_closed forbidden for tickets.
	errs = runValidateConfig(t, model{
		ObjectType:  types.StringValue("tickets"),
		Label:       types.StringValue("X"),
		TicketState: types.StringValue("OPEN"),
		IsClosed:    types.BoolValue(true),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "is_closed is only valid for deals") {
		t.Errorf("expected is_closed-forbidden error, got %v", errs)
	}

	// Valid tickets stage produces no errors.
	errs = runValidateConfig(t, model{
		ObjectType:  types.StringValue("tickets"),
		Label:       types.StringValue("X"),
		TicketState: types.StringValue("CLOSED"),
	})
	if len(errs) != 0 {
		t.Errorf("expected no errors for valid tickets config, got %v", errs)
	}
}

func TestValidateConfig_StandardObject(t *testing.T) {
	// A standard-object stage (e.g. Listings "0-420") carries no
	// object-type-specific metadata: probability and ticket_state must be unset.

	// probability forbidden.
	errs := runValidateConfig(t, model{
		ObjectType:  types.StringValue("0-420"),
		Label:       types.StringValue("X"),
		Probability: types.Float64Value(0.5),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "probability is only valid for deals") {
		t.Errorf("expected probability-forbidden error, got %v", errs)
	}

	// ticket_state forbidden.
	errs = runValidateConfig(t, model{
		ObjectType:  types.StringValue("0-420"),
		Label:       types.StringValue("X"),
		TicketState: types.StringValue("OPEN"),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "ticket_state is only valid for tickets") {
		t.Errorf("expected ticket_state-forbidden error, got %v", errs)
	}

	// Valid standard-object stage (no metadata) produces no errors.
	errs = runValidateConfig(t, model{
		ObjectType: types.StringValue("0-420"),
		Label:      types.StringValue("X"),
	})
	if len(errs) != 0 {
		t.Errorf("expected no errors for valid standard-object config, got %v", errs)
	}
}

func TestValidateConfig_CustomObject(t *testing.T) {
	// A custom-object stage ("2-<digits>") follows the same rule as other
	// non-deal/ticket objects: no object-type-specific metadata.

	// probability forbidden.
	errs := runValidateConfig(t, model{
		ObjectType:  types.StringValue("2-12345"),
		Label:       types.StringValue("X"),
		Probability: types.Float64Value(0.5),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "probability is only valid for deals") {
		t.Errorf("expected probability-forbidden error, got %v", errs)
	}

	// is_closed forbidden.
	errs = runValidateConfig(t, model{
		ObjectType: types.StringValue("2-12345"),
		Label:      types.StringValue("X"),
		IsClosed:   types.BoolValue(true),
	})
	if len(errs) != 1 || !strings.Contains(errs[0], "is_closed is only valid for deals") {
		t.Errorf("expected is_closed-forbidden error, got %v", errs)
	}

	// Valid custom-object stage (no metadata) produces no errors.
	errs = runValidateConfig(t, model{
		ObjectType: types.StringValue("2-12345"),
		Label:      types.StringValue("X"),
	})
	if len(errs) != 0 {
		t.Errorf("expected no errors for valid custom-object config, got %v", errs)
	}
}

// ---------------------------------------------------------------------------
// ImportState
// ---------------------------------------------------------------------------

func newImportResp(t *testing.T) *resource.ImportStateResponse {
	t.Helper()
	sresp := schemaResponse(t)
	return &resource.ImportStateResponse{
		State: tfsdk.State{
			Schema: sresp.Schema,
			Raw:    tftypes.NewValue(sresp.Schema.Type().TerraformType(context.Background()), nil),
		},
	}
}

func TestImportState_Valid(t *testing.T) {
	cases := []struct {
		id             string
		wantObject     string
		wantPipelineID string
		wantStageID    string
	}{
		{"deals/default/100", "deals", "default", "100"},
		{"deals/12345678/87654321", "deals", "12345678", "87654321"},
		{"tickets/abc-1/stg_A", "tickets", "abc-1", "stg_A"},
		{"0-420/default/100", "0-420", "default", "100"},
		{"2-12345/default/100", "2-12345", "default", "100"},
	}
	r := &Resource{}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			resp := newImportResp(t)
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: tc.id}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			var got struct {
				ObjectType types.String `tfsdk:"object_type"`
				PipelineID types.String `tfsdk:"pipeline_id"`
				StageID    types.String `tfsdk:"stage_id"`
			}
			_ = resp.State.GetAttribute(context.Background(), path.Root("object_type"), &got.ObjectType)
			_ = resp.State.GetAttribute(context.Background(), path.Root("pipeline_id"), &got.PipelineID)
			_ = resp.State.GetAttribute(context.Background(), path.Root("stage_id"), &got.StageID)
			if got.ObjectType.ValueString() != tc.wantObject {
				t.Errorf("object_type=%q, want %q", got.ObjectType.ValueString(), tc.wantObject)
			}
			if got.PipelineID.ValueString() != tc.wantPipelineID {
				t.Errorf("pipeline_id=%q, want %q", got.PipelineID.ValueString(), tc.wantPipelineID)
			}
			if got.StageID.ValueString() != tc.wantStageID {
				t.Errorf("stage_id=%q, want %q", got.StageID.ValueString(), tc.wantStageID)
			}
		})
	}
}

func TestImportState_Invalid(t *testing.T) {
	cases := []struct {
		id        string
		wantSubst string
	}{
		{"", "Expected exactly two"},
		{"deals", "Expected exactly two"},
		{"deals/foo", "Expected exactly two"},
		{"deals/foo/", "Expected exactly two"},
		{"deals//100", "Expected exactly two"},
		{"deals/foo/bar/baz", "Expected exactly two"},
		{"contacts/abc/100", "Invalid object_type"},
		{"deals/has space/100", "Invalid pipeline_id"},
		{"deals/abc/has space", "Invalid stage_id"},
		{"deals/" + strings.Repeat("a", 65) + "/100", "Invalid pipeline_id"},
		{"deals/abc/" + strings.Repeat("a", 65), "Invalid stage_id"},
	}
	r := &Resource{}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			resp := newImportResp(t)
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: tc.id}, resp)
			if !resp.Diagnostics.HasError() {
				t.Fatalf("expected error diagnostic for id=%q", tc.id)
			}
			d := resp.Diagnostics.Errors()[0]
			combined := d.Summary() + " " + d.Detail()
			if !strings.Contains(combined, tc.wantSubst) {
				t.Errorf("diagnostic does not mention %q: got %q", tc.wantSubst, combined)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Metadata round-trip
// ---------------------------------------------------------------------------

func TestBuildMetadata_Deals(t *testing.T) {
	got := buildMetadata(model{
		ObjectType:  types.StringValue("deals"),
		Probability: types.Float64Value(0.5),
		IsClosed:    types.BoolValue(true),
	})
	if got["probability"] != "0.5" {
		t.Errorf("probability=%q, want 0.5", got["probability"])
	}
	if got["isClosed"] != "true" {
		t.Errorf("isClosed=%q, want true", got["isClosed"])
	}
	if _, ok := got["ticketState"]; ok {
		t.Errorf("deals metadata should not include ticketState")
	}
}

func TestBuildMetadata_DealsShortFloat(t *testing.T) {
	// 1.0 should serialise as the shortest exact form, not a long padded string.
	got := buildMetadata(model{
		ObjectType:  types.StringValue("deals"),
		Probability: types.Float64Value(1.0),
		IsClosed:    types.BoolValue(true),
	})
	if got["probability"] != "1" {
		t.Errorf("probability for 1.0 should be %q, got %q", "1", got["probability"])
	}
}

func TestBuildMetadata_Tickets(t *testing.T) {
	got := buildMetadata(model{
		ObjectType:  types.StringValue("tickets"),
		TicketState: types.StringValue("OPEN"),
	})
	if got["ticketState"] != "OPEN" {
		t.Errorf("ticketState=%q, want OPEN", got["ticketState"])
	}
	if _, ok := got["probability"]; ok {
		t.Errorf("tickets metadata should not include probability")
	}
}

func TestApplyRemote_Deals(t *testing.T) {
	m := model{
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("p1"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID:           "s1",
		Label:        "Closed Won",
		DisplayOrder: 3,
		Archived:     true,
		Metadata: map[string]string{
			"probability": "0.75",
			"isClosed":    "true",
		},
	})
	if m.StageID.ValueString() != "s1" {
		t.Errorf("StageID=%q", m.StageID.ValueString())
	}
	if m.ID.ValueString() != "deals/p1/s1" {
		t.Errorf("ID=%q, want deals/p1/s1", m.ID.ValueString())
	}
	if m.Probability.ValueFloat64() != 0.75 {
		t.Errorf("Probability=%v, want 0.75", m.Probability.ValueFloat64())
	}
	if !m.IsClosed.ValueBool() {
		t.Errorf("IsClosed should be true")
	}
	if !m.Archived.ValueBool() {
		t.Errorf("Archived should be true")
	}
}

func TestApplyRemote_DealsDefaultsIsClosed(t *testing.T) {
	// HubSpot may omit isClosed entirely; we default to false rather than
	// leaving it Null, which would otherwise produce plan churn.
	m := model{
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("p1"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "s1", Label: "x", Metadata: map[string]string{"probability": "0.1"},
	})
	if m.IsClosed.IsNull() || m.IsClosed.ValueBool() {
		t.Errorf("IsClosed should default to false, got %v (null=%v)", m.IsClosed, m.IsClosed.IsNull())
	}
}

// ---------------------------------------------------------------------------
// Closed-marker read-back.
//
// applyRemote used to hardcode is_closed=false for everything but deals, on
// the assumption that HubSpot "only returns isClosed metadata for deals
// stages". Probing a sandbox portal disproved that: every stage
// of both project ("2-1000001") pipelines reports
// {"isClosed": "false", "state": "OPEN"}, and the tickets pipeline's "Resolved"
// stage reports {"ticketState": "CLOSED", "isClosed": "true"}. The status is
// admin-settable from the pipeline Configure tab, so the hardcode left state
// asserting is_closed=false against a portal that said otherwise, forever.
//
// The same probe established which key is authoritative: PATCHing
// {"state":"CLOSED"} flips isClosed to "true", while PATCHing
// {"isClosed":"true"} alone is echoed back as "true" and then silently
// discarded. So state/ticketState are canonical and isClosed is derived.
// ---------------------------------------------------------------------------

func TestApplyRemote_CustomObjectClosedState(t *testing.T) {
	// The live shape of a closed "2-<n>" stage - e.g. project "Churned"
	// once an admin flips its STATUS dropdown to Closed.
	m := model{
		ObjectType: types.StringValue("2-1000001"),
		PipelineID: types.StringValue("1001"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "2001", Label: "Churned", DisplayOrder: 5,
		Metadata: map[string]string{"isClosed": "true", "state": "CLOSED"},
	})
	if m.IsClosed.IsUnknown() || m.IsClosed.IsNull() {
		t.Fatalf("is_closed must resolve to a known value, got %v", m.IsClosed)
	}
	if !m.IsClosed.ValueBool() {
		t.Errorf("is_closed should be true for a CLOSED custom-object stage")
	}
	// ticket_state is Optional-only: populating it off-tickets would diff
	// against a config that ValidateConfig forces to be null.
	if !m.TicketState.IsNull() {
		t.Errorf("ticket_state must stay null for a custom object, got %v", m.TicketState)
	}
	if !m.Probability.IsNull() {
		t.Errorf("probability must stay null for a custom object, got %v", m.Probability)
	}
}

func TestApplyRemote_CustomObjectOpenState(t *testing.T) {
	// The shape every project stage ships as today.
	m := model{
		ObjectType: types.StringValue("2-1000001"),
		PipelineID: types.StringValue("1002"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "2002", Label: "Complete", DisplayOrder: 5,
		Metadata: map[string]string{"isClosed": "false", "state": "OPEN"},
	})
	if m.IsClosed.IsUnknown() || m.IsClosed.IsNull() {
		t.Fatalf("is_closed must resolve to a known value, got %v", m.IsClosed)
	}
	if m.IsClosed.ValueBool() {
		t.Errorf("is_closed should be false for an OPEN custom-object stage")
	}
}

func TestApplyRemote_CanonicalKeyBeatsStaleIsClosed(t *testing.T) {
	// Exactly what a write echo looks like: HubSpot answers the PATCH that set
	// state=CLOSED with the isClosed from *before* the write. Trusting isClosed
	// would record a stale false; the canonical key must win.
	m := model{
		ObjectType: types.StringValue("2-1000001"),
		PipelineID: types.StringValue("1001"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "2001", Label: "Churned",
		Metadata: map[string]string{"isClosed": "false", "state": "CLOSED"},
	})
	if !m.IsClosed.ValueBool() {
		t.Errorf("state=CLOSED must win over a stale isClosed=false echo")
	}
}

func TestApplyRemote_CustomObjectNoMetadata(t *testing.T) {
	// A create echo can carry no metadata at all. is_closed is Computed, so it
	// still has to land on a known value or the apply fails with "Provider
	// returned invalid result object after apply".
	m := model{
		ObjectType: types.StringValue("2-1000001"),
		PipelineID: types.StringValue("1001"),
	}
	applyRemote(&m, &client.PipelineStage{ID: "s1", Label: "New stage"})
	if m.IsClosed.IsUnknown() || m.IsClosed.IsNull() {
		t.Fatalf("is_closed must be known even with no metadata, got %v", m.IsClosed)
	}
	if m.IsClosed.ValueBool() {
		t.Errorf("is_closed should default to false when HubSpot reports no marker")
	}
}

func TestApplyRemote_StandardObjectClosedState(t *testing.T) {
	// "0-<n>" object types take the same "state" key as custom objects.
	m := model{
		ObjectType: types.StringValue("0-420"),
		PipelineID: types.StringValue("p1"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "s1", Label: "Sold",
		Metadata: map[string]string{"isClosed": "true", "state": "CLOSED"},
	})
	if !m.IsClosed.ValueBool() {
		t.Errorf("is_closed should be true for a CLOSED standard-object stage")
	}
}

func TestApplyRemote_TicketsClosedSetsIsClosed(t *testing.T) {
	// sandbox tickets "Resolved". The old hardcode recorded false here too.
	m := model{
		ObjectType: types.StringValue("tickets"),
		PipelineID: types.StringValue("1003"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "s4", Label: "Resolved",
		Metadata: map[string]string{"ticketState": "CLOSED", "isClosed": "true"},
	})
	if !m.IsClosed.ValueBool() {
		t.Errorf("is_closed should be true for a CLOSED ticket stage")
	}
	if m.TicketState.ValueString() != "CLOSED" {
		t.Errorf("TicketState=%q, want CLOSED", m.TicketState.ValueString())
	}
}

func TestRemoteIsClosed_KeyPrecedence(t *testing.T) {
	cases := []struct {
		name       string
		objectType string
		meta       map[string]string
		want       bool
	}{
		// deals have no OPEN/CLOSED key; isClosed is the canonical one.
		{"deals closed", "deals", map[string]string{"isClosed": "true", "probability": "1.0"}, true},
		{"deals open", "deals", map[string]string{"isClosed": "false", "probability": "0.1"}, false},
		{"deals missing", "deals", map[string]string{"probability": "0.1"}, false},
		// A stray "state" on deals must not be consulted.
		{"deals ignores state", "deals", map[string]string{"isClosed": "false", "state": "CLOSED"}, false},
		{"deals numeric bool", "deals", map[string]string{"isClosed": "1"}, true},

		{"tickets closed", "tickets", map[string]string{"ticketState": "CLOSED", "isClosed": "true"}, true},
		{"tickets open", "tickets", map[string]string{"ticketState": "OPEN", "isClosed": "false"}, false},
		{"tickets stale echo", "tickets", map[string]string{"ticketState": "CLOSED", "isClosed": "false"}, true},
		{"tickets falls back", "tickets", map[string]string{"isClosed": "true"}, true},

		{"custom closed", "2-1000001", map[string]string{"state": "CLOSED", "isClosed": "true"}, true},
		{"custom open", "2-1000001", map[string]string{"state": "OPEN", "isClosed": "false"}, false},
		{"custom stale echo", "2-1000001", map[string]string{"state": "CLOSED", "isClosed": "false"}, true},
		{"custom falls back", "2-1000001", map[string]string{"isClosed": "true"}, true},
		{"custom empty", "2-1000001", map[string]string{}, false},
		{"custom nil", "2-1000001", nil, false},
		// Defensive: HubSpot is consistent about casing, but a bare compare
		// would silently read a lowercase value as open.
		{"custom lowercase", "2-1000001", map[string]string{"state": "closed"}, true},
		// An unrecognised state is not closed.
		{"custom unknown state", "2-1000001", map[string]string{"state": "ARCHIVED"}, false},

		{"standard closed", "0-420", map[string]string{"state": "CLOSED"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := remoteIsClosed(tc.objectType, tc.meta); got != tc.want {
				t.Errorf("remoteIsClosed(%q, %v)=%v, want %v",
					tc.objectType, tc.meta, got, tc.want)
			}
		})
	}
}

func TestApplyRemote_Tickets(t *testing.T) {
	m := model{
		ObjectType: types.StringValue("tickets"),
		PipelineID: types.StringValue("p1"),
	}
	applyRemote(&m, &client.PipelineStage{
		ID: "s2", Label: "Open", Metadata: map[string]string{"ticketState": "OPEN"},
	})
	if m.TicketState.ValueString() != "OPEN" {
		t.Errorf("TicketState=%q, want OPEN", m.TicketState.ValueString())
	}
	if !m.Probability.IsNull() {
		t.Errorf("Probability should remain null for tickets, got %v", m.Probability)
	}
}

// ---------------------------------------------------------------------------
// Lifecycle test - Create / Read / Update / Delete against a fake HubSpot.
// ---------------------------------------------------------------------------

type fakeHubSpot struct {
	t          *testing.T
	stages     map[string]client.PipelineStage // key = objType+"/"+pipeID+"/"+stageID
	requestLog []string
	nextID     int
	// createEcho selects how faithfully POST echoes the stage it just stored.
	// "" is the well-behaved case; "empty" reproduces what a production portal
	// returned. The stage is stored correctly either
	// way - only the echo is degraded.
	createEcho string // "" = full | "empty" = no body
	// dropOnCreate discards the stage immediately after storing it, so an
	// empty-echo recovery has nothing to find. Stands in for any reason the
	// label lookup could come up empty.
	dropOnCreate bool
}

func newFakeHubSpot(t *testing.T) (*fakeHubSpot, *httptest.Server) {
	t.Helper()
	f := &fakeHubSpot{t: t, stages: make(map[string]client.PipelineStage), nextID: 9000}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

// key shape: /crm/pipelines/2026-03/{objType}/{pipelineID}/stages[/{stageID}]
func (f *fakeHubSpot) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.requestLog = append(f.requestLog, r.Method+" "+r.URL.Path+" "+string(body))

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// expected: crm pipelines 2026-03 {objType} {pipelineID} stages [stageID]
	if len(parts) < 6 || parts[0] != "crm" || parts[1] != "pipelines" ||
		parts[2] != "2026-03" || parts[5] != "stages" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	objType, pipeID := parts[3], parts[4]
	keyPrefix := objType + "/" + pipeID + "/"

	switch r.Method {
	case "POST":
		var in client.PipelineStageCreate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Mirror HubSpot's metadata requirements.
		switch objType {
		case "deals":
			if _, ok := in.Metadata["probability"]; !ok {
				http.Error(w, `{"message":"probability cannot be null"}`, http.StatusBadRequest)
				return
			}
		case "tickets":
			if _, ok := in.Metadata["ticketState"]; !ok {
				http.Error(w, `{"message":"ticketState cannot be null"}`, http.StatusBadRequest)
				return
			}
		}
		// Mirror HubSpot's duplicate-label rejection: a 400 whose message says
		// the stage already exists (this is what adopt-on-create keys off).
		for key, s := range f.stages {
			if strings.HasPrefix(key, keyPrefix) && s.Label == in.Label {
				http.Error(w, fmt.Sprintf(
					`{"message":"Stage with label %s in pipeline %s already exists"}`, in.Label, pipeID),
					http.StatusBadRequest)
				return
			}
		}
		id := fmt.Sprintf("%d", f.nextID)
		f.nextID++
		s := client.PipelineStage{
			ID:           id,
			Label:        in.Label,
			DisplayOrder: in.DisplayOrder,
			Metadata:     in.Metadata,
		}
		f.stages[keyPrefix+id] = s
		if f.dropOnCreate {
			delete(f.stages, keyPrefix+id)
		}
		w.Header().Set("Content-Type", "application/json")
		if f.createEcho == "empty" {
			// 201 with no body at all: json.Unmarshal is skipped and the
			// client hands back a zero-valued struct.
			w.WriteHeader(http.StatusCreated)
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	case "GET":
		if len(parts) < 7 {
			// List: GET .../stages with no stage id. Return every stage on this
			// pipeline (used by adopt-on-create).
			var results []client.PipelineStage
			for key, s := range f.stages {
				if strings.HasPrefix(key, keyPrefix) {
					results = append(results, s)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
			return
		}
		id := parts[6]
		s, ok := f.stages[keyPrefix+id]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(s)
	case "PATCH":
		if len(parts) < 7 {
			http.Error(w, "missing stage id", http.StatusNotFound)
			return
		}
		id := parts[6]
		s, ok := f.stages[keyPrefix+id]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		var in client.PipelineStageUpdate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Label != nil {
			s.Label = *in.Label
		}
		if in.DisplayOrder != nil {
			s.DisplayOrder = *in.DisplayOrder
		}
		if in.Metadata != nil {
			s.Metadata = in.Metadata
		}
		f.stages[keyPrefix+id] = s
		_ = json.NewEncoder(w).Encode(s)
	case "DELETE":
		if len(parts) < 7 {
			http.Error(w, "missing stage id", http.StatusNotFound)
			return
		}
		id := parts[6]
		// Mirror HubSpot: a pipeline must keep at least one stage.
		onPipeline := 0
		for key := range f.stages {
			if strings.HasPrefix(key, keyPrefix) {
				onPipeline++
			}
		}
		if _, ok := f.stages[keyPrefix+id]; ok && onPipeline == 1 {
			http.Error(w, `{"message":"Pipeline must have at least one stage"}`, http.StatusBadRequest)
			return
		}
		delete(f.stages, keyPrefix+id)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func newTestClient(srv *httptest.Server) *client.Client {
	return client.New(client.Config{
		AccessToken: "test-token",
		BaseURL:     srv.URL,
	})
}

func schemaResponse(t *testing.T) *resource.SchemaResponse {
	t.Helper()
	r := &Resource{}
	resp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp
}

func buildPlan(t *testing.T, sr *resource.SchemaResponse, m model) tfsdk.Plan {
	t.Helper()
	ctx := context.Background()
	plan := tfsdk.Plan{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := plan.Set(ctx, &m); diags.HasError() {
		t.Fatalf("buildPlan.Set: %v", diags)
	}
	return plan
}

func buildState(t *testing.T, sr *resource.SchemaResponse, m model) tfsdk.State {
	t.Helper()
	ctx := context.Background()
	s := tfsdk.State{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := s.Set(ctx, &m); diags.HasError() {
		t.Fatalf("buildState.Set: %v", diags)
	}
	return s
}

func TestLifecycle_Deals_CRUD(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("deals"),
		PipelineID:   types.StringValue("p1"),
		Label:        types.StringValue("Qualified"),
		DisplayOrder: types.Int64Value(1),
		Probability:  types.Float64Value(0.25),
		IsClosed:     types.BoolValue(false),
	})
	createResp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	if diags := createResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.StageID.ValueString() == "" {
		t.Fatalf("StageID empty after create")
	}
	wantID := "deals/p1/" + state.StageID.ValueString()
	if state.ID.ValueString() != wantID {
		t.Errorf("ID=%q, want %q", state.ID.ValueString(), wantID)
	}
	if state.Probability.ValueFloat64() != 0.25 {
		t.Errorf("Probability=%v, want 0.25", state.Probability.ValueFloat64())
	}

	// Read.
	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	// Update label, display_order, probability, is_closed.
	updPlan := buildPlan(t, sr, model{
		ID:           state.ID,
		ObjectType:   types.StringValue("deals"),
		PipelineID:   types.StringValue("p1"),
		StageID:      state.StageID,
		Label:        types.StringValue("Closed Won"),
		DisplayOrder: types.Int64Value(9),
		Probability:  types.Float64Value(1.0),
		IsClosed:     types.BoolValue(true),
	})
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var updated model
	_ = updResp.State.Get(ctx, &updated)
	if updated.Label.ValueString() != "Closed Won" {
		t.Errorf("Label=%q, want Closed Won", updated.Label.ValueString())
	}
	if !updated.IsClosed.ValueBool() {
		t.Errorf("IsClosed should be true after update")
	}
	if updated.Probability.ValueFloat64() != 1.0 {
		t.Errorf("Probability=%v, want 1.0", updated.Probability.ValueFloat64())
	}

	// Delete.
	delResp := &resource.DeleteResponse{State: updResp.State}
	r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", delResp.Diagnostics)
	}
}

// A destroy of a pipeline and all of its stages deletes the stages first.
// HubSpot refuses to delete the last one, so Delete keeps it with a warning
// and the pipeline delete removes it. Found by the acceptance test, whose
// destroy failed with "Pipeline must have at least one stage".
func TestDelete_KeepsLastStageOfPipeline(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	stage := func(id, label string, order int64) model {
		return model{
			ID:           types.StringValue("deals/p9/" + id),
			ObjectType:   types.StringValue("deals"),
			PipelineID:   types.StringValue("p9"),
			StageID:      types.StringValue(id),
			Label:        types.StringValue(label),
			DisplayOrder: types.Int64Value(order),
			Probability:  types.Float64Value(0.1),
			IsClosed:     types.BoolValue(false),
			Archived:     types.BoolValue(false),
		}
	}
	f.stages["deals/p9/1"] = client.PipelineStage{ID: "1", Label: "New", Metadata: map[string]string{"probability": "0.1"}}
	f.stages["deals/p9/2"] = client.PipelineStage{ID: "2", Label: "Won", DisplayOrder: 1, Metadata: map[string]string{"probability": "1.0"}}

	first := buildState(t, sr, stage("1", "New", 0))
	firstResp := &resource.DeleteResponse{State: first}
	r.Delete(ctx, resource.DeleteRequest{State: first}, firstResp)
	if firstResp.Diagnostics.HasError() || firstResp.Diagnostics.WarningsCount() != 0 {
		t.Fatalf("delete of the first stage: %v", firstResp.Diagnostics)
	}
	if _, ok := f.stages["deals/p9/1"]; ok {
		t.Fatal("the first stage was not deleted")
	}

	last := buildState(t, sr, stage("2", "Won", 1))
	lastResp := &resource.DeleteResponse{State: last}
	r.Delete(ctx, resource.DeleteRequest{State: last}, lastResp)
	if lastResp.Diagnostics.HasError() {
		t.Fatalf("delete of the last stage: %v", lastResp.Diagnostics)
	}
	if lastResp.Diagnostics.WarningsCount() != 1 {
		t.Errorf("want one warning for the kept stage, got %v", lastResp.Diagnostics)
	}
	if _, ok := f.stages["deals/p9/2"]; !ok {
		t.Error("the last stage was deleted; HubSpot refuses that")
	}
	for _, req := range f.requestLog {
		if strings.HasPrefix(req, "DELETE ") && strings.Contains(req, "/stages/2") {
			t.Errorf("sent a DELETE for the last stage: %s", req)
		}
	}
}

func TestLifecycle_Tickets_CRUD(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("tickets"),
		PipelineID:   types.StringValue("tp1"),
		Label:        types.StringValue("Triaged"),
		DisplayOrder: types.Int64Value(2),
		TicketState:  types.StringValue("OPEN"),
	})
	createResp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	_ = createResp.State.Get(ctx, &state)
	if state.TicketState.ValueString() != "OPEN" {
		t.Errorf("TicketState=%q, want OPEN", state.TicketState.ValueString())
	}

	// Update ticket_state to CLOSED.
	updPlan := buildPlan(t, sr, model{
		ID:           state.ID,
		ObjectType:   types.StringValue("tickets"),
		PipelineID:   types.StringValue("tp1"),
		StageID:      state.StageID,
		Label:        types.StringValue("Resolved"),
		DisplayOrder: types.Int64Value(3),
		TicketState:  types.StringValue("CLOSED"),
	})
	updResp := &resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: createResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var updated model
	_ = updResp.State.Get(ctx, &updated)
	if updated.TicketState.ValueString() != "CLOSED" {
		t.Errorf("TicketState=%q, want CLOSED", updated.TicketState.ValueString())
	}
}

func TestRead_NotFound_RemovesFromState(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	st := buildState(t, sr, model{
		ID:         types.StringValue("deals/p1/9999"),
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("p1"),
		StageID:    types.StringValue("9999"),
		Label:      types.StringValue("X"),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("expected no error, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("expected state cleared after 404")
	}
}

func TestRead_DetectsStageIDDrift(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Stored at deals/p1/100 but the server returns a different id field.
	f.stages["deals/p1/100"] = client.PipelineStage{
		ID: "100-renamed", Label: "X",
		Metadata: map[string]string{"probability": "0.5"},
	}
	st := buildState(t, sr, model{
		ID:         types.StringValue("deals/p1/100"),
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("p1"),
		StageID:    types.StringValue("100"),
		Label:      types.StringValue("X"),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic for id drift, got none")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "diverged") {
		t.Errorf("expected divergence summary, got %q", resp.Diagnostics.Errors()[0].Summary())
	}
}

func TestCreate_DealsSendsProbabilityAndIsClosed(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:  types.StringValue("deals"),
		PipelineID:  types.StringValue("p1"),
		Label:       types.StringValue("Qualified"),
		Probability: types.Float64Value(0.6),
		IsClosed:    types.BoolValue(false),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var found bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") {
			found = true
			if !strings.Contains(entry, `"probability":"0.6"`) {
				t.Errorf("POST body missing probability=0.6: %s", entry)
			}
			if !strings.Contains(entry, `"isClosed":"false"`) {
				t.Errorf("POST body missing isClosed=false: %s", entry)
			}
		}
	}
	if !found {
		t.Errorf("expected a POST request; got log=%v", f.requestLog)
	}
}

func TestCreate_AdoptsExistingStageOnLabelConflict(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Simulate an orphan: a stage labelled "Initiated" already exists on the
	// pipeline (created by a prior partial apply) but is absent from state.
	f.stages["tickets/tp1/7777"] = client.PipelineStage{
		ID: "7777", Label: "Initiated", DisplayOrder: 1,
		Metadata: map[string]string{"ticketState": "OPEN"},
	}

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("tickets"),
		PipelineID:   types.StringValue("tp1"),
		Label:        types.StringValue("Initiated"),
		DisplayOrder: types.Int64Value(1),
		TicketState:  types.StringValue("OPEN"),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create should adopt, not error: %v", resp.Diagnostics)
	}
	if resp.Diagnostics.WarningsCount() == 0 {
		t.Errorf("expected an adoption warning")
	}
	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.StageID.ValueString() != "7777" {
		t.Errorf("expected adopted stage_id 7777, got %q", state.StageID.ValueString())
	}
	if state.ID.ValueString() != "tickets/tp1/7777" {
		t.Errorf("ID=%q, want tickets/tp1/7777", state.ID.ValueString())
	}
}

func TestCreate_AdoptReconcilesDivergentMetadata(t *testing.T) {
	// Regression: on an align-to-live apply the pre-existing stage is adopted by
	// label but its live ticket_state / display_order differ from config. The
	// adopt path must PATCH the stage to the plan; recording the live values
	// unchanged fails with "provider produced inconsistent result after apply"
	// (config ticket_state OPEN, adopted CLOSED).
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Live sandbox stage: same label, but CLOSED and a different display_order.
	f.stages["tickets/sports_pick_cs/8888"] = client.PipelineStage{
		ID: "8888", Label: "New", DisplayOrder: 4,
		Metadata: map[string]string{"ticketState": "CLOSED"},
	}

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("tickets"),
		PipelineID:   types.StringValue("sports_pick_cs"),
		Label:        types.StringValue("New"),
		DisplayOrder: types.Int64Value(1),
		TicketState:  types.StringValue("OPEN"),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create should adopt+reconcile, not error: %v", resp.Diagnostics)
	}

	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.StageID.ValueString() != "8888" {
		t.Errorf("expected adopted stage_id 8888, got %q", state.StageID.ValueString())
	}
	// The recorded state must match the plan, not the pre-existing live values.
	if state.TicketState.ValueString() != "OPEN" {
		t.Errorf("TicketState=%q, want OPEN (reconciled to plan)", state.TicketState.ValueString())
	}
	if state.DisplayOrder.ValueInt64() != 1 {
		t.Errorf("DisplayOrder=%d, want 1 (reconciled to plan)", state.DisplayOrder.ValueInt64())
	}
	// And the reconcile must have been persisted server-side via a PATCH.
	if s := f.stages["tickets/sports_pick_cs/8888"]; s.Metadata["ticketState"] != "OPEN" {
		t.Errorf("server ticketState=%q, want OPEN after reconcile PATCH", s.Metadata["ticketState"])
	}
}

func TestUpdate_TicketsSendsMetadata(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.stages["tickets/tp1/500"] = client.PipelineStage{
		ID: "500", Label: "old", Metadata: map[string]string{"ticketState": "OPEN"},
	}
	plan := buildPlan(t, sr, model{
		ID:          types.StringValue("tickets/tp1/500"),
		ObjectType:  types.StringValue("tickets"),
		PipelineID:  types.StringValue("tp1"),
		StageID:     types.StringValue("500"),
		Label:       types.StringValue("new"),
		TicketState: types.StringValue("CLOSED"),
	})
	state := buildState(t, sr, model{
		ID:          types.StringValue("tickets/tp1/500"),
		ObjectType:  types.StringValue("tickets"),
		PipelineID:  types.StringValue("tp1"),
		StageID:     types.StringValue("500"),
		Label:       types.StringValue("old"),
		TicketState: types.StringValue("OPEN"),
	})
	resp := &resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") {
			if !strings.Contains(entry, `"ticketState":"CLOSED"`) {
				t.Errorf("PATCH body missing ticketState=CLOSED: %s", entry)
			}
			if !strings.Contains(entry, `"label":"new"`) {
				t.Errorf("PATCH body missing label=new: %s", entry)
			}
		}
	}
}

func TestReadUpdate_CustomObjectClosedStageIsAdminOwned(t *testing.T) {
	// End-to-end for the project case: an admin has closed a stage from
	// the pipeline Configure tab, and Terraform manages the stage without any
	// say over its status (ValidateConfig rejects is_closed off-deals).
	//
	// Two things must hold: Read records the real value, and a subsequent
	// Update must not revert it - buildMetadata emits nothing for "2-<n>", so
	// `json:"metadata,omitempty"` drops the key and HubSpot leaves the status
	// alone. Verified against a sandbox portal.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	const key = "2-1000001/1001/2001"
	f.stages[key] = client.PipelineStage{
		ID: "2001", Label: "Churned", DisplayOrder: 5,
		Metadata: map[string]string{"isClosed": "true", "state": "CLOSED"},
	}

	st := buildState(t, sr, model{
		ID:           types.StringValue("2-1000001/1001/2001"),
		ObjectType:   types.StringValue("2-1000001"),
		PipelineID:   types.StringValue("1001"),
		StageID:      types.StringValue("2001"),
		Label:        types.StringValue("Churned"),
		DisplayOrder: types.Int64Value(5),
		// What the old hardcode had written into state.
		IsClosed: types.BoolValue(false),
	})
	readResp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var afterRead model
	if diags := readResp.State.Get(ctx, &afterRead); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if !afterRead.IsClosed.ValueBool() {
		t.Errorf("Read must record is_closed=true for a closed custom-object stage")
	}

	// Now rename the stage. The plan leaves is_closed null (config cannot set
	// it for a custom object).
	updPlan := buildPlan(t, sr, model{
		ID:           afterRead.ID,
		ObjectType:   types.StringValue("2-1000001"),
		PipelineID:   types.StringValue("1001"),
		StageID:      types.StringValue("2001"),
		Label:        types.StringValue("Churned / lost"),
		DisplayOrder: types.Int64Value(5),
	})
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}

	// The PATCH must not have carried a metadata key at all.
	var patched bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") {
			patched = true
			if strings.Contains(entry, `"metadata"`) {
				t.Errorf("PATCH for a custom-object stage must omit metadata entirely "+
					"or it clobbers the admin's status: %s", entry)
			}
		}
	}
	if !patched {
		t.Fatalf("expected a PATCH; got log=%v", f.requestLog)
	}

	// Server-side status survived, and state still reflects it.
	if got := f.stages[key].Metadata["state"]; got != "CLOSED" {
		t.Errorf("server state=%q, want CLOSED (preserved through the update)", got)
	}
	var afterUpdate model
	_ = updResp.State.Get(ctx, &afterUpdate)
	if !afterUpdate.IsClosed.ValueBool() {
		t.Errorf("is_closed should remain true after an unrelated update")
	}
	if afterUpdate.Label.ValueString() != "Churned / lost" {
		t.Errorf("Label=%q, want Churned / lost", afterUpdate.Label.ValueString())
	}
}

func TestCreate_CustomObjectStageResolvesIsClosed(t *testing.T) {
	// is_closed is Optional+Computed, so a create that leaves it unset plans it
	// as unknown; applyRemote has to resolve it or the apply dies with
	// "Provider returned invalid result object after apply".
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-1000001"),
		PipelineID:   types.StringValue("1002"),
		Label:        types.StringValue("Complete"),
		DisplayOrder: types.Int64Value(5),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.IsClosed.IsUnknown() || state.IsClosed.IsNull() {
		t.Fatalf("is_closed must be known after create, got %v", state.IsClosed)
	}
	if state.IsClosed.ValueBool() {
		t.Errorf("a newly created stage should not be closed")
	}
}

// ---------------------------------------------------------------------------
// Degraded create echoes.
//
// A production portal answered stage POSTs with an
// empty body. Decoded into a zero-valued struct that is id "", label "",
// display_order 0 - which sent the display_order re-assert below to
// ".../stages/", a collection URL, for a 405 ("Stage \"\" was created but
// HubSpot assigned display_order 0"), and would otherwise have recorded an
// empty label over the configured one. HubSpot had created every stage
// correctly, orders and all.
// ---------------------------------------------------------------------------

func TestCreate_EmptyEcho_RecoversStageByLabel(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-1000002"),
		PipelineID:   types.StringValue("1004"),
		Label:        types.StringValue("In Repair / RMA"),
		DisplayOrder: types.Int64Value(5),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}

	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.StageID.ValueString() != "9000" {
		t.Errorf("stage_id=%q, want 9000 (recovered by label)", state.StageID.ValueString())
	}
	if state.ID.ValueString() != "2-1000002/1004/9000" {
		t.Errorf("ID=%q, want 2-1000002/1004/9000", state.ID.ValueString())
	}
	// The configured label and order must survive verbatim - either diverging
	// is the taint, and an empty label is what the 405 diagnostic showed.
	if state.Label.ValueString() != "In Repair / RMA" {
		t.Errorf("label=%q, want In Repair / RMA", state.Label.ValueString())
	}
	if state.DisplayOrder.ValueInt64() != 5 {
		t.Errorf("display_order=%d, want 5", state.DisplayOrder.ValueInt64())
	}
	// Recovery must not have gone near the collection URL with an empty id.
	for _, entry := range f.requestLog {
		if strings.Contains(entry, "/stages/ ") || strings.HasSuffix(entry, "/stages/") {
			t.Errorf("request against an empty stage id: %q", entry)
		}
	}
}

func TestCreate_EmptyEcho_UnknownLabelErrorsCleanly(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	// Drop the stage the moment it is stored, so the label lookup finds
	// nothing and recovery has to fail rather than record a broken id.
	f.dropOnCreate = true
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-1000002"),
		PipelineID:   types.StringValue("1004"),
		Label:        types.StringValue("In Repair / RMA"),
		DisplayOrder: types.Int64Value(5),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected an error rather than a half-built resource")
	}
	d := resp.Diagnostics.Errors()[0]
	combined := d.Summary() + " " + d.Detail()
	if !strings.Contains(combined, "could not be identified") {
		t.Errorf("diagnostic should name the failure, got %q", combined)
	}
	// Re-applying is safe here - the operator should be told so.
	if !strings.Contains(combined, "adopt it by label") {
		t.Errorf("diagnostic should say a re-apply adopts rather than duplicates, got %q", combined)
	}
}
