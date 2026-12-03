package pipeline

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
		// Accepted: pipelines exist on deals, tickets, standard-object IDs,
		// and custom-object IDs ("2-<digits>").
		{"deals", true},
		{"tickets", true},
		{"0-420", true},
		{"0-1", true},
		{"2-12345", true},
		{"2-1", true},

		// Rejected: contacts/companies do not have pipelines.
		{"contacts", false},
		{"companies", false},

		// Rejected: typos, casing, malformed object-type IDs.
		{"", false},
		{"deal", false},
		{"Deals", false},
		{"TICKETS", false},
		{"2-", false},
		{"2-abc", false},
		{"1-12345", false},
		{"random", false},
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
		{"Sales Pipeline", true},
		{"X", true},
		{"", false},
		{"   ", false},
		{"\t\n", false},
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
	// Pipelines, unlike property groups, have no -1 sentinel. Reject negatives.
	cases := []struct {
		in    int64
		valid bool
	}{
		{0, true},
		{1, true},
		{100, true},
		{-1, false},
		{-100, false},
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

// ---------------------------------------------------------------------------
// Schema shape - immutability, required/computed flags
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
		if len(a.Validators) == 0 {
			t.Errorf("object_type should carry validators")
		}
	}

	if a, ok := get("pipeline_id").(rsschema.StringAttribute); !ok || !a.Computed {
		t.Errorf("pipeline_id must be Computed string")
	}

	if a, ok := get("label").(rsschema.StringAttribute); !ok || !a.Required {
		t.Errorf("label must be Required string")
	} else if len(a.Validators) == 0 {
		t.Errorf("label should carry validators")
	}

	if a, ok := get("display_order").(rsschema.Int64Attribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("display_order must be Optional+Computed int64")
	}
	if a, ok := get("archived").(rsschema.BoolAttribute); !ok || !a.Computed {
		t.Errorf("archived must be Computed bool")
	}
	if a, ok := get("id").(rsschema.StringAttribute); !ok || !a.Computed {
		t.Errorf("id must be Computed string")
	}
}

// ---------------------------------------------------------------------------
// ImportState
// ---------------------------------------------------------------------------

func newImportResp(t *testing.T) *resource.ImportStateResponse {
	t.Helper()
	r := &Resource{}
	sresp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, sresp)
	if sresp.Diagnostics.HasError() {
		t.Fatalf("schema diagnostics: %v", sresp.Diagnostics)
	}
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
	}{
		{"deals/default", "deals", "default"},
		{"deals/12345678", "deals", "12345678"},
		{"tickets/abc_DEF-123", "tickets", "abc_DEF-123"},
		{"0-420/default", "0-420", "default"},
		{"2-12345/default", "2-12345", "default"},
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
			}
			if diags := resp.State.GetAttribute(context.Background(), path.Root("object_type"), &got.ObjectType); diags.HasError() {
				t.Fatalf("read object_type: %v", diags)
			}
			if diags := resp.State.GetAttribute(context.Background(), path.Root("pipeline_id"), &got.PipelineID); diags.HasError() {
				t.Fatalf("read pipeline_id: %v", diags)
			}
			if got.ObjectType.ValueString() != tc.wantObject {
				t.Errorf("object_type=%q, want %q", got.ObjectType.ValueString(), tc.wantObject)
			}
			if got.PipelineID.ValueString() != tc.wantPipelineID {
				t.Errorf("pipeline_id=%q, want %q", got.PipelineID.ValueString(), tc.wantPipelineID)
			}
		})
	}
}

