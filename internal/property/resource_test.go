package property

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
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
		{"contacts", true},
		{"companies", true},
		{"deals", true},
		{"tickets", true},
		{"2-12345", true},
		// Standard non-CRM object ids ("0-<digits>"), e.g. Service is 0-162.
		{"0-162", true},
		{"0-1", true},
		{"", false},
		{"contact", false},
		{"Contacts", false},
		{"3-12345", false},
		{"1-12345", false},
		{"2-", false},
		{"2-abc", false},
		{"0-", false},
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
		{"a", true},
		{"lead_score", true},
		{"sales_metadata_2024", true},
		{"", false},
		{"Lead", false},
		{"lead-score", false},
		{"lead score", false},
		{"_leading", false},
		{"1leading", false},
		{strings.Repeat("a", 101), false},
	}
	vs := nameValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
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
		{"Lead Score", true},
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
			if (errs == 0) != tc.valid {
				t.Fatalf("label=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_Type(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"string", true},
		{"number", true},
		{"date", true},
		{"datetime", true},
		{"enumeration", true},
		{"bool", true},

		// Common typos / wrong casings.
		{"", false},
		{"String", false},
		{"int", false},
		{"boolean", false},
		{"enum", false},
	}
	vs := typeValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("type=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_FieldType(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"text", true},
		{"textarea", true},
		{"date", true},
		{"file", true},
		{"number", true},
		{"select", true},
		{"radio", true},
		{"checkbox", true},
		{"booleancheckbox", true},
		{"calculation_equation", true},
		{"html", true},
		{"phonenumber", true},
		{"", false},
		{"Text", false},
		{"dropdown", false},
		{"string", false},
	}
	vs := fieldTypeValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("field_type=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_CalculationFormula(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"max([properties.num_a], [properties.num_b])", true},
		{"true", true},
		{"", false},
		{"   ", false},
		{"\t\n", false},
	}
	vs := calculationFormulaValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("calculation_formula=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_GroupName(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"contactinformation", true},
		{"sales_metadata", true},
		{"", false},
		{"Sales", false},
		{"1leading", false},
	}
	vs := groupNameValidators()
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			errs, _ := runStringValidators(t, vs, tc.in)
			if (errs == 0) != tc.valid {
				t.Fatalf("group_name=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
			}
		})
	}
}

func TestValidate_DisplayOrder(t *testing.T) {
	cases := []struct {
		in    int64
		valid bool
	}{
		{-1, true}, {0, true}, {1, true}, {100, true},
		{-2, false}, {-100, false},
	}
	vs := displayOrderValidators()
	for _, tc := range cases {
		errs := runInt64Validators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Fatalf("display_order=%d: valid=%v, errs=%d", tc.in, tc.valid, errs)
		}
	}
}

func TestValidate_OptionLabel(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"Hot", true},
		{"", false},
		{"   ", false},
		{strings.Repeat("L", 256), false},
	}
	vs := optionLabelValidators()
	for _, tc := range cases {
		errs, _ := runStringValidators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Fatalf("option label=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
		}
	}
}

func TestValidate_OptionValue(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"hot", true},
		{"1", true},
		{"", false},
		{strings.Repeat("v", 256), false},
	}
	vs := optionValueValidators()
	for _, tc := range cases {
		errs, _ := runStringValidators(t, vs, tc.in)
		if (errs == 0) != tc.valid {
			t.Fatalf("option value=%q: valid=%v, errs=%d", tc.in, tc.valid, errs)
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

	// ForceNew + validated string attrs. `name` is not here: ModifyPlan
	// decides its replacement from the composed HubSpot name.
	for _, name := range []string{"object_type", "type", "field_type"} {
		a, ok := get(name).(rsschema.StringAttribute)
		if !ok {
			t.Fatalf("%s wrong type", name)
		}
		if !a.Required {
			t.Errorf("%s should be Required", name)
		}
		if len(a.PlanModifiers) == 0 {
			t.Errorf("%s should carry RequiresReplace", name)
		}
		if len(a.Validators) == 0 {
			t.Errorf("%s should carry validators", name)
		}
	}

	if a, ok := get("name").(rsschema.StringAttribute); !ok || !a.Required || len(a.PlanModifiers) != 0 {
		t.Errorf("name must be a Required string with no plan modifier (ModifyPlan replaces on a name change)")
	}
	if a, ok := get("unversioned").(rsschema.BoolAttribute); !ok || a.DeprecationMessage == "" {
		t.Errorf("unversioned must be a deprecated bool")
	}
	var _ resource.ResourceWithModifyPlan = r

	if a, ok := get("has_unique_value").(rsschema.BoolAttribute); !ok || len(a.PlanModifiers) == 0 {
		t.Errorf("has_unique_value must be Bool with RequiresReplace plan modifier")
	}

	if a, ok := get("label").(rsschema.StringAttribute); !ok || !a.Required {
		t.Errorf("label must be Required string")
	}
	if a, ok := get("group_name").(rsschema.StringAttribute); !ok || !a.Required {
		t.Errorf("group_name must be Required string")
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
	if _, ok := get("options").(rsschema.ListNestedAttribute); !ok {
		t.Errorf("options must be ListNestedAttribute")
	}
}

// ---------------------------------------------------------------------------
// ValidateConfig - type ↔ options cross-field rule
// ---------------------------------------------------------------------------

func optionsListValue(t *testing.T, opts []optionModel) types.List {
	t.Helper()
	elemType := types.ObjectType{AttrTypes: optionAttrTypes()}
	if len(opts) == 0 {
		return types.ListNull(elemType)
	}
	v, diags := types.ListValueFrom(context.Background(), elemType, opts)
	if diags.HasError() {
		t.Fatalf("list build: %v", diags)
	}
	return v
}

func buildConfigForValidate(t *testing.T, sr *resource.SchemaResponse, m model) tfsdk.Config {
	t.Helper()
	// tfsdk.Config has no Set method, so we build a Plan first and reuse its
	// Raw value - Plan.Set drives the same encoding path Config uses.
	p := buildPlan(t, sr, m)
	return tfsdk.Config{Schema: sr.Schema, Raw: p.Raw}
}

func nullOpts(t *testing.T) types.List {
	return optionsListValue(t, nil)
}

func TestValidateConfig_EnumRequiresOptions(t *testing.T) {
	r := &Resource{}
	sr := schemaResponse(t)

	cfg := buildConfigForValidate(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("lead_status"),
		Label:      types.StringValue("Lead Status"),
		Type:       types.StringValue("enumeration"),
		FieldType:  types.StringValue("select"),
		GroupName:  types.StringValue("contactinformation"),
		Options:    nullOpts(t),
	})
	resp := &resource.ValidateConfigResponse{}
	r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: cfg}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic when enumeration has no options")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "options required") {
		t.Errorf("summary %q does not mention required options", resp.Diagnostics.Errors()[0].Summary())
	}
}

