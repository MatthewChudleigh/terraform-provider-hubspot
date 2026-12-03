package propertygroup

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
		// Accepted
		{"contacts", true},
		{"companies", true},
		{"deals", true},
		{"tickets", true},
		{"2-12345", true},
		{"2-1", true},
		// Standard non-CRM object ids ("0-<digits>"), e.g. Service is 0-162.
		{"0-162", true},
		{"0-1", true},

		// Rejected - typos, casing, plural/singular swap
		{"", false},
		{"contact", false},
		{"Contacts", false},
		{"CONTACTS", false},
		{"company", false},
		{"Deal", false},

		// Rejected - bad custom-object-id shapes
		{"2-", false},
		{"2-abc", false},
		{"2", false},
		{"3-12345", false},
		{"2-12345 ", false},
		{" 2-12345", false},

		// Rejected - arbitrary garbage
		{"random", false},
		{"contacts/foo", false},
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

func TestValidate_Name(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		// Accepted
		{"a", true},
		{"sales_metadata", true},
		{"a1", true},
		{"sales_metadata_2024", true},

		// Rejected - empty / bad chars / casing / leading non-letter
		{"", false},
		{"Sales", false},
		{"sales-metadata", false},
		{"sales metadata", false},
		{"sales.metadata", false},
		{"sales/metadata", false},
		{"_leading", false},
		{"1leading", false},
		{strings.Repeat("a", 101), false},
	}
	vs := nameValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, summary := runStringValidators(t, vs, tc.in)
			gotValid := errs == 0
			if gotValid != tc.valid {
				t.Fatalf("name=%q: expected valid=%v, got valid=%v (errs=%d, first=%q)",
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
		{"Sales Metadata", true},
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
	cases := []struct {
		in    int64
		valid bool
	}{
		{-1, true},
		{0, true},
		{1, true},
		{100, true},
		{-2, false},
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

	if a, ok := get("name").(rsschema.StringAttribute); !ok {
		t.Fatalf("name wrong type")
	} else {
		if !a.Required {
			t.Errorf("name should be Required")
		}
		if len(a.PlanModifiers) != 0 {
			t.Errorf("name should carry no plan modifier: ModifyPlan replaces on a name change")
		}
		if len(a.Validators) == 0 {
			t.Errorf("name should carry validators")
		}
	}

	if a, ok := get("label").(rsschema.StringAttribute); !ok || !a.Required {
		t.Errorf("label must be Required string")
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
		id, wantObject, wantName, wantHubspotName string
		wantVersion                               int64 // 0 means unversioned
	}{
		// A name without a "_v<n>" suffix imports as `name` with no version.
		// HubSpot built-ins like "contactinformation" take this path.
		{"contacts/sales_metadata", "contacts", "sales_metadata", "sales_metadata", 0},
		{"companies/x", "companies", "x", "x", 0},
		{"2-12345/custom_group_1", "2-12345", "custom_group_1", "custom_group_1", 0},
		{"0-162/lifecycle_v1", "0-162", "lifecycle", "lifecycle_v1", 1},
		// Names produced by this provider's versioning round-trip cleanly.
		{"contacts/sales_metadata_v1", "contacts", "sales_metadata", "sales_metadata_v1", 1},
		{"contacts/sales_metadata_v42", "contacts", "sales_metadata", "sales_metadata_v42", 42},
		// Trailing "_v0" must NOT split (positive integers only) - round-trip
		// as a literal unversioned name.
		{"contacts/something_v0", "contacts", "something_v0", "something_v0", 0},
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
				ObjectType  types.String `tfsdk:"object_type"`
				Name        types.String `tfsdk:"name"`
				Version     types.Int64  `tfsdk:"version"`
				Unversioned types.Bool   `tfsdk:"unversioned"`
				HubspotName types.String `tfsdk:"hubspot_name"`
			}
			for attr, target := range map[string]interface{}{
				"object_type":  &got.ObjectType,
				"name":         &got.Name,
				"version":      &got.Version,
				"unversioned":  &got.Unversioned,
				"hubspot_name": &got.HubspotName,
			} {
				if diags := resp.State.GetAttribute(context.Background(), path.Root(attr), target); diags.HasError() {
					t.Fatalf("read %s: %v", attr, diags)
				}
			}
			if got.ObjectType.ValueString() != tc.wantObject {
				t.Errorf("object_type=%q, want %q", got.ObjectType.ValueString(), tc.wantObject)
			}
			if got.Name.ValueString() != tc.wantName {
				t.Errorf("name=%q, want %q", got.Name.ValueString(), tc.wantName)
			}
			if got.HubspotName.ValueString() != tc.wantHubspotName {
				t.Errorf("hubspot_name=%q, want %q", got.HubspotName.ValueString(), tc.wantHubspotName)
			}
			if tc.wantVersion == 0 {
				if !got.Unversioned.IsNull() || !got.Version.IsNull() {
					t.Errorf("expected version and unversioned null for id=%q", tc.id)
				}
			} else if got.Version.ValueInt64() != tc.wantVersion {
				t.Errorf("version=%d, want %d", got.Version.ValueInt64(), tc.wantVersion)
			}
		})
	}
}

