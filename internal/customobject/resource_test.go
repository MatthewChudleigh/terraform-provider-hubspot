package customobject

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rsschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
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

func TestValidate_Name(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"machine", true},
		{"car_part", true},
		{"a1", true},
		{"", false},
		{"Machine", false},
		{"_leading", false},
		{"1leading", false},
		{"car-part", false},
		{"car part", false},
		{strings.Repeat("a", 101), false},
	}
	vs := nameValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("name=%q: valid=%v want %v", tc.in, errs == 0, tc.valid)
			}
		})
	}
}

func TestValidate_Label(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"Machine", true},
		{"X", true},
		{"", false},
		{"   ", false},
		{"\t\n", false},
		{strings.Repeat("L", 256), false},
	}
	vs := labelValidators()
	for _, tc := range cases {
		errs, _ := runStringValidators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Errorf("label=%q: valid=%v want %v", tc.in, errs == 0, tc.valid)
		}
	}
}

func TestValidate_PropertyName(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"model", true},
		{"serial_number", true},
		{"", false},
		{"Model", false},
		{"1model", false},
		{"model-name", false},
	}
	vs := propertyNameValidators()
	for _, tc := range cases {
		errs, _ := runStringValidators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Errorf("property_name=%q: valid=%v want %v", tc.in, errs == 0, tc.valid)
		}
	}
}

func TestValidate_ObjectTypeID(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"2-12345", true},
		{"2-1", true},
		{"", false},
		{"contacts", false},
		{"3-12345", false},
		{"2-", false},
		{"2-abc", false},
		{" 2-1", false},
	}
	vs := objectTypeIDValidators()
	for _, tc := range cases {
		errs, _ := runStringValidators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Errorf("object_type_id=%q: valid=%v want %v", tc.in, errs == 0, tc.valid)
		}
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
		t.Fatalf("schema diagnostics: %v", resp.Diagnostics)
	}

	get := func(name string) rsschema.Attribute {
		a, ok := resp.Schema.Attributes[name]
		if !ok {
			t.Fatalf("missing attribute %q", name)
		}
		return a
	}

	// ForceNew immutables.
	for _, n := range []string{"name", "label_singular", "label_plural", "primary_display_property"} {
		a, ok := get(n).(rsschema.StringAttribute)
		if !ok {
			t.Fatalf("%s must be StringAttribute", n)
		}
		if !a.Required {
			t.Errorf("%s should be Required", n)
		}
		if len(a.PlanModifiers) == 0 {
			t.Errorf("%s should carry RequiresReplace", n)
		}
	}

	if a, ok := get("secondary_display_properties").(rsschema.ListAttribute); !ok {
		t.Fatalf("secondary_display_properties wrong type")
	} else if len(a.PlanModifiers) == 0 {
		t.Errorf("secondary_display_properties should carry RequiresReplace")
	}

	if a, ok := get("initial_properties").(rsschema.ListNestedAttribute); !ok {
		t.Fatalf("initial_properties wrong type")
	} else {
		if !a.Required {
			t.Errorf("initial_properties should be Required")
		}
		if len(a.PlanModifiers) == 0 {
			t.Errorf("initial_properties should carry RequiresReplace")
		}
	}

	// Mutable.
	if a, ok := get("required_properties").(rsschema.SetAttribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("required_properties must be Optional+Computed Set")
	} else if len(a.PlanModifiers) != 0 {
		t.Errorf("required_properties must not carry RequiresReplace")
	}
	if a, ok := get("searchable_properties").(rsschema.SetAttribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("searchable_properties must be Optional+Computed Set")
	}
	if a, ok := get("associations").(rsschema.SetNestedAttribute); !ok || !a.Optional || !a.Computed {
		t.Errorf("associations must be Optional+Computed Set")
	} else if len(a.PlanModifiers) != 0 {
		t.Errorf("associations must not carry RequiresReplace")
	}

	// Computed identity / read-only.
	for _, n := range []string{"id", "object_type_id", "fully_qualified_name"} {
		a, ok := get(n).(rsschema.StringAttribute)
		if !ok || !a.Computed {
			t.Errorf("%s must be Computed string", n)
		}
	}
	if a, ok := get("archived").(rsschema.BoolAttribute); !ok || !a.Computed {
		t.Errorf("archived must be Computed bool")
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
	return &resource.ImportStateResponse{
		State: tfsdk.State{
			Schema: sresp.Schema,
			Raw:    tftypes.NewValue(sresp.Schema.Type().TerraformType(context.Background()), nil),
		},
	}
}

func TestImportState_Valid(t *testing.T) {
	// ImportState reads the schema back (to seed secondary_display_properties),
	// so it needs a configured client. The framework always configures a
	// resource before ImportResourceState, so this mirrors real usage.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	for _, id := range []string{"2-12345", "2-1", "2-9999999"} {
		t.Run(id, func(t *testing.T) {
			f.schemas[id] = &client.CustomObjectSchema{
				Name:         "thing",
				ObjectTypeID: id,
				Labels:       client.SchemaLabels{Singular: "Thing", Plural: "Things"},
			}
			resp := newImportResp(t)
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: id}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
			}
			var got struct {
				ID           types.String `tfsdk:"id"`
				ObjectTypeID types.String `tfsdk:"object_type_id"`
			}
			for attr, target := range map[string]interface{}{
				"id":             &got.ID,
				"object_type_id": &got.ObjectTypeID,
			} {
				if diags := resp.State.GetAttribute(context.Background(), path.Root(attr), target); diags.HasError() {
					t.Fatalf("read %s: %v", attr, diags)
				}
			}
			if got.ID.ValueString() != id || got.ObjectTypeID.ValueString() != id {
				t.Errorf("id=%q object_type_id=%q want both %q", got.ID.ValueString(), got.ObjectTypeID.ValueString(), id)
			}
		})
	}
}