func TestValidateConfig_NonEnumRejectsOptions(t *testing.T) {
	r := &Resource{}
	sr := schemaResponse(t)

	opts := optionsListValue(t, []optionModel{{
		Label:        types.StringValue("Hot"),
		Value:        types.StringValue("hot"),
		Description:  types.StringNull(),
		DisplayOrder: types.Int64Null(),
		Hidden:       types.BoolValue(false),
	}})
	cfg := buildConfigForValidate(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("score"),
		Label:      types.StringValue("Score"),
		Type:       types.StringValue("number"),
		FieldType:  types.StringValue("number"),
		GroupName:  types.StringValue("contactinformation"),
		Options:    opts,
	})
	resp := &resource.ValidateConfigResponse{}
	r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: cfg}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic when non-enum has options")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "only valid for enumeration") {
		t.Errorf("summary %q wrong", resp.Diagnostics.Errors()[0].Summary())
	}
}

func TestValidateConfig_EnumWithOptionsOK(t *testing.T) {
	r := &Resource{}
	sr := schemaResponse(t)

	opts := optionsListValue(t, []optionModel{{
		Label:        types.StringValue("Hot"),
		Value:        types.StringValue("hot"),
		Description:  types.StringNull(),
		DisplayOrder: types.Int64Null(),
		Hidden:       types.BoolValue(false),
	}})
	cfg := buildConfigForValidate(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("lead_status"),
		Version:    types.Int64Value(1),
		Label:      types.StringValue("Lead Status"),
		Type:       types.StringValue("enumeration"),
		FieldType:  types.StringValue("select"),
		GroupName:  types.StringValue("contactinformation"),
		Options:    opts,
	})
	resp := &resource.ValidateConfigResponse{}
	r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: cfg}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostic: %v", resp.Diagnostics)
	}
}

// ---------------------------------------------------------------------------
// ValidateConfig - field_type ↔ calculation_formula cross-field rule
// ---------------------------------------------------------------------------