func TestImportState_Invalid(t *testing.T) {
	cases := []struct {
		id        string
		wantSubst string // substring that must appear in the diagnostic
	}{
		{"", "Expected exactly one"},
		{"contacts", "Expected exactly one"},
		{"/foo", "Expected exactly one"},
		{"contacts/", "Expected exactly one"},
		{"contacts/foo/bar", "Expected exactly one"},
		{"Contacts/foo", "Invalid object_type"},
		{"contact/foo", "Invalid object_type"},
		{"3-12345/foo", "Invalid object_type"},
		{"2-/foo", "Invalid object_type"},
		{"contacts/Foo", "Invalid name"},
		{"contacts/foo-bar", "Invalid name"},
		{"contacts/_leading", "Invalid name"},
		{"contacts/1leading", "Invalid name"},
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
	t              *testing.T
	mu             map[string]client.PropertyGroup // key = objectType+"/"+name
	requestLog     []string
	deleteResponds int // 0 = 204; 409 = conflict; 400 = bad-request w/ GROUP_WITH_ACTIVE_PROPERTIES subCategory
	// createEcho selects how faithfully POST echoes the group it just stored.
	// "" is the well-behaved case; the other two reproduce what a production
	// portal actually returned. The group is stored
	// correctly either way - only the echo is degraded.
	createEcho string // "" = full | "thin" = no displayOrder | "empty" = no body
}

func newFakeHubSpot(t *testing.T) (*fakeHubSpot, *httptest.Server) {
	t.Helper()
	f := &fakeHubSpot{t: t, mu: make(map[string]client.PropertyGroup)}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHubSpot) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.requestLog = append(f.requestLog, r.Method+" "+r.URL.Path+" "+string(body))

	// Path shapes:
	//   POST /crm/properties/2026-03/{objType}/groups
	//   GET|PATCH|DELETE /crm/properties/2026-03/{objType}/groups/{name}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// crm properties 2026-03 {objType} groups [name]
	if len(parts) < 5 || parts[0] != "crm" || parts[1] != "properties" || parts[2] != "2026-03" || parts[4] != "groups" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	objType := parts[3]

	switch r.Method {
	case "POST":
		var in client.PropertyGroupCreate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Mirror HubSpot's duplicate rejection so adopt-on-create has something
		// to key off.
		if _, exists := f.mu[objType+"/"+in.Name]; exists {
			http.Error(w, `{"message":"Property group already exists"}`, http.StatusConflict)
			return
		}
		pg := client.PropertyGroup{
			Name:         in.Name,
			Label:        in.Label,
			DisplayOrder: in.DisplayOrder,
		}
		f.mu[objType+"/"+in.Name] = pg
		w.Header().Set("Content-Type", "application/json")
		switch f.createEcho {
		case "thin":
			_, _ = fmt.Fprintf(w, `{"name":%q,"label":%q}`, pg.Name, pg.Label)
		case "empty":
			// 201 with no body at all: json.Unmarshal is skipped and the
			// client hands back a zero-valued struct.
			w.WriteHeader(http.StatusCreated)
		default:
			_ = json.NewEncoder(w).Encode(pg)
		}
	case "GET":
		name := parts[5]
		pg, ok := f.mu[objType+"/"+name]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(pg)
	case "PATCH":
		name := parts[5]
		pg, ok := f.mu[objType+"/"+name]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		var in client.PropertyGroupUpdate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Label != nil {
			pg.Label = *in.Label
		}
		if in.DisplayOrder != nil {
			pg.DisplayOrder = *in.DisplayOrder
		}
		f.mu[objType+"/"+name] = pg
		_ = json.NewEncoder(w).Encode(pg)
	case "DELETE":
		name := parts[5]
		if f.deleteResponds == http.StatusConflict {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"message":"Group contains properties","category":"CONFLICT","errors":[{"message":"property foo still references this group"}]}`))
			return
		}
		if f.deleteResponds == http.StatusBadRequest {
			// Mirrors the actual HubSpot response shape observed for non-empty
			// groups: 400 with subCategory PropertyGroupError.GROUP_WITH_ACTIVE_PROPERTIES.
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"Can't delete or purge a group with active properties","category":"VALIDATION_ERROR","subCategory":"PropertyGroupError.GROUP_WITH_ACTIVE_PROPERTIES"}`))
			return
		}
		delete(f.mu, objType+"/"+name)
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