func TestImportState_Invalid(t *testing.T) {
	cases := []struct {
		id        string
		wantSubst string
	}{
		{"", "Expected exactly one"},
		{"deals", "Expected exactly one"},
		{"/foo", "Expected exactly one"},
		{"deals/", "Expected exactly one"},
		{"deals/foo/bar", "Expected exactly one"},
		{"contacts/default", "Invalid object_type"},
		{"Deals/default", "Invalid object_type"},
		{"1-12345/default", "Invalid object_type"},
		{"deals/has spaces", "Invalid pipeline_id"},
		{"deals/has/slash", "Expected exactly one"},
		{"deals/" + strings.Repeat("a", 65), "Invalid pipeline_id"},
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
// Lifecycle test - Create / Read / Update / Delete against a fake HubSpot.
// ---------------------------------------------------------------------------

type fakeHubSpot struct {
	t          *testing.T
	mu         map[string]client.Pipeline // key = objectType+"/"+id
	requestLog []string
	nextID     int
	// createEcho selects how faithfully POST echoes the pipeline it just
	// stored. "" is the well-behaved case; "empty" reproduces what a production
	// portal returned for a pipeline on a custom
	// object type created earlier in the same apply. The pipeline is stored
	// correctly either way - only the echo is degraded.
	createEcho string // "" = full | "empty" = no body
}

func newFakeHubSpot(t *testing.T) (*fakeHubSpot, *httptest.Server) {
	t.Helper()
	f := &fakeHubSpot{t: t, mu: make(map[string]client.Pipeline), nextID: 1000}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHubSpot) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.requestLog = append(f.requestLog, r.Method+" "+r.URL.Path+" "+string(body))

	// Path shapes:
	//   POST /crm/pipelines/2026-03/{objType}
	//   GET|PATCH|DELETE /crm/pipelines/2026-03/{objType}/{id}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "crm" || parts[1] != "pipelines" || parts[2] != "2026-03" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	objType := parts[3]

	switch r.Method {
	case "POST":
		var in client.PipelineCreate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Mirror HubSpot's 400s on stage metadata so tests catch regressions
		// that would otherwise only surface against the real API.
		if len(in.Stages) == 0 {
			http.Error(w, `{"message":"stages is required"}`, http.StatusBadRequest)
			return
		}
		for _, s := range in.Stages {
			switch objType {
			case "deals":
				if _, ok := s.Metadata["probability"]; !ok {
					http.Error(w, `{"message":"probability cannot be null"}`, http.StatusBadRequest)
					return
				}
			case "tickets":
				if _, ok := s.Metadata["ticketState"]; !ok {
					http.Error(w, `{"message":"ticketState cannot be null"}`, http.StatusBadRequest)
					return
				}
			}
		}
		id := fmt.Sprintf("%d", f.nextID)
		f.nextID++
		p := client.Pipeline{
			ID:           id,
			Label:        in.Label,
			DisplayOrder: in.DisplayOrder,
		}
		f.mu[objType+"/"+id] = p
		w.Header().Set("Content-Type", "application/json")
		if f.createEcho == "empty" {
			// 201 with no body at all: json.Unmarshal is skipped and the
			// client hands back a zero-valued struct.
			w.WriteHeader(http.StatusCreated)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	case "GET":
		// No id segment: the list endpoint, which is how a create that
		// returned no id gets recovered.
		if len(parts) == 4 {
			var out struct {
				Results []client.Pipeline `json:"results"`
			}
			for k, p := range f.mu {
				if strings.HasPrefix(k, objType+"/") {
					out.Results = append(out.Results, p)
				}
			}
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		id := parts[4]
		p, ok := f.mu[objType+"/"+id]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	case "PATCH":
		id := parts[4]
		p, ok := f.mu[objType+"/"+id]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		var in client.PipelineUpdate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Label != nil {
			p.Label = *in.Label
		}
		if in.DisplayOrder != nil {
			p.DisplayOrder = *in.DisplayOrder
		}
		f.mu[objType+"/"+id] = p
		_ = json.NewEncoder(w).Encode(p)
	case "DELETE":
		id := parts[4]
		delete(f.mu, objType+"/"+id)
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

func buildPlan(t *testing.T, schemaResp *resource.SchemaResponse, m model) tfsdk.Plan {
	t.Helper()
	ctx := context.Background()
	plan := tfsdk.Plan{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := plan.Set(ctx, &m); diags.HasError() {
		t.Fatalf("buildPlan.Set: %v", diags)
	}
	return plan
}

func buildState(t *testing.T, schemaResp *resource.SchemaResponse, m model) tfsdk.State {
	t.Helper()
	ctx := context.Background()
	s := tfsdk.State{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaResp.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := s.Set(ctx, &m); diags.HasError() {
		t.Fatalf("buildState.Set: %v", diags)
	}
	return s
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

func TestLifecycle_CRUD(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("deals"),
		Label:        types.StringValue("Sales Pipeline"),
		DisplayOrder: types.Int64Value(2),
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
	if state.PipelineID.ValueString() == "" {
		t.Fatalf("PipelineID empty after create")
	}
	wantID := "deals/" + state.PipelineID.ValueString()
	if state.ID.ValueString() != wantID {
		t.Errorf("ID=%q, want %q", state.ID.ValueString(), wantID)
	}
	if state.DisplayOrder.ValueInt64() != 2 {
		t.Errorf("DisplayOrder=%d, want 2", state.DisplayOrder.ValueInt64())
	}

	// Read.
	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	// Update.
	updPlan := buildPlan(t, sr, model{
		ID:           state.ID,
		ObjectType:   types.StringValue("deals"),
		PipelineID:   state.PipelineID,
		Label:        types.StringValue("Sales Pipeline v2"),
		DisplayOrder: types.Int64Value(5),
	})
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var updated model
	_ = updResp.State.Get(ctx, &updated)
	if updated.Label.ValueString() != "Sales Pipeline v2" {
		t.Errorf("Label=%q, want Sales Pipeline v2", updated.Label.ValueString())
	}
	if updated.DisplayOrder.ValueInt64() != 5 {
		t.Errorf("DisplayOrder=%d, want 5", updated.DisplayOrder.ValueInt64())
	}

	// Delete.
	delResp := &resource.DeleteResponse{State: updResp.State}
	r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", delResp.Diagnostics)
	}
}

func TestRead_NotFound_RemovesFromState(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	st := buildState(t, sr, model{
		ID:         types.StringValue("deals/9999"),
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("9999"),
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

func TestRead_DetectsPipelineIDDrift(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Seed the fake at "deals/100" but make it return a different id field.
	f.mu["deals/100"] = client.Pipeline{ID: "100-renamed", Label: "X"}
	st := buildState(t, sr, model{
		ID:         types.StringValue("deals/100"),
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("100"),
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

func TestDelete_RefusesDefaultPipeline(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	st := buildState(t, sr, model{
		ID:         types.StringValue("deals/default"),
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("default"),
		Label:      types.StringValue("Sales Pipeline"),
	})
	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic on default pipeline delete")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Summary(), "Default pipeline") {
		t.Errorf("summary should mention 'Default pipeline', got %q", d.Summary())
	}
	if !strings.Contains(d.Detail(), "terraform state rm") {
		t.Errorf("detail should mention remediation, got %q", d.Detail())
	}
}

func TestCreate_SendsStagePlaceholder(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("deals"),
		Label:        types.StringValue("X"),
		DisplayOrder: types.Int64Value(0),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var found bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"stages":[`) {
			found = true
			if !strings.Contains(entry, `"probability"`) {
				t.Errorf("deals stage placeholder must include probability metadata; got %s", entry)
			}
			break
		}
	}
	if !found {
		t.Errorf("expected POST body to contain stages array; requestLog=%v", f.requestLog)
	}
}

func TestCreate_TicketsStagePlaceholderHasTicketState(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("tickets"),
		Label:        types.StringValue("Support"),
		DisplayOrder: types.Int64Value(0),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && !strings.Contains(entry, `"ticketState"`) {
			t.Errorf("tickets stage placeholder must include ticketState metadata; got %s", entry)
		}
	}
}

func TestCreate_StandardObjectStagePlaceholderHasEmptyMetadata(t *testing.T) {
	// A standard-object pipeline (e.g. Listings "0-420") has no
	// object-type-specific stage metadata. The placeholder stage must carry an
	// empty metadata object and NOT probability/ticketState.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("0-420"),
		Label:        types.StringValue("Listings"),
		DisplayOrder: types.Int64Value(0),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var found bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"stages":[`) {
			found = true
			if strings.Contains(entry, `"probability"`) {
				t.Errorf("0-420 placeholder must not include probability metadata; got %s", entry)
			}
			if strings.Contains(entry, `"ticketState"`) {
				t.Errorf("0-420 placeholder must not include ticketState metadata; got %s", entry)
			}
			break
		}
	}
	if !found {
		t.Errorf("expected POST body to contain stages array; requestLog=%v", f.requestLog)
	}
}

func TestCreate_CustomObjectStagePlaceholderHasEmptyMetadata(t *testing.T) {
	// A custom-object pipeline ("2-<digits>") has no object-type-specific stage
	// metadata, exactly like other non-deal/ticket objects. The placeholder
	// stage must carry an empty metadata object and NOT probability/ticketState.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-12345"),
		Label:        types.StringValue("Project"),
		DisplayOrder: types.Int64Value(0),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var found bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"stages":[`) {
			found = true
			if strings.Contains(entry, `"probability"`) {
				t.Errorf("2-12345 placeholder must not include probability metadata; got %s", entry)
			}
			if strings.Contains(entry, `"ticketState"`) {
				t.Errorf("2-12345 placeholder must not include ticketState metadata; got %s", entry)
			}
			break
		}
	}
	if !found {
		t.Errorf("expected POST body to contain stages array; requestLog=%v", f.requestLog)
	}
}

func TestUpdate_PatchOmitsObjectType(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["deals/500"] = client.Pipeline{ID: "500", Label: "old", DisplayOrder: 1}

	plan := buildPlan(t, sr, model{
		ID:           types.StringValue("deals/500"),
		ObjectType:   types.StringValue("deals"),
		PipelineID:   types.StringValue("500"),
		Label:        types.StringValue("new"),
		DisplayOrder: types.Int64Value(2),
	})
	state := buildState(t, sr, model{
		ID:         types.StringValue("deals/500"),
		ObjectType: types.StringValue("deals"),
		PipelineID: types.StringValue("500"),
		Label:      types.StringValue("old"),
	})
	resp := &resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") {
			if strings.Contains(entry, `"objectType"`) {
				t.Errorf("PATCH body must not contain 'objectType': %s", entry)
			}
			if !strings.Contains(entry, `"label":"new"`) {
				t.Errorf("PATCH body should contain new label: %s", entry)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Degraded create echoes.
//
// A production portal answered a create for a pipeline on
// a custom object type - one created earlier in the same apply - with 2xx and
// an empty body. Recorded as-is that gives `pipeline_id = ""`, `label = ""`
// and `id = "<object_type>/"`, contradicting the plan: OpenTofu rejects the
// result and taints, and the tainted replace then deletes against an empty id
// while the real pipeline is orphaned outside state.
// ---------------------------------------------------------------------------

func TestCreate_EmptyEcho_RecoversIDByLabel(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-1000002"),
		Label:        types.StringValue("Device Lifecycle"),
		DisplayOrder: types.Int64Value(1),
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
	if state.PipelineID.ValueString() != "1000" {
		t.Errorf("pipeline_id=%q, want 1000 (recovered by label)", state.PipelineID.ValueString())
	}
	if state.ID.ValueString() != "2-1000002/1000" {
		t.Errorf("ID=%q, want 2-1000002/1000", state.ID.ValueString())
	}
	// Both config-pinned values must survive verbatim: either one diverging is
	// the taint.
	if state.Label.ValueString() != "Device Lifecycle" {
		t.Errorf("label=%q, want Device Lifecycle", state.Label.ValueString())
	}
	if state.DisplayOrder.ValueInt64() != 1 {
		t.Errorf("display_order=%d, want 1", state.DisplayOrder.ValueInt64())
	}
}

func TestCreate_EmptyEcho_AmbiguousLabelRefuses(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	// A second active pipeline already carrying the label. HubSpot should not
	// permit this, so if we ever see it the safe move is to fail rather than
	// bind state to whichever one we happened to enumerate first.
	f.mu["2-1000002/9999"] = client.Pipeline{ID: "9999", Label: "Device Lifecycle", DisplayOrder: 4}

	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-1000002"),
		Label:        types.StringValue("Device Lifecycle"),
		DisplayOrder: types.Int64Value(1),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected an error rather than a guess")
	}
	d := resp.Diagnostics.Errors()[0]
	combined := d.Summary() + " " + d.Detail()
	if !strings.Contains(combined, "refusing to guess") {
		t.Errorf("diagnostic should explain the refusal, got %q", combined)
	}
	// The operator needs to be pointed at import, not at a re-apply that would
	// create a third pipeline.
	if !strings.Contains(combined, "import") {
		t.Errorf("diagnostic should point at terraform import, got %q", combined)
	}
}

func TestCreate_ArchivedLabelTwinIgnored(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	// An archived pipeline does not reserve its label, so it must not make the
	// recovery look ambiguous.
	f.mu["2-1000002/8888"] = client.Pipeline{
		ID: "8888", Label: "Device Lifecycle", DisplayOrder: 4, Archived: true,
	}

	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("2-1000002"),
		Label:        types.StringValue("Device Lifecycle"),
		DisplayOrder: types.Int64Value(1),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("archived twin should be ignored: %v", resp.Diagnostics)
	}
	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.PipelineID.ValueString() != "1000" {
		t.Errorf("pipeline_id=%q, want 1000", state.PipelineID.ValueString())
	}
}