func TestValidateConfig_CalculationFormula(t *testing.T) {
	r := &Resource{}
	sr := schemaResponse(t)

	mk := func(fieldType string, formula types.String) model {
		return model{
			ObjectType:         types.StringValue("companies"),
			Name:               types.StringValue("is_active"),
			Version:            types.Int64Value(1),
			Label:              types.StringValue("Is Active"),
			Type:               types.StringValue("bool"),
			FieldType:          types.StringValue(fieldType),
			GroupName:          types.StringValue("product_rollups"),
			Options:            nullOpts(t),
			CalculationFormula: formula,
		}
	}

	cases := []struct {
		name      string
		m         model
		wantError bool
		wantSubst string
	}{
		{"calc without formula", mk("calculation_equation", types.StringNull()), true, "calculation_formula required"},
		{"formula on non-calc", mk("booleancheckbox", types.StringValue("true")), true, "only valid for calculation_equation"},
		{"calc with formula", mk("calculation_equation", types.StringValue("bool(1)")), false, ""},
		{"non-calc without formula", mk("booleancheckbox", types.StringNull()), false, ""},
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

// ---------------------------------------------------------------------------
// ImportState
// ---------------------------------------------------------------------------

func newImportResp(t *testing.T) *resource.ImportStateResponse {
	t.Helper()
	sresp := &resource.SchemaResponse{}
	(&Resource{}).Schema(context.Background(), resource.SchemaRequest{}, sresp)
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
		{"contacts/lead_score", "contacts", "lead_score", "lead_score", 0},
		{"companies/x", "companies", "x", "x", 0},
		{"2-12345/custom_prop_1", "2-12345", "custom_prop_1", "custom_prop_1", 0},
		{"0-162/status_v1", "0-162", "status", "status_v1", 1},
		// Names produced by this provider's versioning round-trip cleanly:
		// "_v<n>" gets split back into name + version.
		{"contacts/lead_score_v1", "contacts", "lead_score", "lead_score_v1", 1},
		{"contacts/lead_score_v42", "contacts", "lead_score", "lead_score_v42", 42},
		// A trailing "_v0" doesn't match the suffix regex (positive integers
		// only), so it should round-trip as an unversioned literal name -
		// not as version=0.
		{"contacts/some_v0", "contacts", "some_v0", "some_v0", 0},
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
				if !got.Unversioned.IsNull() {
					t.Errorf("expected unversioned=null for id=%q: the attribute is deprecated", tc.id)
				}
				if !got.Version.IsNull() {
					t.Errorf("expected version=null for unversioned import, got %d", got.Version.ValueInt64())
				}
			} else {
				if got.Unversioned.ValueBool() {
					t.Errorf("expected unversioned=false (or null) for id=%q", tc.id)
				}
				if got.Version.ValueInt64() != tc.wantVersion {
					t.Errorf("version=%d, want %d", got.Version.ValueInt64(), tc.wantVersion)
				}
			}
		})
	}
}

