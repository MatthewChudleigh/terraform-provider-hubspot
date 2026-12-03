package naming

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestCompose(t *testing.T) {
	cases := []struct {
		name    string
		version types.Int64
		want    string
	}{
		{"lead_score", types.Int64Value(1), "lead_score_v1"},
		{"lead_score", types.Int64Value(42), "lead_score_v42"},
		{"lead_score", types.Int64Null(), "lead_score"},
		{"lead_score_v3", types.Int64Null(), "lead_score_v3"},
	}
	for _, tc := range cases {
		if got := Compose(tc.name, tc.version); got != tc.want {
			t.Errorf("Compose(%q, %v) = %q, want %q", tc.name, tc.version, got, tc.want)
		}
	}
}

func TestSplit(t *testing.T) {
	cases := []struct {
		in       string
		wantBase string
		wantVer  int64
		wantOK   bool
	}{
		{"lead_score_v1", "lead_score", 1, true},
		{"lead_score_v42", "lead_score", 42, true},
		{"lead_score", "lead_score", 0, false},
		// Only a positive integer is a version.
		{"something_v0", "something_v0", 0, false},
		{"something_v01", "something_v01", 0, false},
		// Too large for an int64: a plain name, not a version.
		{"x_v99999999999999999999", "x_v99999999999999999999", 0, false},
	}
	for _, tc := range cases {
		base, ver, ok := Split(tc.in)
		if base != tc.wantBase || ver != tc.wantVer || ok != tc.wantOK {
			t.Errorf("Split(%q) = (%q, %d, %v), want (%q, %d, %v)",
				tc.in, base, ver, ok, tc.wantBase, tc.wantVer, tc.wantOK)
		}
	}
}

func TestValidateConfig(t *testing.T) {
	cases := []struct {
		label       string
		version     types.Int64
		unversioned types.Bool
		wantErr     string // empty: no error
	}{
		{"neither set", types.Int64Null(), types.BoolNull(), ""},
		{"version only", types.Int64Value(1), types.BoolNull(), ""},
		{"unversioned only", types.Int64Null(), types.BoolValue(true), ""},
		{"both set", types.Int64Value(3), types.BoolValue(true), "mutually exclusive"},
		{"unversioned false without version", types.Int64Null(), types.BoolValue(false), "needs a version"},
		{"unversioned false with version", types.Int64Value(2), types.BoolValue(false), ""},
		{"version unknown", types.Int64Unknown(), types.BoolValue(true), ""},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			diags := ValidateConfig(tc.version, tc.unversioned)
			if tc.wantErr == "" {
				if diags.HasError() {
					t.Fatalf("unexpected error: %v", diags)
				}
				return
			}
			if !diags.HasError() || !strings.Contains(diags.Errors()[0].Summary(), tc.wantErr) {
				t.Fatalf("want an error with %q, got %v", tc.wantErr, diags)
			}
		})
	}
}

// row has the four attributes that ModifyPlan reads and writes.
type row struct {
	Name        types.String `tfsdk:"name"`
	Version     types.Int64  `tfsdk:"version"`
	Unversioned types.Bool   `tfsdk:"unversioned"`
	HubspotName types.String `tfsdk:"hubspot_name"`
}

func testSchema() schema.Schema {
	return schema.Schema{Attributes: map[string]schema.Attribute{
		"name":         schema.StringAttribute{Required: true},
		"version":      schema.Int64Attribute{Optional: true},
		"unversioned":  schema.BoolAttribute{Optional: true},
		"hubspot_name": schema.StringAttribute{Computed: true},
	}}
}

func nullRaw(s schema.Schema) tftypes.Value {
	return tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)
}

func planOf(t *testing.T, r *row) tfsdk.Plan {
	t.Helper()
	s := testSchema()
	p := tfsdk.Plan{Schema: s, Raw: nullRaw(s)}
	if r != nil {
		if d := p.Set(context.Background(), r); d.HasError() {
			t.Fatalf("plan: %v", d)
		}
	}
	return p
}

func stateOf(t *testing.T, r *row) tfsdk.State {
	t.Helper()
	s := testSchema()
	st := tfsdk.State{Schema: s, Raw: nullRaw(s)}
	if r != nil {
		if d := st.Set(context.Background(), r); d.HasError() {
			t.Fatalf("state: %v", d)
		}
	}
	return st
}