func TestImportState_Invalid(t *testing.T) {
	r := &Resource{}
	for _, id := range []string{"", "contacts", "12345", "2-", "2-abc", "3-12345", "2-12345/extra"} {
		t.Run(id, func(t *testing.T) {
			resp := newImportResp(t)
			r.ImportState(context.Background(), resource.ImportStateRequest{ID: id}, resp)
			if !resp.Diagnostics.HasError() {
				t.Fatalf("expected error diagnostic for id=%q", id)
			}
			if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "Invalid import ID") {
				t.Errorf("unexpected summary: %q", resp.Diagnostics.Errors()[0].Summary())
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Fake HubSpot server
// ---------------------------------------------------------------------------

type fakeHubSpot struct {
	t             *testing.T
	mu            sync.Mutex
	schemas       map[string]*client.CustomObjectSchema // keyed by objectTypeId
	assocs        map[string]map[string]client.SchemaAssociation
	nextSchemaID  int
	nextAssocID   int
	requestLog    []string
	purgeResponds int    // 0 = 204; non-zero = that status code
	purgeMsg      string // error body when purgeResponds != 0
	// purgeNoOps models a purge that answers 204 and changes nothing - what a
	// request to a retired route looks like from the client's side. The purge
	// is only believed once the schema stops resolving, so this must surface as
	// an error rather than a clean destroy.
	purgeNoOps bool
	// staleReadsAfterPatch models HubSpot's eventually-consistent schema PATCH:
	// that many GETs after a PATCH answer with the schema as it was BEFORE the
	// PATCH, then the fake converges. Zero means every read is fresh.
	staleReadsAfterPatch int
	staleSchema          *client.CustomObjectSchema
	staleReadsLeft       int
	// labels answers GET /crm/associations/2026-03/{from}/{to}/labels, keyed
	// "from/to". A pair with no entry answers an empty list.
	labels map[string][]client.AssociationLabel
}

func newFakeHubSpot(t *testing.T) (*fakeHubSpot, *httptest.Server) {
	t.Helper()
	f := &fakeHubSpot{
		t:            t,
		schemas:      map[string]*client.CustomObjectSchema{},
		assocs:       map[string]map[string]client.SchemaAssociation{},
		labels:       map[string][]client.AssociationLabel{},
		nextSchemaID: 12345,
		nextAssocID:  1,
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHubSpot) lookupSchemaByKey(key string) (*client.CustomObjectSchema, string) {
	// HubSpot accepts both name and objectTypeId in the path. We index by id;
	// fall back to a linear scan over name when the key is not an id.
	if s, ok := f.schemas[key]; ok {
		return s, key
	}
	for id, s := range f.schemas {
		if s.Name == key {
			return s, id
		}
	}
	return nil, ""
}

func (f *fakeHubSpot) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	// RequestURI, not Path: archive and purge are the same route distinguished
	// only by ?archived=true, so a log without the query cannot tell them apart.
	f.requestLog = append(f.requestLog, r.Method+" "+r.URL.RequestURI()+" "+string(body))

	path := strings.TrimPrefix(r.URL.Path, "/")
	parts := strings.Split(path, "/")

	// GET /crm/associations/2026-03/{from}/{to}/labels
	if r.Method == "GET" && len(parts) == 6 && parts[0] == "crm" && parts[1] == "associations" && parts[5] == "labels" {
		results := f.labels[parts[3]+"/"+parts[4]]
		if results == nil {
			results = []client.AssociationLabel{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
		return
	}

	// POST /crm-object-schemas/2026-03/schemas
	if r.Method == "POST" && len(parts) == 3 && parts[2] == "schemas" {
		var in client.CustomObjectSchemaCreate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id := fmt.Sprintf("2-%d", f.nextSchemaID)
		f.nextSchemaID++
		props := make([]client.Property, 0, len(in.Properties))
		for _, p := range in.Properties {
			props = append(props, client.Property{
				Name: p.Name, Label: p.Label, Type: p.Type, FieldType: p.FieldType, GroupName: p.GroupName,
			})
		}
		s := &client.CustomObjectSchema{
			Name:                       in.Name,
			ObjectTypeID:               id,
			FullyQualifiedName:         "p12345_" + in.Name,
			Labels:                     in.Labels,
			PrimaryDisplayProperty:     in.PrimaryDisplayProperty,
			SecondaryDisplayProperties: in.SecondaryDisplayProperties,
			RequiredProperties:         in.RequiredProperties,
			SearchableProperties:       in.SearchableProperties,
			Properties:                 props,
		}
		f.schemas[id] = s
		f.assocs[id] = map[string]client.SchemaAssociation{}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s)
		return
	}

	// /crm-object-schemas/2026-03/schemas/{key}[...]
	if len(parts) < 4 || parts[0] != "crm-object-schemas" || parts[1] != "2026-03" || parts[2] != "schemas" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	key := parts[3]
	schema, id := f.lookupSchemaByKey(key)

	// .../associations[/id]
	if len(parts) >= 5 && parts[4] == "associations" {
		if schema == nil {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		switch {
		case r.Method == "POST" && len(parts) == 5:
			var in client.SchemaAssociation
			_ = json.Unmarshal(body, &in)
			// HubSpot enforces one unlabelled association definition per
			// (from, to) pair and rejects a duplicate with this 400. Modelled
			// here because it is the collision an imported schema hits: import
			// records no associations, so Update re-POSTs one that exists.
			for _, existing := range schema.Associations {
				if existing.FromObjectTypeID == id && existing.ToObjectTypeID == in.ToObjectTypeID {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(fmt.Sprintf(
						`{"message":"Association definition label \"\" already exists for portal 12345 on ObjectType pair %s-%s"}`,
						id, in.ToObjectTypeID)))
					return
				}
			}
			in.ID = fmt.Sprintf("a%d", f.nextAssocID)
			f.nextAssocID++
			in.FromObjectTypeID = id
			f.assocs[id][in.ID] = in
			schema.Associations = append(schema.Associations, in)
			_ = json.NewEncoder(w).Encode(in)
			return
		case r.Method == "DELETE" && len(parts) == 6:
			aid := parts[5]
			delete(f.assocs[id], aid)
			filtered := schema.Associations[:0]
			for _, a := range schema.Associations {
				if a.ID != aid {
					filtered = append(filtered, a)
				}
			}
			schema.Associations = filtered
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Error(w, "bad assoc path", http.StatusNotFound)
		return
	}

	// /crm-object-schemas/2026-03/schemas/{key}
	if len(parts) == 4 {
		if schema == nil && r.Method != "POST" {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		switch r.Method {
		case "GET":
			if f.staleReadsLeft > 0 && f.staleSchema != nil && f.staleSchema.ObjectTypeID == id {
				f.staleReadsLeft--
				_ = json.NewEncoder(w).Encode(f.staleSchema)
				return
			}
			_ = json.NewEncoder(w).Encode(schema)
		case "PATCH":
			var in client.CustomObjectSchemaUpdate
			_ = json.Unmarshal(body, &in)
			if f.staleReadsAfterPatch > 0 {
				before := *schema
				before.RequiredProperties = append([]string(nil), schema.RequiredProperties...)
				before.SearchableProperties = append([]string(nil), schema.SearchableProperties...)
				f.staleSchema = &before
				f.staleReadsLeft = f.staleReadsAfterPatch
			}
			if in.RequiredProperties != nil {
				schema.RequiredProperties = in.RequiredProperties
			}
			if in.SearchableProperties != nil {
				schema.SearchableProperties = in.SearchableProperties
			}
			_ = json.NewEncoder(w).Encode(schema)
		case "DELETE":
			// The hard delete is the same route with ?archived=true - it acts on
			// the archived copy. Without it, DELETE archives.
			if r.URL.Query().Get("archived") != "true" {
				schema.Archived = true
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if f.purgeResponds != 0 {
				w.WriteHeader(f.purgeResponds)
				_, _ = w.Write([]byte(f.purgeMsg))
				return
			}
			if !f.purgeNoOps {
				delete(f.schemas, id)
				delete(f.assocs, id)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	}

	http.Error(w, "unhandled", http.StatusNotFound)
}

func newTestClient(srv *httptest.Server) *client.Client {
	return client.New(client.Config{
		AccessToken: "test-token",
		BaseURL:     srv.URL,
		// Keep the purge read-back loop, drop its sleeps: a fake portal answers
		// instantly, so waiting out the real ~30s schedule would only slow the
		// suite down.
		PurgeVerifyDelays: []time.Duration{0, 0, 0},
	})
}

// ---------------------------------------------------------------------------
// Test helpers - building plan/state values
// ---------------------------------------------------------------------------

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
	m = nullCollections(m)
	p := tfsdk.Plan{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := p.Set(ctx, &m); diags.HasError() {
		t.Fatalf("buildPlan: %v", diags)
	}
	return p
}

func buildState(t *testing.T, sr *resource.SchemaResponse, m model) tfsdk.State {
	t.Helper()
	ctx := context.Background()
	m = nullCollections(m)
	s := tfsdk.State{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil),
	}
	if diags := s.Set(ctx, &m); diags.HasError() {
		t.Fatalf("buildState: %v", diags)
	}
	return s
}

func initialPropList(t *testing.T, ps ...initialPropertyModel) types.List {
	t.Helper()
	if len(ps) == 0 {
		return types.ListNull(types.ObjectType{AttrTypes: initialPropertyAttrTypes()})
	}
	v, diags := types.ListValueFrom(context.Background(), types.ObjectType{AttrTypes: initialPropertyAttrTypes()}, ps)
	if diags.HasError() {
		t.Fatalf("initialPropList: %v", diags)
	}
	return v
}

func stringList(t *testing.T, vals ...string) types.List {
	t.Helper()
	if len(vals) == 0 {
		return types.ListNull(types.StringType)
	}
	v, diags := types.ListValueFrom(context.Background(), types.StringType, vals)
	if diags.HasError() {
		t.Fatalf("stringList: %v", diags)
	}
	return v
}

func stringSet(t *testing.T, vals ...string) types.Set {
	t.Helper()
	if len(vals) == 0 {
		return types.SetNull(types.StringType)
	}
	v, diags := types.SetValueFrom(context.Background(), types.StringType, vals)
	if diags.HasError() {
		t.Fatalf("stringSet: %v", diags)
	}
	return v
}

func assocSet(t *testing.T, ms ...associationModel) types.Set {
	t.Helper()
	elemType := types.ObjectType{AttrTypes: associationAttrTypes()}
	if len(ms) == 0 {
		return types.SetNull(elemType)
	}
	v, diags := types.SetValueFrom(context.Background(), elemType, ms)
	if diags.HasError() {
		t.Fatalf("assocSet: %v", diags)
	}
	return v
}

// nullCollections fills every collection-typed model field with the right
// typed-null. The terraform-plugin-framework's tfsdk.Plan.Set refuses to
// accept a bare `types.Set{}` because it lacks element-type metadata.
func nullCollections(m model) model {
	if m.SecondaryDisplayProperties.IsNull() && m.SecondaryDisplayProperties.ElementType(context.Background()) == nil {
		m.SecondaryDisplayProperties = types.ListNull(types.StringType)
	}
	if m.RequiredProperties.IsNull() && m.RequiredProperties.ElementType(context.Background()) == nil {
		m.RequiredProperties = types.SetNull(types.StringType)
	}
	if m.SearchableProperties.IsNull() && m.SearchableProperties.ElementType(context.Background()) == nil {
		m.SearchableProperties = types.SetNull(types.StringType)
	}
	if m.InitialProperties.IsNull() && m.InitialProperties.ElementType(context.Background()) == nil {
		m.InitialProperties = types.ListNull(types.ObjectType{AttrTypes: initialPropertyAttrTypes()})
	}
	if m.Associations.IsNull() && m.Associations.ElementType(context.Background()) == nil {
		m.Associations = types.SetNull(types.ObjectType{AttrTypes: associationAttrTypes()})
	}
	return m
}

// basicPlan returns a minimal valid create-plan model used across happy-path
// tests.
func basicPlan(t *testing.T) model {
	return nullCollections(model{
		Name:                   types.StringValue("machine"),
		LabelSingular:          types.StringValue("Machine"),
		LabelPlural:            types.StringValue("Machines"),
		PrimaryDisplayProperty: types.StringValue("model"),
		InitialProperties: initialPropList(t, initialPropertyModel{
			Name:      types.StringValue("model"),
			Label:     types.StringValue("Model"),
			Type:      types.StringValue("string"),
			FieldType: types.StringValue("text"),
		}),
	})
}

// ---------------------------------------------------------------------------
// Lifecycle - Create, Read, Update, Delete
// ---------------------------------------------------------------------------

func TestLifecycle_CRUD(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Create.
	plan := buildPlan(t, sr, basicPlan(t))
	createResp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	if diags := createResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if !strings.HasPrefix(state.ID.ValueString(), "2-") {
		t.Errorf("expected id to be 2-<digits>, got %q", state.ID.ValueString())
	}
	if state.ObjectTypeID.ValueString() != state.ID.ValueString() {
		t.Errorf("object_type_id (%q) should match id (%q)", state.ObjectTypeID.ValueString(), state.ID.ValueString())
	}
	// required_properties must echo back the primary display, even though the
	// user didn't list it.
	var req []string
	_ = state.RequiredProperties.ElementsAs(ctx, &req, false)
	found := false
	for _, x := range req {
		if x == "model" {
			found = true
		}
	}
	if !found {
		t.Errorf("required_properties should include primary display 'model', got %v", req)
	}

	// Read.
	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}

	// Update mutable fields (add searchable_properties).
	updPlanModel := basicPlan(t)
	updPlanModel.ID = state.ID
	updPlanModel.ObjectTypeID = state.ObjectTypeID
	updPlanModel.SearchableProperties = stringSet(t, "model")
	updPlan := buildPlan(t, sr, updPlanModel)
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	// PATCH body must NOT carry name/labels/initial_properties - only the
	// schema-mutable subset.
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") && strings.Contains(entry, "/schemas/") {
			for _, banned := range []string{`"name"`, `"labels"`, `"primaryDisplayProperty"`, `"properties"`} {
				if strings.Contains(entry, banned) {
					t.Errorf("PATCH body must not contain %s: %s", banned, entry)
				}
			}
		}
	}

	// Delete.
	delResp := &resource.DeleteResponse{State: updResp.State}
	r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", delResp.Diagnostics)
	}
	// We expect both an archive DELETE and a purge DELETE. They share a route;
	// ?archived=true is what makes the second one a hard delete.
	var sawArchive, sawPurge bool
	for _, entry := range f.requestLog {
		if !strings.HasPrefix(entry, "DELETE ") || !strings.Contains(entry, "/schemas/") {
			continue
		}
		if strings.Contains(strings.Fields(entry)[1], "archived=true") {
			sawPurge = true
		} else {
			sawArchive = true
		}
	}
	if !sawArchive || !sawPurge {
		t.Errorf("expected both archive and purge DELETEs; log=%v", f.requestLog)
	}
}

func TestCreate_RejectsPrimaryNotInInitialProperties(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := basicPlan(t)
	m.PrimaryDisplayProperty = types.StringValue("nonexistent")
	plan := buildPlan(t, sr, m)
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error when primary_display_property missing from initial_properties")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Summary(), "primary_display_property") {
		t.Errorf("summary should mention primary_display_property, got %q", d.Summary())
	}
}

func TestCreate_AutoInjectsPrimaryIntoRequired(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// User leaves required_properties null. Server should still see "model".
	plan := buildPlan(t, sr, basicPlan(t))
	resp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, "/schemas") {
			if !strings.Contains(entry, `"requiredProperties":["model"]`) {
				t.Errorf("POST body should include requiredProperties=[model]: %s", entry)
			}
		}
	}
}

func TestRead_NotFound_RemovesFromState(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	st := buildState(t, sr, model{
		ID:           types.StringValue("2-99999"),
		ObjectTypeID: types.StringValue("2-99999"),
		Name:         types.StringValue("missing"),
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

func TestRead_DetectsNameDrift(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	id := "2-77777"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "machine_renamed",
		ObjectTypeID: id,
		Labels:       client.SchemaLabels{Singular: "Machine", Plural: "Machines"},
	}

	st := buildState(t, sr, model{
		ID:           types.StringValue(id),
		ObjectTypeID: types.StringValue(id),
		Name:         types.StringValue("machine"),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic for name drift")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "diverged") {
		t.Errorf("expected divergence summary, got %q", resp.Diagnostics.Errors()[0].Summary())
	}
}

func TestDelete_PurgeFailure_SurfacesStructuredError(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	id := "2-55555"
	f.schemas[id] = &client.CustomObjectSchema{Name: "machine", ObjectTypeID: id}
	f.assocs[id] = map[string]client.SchemaAssociation{}
	f.purgeResponds = http.StatusBadRequest
	f.purgeMsg = `{"message":"schema has live records","category":"VALIDATION_ERROR"}`

	st := buildState(t, sr, model{
		ID:           types.StringValue(id),
		ObjectTypeID: types.StringValue(id),
		Name:         types.StringValue("machine"),
	})
	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic when purge fails")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Summary(), "purge") {
		t.Errorf("summary should mention purge, got %q", d.Summary())
	}
	if !strings.Contains(d.Detail(), "terraform state rm") {
		t.Errorf("detail should mention remediation, got %q", d.Detail())
	}
}

// A purge that answers 204 without deleting anything - what a request to a
// retired route looks like - must fail the destroy, not complete it. Reporting
// success here leaves an archived schema still reserving its name while the
// operator believes it is free, and the next create collides with no adopt path
// to recover through.
func TestDelete_PurgeThatChangesNothing_IsNotReportedAsSuccess(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	id := "2-55556"
	f.schemas[id] = &client.CustomObjectSchema{Name: "machine", ObjectTypeID: id}
	f.assocs[id] = map[string]client.SchemaAssociation{}
	f.purgeNoOps = true

	st := buildState(t, sr, model{
		ID:           types.StringValue(id),
		ObjectTypeID: types.StringValue(id),
		Name:         types.StringValue("machine"),
	})
	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected a diagnostic when the schema survives its own purge")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "still resolves") {
		t.Errorf("detail should say the schema still resolves, got %q", resp.Diagnostics.Errors()[0].Detail())
	}
}

// ---------------------------------------------------------------------------
// Associations diff on update
// ---------------------------------------------------------------------------

func TestUpdate_AssociationsDiff_AddsAndRemoves(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Create with one association ("to_a").
	planModel := basicPlan(t)
	planModel.Associations = assocSet(t, associationModel{
		Name:           types.StringValue("link_a"),
		ToObjectTypeID: types.StringValue("2-1111"),
		ID:             types.StringNull(),
	})
	plan := buildPlan(t, sr, planModel)
	createResp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}

	var state model
	_ = createResp.State.Get(ctx, &state)
	id := state.ObjectTypeID.ValueString()

	// Now plan removes "to_a" and adds "to_b" - Update should issue one DELETE
	// and one POST.
	beforeLen := len(f.requestLog)

	updModel := basicPlan(t)
	updModel.ID = state.ID
	updModel.ObjectTypeID = state.ObjectTypeID
	updModel.Associations = assocSet(t, associationModel{
		Name:           types.StringValue("link_b"),
		ToObjectTypeID: types.StringValue("2-2222"),
		ID:             types.StringNull(),
	})
	updPlan := buildPlan(t, sr, updModel)
	updResp := &resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: createResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}

	var sawAssocDelete, sawAssocPost bool
	for _, entry := range f.requestLog[beforeLen:] {
		switch {
		case strings.HasPrefix(entry, "DELETE ") && strings.Contains(entry, "/associations/"):
			sawAssocDelete = true
		case strings.HasPrefix(entry, "POST ") && strings.Contains(entry, "/associations"):
			if strings.Contains(entry, `"toObjectTypeId":"2-2222"`) {
				sawAssocPost = true
			}
		}
	}
	if !sawAssocDelete {
		t.Errorf("expected an associations DELETE; log=%v", f.requestLog[beforeLen:])
	}
	if !sawAssocPost {
		t.Errorf("expected associations POST to 2-2222; log=%v", f.requestLog[beforeLen:])
	}

	// Server side, the schema should now hold exactly one association pointing
	// at 2-2222.
	finalSchema := f.schemas[id]
	if len(finalSchema.Associations) != 1 || finalSchema.Associations[0].ToObjectTypeID != "2-2222" {
		t.Errorf("server associations=%+v, want single 2-2222", finalSchema.Associations)
	}
}

// The schema PATCH is eventually consistent: a GET straight after it can
// still show the pre-PATCH searchable set. Update must poll until the portal
// reflects the request instead of recording the stale read, which contradicts
// the plan and fails the apply with "inconsistent result after apply" even
// though the PATCH landed (seen live adding a property to searchable_properties).
func TestUpdate_SearchableProperties_WaitsForEventualConsistency(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.staleReadsAfterPatch = 2
	r := &Resource{client: newTestClient(srv), settleDelays: []time.Duration{0, 0, 0}}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, basicPlan(t))
	createResp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	_ = createResp.State.Get(ctx, &state)

	beforeLen := len(f.requestLog)
	updModel := basicPlan(t)
	updModel.ID = state.ID
	updModel.ObjectTypeID = state.ObjectTypeID
	updModel.SearchableProperties = stringSet(t, "model", "serial_v1")
	updPlan := buildPlan(t, sr, updModel)
	updResp := &resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: createResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}

	// The recorded state must carry the planned set, not the stale read.
	var after model
	_ = updResp.State.Get(ctx, &after)
	var got []string
	_ = after.SearchableProperties.ElementsAs(ctx, &got, false)
	if !sameStringSet(got, []string{"model", "serial_v1"}) {
		t.Errorf("searchable_properties after update = %v, want [model serial_v1]", got)
	}

	// And it got there by re-reading past the stale answers: one PATCH, then
	// at least three GETs (two stale, one fresh).
	var patches, gets int
	for _, entry := range f.requestLog[beforeLen:] {
		switch {
		case strings.HasPrefix(entry, "PATCH ") && strings.Contains(entry, "/schemas/"):
			patches++
		case strings.HasPrefix(entry, "GET ") && strings.Contains(entry, "/schemas/"):
			gets++
		}
	}
	if patches != 1 || gets < 3 {
		t.Errorf("expected 1 PATCH and >=3 GETs after it, got %d PATCH / %d GET; log=%v", patches, gets, f.requestLog[beforeLen:])
	}
	if f.staleReadsLeft != 0 {
		t.Errorf("fake still had %d stale reads queued - Update stopped polling too early", f.staleReadsLeft)
	}
}