// buildPlan turns the given model into a tfsdk.Plan with the resource schema.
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

	// Create with display_order null → should send -1.
	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("contacts"),
		Name:         types.StringValue("sales_metadata"),
		Unversioned:  types.BoolValue(true),
		Label:        types.StringValue("Sales Metadata"),
		DisplayOrder: types.Int64Null(),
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
	if state.ID.ValueString() != "contacts/sales_metadata" {
		t.Errorf("ID=%q, want contacts/sales_metadata", state.ID.ValueString())
	}
	if state.DisplayOrder.ValueInt64() != -1 {
		t.Errorf("DisplayOrder=%d, want -1 (default)", state.DisplayOrder.ValueInt64())
	}

	// Read.
	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	// Update label and display_order.
	updPlan := buildPlan(t, sr, model{
		ID:           types.StringValue("contacts/sales_metadata"),
		ObjectType:   types.StringValue("contacts"),
		Name:         types.StringValue("sales_metadata"),
		Unversioned:  types.BoolValue(true),
		HubspotName:  types.StringValue("sales_metadata"),
		Label:        types.StringValue("Sales Metadata v2"),
		DisplayOrder: types.Int64Value(5),
	})
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var updated model
	_ = updResp.State.Get(ctx, &updated)
	if updated.Label.ValueString() != "Sales Metadata v2" {
		t.Errorf("Label=%q, want Sales Metadata v2", updated.Label.ValueString())
	}
	if updated.DisplayOrder.ValueInt64() != 5 {
		t.Errorf("DisplayOrder=%d, want 5", updated.DisplayOrder.ValueInt64())
	}

	// Delete (happy path).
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

	// State exists but server has nothing.
	st := buildState(t, sr, model{
		ID:          types.StringValue("contacts/missing"),
		ObjectType:  types.StringValue("contacts"),
		Name:        types.StringValue("missing"),
		Unversioned: types.BoolValue(true),
		HubspotName: types.StringValue("missing"),
		Label:       types.StringValue("X"),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("expected no error, got %v", resp.Diagnostics)
	}
	// Raw should now be null (resource removed).
	if !resp.State.Raw.IsNull() {
		t.Errorf("expected state cleared after 404")
	}
}