func TestImportState_Invalid(t *testing.T) {
	cases := []struct {
		id, wantSubst string
	}{
		{"", "Expected exactly one"},
		{"contacts", "Expected exactly one"},
		{"/foo", "Expected exactly one"},
		{"contacts/", "Expected exactly one"},
		{"contacts/foo/bar", "Expected exactly one"},
		{"Contacts/foo", "Invalid object_type"},
		{"3-12345/foo", "Invalid object_type"},
		{"contacts/Foo", "Invalid name"},
		{"contacts/_leading", "Invalid name"},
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
	mu             map[string]client.Property // key = objectType+"/"+name
	requestLog     []string
	deleteResponds int
	// createEcho selects how faithfully POST echoes the property it just
	// stored. "" is the well-behaved case; "empty" reproduces what a production
	// portal returned. The property is stored
	// correctly either way - only the echo is degraded.
	createEcho string // "" = full | "empty" = no body
	// renderFormula, when set, re-renders each formula the fake stores, the
	// way HubSpot re-renders a stored calculationFormula.
	renderFormula func(string) string
}

// stored returns the formula as the fake stores it.
func (f *fakeHubSpot) stored(formula string) string {
	if f.renderFormula == nil || formula == "" {
		return formula
	}
	return f.renderFormula(formula)
}

func newFakeHubSpot(t *testing.T) (*fakeHubSpot, *httptest.Server) {
	t.Helper()
	f := &fakeHubSpot{t: t, mu: make(map[string]client.Property)}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeHubSpot) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.requestLog = append(f.requestLog, r.Method+" "+r.URL.Path+" "+string(body))

	// Path shapes:
	//   POST /crm/properties/2026-03/{objType}
	//   GET|PATCH|DELETE /crm/properties/2026-03/{objType}/{name}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "crm" || parts[1] != "properties" || parts[2] != "2026-03" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	objType := parts[3]

	switch r.Method {
	case "POST":
		var in client.PropertyCreate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		// Mirror HubSpot's create conflict: POSTing a name the portal already
		// holds (live or archived) returns 409. adopt-on-create keys off this.
		if _, exists := f.mu[objType+"/"+in.Name]; exists {
			http.Error(w, `{"message":"Property already exists"}`, http.StatusConflict)
			return
		}
		p := client.Property{
			Name:               in.Name,
			Label:              in.Label,
			Type:               in.Type,
			FieldType:          in.FieldType,
			GroupName:          in.GroupName,
			Description:        in.Description,
			DisplayOrder:       in.DisplayOrder,
			HasUniqueValue:     in.HasUniqueValue,
			Hidden:             in.Hidden,
			FormField:          in.FormField,
			Options:            in.Options,
			CalculationFormula: f.stored(in.CalculationFormula),
			Calculated:         in.CalculationFormula != "",
		}
		f.mu[objType+"/"+in.Name] = p
		w.Header().Set("Content-Type", "application/json")
		if f.createEcho == "empty" {
			// 201 with no body at all: json.Unmarshal is skipped and the
			// client hands back a zero-valued struct.
			w.WriteHeader(http.StatusCreated)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	case "GET":
		name := parts[4]
		p, ok := f.mu[objType+"/"+name]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(p)
	case "PATCH":
		name := parts[4]
		p, ok := f.mu[objType+"/"+name]
		if !ok {
			http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
			return
		}
		var in client.PropertyUpdate
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Label != nil {
			p.Label = *in.Label
		}
		if in.GroupName != nil {
			p.GroupName = *in.GroupName
		}
		if in.Description != nil {
			p.Description = *in.Description
		}
		if in.DisplayOrder != nil {
			p.DisplayOrder = *in.DisplayOrder
		}
		if in.Hidden != nil {
			p.Hidden = *in.Hidden
		}
		if in.FormField != nil {
			p.FormField = *in.FormField
		}
		if in.Options != nil {
			p.Options = in.Options
		}
		if in.CalculationFormula != nil {
			p.CalculationFormula = f.stored(*in.CalculationFormula)
		}
		f.mu[objType+"/"+name] = p
		_ = json.NewEncoder(w).Encode(p)
	case "DELETE":
		name := parts[4]
		if f.deleteResponds != 0 && f.deleteResponds != http.StatusNoContent {
			w.WriteHeader(f.deleteResponds)
			_, _ = w.Write([]byte(`{"message":"err"}`))
			return
		}
		p, ok := f.mu[objType+"/"+name]
		if ok {
			p.Archived = true
			f.mu[objType+"/"+name] = p
		}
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

// emptyState returns a tfsdk.State with a null Raw matching the schema - used
// as the initial state passed to Create, where there is no prior model yet.
// (We can't just call buildState(model{}) because the zero-value types.List
// for `options` has no element type, which fails schema validation.)
func emptyState(t *testing.T, sr *resource.SchemaResponse) tfsdk.State {
	t.Helper()
	return tfsdk.State{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil),
	}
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

// boolValOrFalse exists so tests can spell their intent (defaulted-false
// values are very common in the model).
var _ = func() bool { var b attr.Value = types.BoolValue(false); _ = b; return true }()

func baseModel() model {
	// Default to unversioned=true so existing tests target "contacts/lead_score"
	// rather than "contacts/lead_score_v<n>". Versioned-mode tests opt in
	// explicitly by overriding Unversioned and setting Version.
	return model{
		ObjectType:     types.StringValue("contacts"),
		Name:           types.StringValue("lead_score"),
		Version:        types.Int64Null(),
		Unversioned:    types.BoolValue(true),
		HubspotName:    types.StringValue("lead_score"),
		Label:          types.StringValue("Lead Score"),
		Type:           types.StringValue("number"),
		FieldType:      types.StringValue("number"),
		GroupName:      types.StringValue("contactinformation"),
		Description:    types.StringNull(),
		DisplayOrder:   types.Int64Null(),
		HasUniqueValue: types.BoolValue(false),
		Hidden:         types.BoolValue(false),
		FormField:      types.BoolValue(false),
		Options:        types.ListNull(types.ObjectType{AttrTypes: optionAttrTypes()}),
	}
}

func TestLifecycle_CRUD(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Create with display_order null → should send -1.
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
	if state.ID.ValueString() != "contacts/lead_score" {
		t.Errorf("ID=%q, want contacts/lead_score", state.ID.ValueString())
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

	// Update label + group + display_order.
	updModel := baseModel()
	updModel.ID = types.StringValue("contacts/lead_score")
	updModel.Label = types.StringValue("Lead Score v2")
	updModel.GroupName = types.StringValue("salesmetadata")
	updModel.DisplayOrder = types.Int64Value(5)
	updPlan := buildPlan(t, sr, updModel)
	updResp := &resource.UpdateResponse{State: readResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: readResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var updated model
	_ = updResp.State.Get(ctx, &updated)
	if updated.Label.ValueString() != "Lead Score v2" {
		t.Errorf("Label=%q, want Lead Score v2", updated.Label.ValueString())
	}
	if updated.GroupName.ValueString() != "salesmetadata" {
		t.Errorf("GroupName=%q, want salesmetadata", updated.GroupName.ValueString())
	}
	if updated.DisplayOrder.ValueInt64() != 5 {
		t.Errorf("DisplayOrder=%d, want 5", updated.DisplayOrder.ValueInt64())
	}

	// Delete (archive). Expect a warning, no error.
	delResp := &resource.DeleteResponse{State: updResp.State}
	r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, delResp)
	if delResp.Diagnostics.HasError() {
		t.Fatalf("delete: %v", delResp.Diagnostics)
	}
	if delResp.Diagnostics.WarningsCount() == 0 {
		t.Errorf("expected a warning about archival, got none")
	}
}

func TestRead_NotFound_RemovesFromState(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.ID = types.StringValue("contacts/missing")
	m.Name = types.StringValue("missing")
	st := buildState(t, sr, m)

	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("expected no error, got %v", resp.Diagnostics)
	}
	if !resp.State.Raw.IsNull() {
		t.Errorf("expected state cleared after 404")
	}
}

func TestRead_Archived_RaisesDiagnostic(t *testing.T) {
	// The provider must NOT silently drop archived properties from state -
	// that would hide a live-portal fact behind a clean plan. It should error
	// with guidance, and NAME the property the way the portal holds it: the
	// composed hubspot_name, not the user-facing base name. Reporting the base
	// name sends the operator hunting for a property that does not exist.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score_v1"] = client.Property{
		Name: "lead_score_v1", Label: "X", Type: "number", FieldType: "number",
		GroupName: "g", Archived: true,
	}
	m := baseModel()
	m.Version = types.Int64Value(1)
	m.Unversioned = types.BoolValue(false)
	m.HubspotName = types.StringValue("lead_score_v1")
	m.ID = types.StringValue("contacts/lead_score_v1")
	st := buildState(t, sr, m)

	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic for archived property, got none")
	}
	d := resp.Diagnostics.Errors()[0]
	if !strings.Contains(d.Summary(), "archived") {
		t.Errorf("summary should mention 'archived', got %q", d.Summary())
	}
	if !strings.Contains(d.Detail(), "lead_score_v1") {
		t.Errorf("detail must name the HubSpot name lead_score_v1, got %q", d.Detail())
	}
	// Re-create is the restore path (there is no unarchive API), so it must
	// lead the remedies - ahead of the UI/rename/state-rm fallbacks.
	if !strings.Contains(d.Detail(), "re-create") {
		t.Errorf("detail should lead with re-create remediation, got %q", d.Detail())
	}
	if !strings.Contains(d.Detail(), "terraform state rm") {
		t.Errorf("detail should still offer `terraform state rm`, got %q", d.Detail())
	}
}

func TestRead_DetectsNameDrift(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score"] = client.Property{
		Name: "lead_score_normalised", Label: "X", Type: "number", FieldType: "number", GroupName: "g",
	}
	m := baseModel()
	m.ID = types.StringValue("contacts/lead_score")
	st := buildState(t, sr, m)

	resp := &resource.ReadResponse{State: st}
	r.Read(ctx, resource.ReadRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic for name drift, got none")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Summary(), "diverged") {
		t.Errorf("expected divergence summary, got %q", resp.Diagnostics.Errors()[0].Summary())
	}
}