// Read must track only the associations this resource created (by id) and
// ignore HubSpot's auto engagement associations AND association-label
// associations - including label associations to the SAME object type as an
// owned one. Otherwise the resource absorbs them and the plan never converges.
func TestRead_IgnoresEngagementAndLabelAssociations(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Create with one configured association to 2-1111.
	pm := basicPlan(t)
	pm.Associations = assocSet(t, associationModel{
		Name:           types.StringValue("link_owned"),
		ToObjectTypeID: types.StringValue("2-1111"),
		ID:             types.StringNull(),
	})
	createResp := &resource.CreateResponse{State: buildState(t, sr, model{})}
	r.Create(ctx, resource.CreateRequest{Plan: buildPlan(t, sr, pm)}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var state model
	_ = createResp.State.Get(ctx, &state)
	id := state.ObjectTypeID.ValueString()

	var owned []associationModel
	_ = state.Associations.ElementsAs(ctx, &owned, false)
	if len(owned) != 1 {
		t.Fatalf("expected 1 owned association after create, got %d", len(owned))
	}
	ownedID := owned[0].ID.ValueString()

	// Simulate HubSpot adding a standard engagement association (to 0-49) and an
	// association-label association to the SAME object type as the owned one
	// (2-1111). Both must be ignored by Read.
	f.schemas[id].Associations = append(f.schemas[id].Associations,
		client.SchemaAssociation{ID: "eng1", FromObjectTypeID: id, ToObjectTypeID: "0-49", Name: "email_to_x"},
		client.SchemaAssociation{ID: "label1", FromObjectTypeID: id, ToObjectTypeID: "2-1111", Name: "role_label"},
	)

	readResp := &resource.ReadResponse{State: createResp.State}
	r.Read(ctx, resource.ReadRequest{State: createResp.State}, readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("read: %v", readResp.Diagnostics)
	}
	var got model
	_ = readResp.State.Get(ctx, &got)
	var assocs []associationModel
	_ = got.Associations.ElementsAs(ctx, &assocs, false)
	if len(assocs) != 1 || assocs[0].ID.ValueString() != ownedID {
		t.Errorf("Read should keep only owned association %q, got %+v", ownedID, assocs)
	}
}

// ---------------------------------------------------------------------------
// Misc helpers
// ---------------------------------------------------------------------------

func TestEnsureContains(t *testing.T) {
	if got := ensureContains([]string{"a"}, "a"); len(got) != 1 {
		t.Errorf("dup add: got %v", got)
	}
	if got := ensureContains([]string{"a"}, "b"); len(got) != 2 || got[1] != "b" {
		t.Errorf("append: got %v", got)
	}
	if got := ensureContains(nil, ""); got != nil {
		t.Errorf("empty want: got %v", got)
	}
	if got := ensureContains(nil, "a"); len(got) != 1 || got[0] != "a" {
		t.Errorf("nil base: got %v", got)
	}
}

// TestRead_ImportDoesNotTripNameDrift is a regression test for the import path.
// ImportState records only object_type_id - the import ID has no room for the
// name, unlike property's "<object_type>/<name>" - so `name` is null until this
// Read populates it. The drift guard used to compare that null against the
// server's name, read it as `"" != "events"`, and fail the plan before the
// import could start. Hit for real adopting a sandbox portal's pre-existing events
// schema (2-1000003).
func TestRead_ImportDoesNotTripNameDrift(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	id := "2-1000003"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "events",
		ObjectTypeID: id,
		Labels:       client.SchemaLabels{Singular: "Event", Plural: "Events"},
	}

	// Exactly what ImportState leaves behind: the id, and nothing else.
	st := buildState(t, sr, model{
		ID:           types.StringValue(id),
		ObjectTypeID: types.StringValue(id),
		Name:         types.StringNull(),
	})
	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)

	if resp.Diagnostics.HasError() {
		t.Fatalf("import Read must not report drift against an unread name: %v", resp.Diagnostics)
	}

	var got model
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("get state: %v", diags)
	}
	if got.Name.ValueString() != "events" {
		t.Errorf("name = %q; want the server value populated by Read", got.Name.ValueString())
	}
}