func versioned(name string, v int64, hubspotName types.String) *row {
	return &row{
		Name:        types.StringValue(name),
		Version:     types.Int64Value(v),
		Unversioned: types.BoolNull(),
		HubspotName: hubspotName,
	}
}

func plain(name string, hubspotName types.String) *row {
	return &row{
		Name:        types.StringValue(name),
		Version:     types.Int64Null(),
		Unversioned: types.BoolNull(),
		HubspotName: hubspotName,
	}
}

func TestModifyPlan(t *testing.T) {
	unknown := types.StringUnknown()
	cases := []struct {
		label       string
		state       *row // nil: create
		plan        *row
		wantName    types.String
		wantReplace []string
	}{
		{
			label:    "create versioned",
			plan:     versioned("score", 2, unknown),
			wantName: types.StringValue("score_v2"),
		},
		{
			label:    "create plain",
			plan:     plain("score", unknown),
			wantName: types.StringValue("score"),
		},
		{
			label:    "no change",
			state:    versioned("score", 2, types.StringValue("score_v2")),
			plan:     versioned("score", 2, types.StringValue("score_v2")),
			wantName: types.StringValue("score_v2"),
		},
		{
			label:       "version bump replaces",
			state:       versioned("score", 1, types.StringValue("score_v1")),
			plan:        versioned("score", 2, types.StringValue("score_v1")),
			wantName:    types.StringValue("score_v2"),
			wantReplace: []string{"version"},
		},
		{
			label:       "rename replaces",
			state:       plain("score", types.StringValue("score")),
			plan:        plain("points", types.StringValue("score")),
			wantName:    types.StringValue("points"),
			wantReplace: []string{"name"},
		},
		{
			label:    "same HubSpot name written another way",
			state:    versioned("score", 2, types.StringValue("score_v2")),
			plan:     plain("score_v2", types.StringValue("score_v2")),
			wantName: types.StringValue("score_v2"),
		},
		{
			label:    "earlier state without hubspot_name",
			state:    versioned("score", 1, types.StringNull()),
			plan:     versioned("score", 1, unknown),
			wantName: types.StringValue("score_v1"),
		},
		{
			label: "unknown name replaces",
			state: plain("score", types.StringValue("score")),
			plan: &row{
				Name:        types.StringUnknown(),
				Version:     types.Int64Null(),
				Unversioned: types.BoolNull(),
				HubspotName: unknown,
			},
			wantName:    unknown,
			wantReplace: []string{"name"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			ctx := context.Background()
			req := resource.ModifyPlanRequest{
				Plan:  planOf(t, tc.plan),
				State: stateOf(t, tc.state),
			}
			resp := &resource.ModifyPlanResponse{Plan: req.Plan}
			ModifyPlan(ctx, req, resp)
			if resp.Diagnostics.HasError() {
				t.Fatalf("diagnostics: %v", resp.Diagnostics)
			}

			var got types.String
			if d := resp.Plan.GetAttribute(ctx, path.Root("hubspot_name"), &got); d.HasError() {
				t.Fatalf("read hubspot_name: %v", d)
			}
			if !got.Equal(tc.wantName) {
				t.Errorf("hubspot_name = %v, want %v", got, tc.wantName)
			}

			var gotReplace []string
			for _, p := range resp.RequiresReplace {
				gotReplace = append(gotReplace, p.String())
			}
			if strings.Join(gotReplace, ",") != strings.Join(tc.wantReplace, ",") {
				t.Errorf("RequiresReplace = %v, want %v", gotReplace, tc.wantReplace)
			}
		})
	}
}

func TestModifyPlan_DestroyIsLeftAlone(t *testing.T) {
	req := resource.ModifyPlanRequest{
		Plan:  planOf(t, nil),
		State: stateOf(t, plain("score", types.StringValue("score"))),
	}
	resp := &resource.ModifyPlanResponse{Plan: req.Plan}
	ModifyPlan(context.Background(), req, resp)
	if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 0 || !resp.Plan.Raw.IsNull() {
		t.Fatalf("destroy plan changed: diags=%v replace=%v", resp.Diagnostics, resp.RequiresReplace)
	}
}