func TestCreate_DefaultsDisplayOrderToMinusOne_OnTheWire(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	plan := buildPlan(t, sr, baseModel())
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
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

func TestUpdate_PatchOmitsImmutables(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score"] = client.Property{
		Name: "lead_score", Label: "old", Type: "number", FieldType: "number", GroupName: "g",
	}

	planModel := baseModel()
	planModel.ID = types.StringValue("contacts/lead_score")
	planModel.Label = types.StringValue("new")
	planModel.DisplayOrder = types.Int64Value(2)
	plan := buildPlan(t, sr, planModel)

	stateModel := baseModel()
	stateModel.ID = types.StringValue("contacts/lead_score")
	state := buildState(t, sr, stateModel)

	resp := &resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if !strings.HasPrefix(entry, "PATCH ") {
			continue
		}
		// Immutable fields must NOT appear in the PATCH body.
		for _, bad := range []string{`"name"`, `"type"`, `"fieldType"`, `"hasUniqueValue"`} {
			if strings.Contains(entry, bad) {
				t.Errorf("PATCH body must not contain %s: %s", bad, entry)
			}
		}
		if !strings.Contains(entry, `"label":"new"`) {
			t.Errorf("PATCH body should contain new label: %s", entry)
		}
	}
}

func TestDelete_DestroyError_RefusesAndDoesNotCallAPI(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	c := client.New(client.Config{
		AccessToken:     "t",
		BaseURL:         srv.URL,
		DestroyBehavior: client.DestroyError,
	})
	r := &Resource{client: c}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score"] = client.Property{
		Name: "lead_score", Label: "X", Type: "number", FieldType: "number", GroupName: "g",
	}
	m := baseModel()
	m.ID = types.StringValue("contacts/lead_score")
	st := buildState(t, sr, m)

	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error diagnostic with destroy_behavior=error")
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "DELETE ") {
			t.Errorf("DELETE should not have been called: %s", entry)
		}
	}
}

func TestDelete_Archive_EmitsWarning(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)} // default = archive
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score"] = client.Property{
		Name: "lead_score", Label: "X", Type: "number", FieldType: "number", GroupName: "g",
	}
	m := baseModel()
	m.ID = types.StringValue("contacts/lead_score")
	st := buildState(t, sr, m)

	resp := &resource.DeleteResponse{State: st}
	r.Delete(ctx, resource.DeleteRequest{State: st}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected error: %v", resp.Diagnostics)
	}
	if resp.Diagnostics.WarningsCount() == 0 {
		t.Errorf("expected archive warning")
	}
	var sawDelete bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "DELETE ") {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Errorf("expected DELETE call to be made")
	}
}