// TestImportState_SeedsSecondaryDisplayProperties is a regression test for the
// nastiest shape of the import path. secondary_display_properties is
// Optional-not-Computed and ForceNew, and mergeFromAPI deliberately preserves
// the prior value instead of re-deriving it from the API. On import there is no
// prior value, so it stayed null, and the first plan compared null against the
// config's ["event_name"] - a change to an immutable field - and planned to
// REPLACE the schema. Replace here means archive + purge: the apply would have
// destroyed the sandbox portal's events object and its records while "adopting" it.
func TestImportState_SeedsSecondaryDisplayProperties(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}

	id := "2-1000003"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:                       "events",
		ObjectTypeID:               id,
		Labels:                     client.SchemaLabels{Singular: "Event", Plural: "Events"},
		PrimaryDisplayProperty:     "event_id",
		SecondaryDisplayProperties: []string{"event_name"},
	}

	resp := newImportResp(t)
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}

	var got types.List
	if diags := resp.State.GetAttribute(context.Background(), path.Root("secondary_display_properties"), &got); diags.HasError() {
		t.Fatalf("read secondary_display_properties: %v", diags)
	}
	if got.IsNull() {
		t.Fatal("secondary_display_properties is null after import; the next plan would force a replace (archive+purge) of the adopted schema")
	}
	var vals []string
	if diags := got.ElementsAs(context.Background(), &vals, false); diags.HasError() {
		t.Fatalf("decode: %v", diags)
	}
	if len(vals) != 1 || vals[0] != "event_name" {
		t.Errorf("secondary_display_properties = %v; want [event_name] from the API", vals)
	}
}

