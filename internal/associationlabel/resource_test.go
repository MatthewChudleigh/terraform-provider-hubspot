package associationlabel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
)

// ---------------------------------------------------------------------------
// Validator unit tests
// ---------------------------------------------------------------------------

func runStringValidators(t *testing.T, vs []validator.String, in string) int {
	t.Helper()
	req := validator.StringRequest{
		Path:        path.Root("test"),
		ConfigValue: types.StringValue(in),
	}
	count := 0
	for _, v := range vs {
		resp := &validator.StringResponse{}
		v.ValidateString(context.Background(), req, resp)
		count += resp.Diagnostics.ErrorsCount()
	}
	return count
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
		{"contacts", true},
		{"contact", true},
		{"companies", true},
		{"deals", true},
		{"0-162", true},
		{"2-12345", true},
		{"", false},
		{"Contacts", false},
		{"3-12345", false},
		{"0-", false},
		{"2-abc", false},
	}
	vs := objectTypeValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("object_type=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_Name(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"company_contact_role", true},
		{"PRIMARY_CONTACT", true},
		{"a", true},
		{"", false},
		{"1leading", false},
		{"_leading", false},
		{"has space", false},
		{"has-dash", false},
		{strings.Repeat("a", 101), false},
	}
	vs := nameValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("name=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_Label(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"Primary contact", true},
		{"X", true},
		{"", false},
		{"   ", false},
		{strings.Repeat("L", 256), false},
	}
	vs := labelValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("label=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_MaxToObjectIDs(t *testing.T) {
	cases := []struct {
		in    int64
		valid bool
	}{
		{1, true}, {5, true}, {1000, true},
		{0, false}, {-1, false},
	}
	vs := maxToObjectIDsValidators()
	for _, tc := range cases {
		errs := runInt64Validators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Fatalf("max_to_object_ids=%d: valid=%v, errs=%d", tc.in, tc.valid, errs)
		}
	}
}

// ---------------------------------------------------------------------------
// Fake HubSpot associations API
// ---------------------------------------------------------------------------

type fakeLabel struct {
	client.AssociationLabel
	name         string
	inverseLabel string
}

type fakeHubSpot struct {
	t          *testing.T
	nextTypeID int64
	// key = from+"/"+to
	labels  map[string][]fakeLabel
	configs map[string][]client.AssociationConfiguration
	log     []string
}