func TestCreate_WithEnumerationOptions_RoundTrips(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	opts := optionsListValue(t, []optionModel{
		{Label: types.StringValue("Hot"), Value: types.StringValue("hot"), Description: types.StringNull(), DisplayOrder: types.Int64Null(), Hidden: types.BoolValue(false)},
		{Label: types.StringValue("Cold"), Value: types.StringValue("cold"), Description: types.StringNull(), DisplayOrder: types.Int64Null(), Hidden: types.BoolValue(false)},
	})
	m := baseModel()
	m.Name = types.StringValue("lead_status")
	m.Label = types.StringValue("Lead Status")
	m.Type = types.StringValue("enumeration")
	m.FieldType = types.StringValue("select")
	m.Options = opts

	plan := buildPlan(t, sr, m)
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}

	var found bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"hot"`) && strings.Contains(entry, `"cold"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("expected POST body to contain both option values; requestLog=%v", f.requestLog)
	}

	// Options round-tripped to state with assigned positional display_order.
	var got model
	_ = resp.State.Get(ctx, &got)
	if got.Options.IsNull() || len(got.Options.Elements()) != 2 {
		t.Errorf("expected 2 options in state, got %v", got.Options)
	}
}

func TestLifecycle_CalculatedProperty(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.Name = types.StringValue("days_since_last_contact")
	m.Label = types.StringValue("Days Since Last Contact")
	m.FieldType = types.StringValue("calculation_equation")
	m.CalculationFormula = types.StringValue("time_between(now(), [properties.notes_last_contacted])")

	// Create: formula on the wire, calculated + formula in state.
	plan := buildPlan(t, sr, m)
	createResp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatalf("create: %v", createResp.Diagnostics)
	}
	var sawFormulaPost bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"calculationFormula":"time_between(`) {
			sawFormulaPost = true
			break
		}
	}
	if !sawFormulaPost {
		t.Errorf("expected POST body to carry calculationFormula; requestLog=%v", f.requestLog)
	}
	var state model
	if diags := createResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if !state.Calculated.ValueBool() {
		t.Errorf("expected calculated=true in state after create")
	}
	if state.CalculationFormula.ValueString() != "time_between(now(), [properties.notes_last_contacted])" {
		t.Errorf("calculation_formula=%q did not round-trip", state.CalculationFormula.ValueString())
	}

	// Update the formula: PATCH carries it; state follows.
	updModel := m
	updModel.ID = state.ID
	updModel.CalculationFormula = types.StringValue("time_between(now(), [properties.hs_last_sales_activity_date])")
	updPlan := buildPlan(t, sr, updModel)
	updResp := &resource.UpdateResponse{State: createResp.State}
	r.Update(ctx, resource.UpdateRequest{Plan: updPlan, State: createResp.State}, updResp)
	if updResp.Diagnostics.HasError() {
		t.Fatalf("update: %v", updResp.Diagnostics)
	}
	var sawFormulaPatch bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") && strings.Contains(entry, `hs_last_sales_activity_date`) {
			sawFormulaPatch = true
			break
		}
	}
	if !sawFormulaPatch {
		t.Errorf("expected PATCH body to carry the new calculationFormula; requestLog=%v", f.requestLog)
	}
	var updated model
	_ = updResp.State.Get(ctx, &updated)
	if !strings.Contains(updated.CalculationFormula.ValueString(), "hs_last_sales_activity_date") {
		t.Errorf("calculation_formula=%q, want updated formula", updated.CalculationFormula.ValueString())
	}
}

func TestUpdate_NonCalculatedOmitsCalculationFormula(t *testing.T) {
	// A null calculation_formula must stay off the wire entirely - PATCHing
	// an empty formula onto a normal property would be rejected by HubSpot.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score"] = client.Property{
		Name: "lead_score", Label: "old", Type: "number", FieldType: "number", GroupName: "g",
	}

	planModel := baseModel()
	planModel.ID = types.StringValue("contacts/lead_score")
	planModel.Label = types.StringValue("new")
	plan := buildPlan(t, sr, planModel)
	state := buildState(t, sr, planModel)

	resp := &resource.UpdateResponse{State: state}
	r.Update(ctx, resource.UpdateRequest{Plan: plan, State: state}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("update: %v", resp.Diagnostics)
	}
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "PATCH ") && strings.Contains(entry, `"calculationFormula"`) {
			t.Errorf("PATCH body must not contain calculationFormula when unset: %s", entry)
		}
	}
}

// ---------------------------------------------------------------------------
// Versioning - schema-level validation and HubSpot-name composition
// ---------------------------------------------------------------------------