// Regression: a sandbox apply. `events` was adopted by import,
// which records no associations (ImportState cannot seed them, and Read tracks
// by id - empty on import). The first Update therefore re-POSTed the schema's
// real, pre-existing Company edge and HubSpot answered
// `400 ... Association definition label "" already exists`, failing the apply
// before any property was created. Update must adopt it instead.
func TestUpdate_AdoptsPreExistingAssociationAfterImport(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// A live schema that already links to Company, as a sandbox's events did.
	id := "2-1000003"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:                   "events",
		ObjectTypeID:           id,
		Labels:                 client.SchemaLabels{Singular: "Event", Plural: "Events"},
		PrimaryDisplayProperty: "event_id",
		Associations: []client.SchemaAssociation{
			{ID: "pre1", FromObjectTypeID: id, ToObjectTypeID: "0-2", Name: "events_to_company"},
		},
	}
	f.assocs[id] = map[string]client.SchemaAssociation{}

	importResp := newImportResp(t)
	r.ImportState(ctx, resource.ImportStateRequest{ID: id}, importResp)
	if importResp.Diagnostics.HasError() {
		t.Fatalf("import: %v", importResp.Diagnostics)
	}

	// Config declares that same Company edge.
	updModel := basicPlan(t)
	updModel.ID = types.StringValue(id)
	updModel.ObjectTypeID = types.StringValue(id)
	updModel.Associations = assocSet(t, associationModel{
		Name:           types.StringValue("events_to_company"),
		ToObjectTypeID: types.StringValue("0-2"),
		ID:             types.StringNull(),
	})

	priorState := buildState(t, sr, model{
		ID:           types.StringValue(id),
		ObjectTypeID: types.StringValue(id),
	})
	updResp := &resource.UpdateResponse{State: priorState}
	r.Update(ctx, resource.UpdateRequest{Plan: buildPlan(t, sr, updModel), State: priorState}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update should adopt the pre-existing association, not fail: %v", updResp.Diagnostics)
	}

	// State must track the association HubSpot already had, by its real id.
	var got model
	_ = updResp.State.Get(ctx, &got)
	var assocs []associationModel
	_ = got.Associations.ElementsAs(ctx, &assocs, false)
	if len(assocs) != 1 || assocs[0].ID.ValueString() != "pre1" {
		t.Fatalf("want the pre-existing association pre1 adopted into state, got %+v", assocs)
	}

	// And it must not have been duplicated server-side.
	if n := len(f.schemas[id].Associations); n != 1 {
		t.Errorf("server association count = %d, want 1 (adopted, not re-created)", n)
	}
}