func TestRead_DetectsNameDrift(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Seed the fake with a group whose remote name differs from state.
	f.mu["contacts/sales_metadata"] = client.PropertyGroup{
		Name:  "sales_metadata_normalised",
		Label: "X",
	}
	st := buildState(t, sr, model{
		ID:          types.StringValue("contacts/sales_metadata"),
		ObjectType:  types.StringValue("contacts"),
		Name:        types.StringValue("sales_metadata"),
		Unversioned: types.BoolValue(true),
		HubspotName: types.StringValue("sales_metadata"),
		Label:       types.StringValue("X"),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic for name drift, got none")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "diverged") {
		t.Errorf("expected divergence summary, got %q", resp.Diagnostics.Errors()[0].Summary())
	}
}

func TestDelete_409_NotEmpty_StructuredError(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/sales_metadata"] = client.PropertyGroup{Name: "sales_metadata", Label: "X"}
	f.deleteResponds = http.StatusConflict

	st := buildState(t, sr, model{
		ID:          types.StringValue("contacts/sales_metadata"),
		ObjectType:  types.StringValue("contacts"),
		Name:        types.StringValue("sales_metadata"),
		Unversioned: types.BoolValue(true),
		HubspotName: types.StringValue("sales_metadata"),
		Label:       types.StringValue("X"),
	})
	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic on 409")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Summary(), "not empty") {
		t.Errorf("summary should mention 'not empty', got %q", d.Summary())
	}
	if !strings.Contains(d.Detail(), "terraform state rm") {
		t.Errorf("detail should mention `terraform state rm` remediation, got %q", d.Detail())
	}
	if !strings.Contains(d.Detail(), "property foo still references this group") {
		t.Errorf("detail should surface inner API error messages, got %q", d.Detail())
	}
}

// TestDelete_400_GroupWithActiveProperties_StructuredError pins the
// alternate response shape HubSpot returns for the same situation: 400 with
// subCategory PropertyGroupError.GROUP_WITH_ACTIVE_PROPERTIES. We hit this
// in the field and the original 409-only handler fell through to the
// generic "Failed to delete property group" message.
func TestDelete_400_GroupWithActiveProperties_StructuredError(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/sales_metadata"] = client.PropertyGroup{Name: "sales_metadata", Label: "X"}
	f.deleteResponds = http.StatusBadRequest

	st := buildState(t, sr, model{
		ID:          types.StringValue("contacts/sales_metadata"),
		ObjectType:  types.StringValue("contacts"),
		Name:        types.StringValue("sales_metadata"),
		Unversioned: types.BoolValue(true),
		HubspotName: types.StringValue("sales_metadata"),
		Label:       types.StringValue("X"),
	})
	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic on 400 GROUP_WITH_ACTIVE_PROPERTIES")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Summary(), "not empty") {
		t.Errorf("summary should mention 'not empty', got %q", d.Summary())
	}
	if !strings.Contains(d.Detail(), "archived") {
		t.Errorf("detail should explain archived-counts-as-active gotcha, got %q", d.Detail())
	}
	if !strings.Contains(d.Detail(), "terraform state rm") {
		t.Errorf("detail should mention `terraform state rm` remediation, got %q", d.Detail())
	}
}