func TestValidateConfig_Versioning(t *testing.T) {
	r := &Resource{}
	sr := schemaResponse(t)

	mk := func(version types.Int64, unversioned types.Bool) model {
		return model{
			ObjectType:  types.StringValue("contacts"),
			Name:        types.StringValue("lead_score"),
			Version:     version,
			Unversioned: unversioned,
			Label:       types.StringValue("Lead Score"),
			Type:        types.StringValue("number"),
			FieldType:   types.StringValue("number"),
			GroupName:   types.StringValue("contactinformation"),
			Options:     nullOpts(t),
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
	// End-to-end check that the versioning is what actually hits HubSpot -
	// the whole point of the feature is that the wire-level name carries the
	// version suffix, not just the in-memory state.
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.Unversioned = types.BoolNull()
	m.HubspotName = types.StringUnknown()
	m.Version = types.Int64Value(3)

	plan := buildPlan(t, sr, m)
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}

	var sawSuffixedPost bool
	for _, entry := range f.requestLog {
		if strings.HasPrefix(entry, "POST ") && strings.Contains(entry, `"name":"lead_score_v3"`) {
			sawSuffixedPost = true
			break
		}
	}
	if !sawSuffixedPost {
		t.Errorf("expected POST body to contain name=lead_score_v3; requestLog=%v", f.requestLog)
	}

	var got model
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if got.HubspotName.ValueString() != "lead_score_v3" {
		t.Errorf("hubspot_name=%q, want lead_score_v3", got.HubspotName.ValueString())
	}
	if got.ID.ValueString() != "contacts/lead_score_v3" {
		t.Errorf("id=%q, want contacts/lead_score_v3", got.ID.ValueString())
	}
	if got.Name.ValueString() != "lead_score" {
		t.Errorf("name=%q should remain the user-facing base, want lead_score", got.Name.ValueString())
	}
}

// ---------------------------------------------------------------------------
// Adopt-on-create - a colliding create (409) adopts the existing property
// where safe, and refuses where adoption would be destructive.
// ---------------------------------------------------------------------------

func TestCreate_AdoptsExistingPropertyOnConflict(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Orphan: an identical property already exists in HubSpot but not in state.
	f.mu["contacts/lead_score_v1"] = client.Property{
		Name: "lead_score_v1", Label: "Lead Score", Type: "number",
		FieldType: "number", GroupName: "scoring",
	}

	plan := buildPlan(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("lead_score"),
		Version:    types.Int64Value(1),
		Label:      types.StringValue("Lead Score"),
		Type:       types.StringValue("number"),
		FieldType:  types.StringValue("number"),
		GroupName:  types.StringValue("scoring"),
		Options:    nullOpts(t),
	})
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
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
	if state.HubspotName.ValueString() != "lead_score_v1" {
		t.Errorf("hubspot_name=%q, want lead_score_v1", state.HubspotName.ValueString())
	}
	if state.ID.ValueString() != "contacts/lead_score_v1" {
		t.Errorf("ID=%q, want contacts/lead_score_v1", state.ID.ValueString())
	}
}

// A sandbox portal stored the declared formula with its
// number literal re-rendered: "86400000" became "86400000.0".
const (
	declaredDaysFormula = "((NOW - notes_last_contacted) / 86400000)"
	storedDaysFormula   = "((NOW - notes_last_contacted) / 86400000.0)"
)

func reRenderLiteral(s string) string {
	return strings.ReplaceAll(s, "86400000)", "86400000.0)")
}

func daysSinceModel() model {
	m := baseModel()
	m.ObjectType = types.StringValue("companies")
	m.Name = types.StringValue("days_since_last_contact")
	m.HubspotName = types.StringValue("days_since_last_contact")
	m.Label = types.StringValue("Days Since Last Contact")
	m.FieldType = types.StringValue("calculation_equation")
	m.CalculationFormula = types.StringValue(declaredDaysFormula)
	return m
}

// Regression: the second apply on a freshly recreated sandbox portal.
// The calculated property already existed, so Create adopted it and patched the formula. HubSpot stored
// it as "...86400000.0)". Create recorded that text, which contradicted the
// plan, so OpenTofu failed the apply with "inconsistent result" and tainted
// the property. The computation is the same, so the planned text must stand.
func TestCreate_AdoptKeepsPlannedFormulaWhenHubSpotReRendersIt(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.renderFormula = reRenderLiteral
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["companies/days_since_last_contact"] = client.Property{
		Name: "days_since_last_contact", Label: "Days Since Last Contact", Type: "number",
		FieldType: "calculation_equation", GroupName: "contactinformation",
		CalculationFormula: storedDaysFormula, Calculated: true,
	}

	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: buildPlan(t, sr, daysSinceModel())}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create should adopt: %v", resp.Diagnostics)
	}
	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if got := state.CalculationFormula.ValueString(); got != declaredDaysFormula {
		t.Errorf("calculation_formula = %q; want the planned %q", got, declaredDaysFormula)
	}
}

// A fresh create meets the same re-render on the read-back.
func TestCreate_KeepsPlannedFormulaWhenHubSpotReRendersIt(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.renderFormula = reRenderLiteral
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: buildPlan(t, sr, daysSinceModel())}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}
	if got := f.mu["companies/days_since_last_contact"].CalculationFormula; got != storedDaysFormula {
		t.Fatalf("fake stored %q; the test needs the re-rendered %q", got, storedDaysFormula)
	}
	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	if got := state.CalculationFormula.ValueString(); got != declaredDaysFormula {
		t.Errorf("calculation_formula = %q; want the planned %q", got, declaredDaysFormula)
	}
}