// Adoption keys on the (from, to) pair, so several outbound definitions for the
// same pair - typically hubspot_association_label rows - make the match
// ambiguous. Guessing one would bind state to an arbitrary label, so this must
// fail loudly instead.
func TestAdoptSchemaAssociation_AmbiguousPairIsRefused(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}

	id := "2-9001"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "ambiguous",
		ObjectTypeID: id,
		Associations: []client.SchemaAssociation{
			{ID: "a1", FromObjectTypeID: id, ToObjectTypeID: "0-2", Name: "plain"},
			{ID: "a2", FromObjectTypeID: id, ToObjectTypeID: "0-2", Name: "labelled"},
		},
	}

	// Neither definition carries a label (the fake's labels list is empty), so
	// the label filter cannot tell them apart.
	_, err := r.adoptSchemaAssociation(context.Background(), id, "0-2")
	if err == nil {
		t.Fatal("expected an error when two outbound definitions match the pair")
	}
	if !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("error should explain the ambiguity, got: %v", err)
	}
}

// Regression: the first apply on a freshly recreated sandbox portal. The
// imported project carried its own contacts association beside three
// association labels on the same pair, and each label is one more outbound
// definition on the schema. The adopt refused the pair as ambiguous. The
// labels endpoint reports the schema's own association with a null label, so
// it is the one to adopt.
func TestAdoptSchemaAssociation_SkipsAssociationLabels(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}

	id := "2-1000004"
	out := func(aid, name string) client.SchemaAssociation {
		return client.SchemaAssociation{ID: aid, FromObjectTypeID: id, ToObjectTypeID: "0-1", Name: name}
	}
	in := func(aid, name string) client.SchemaAssociation {
		return client.SchemaAssociation{ID: aid, FromObjectTypeID: "0-1", ToObjectTypeID: id, Name: name}
	}
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "project",
		ObjectTypeID: id,
		Associations: []client.SchemaAssociation{
			out("103", "role_reviewer"), in("104", "role_reviewer"),
			out("107", "role_owner"), in("108", "role_owner"),
			out("105", "role_sponsor"), in("106", "role_sponsor"),
			out("101", "project_to_contact"), in("102", "project_to_contact"),
		},
	}
	f.labels[id+"/0-1"] = []client.AssociationLabel{
		{Category: "USER_DEFINED", TypeID: 107, Label: "Owner"},
		{Category: "USER_DEFINED", TypeID: 105, Label: "Sponsor"},
		{Category: "USER_DEFINED", TypeID: 101},
		{Category: "USER_DEFINED", TypeID: 103, Label: "Reviewer"},
	}

	got, err := r.adoptSchemaAssociation(context.Background(), id, "0-1")
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if got.ID != "101" || got.Name != "project_to_contact" {
		t.Errorf("adopted %s (%s); want 101 (project_to_contact), the unlabelled definition", got.ID, got.Name)
	}
}