func newFakeHubSpot(t *testing.T) (*fakeHubSpot, *httptest.Server) {
	t.Helper()
	f := &fakeHubSpot{
		t:          t,
		nextTypeID: 100,
		labels:     make(map[string][]fakeLabel),
		configs:    make(map[string][]client.AssociationConfiguration),
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHubSpot) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.log = append(f.log, r.Method+" "+r.URL.Path+" "+string(body))

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// Path shapes:
	//   /crm/associations/2026-03/{from}/{to}/labels[/{typeId}]
	//   /crm/associations/2026-03/definitions/configurations/{from}/{to}[/batch/{create|update|purge}]
	if len(parts) < 5 || parts[0] != "crm" || parts[1] != "associations" || parts[2] != "2026-03" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}

	if parts[3] == "definitions" && parts[4] == "configurations" {
		f.serveConfigurations(w, r, parts[5:], body)
		return
	}

	from, to := parts[3], parts[4]
	if len(parts) < 6 || parts[5] != "labels" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	key := from + "/" + to

	switch {
	case r.Method == "POST" && len(parts) == 6:
		var in client.AssociationLabelCreate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// HubSpot creates BOTH directions of the label and returns a spec for
		// each: the forward (from→to) spec, listed by GET on from/to, and the
		// inverse (to→from) spec, listed by GET on to/from. For a symmetric
		// label both specs carry the same Label text. The forward typeId is
		// assigned first here, but the results array is returned INVERSE-FIRST
		// to mirror HubSpot's observed (unstable) ordering - the resource must
		// not rely on order or label text to pick the forward direction.
		fwd := fakeLabel{
			AssociationLabel: client.AssociationLabel{Category: "USER_DEFINED", TypeID: f.nextTypeID, Label: in.Label},
			name:             in.Name,
			inverseLabel:     in.InverseLabel,
		}
		f.nextTypeID++
		f.labels[key] = append(f.labels[key], fwd)

		invLabel := in.Label
		if in.InverseLabel != "" {
			invLabel = in.InverseLabel
		}
		inv := client.AssociationLabel{Category: "USER_DEFINED", TypeID: f.nextTypeID, Label: invLabel}
		f.nextTypeID++
		revKey := to + "/" + from
		f.labels[revKey] = append(f.labels[revKey], fakeLabel{AssociationLabel: inv, name: in.Name, inverseLabel: in.Label})

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []client.AssociationLabel{inv, fwd.AssociationLabel}})

	case r.Method == "GET" && len(parts) == 6:
		results := []client.AssociationLabel{}
		for _, l := range f.labels[key] {
			results = append(results, l.AssociationLabel)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})

	case r.Method == "PUT" && len(parts) == 6:
		var in client.AssociationLabelUpdate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for i := range f.labels[key] {
			if f.labels[key][i].TypeID == in.AssociationTypeID {
				f.labels[key][i].Label = in.Label
				f.labels[key][i].inverseLabel = in.InverseLabel
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)

	case r.Method == "DELETE" && len(parts) == 7:
		typeID, _ := strconv.ParseInt(parts[6], 10, 64)
		kept := f.labels[key][:0]
		found := false
		for _, l := range f.labels[key] {
			if l.TypeID == typeID {
				found = true
				continue
			}
			kept = append(kept, l)
		}
		f.labels[key] = kept
		if !found {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (f *fakeHubSpot) serveConfigurations(w http.ResponseWriter, r *http.Request, parts []string, body []byte) {
	if len(parts) < 2 {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	key := parts[0] + "/" + parts[1]

	if r.Method == "GET" && len(parts) == 2 {
		results := f.configs[key]
		if results == nil {
			results = []client.AssociationConfiguration{}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
		return
	}

	if r.Method == "POST" && len(parts) == 4 && parts[2] == "batch" {
		switch parts[3] {
		case "create", "update":
			var in struct {
				Inputs []client.AssociationConfigurationWrite `json:"inputs"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for _, cw := range in.Inputs {
				replaced := false
				for i := range f.configs[key] {
					if f.configs[key][i].TypeID == cw.TypeID {
						f.configs[key][i].UserEnforcedMaxToObjectIDs = cw.MaxToObjectIDs
						replaced = true
					}
				}
				if !replaced {
					f.configs[key] = append(f.configs[key], client.AssociationConfiguration{
						Category:                   cw.Category,
						TypeID:                     cw.TypeID,
						UserEnforcedMaxToObjectIDs: cw.MaxToObjectIDs,
					})
				}
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"status":"COMPLETE","results":[]}`))
		case "purge":
			var in struct {
				Inputs []client.AssociationSpec `json:"inputs"`
			}
			if err := json.Unmarshal(body, &in); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for _, spec := range in.Inputs {
				kept := f.configs[key][:0]
				for _, cfg := range f.configs[key] {
					if cfg.TypeID == spec.TypeID {
						continue
					}
					kept = append(kept, cfg)
				}
				f.configs[key] = kept
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "bad path", http.StatusNotFound)
		}
		return
	}

	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

// ---------------------------------------------------------------------------
// Harness helpers (mirrors internal/property tests)
// ---------------------------------------------------------------------------

func newTestClient(srv *httptest.Server) *client.Client {
	return client.New(client.Config{
		AccessToken: "test-token",
		BaseURL:     srv.URL,
	})
}

func schemaResponse(t *testing.T) *resource.SchemaResponse {
	t.Helper()
	resp := &resource.SchemaResponse{}
	(&Resource{}).Schema(context.Background(), resource.SchemaRequest{}, resp)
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

func emptyState(t *testing.T, sr *resource.SchemaResponse) tfsdk.State {
	t.Helper()
	return tfsdk.State{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil),
	}
}

func baseModel() model {
	return model{
		FromObjectType: types.StringValue("companies"),
		ToObjectType:   types.StringValue("contacts"),
		Name:           types.StringValue("company_contact_role"),
		Label:          types.StringValue("Role"),
		InverseLabel:   types.StringNull(),
		MaxToObjectIDs: types.Int64Null(),
		TypeID:         types.Int64Unknown(),
		Category:       types.StringUnknown(),
	}
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

func TestLifecycle_CRUD(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Create a symmetric label, no cardinality.
	plan := buildPlan(t, sr, baseModel())
	createResp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	if diags := createResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if state.TypeID.ValueInt64() != 100 {
		t.Errorf("type_id=%d, want 100", state.TypeID.ValueInt64())
	}
	if state.Category.ValueString() != "USER_DEFINED" {
		t.Errorf("category=%q, want USER_DEFINED", state.Category.ValueString())
	}
	if state.ID.ValueString() != "companies/contacts/100" {
		t.Errorf("id=%q, want companies/contacts/100", state.ID.ValueString())
	}
	// No cardinality requested -> no configuration call.
	for _, entry := range f.log {
		if strings.Contains(entry, "configurations") {
			t.Errorf("unexpected configuration call: %s", entry)
		}
	}

	// Read round-trips.
	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var readState model
	_ = readResp.State.Get(ctx, &readState)
	if readState.Label.ValueString() != "Role" {
		t.Errorf("label=%q after read, want Role", readState.Label.ValueString())
	}
	if readState.Name.ValueString() != "company_contact_role" {
		t.Errorf("name=%q after read; must be preserved from state", readState.Name.ValueString())
	}

	// Update the label text.
	updModel := readState
	updModel.Label = types.StringValue("Contact role")
	updPlan := buildPlan(t, sr, updModel)
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var sawPut bool
	for _, entry := range f.log {
		if strings.HasPrefix(entry, "PUT ") && strings.Contains(entry, `"label":"Contact role"`) && strings.Contains(entry, `"associationTypeId":100`) {
			sawPut = true
		}
	}
	if !sawPut {
		t.Errorf("expected PUT with new label and associationTypeId; log=%v", f.log)
	}

	// Delete.
	delResp := &resource.DeleteResponse{State: updResp.State}
	r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", delResp.Diagnostics)
	}
	if len(f.labels["companies/contacts"]) != 0 {
		t.Errorf("label not deleted server-side")
	}
}

func TestCreate_AsymmetricPicksForwardTypeID(t *testing.T) {
	// With inverseLabel the API returns two specs; the resource must adopt
	// the one matching the forward label, not the inverse.
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.Label = types.StringValue("Manager")
	m.InverseLabel = types.StringValue("Reports to")

	plan := buildPlan(t, sr, m)
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var state model
	_ = resp.State.Get(ctx, &state)
	// Fake assigns 100 to the forward spec, 101 to the inverse.
	if state.TypeID.ValueInt64() != 100 {
		t.Errorf("type_id=%d, want forward spec 100", state.TypeID.ValueInt64())
	}
}

func TestCreate_SymmetricPicksForwardTypeID_AndReadRoundTrips(t *testing.T) {
	// Regression: a symmetric label's create returns two same-label specs and
	// the fake returns them inverse-first. The resource must store the forward
	// (from→to) typeId - the one ListAssociationLabels(from,to) returns - so
	// that the immediately-following Read finds it instead of dropping the
	// resource from state (which manifested as a perpetual "to add" diff).
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, baseModel()) // symmetric "Role", no inverse_label
	createResp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	_ = createResp.State.Get(ctx, &state)
	// Forward typeId is assigned first (100); the inverse (101) is what the
	// buggy implementation would have stored.
	if state.TypeID.ValueInt64() != 100 {
		t.Fatalf("type_id=%d, want forward 100 (storing the inverse 101 is the bug)", state.TypeID.ValueInt64())
	}

	// Read must keep the resource in state, not remove it.
	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	if readResp.State.Raw.IsNull() {
		t.Fatalf("Read dropped the resource from state - forward typeId was not stored on create")
	}
}

func TestCreate_WithCardinality_CallsConfiguration(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.Name = types.StringValue("primary_contact")
	m.Label = types.StringValue("Primary contact")
	m.MaxToObjectIDs = types.Int64Value(1)

	plan := buildPlan(t, sr, m)
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var sawConfig bool
	for _, entry := range f.log {
		if strings.Contains(entry, "/batch/create") && strings.Contains(entry, `"maxToObjectIds":1`) && strings.Contains(entry, `"typeId":100`) {
			sawConfig = true
		}
	}
	if !sawConfig {
		t.Errorf("expected configuration batch/create with maxToObjectIds=1; log=%v", f.log)
	}
	var state model
	_ = resp.State.Get(ctx, &state)
	if state.MaxToObjectIDs.ValueInt64() != 1 {
		t.Errorf("max_to_object_ids=%d in state, want 1", state.MaxToObjectIDs.ValueInt64())
	}

	// Read reflects the configuration.
	readResp := &resource.ReadResponse{State: resp.State}
	r.Read(ctx, resource.ReadRequest{State: resp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var readState model
	_ = readResp.State.Get(ctx, &readState)
	if readState.MaxToObjectIDs.ValueInt64() != 1 {
		t.Errorf("max_to_object_ids=%d after read, want 1", readState.MaxToObjectIDs.ValueInt64())
	}
}

func TestUpdate_CardinalityTransitions(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Seed a label without configuration.
	m := baseModel()
	plan := buildPlan(t, sr, m)
	createResp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	_ = createResp.State.Get(ctx, &state)

	// null -> 1: batch/create.
	withMax := state
	withMax.MaxToObjectIDs = types.Int64Value(1)
	updResp := &resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: buildPlan(t, sr, withMax), State: buildState(t, sr, state)}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update null->1: %v", updResp.Diagnostics)
	}
	if !logContains(f.log, "/batch/create", `"maxToObjectIds":1`) {
		t.Errorf("expected batch/create for null->1; log=%v", f.log)
	}

	// 1 -> 3: batch/update.
	withMax3 := withMax
	withMax3.MaxToObjectIDs = types.Int64Value(3)
	updResp2 := &resource.UpdateResponse{State: updResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: buildPlan(t, sr, withMax3), State: buildState(t, sr, withMax)}, updResp2)
	if updResp2.Diagnostics.HasError() {
		t.Fatalf("update 1->3: %v", updResp2.Diagnostics)
	}
	if !logContains(f.log, "/batch/update", `"maxToObjectIds":3`) {
		t.Errorf("expected batch/update for 1->3; log=%v", f.log)
	}

	// 3 -> null: batch/purge.
	noMax := withMax3
	noMax.MaxToObjectIDs = types.Int64Null()
	updResp3 := &resource.UpdateResponse{State: updResp2.State}
	r.Update(ctx, resource.UpdateRequest{Plan: buildPlan(t, sr, noMax), State: buildState(t, sr, withMax3)}, updResp3)
	if updResp3.Diagnostics.HasError() {
		t.Fatalf("update 3->null: %v", updResp3.Diagnostics)
	}
	if !logContains(f.log, "/batch/purge", `"typeId":100`) {
		t.Errorf("expected batch/purge for 3->null; log=%v", f.log)
	}
	if len(f.configs["companies/contacts"]) != 0 {
		t.Errorf("configuration not purged server-side")
	}
}

func logContains(log []string, substrs ...string) bool {
	for _, entry := range log {
		all := true
		for _, s := range substrs {
			if !strings.Contains(entry, s) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

func TestRead_NotFound_RemovesFromState(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.ID = types.StringValue("companies/contacts/999")
	m.TypeID = types.Int64Value(999)
	m.Category = types.StringValue("USER_DEFINED")
	st := buildState(t, sr, m)

	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("expected no error, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("expected state cleared when label is gone")
	}
}

func TestDelete_NotFound_IsTolerated(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.ID = types.StringValue("companies/contacts/999")
	m.TypeID = types.Int64Value(999)
	m.Category = types.StringValue("USER_DEFINED")
	st := buildState(t, sr, m)

	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("delete of an already-gone label should succeed: %v", resp.Diagnostics)
	}
}

// ---------------------------------------------------------------------------
// ImportState
// ---------------------------------------------------------------------------

func newImportResp(t *testing.T) *resource.ImportStateResponse {
	t.Helper()
	sr := schemaResponse(t)
	return &resource.ImportStateResponse{
		State: tfsdk.State{
			Schema: sr.Schema,
			Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil),
		},
	}
}

func TestImportState_Valid(t *testing.T) {
	r := &Resource{}
	resp := newImportResp(t)
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "companies/contacts/42/company_contact_role"}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}
	checks := map[string]any{
		"from_object_type": "companies",
		"to_object_type":   "contacts",
		"name":             "company_contact_role",
		"category":         "USER_DEFINED",
		"id":               "companies/contacts/42",
	}
	for attr, want := range checks {
		var got types.String
		if diags := resp.State.GetAttribute(context.Background(), path.Root(attr), &got); diags.HasError() {
			t.Fatalf("read %s: %v", attr, diags)
		}
		if got.ValueString() != want {
			t.Errorf("%s=%q, want %q", attr, got.ValueString(), want)
		}
	}
	var typeID types.Int64
	if diags := resp.State.GetAttribute(context.Background(), path.Root("type_id"), &typeID); diags.HasError() {
		t.Fatalf("read type_id: %v", diags)
	}
	if typeID.ValueInt64() != 42 {
		t.Errorf("type_id=%d, want 42", typeID.ValueInt64())
	}
}

func TestImportState_Invalid(t *testing.T) {
	cases := []struct {
		id, wantSubst string
	}{
		{"", "Invalid import ID"},
		{"companies/contacts/42", "Invalid import ID"},
		{"companies/contacts/42/role/extra", "Invalid import ID"},
		{"Companies/contacts/42/role", "Invalid object type"},
		{"companies/contacts/abc/role", "Invalid type_id"},
		{"companies/contacts/0/role", "Invalid type_id"},
		{"companies/contacts/42/1bad", "Invalid name"},
	}
	r := &Resource{}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("id=%s", tc.id), func(t *testing.T) {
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