// Read keeps the stored text while HubSpot's formula computes the same value,
// and takes HubSpot's text when the computation differs, so a real edit in the
// portal still shows as drift.
func TestRead_CalculationFormula_KeepsEquivalentTakesDifferent(t *testing.T) {
	cases := []struct {
		name, live, want string
	}{
		{"re-rendered literal", storedDaysFormula, declaredDaysFormula},
		{"different computation", "((NOW - notes_last_contacted) / 3600000)", "((NOW - notes_last_contacted) / 3600000)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, srv := newFakeHubSpot(t)
			r := &Resource{client: newTestClient(srv)}
			sr := schemaResponse(t)
			ctx := context.Background()

			f.mu["companies/days_since_last_contact"] = client.Property{
				Name: "days_since_last_contact", Label: "Days Since Last Contact", Type: "number",
				FieldType: "calculation_equation", GroupName: "contactinformation",
				CalculationFormula: tc.live, Calculated: true,
			}
			m := daysSinceModel()
			m.ID = types.StringValue("companies/days_since_last_contact")
			st := buildState(t, sr, m)

			resp := &resource.ReadResponse{State: st}
			r.Read(ctx, resource.ReadRequest{State: st}, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("read: %v", resp.Diagnostics)
			}
			var got model
			if diags := resp.State.Get(ctx, &got); diags.HasError() {
				t.Fatalf("read state: %v", diags)
			}
			if got.CalculationFormula.ValueString() != tc.want {
				t.Errorf("calculation_formula = %q; want %q", got.CalculationFormula.ValueString(), tc.want)
			}
		})
	}
}

func TestCreate_RefusesToAdoptIncompatibleType(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	// Existing property has a different (immutable) type than the config.
	f.mu["contacts/lead_score_v1"] = client.Property{
		Name: "lead_score_v1", Label: "Lead Score", Type: "string",
		FieldType: "text", GroupName: "scoring",
	}

	plan := buildPlan(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("lead_score"),
		Version:    types.Int64Value(1),
		Label:      types.StringValue("Lead Score"),
		Type:       types.StringValue("number"),
		FieldType:  types.StringValue("number"),
		GroupName:  types.StringValue("scoring"),
		Options:    nullOpts(t),
	})
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error refusing to adopt incompatible type")
	}
	if !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "incompatible definition") {
		t.Errorf("expected incompatible-definition detail, got %q", resp.Diagnostics.Errors()[0].Detail())
	}
}

func TestCreate_RefusesToAdoptArchived(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	f.mu["contacts/lead_score_v1"] = client.Property{
		Name: "lead_score_v1", Label: "Lead Score", Type: "number",
		FieldType: "number", GroupName: "scoring", Archived: true,
	}

	plan := buildPlan(t, sr, model{
		ObjectType: types.StringValue("contacts"),
		Name:       types.StringValue("lead_score"),
		Version:    types.Int64Value(1),
		Label:      types.StringValue("Lead Score"),
		Type:       types.StringValue("number"),
		FieldType:  types.StringValue("number"),
		GroupName:  types.StringValue("scoring"),
		Options:    nullOpts(t),
	})
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected error refusing to adopt archived property")
	}
	detail := resp.Diagnostics.Errors()[0].Detail()
	if !strings.Contains(detail, "archived") {
		t.Errorf("expected archived detail, got %q", detail)
	}
	// Re-create is the restore path on custom objects, so the refusal must
	// offer it rather than claiming the name is permanently reserved.
	if !strings.Contains(detail, "Re-create") {
		t.Errorf("refusal should offer re-create as the remedy, got %q", detail)
	}
}

// ---------------------------------------------------------------------------
// Degraded create echo.
//
// mergeFromAPI is shared with Read, where taking the server's word is right,
// so it cannot tell a thin create body from a real one. A production portal
// answered creates thinly enough to zero
// config-pinned fields; OpenTofu rejected the results and tainted the
// properties. A tainted property's replace ARCHIVES it, and the follow-up
// create then collides with the archived name (409) rather than sailing
// through. Create therefore re-reads before merging.
// ---------------------------------------------------------------------------

func TestCreate_EmptyEcho_RecoveredByReadBack(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	f.createEcho = "empty"
	r := &Resource{client: newTestClient(srv)}
	sr := schemaResponse(t)
	ctx := context.Background()

	m := baseModel()
	m.Label = types.StringValue("Lead Score")
	plan := buildPlan(t, sr, m)
	resp := &resource.CreateResponse{State: emptyState(t, sr)}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("create: %v", resp.Diagnostics)
	}

	var state model
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("read state: %v", diags)
	}
	// Straight off the empty struct these would be "" / "" / "" - every one of
	// them a config-pinned value, and each divergence a taint.
	if state.HubspotName.ValueString() != "lead_score" {
		t.Errorf("hubspot_name=%q, want lead_score", state.HubspotName.ValueString())
	}
	if state.ID.ValueString() != "contacts/lead_score" {
		t.Errorf("ID=%q, want contacts/lead_score", state.ID.ValueString())
	}
	if state.Label.ValueString() != "Lead Score" {
		t.Errorf("label=%q, want Lead Score", state.Label.ValueString())
	}
	if state.Type.ValueString() != "number" {
		t.Errorf("type=%q, want number", state.Type.ValueString())
	}
	if state.FieldType.ValueString() != "number" {
		t.Errorf("field_type=%q, want number", state.FieldType.ValueString())
	}
	if state.GroupName.ValueString() != "contactinformation" {
		t.Errorf("group_name=%q, want contactinformation", state.GroupName.ValueString())
	}
}