func TestCreate_DefaultsDisplayOrderToMinusOne_OnTheWire(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("contacts"),
		Name:         types.StringValue("sales_metadata"),
		Unversioned:  types.BoolValue(true),
		Label:        types.StringValue("X"),
		DisplayOrder: types.Int64Null(),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	var found bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"displayOrder":-1`) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected POST body to contain displayOrder:-1; requestLog=%v", f.requestLog)
	}
}

func TestUpdate_PatchOmitsName(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/sales_metadata"] = client.PropertyGroup{Name: "sales_metadata", Label: "old"}

	plan := buildPlan(t, sr, model{
		ID:           types.StringValue("contacts/sales_metadata"),
		ObjectType:   types.StringValue("contacts"),
		Name:         types.StringValue("sales_metadata"),
		Unversioned:  types.BoolValue(true),
		HubspotName:  types.StringValue("sales_metadata"),
		Label:        types.StringValue("new"),
		DisplayOrder: types.Int64Value(2),
	})
	state := buildState(t, sr, model{
		ID:          types.StringValue("contacts/sales_metadata"),
		ObjectType:  types.StringValue("contacts"),
		Name:        types.StringValue("sales_metadata"),
		Unversioned: types.BoolValue(true),
		HubspotName: types.StringValue("sales_metadata"),
		Label:       types.StringValue("old"),
	})
	resp := &resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") {
			if strings.Contains(entry, `"name"`) {
				t.Errorf("PATCH body must not contain 'name': %s", entry)
			}
			if !strings.Contains(entry, `"label":"new"`) {
				t.Errorf("PATCH body should contain new label: %s", entry)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Versioning - schema-level validation and HubSpot-name composition
// ---------------------------------------------------------------------------

func buildConfigForValidate(t *testing.T, sr *resource.SchemaResponse, m model) tfsdk.Config {
	t.Helper()
	// tfsdk.Config has no Set method, so build a Plan first and reuse its Raw.
	p := buildPlan(t, sr, m)
	return tfsdk.Config{Schema: sr.Schema, Raw: p.Raw}
}

func TestValidateConfig_Versioning(t *testing.T) {
	r := &Resource{}
	sr := schemaResponse(t)

	mk := func(version types.Int64, unversioned types.Bool) model {
		return model{
			ObjectType:  types.StringValue("contacts"),
			Name:        types.StringValue("sales_metadata"),
			Version:     version,
			Unversioned: unversioned,
			Label:       types.StringValue("Sales Metadata"),
		}
	}

	cases := []struct {
		name      string
		m         model
		wantError bool
		wantSubst string
	}{
		{"neither set", mk(types.Int64Null(), types.BoolNull()), false, ""},
		{"unversioned=false without version", mk(types.Int64Null(), types.BoolValue(false)), true, "needs a version"},
		{"both set", mk(types.Int64Value(3), types.BoolValue(true)), true, "mutually exclusive"},
		{"version only", mk(types.Int64Value(1), types.BoolNull()), false, ""},
		{"unversioned only", mk(types.Int64Null(), types.BoolValue(true)), false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := buildConfigForValidate(t, sr, tc.m)
			resp := &resource.ValidateConfigResponse{}
			r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: cfg}, resp)
			if got := resp.Diagnostics.HasError(); got != tc.wantError {
				t.Fatalf("HasError=%v want %v; diags=%v", got, tc.wantError, resp.Diagnostics)
			}
			if tc.wantError {
				combined := ""
				for _, d := range resp.Diagnostics.Errors() {
					combined += d.Summary() + " " + d.Detail() + " "
				}
				if !strings.Contains(combined, tc.wantSubst) {
					t.Errorf("expected diagnostic mentioning %q; got %q", tc.wantSubst, combined)
				}
			}
		})
	}
}

func TestCreate_VersionedSendsSuffixedName(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("sales_metadata"),
		Version:    types.Int64Value(3),
		Label:      types.StringValue("Sales Metadata"),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}

	var sawSuffixedPost bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"name":"sales_metadata_v3"`) {
			sawSuffixedPost = true
			break
		}
	}
	if !sawSuffixedPost {
		t.Errorf("expected POST body to contain name=sales_metadata_v3; requestLog=%v", f.requestLog)
	}

	var got model
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if got.HubspotName.ValueString() != "sales_metadata_v3" {
		t.Errorf("hubspot_name=%q, want sales_metadata_v3", got.HubspotName.ValueString())
	}
	if got.ID.ValueString() != "contacts/sales_metadata_v3" {
		t.Errorf("id=%q, want contacts/sales_metadata_v3", got.ID.ValueString())
	}
	if got.Name.ValueString() != "sales_metadata" {
		t.Errorf("name=%q should remain the user-facing base, want sales_metadata", got.Name.ValueString())
	}
}