// A pair whose only outbound definition is an association label has no schema
// association to adopt. Binding the schema's state to the label would let a
// later Update delete it as an unwanted association.
func TestAdoptSchemaAssociation_LabelOnlyIsNotAdopted(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}

	id := "2-1000005"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "asset",
		ObjectTypeID: id,
		Associations: []client.SchemaAssociation{
			{ID: "203", FromObjectTypeID: id, ToObjectTypeID: "0-1", Name: "asset_onsite_contact"},
		},
	}
	f.labels[id+"/0-1"] = []client.AssociationLabel{
		{Category: "USER_DEFINED", TypeID: 203, Label: "On-site contact"},
	}

	if got, err := r.adoptSchemaAssociation(context.Background(), id, "0-1"); err == nil {
		t.Fatalf("adopted %s (%s); a label must not be adopted as the schema's association", got.ID, got.Name)
	}
}

// Schemas report associations from both sides. An inbound edge for the pair is
// not ours to adopt, so it must not be mistaken for one.
func TestAdoptSchemaAssociation_IgnoresInboundEdges(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}

	id := "2-9002"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "inbound",
		ObjectTypeID: id,
		Associations: []client.SchemaAssociation{
			{ID: "in1", FromObjectTypeID: "0-2", ToObjectTypeID: id, Name: "company_to_x"},
		},
	}

	if _, err := r.adoptSchemaAssociation(context.Background(), id, "0-2"); err == nil {
		t.Fatal("an inbound association must not be adopted as an outbound one")
	}
}