func TestCreate_AdoptsExistingGroupOnConflict(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Orphan: group already exists in HubSpot but not in state.
	f.mu["contacts/scoring_v1"] = client.PropertyGroup{
		Name: "scoring_v1", Label: "Scoring", DisplayOrder: 3,
	}

	plan := buildPlan(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("scoring"),
		Version:    types.Int64Value(1),
		Label:      types.StringValue("Scoring"),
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
	if state.HubspotName.ValueString() != "scoring_v1" {
		t.Errorf("hubspot_name=%q, want scoring_v1", state.HubspotName.ValueString())
	}
	if state.ID.ValueString() != "contacts/scoring_v1" {
		t.Errorf("ID=%q, want contacts/scoring_v1", state.ID.ValueString())
	}
}

// ---------------------------------------------------------------------------
// Degraded create echoes.
//
// The regression these cover cost a production apply:
// the portal answered every property-group POST without a `displayOrder`
// field. Decoded into a non-pointer int64 that reads as 0, and recorded
// blindly, it contradicted the config-pinned display_order - OpenTofu rejected
// the result as "Provider produced inconsistent result after apply" and
// tainted every group, whose replace would then have archived groups HubSpot
// had created correctly. Every pre-existing test faked a complete echo, so
// nothing caught it.
// ---------------------------------------------------------------------------

func TestCreate_ThinEcho_KeepsConfiguredDisplayOrder(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "thin"
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("companies"),
		Name:         types.StringValue("health_score"),
		Version:      types.Int64Value(1),
		Label:        types.StringValue("Health Score"),
		DisplayOrder: types.Int64Value(7),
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
	// The planned value must survive: anything else is the taint.
	if state.DisplayOrder.ValueInt64() != 7 {
		t.Errorf("display_order=%d, want 7 (the configured value)", state.DisplayOrder.ValueInt64())
	}
	if state.ID.ValueString() != "companies/health_score_v1" {
		t.Errorf("ID=%q, want companies/health_score_v1", state.ID.ValueString())
	}
	// The read-back saw the stored order, so there is nothing to warn about.
	if resp.Diagnostics.WarningsCount() != 0 {
		t.Errorf("unexpected warning: %v", resp.Diagnostics.Warnings())
	}
}

func TestCreate_EmptyEcho_RecoveredByReadBack(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("companies"),
		Name:         types.StringValue("identity"),
		Version:      types.Int64Value(1),
		Label:        types.StringValue("Identity & External Keys"),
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
	// Without the read-back the name is "" and the ID collapses to "companies/".
	if state.HubspotName.ValueString() != "identity_v1" {
		t.Errorf("hubspot_name=%q, want identity_v1", state.HubspotName.ValueString())
	}
	if state.ID.ValueString() != "companies/identity_v1" {
		t.Errorf("ID=%q, want companies/identity_v1", state.ID.ValueString())
	}
	if state.DisplayOrder.ValueInt64() != 1 {
		t.Errorf("display_order=%d, want 1", state.DisplayOrder.ValueInt64())
	}
}

func TestCreate_AdoptedGroup_KeepsPlannedOrderAndWarns(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	// A pre-existing group carrying a different display_order - the shape a
	// partial apply leaves behind.
	f.mu["contacts/scoring_v1"] = client.PropertyGroup{
		Name: "scoring_v1", Label: "Scoring", DisplayOrder: 3,
	}
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, model{
		ObjectType:   types.StringValue("contacts"),
		Name:         types.StringValue("scoring"),
		Version:      types.Int64Value(1),
		Label:        types.StringValue("Scoring"),
		DisplayOrder: types.Int64Value(9),
	})
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create should adopt, not error: %v", resp.Diagnostics)
	}

	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	// Recording the adopted 3 would taint. Keep 9 and let the next plan show
	// the drift for Update to reconcile.
	if state.DisplayOrder.ValueInt64() != 9 {
		t.Errorf("display_order=%d, want 9 (the configured value)", state.DisplayOrder.ValueInt64())
	}
	var warned bool
	for _, w := range resp.Diagnostics.Warnings() {
		if strings.Contains(w.Summary(), "display_order differs") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("expected a display_order divergence warning, got %v", resp.Diagnostics.Warnings())
	}
}