// A schema with no secondary display properties imports as null: the attribute
// is Optional, and null is what a config that omits it produces, so that config
// plans no diff. A config that spells it [] must not plan a replace either; see
// TestSecondaryDisplayProperties_ReplaceOnlyOnRealChange.
func TestImportState_SecondaryDisplayPropertiesNullWhenAbsent(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}

	id := "2-4242"
	f.schemas[id] = &client.CustomObjectSchema{
		Name:         "bare",
		ObjectTypeID: id,
		Labels:       client.SchemaLabels{Singular: "Bare", Plural: "Bares"},
	}

	resp := newImportResp(t)
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}

	var got types.List
	if diags := resp.State.GetAttribute(context.Background(), path.Root("secondary_display_properties"), &got); diags.HasError() {
		t.Fatalf("read secondary_display_properties: %v", diags)
	}
	if !got.IsNull() {
		t.Errorf("secondary_display_properties = %v; want null to match an omitting config", got)
	}
}

// Regression: a freshly recreated sandbox portal. Several of its schemas
// have no secondary display properties, so ImportState recorded null, while
// the config spelled "none" as []. An unconditional RequiresReplace read
// null -> [] as a change to an immutable field and planned to replace - archive
// and purge - all of those schemas, with every pipeline, stage and association
// label on them. A change between null and an empty list is not a change. A real change
// must still force a replace.
func TestSecondaryDisplayProperties_ReplaceOnlyOnRealChange(t *testing.T) {
	ctx := context.Background()
	r := &Resource{}
	sresp := &resource.SchemaResponse{}
	r.Schema(ctx, resource.SchemaRequest{}, sresp)
	attr := sresp.Schema.Attributes["secondary_display_properties"].(rsschema.ListAttribute)

	// The modifier only checks that state and plan exist (not a create or a
	// destroy); the attribute values travel in StateValue and PlanValue.
	existing := tftypes.NewValue(sresp.Schema.Type().TerraformType(ctx), tftypes.UnknownValue)

	null := types.ListNull(types.StringType)
	unknown := types.ListUnknown(types.StringType)
	list := func(vs ...string) types.List {
		v, diags := types.ListValueFrom(ctx, types.StringType, vs)
		if diags.HasError() {
			t.Fatalf("build list: %v", diags)
		}
		return v
	}

	cases := []struct {
		name        string
		state, plan types.List
		wantReplace bool
	}{
		{"import null, config empty", null, list(), false},
		{"state empty, config omits", list(), null, false},
		{"both empty", list(), list(), false},
		{"null to a value", null, list("event_name"), true},
		{"value to empty", list("event_name"), list(), true},
		{"value to null", list("event_name"), null, true},
		{"value changes", list("a"), list("b"), true},
		{"null to unknown", null, unknown, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := planmodifier.ListRequest{
				Path:       path.Root("secondary_display_properties"),
				State:      tfsdk.State{Schema: sresp.Schema, Raw: existing},
				Plan:       tfsdk.Plan{Schema: sresp.Schema, Raw: existing},
				StateValue: tc.state,
				PlanValue:  tc.plan,
			}
			got := false
			for _, m := range attr.PlanModifiers {
				resp := &planmodifier.ListResponse{PlanValue: tc.plan}
				m.PlanModifyList(ctx, req, resp)
				if resp.Diagnostics.HasError() {
					t.Fatalf("diagnostics: %v", resp.Diagnostics)
				}
				got = got || resp.RequiresReplace
			}
			if got != tc.wantReplace {
				t.Errorf("RequiresReplace = %v; want %v", got, tc.wantReplace)
			}
		})
	}
}
