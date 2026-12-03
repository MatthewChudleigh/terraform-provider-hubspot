package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/MatthewChudleigh/terraform-provider-hubspot/internal/client"
)

func dsSchemaResponse(t *testing.T) *datasource.SchemaResponse {
	t.Helper()
	d := &DataSource{}
	resp := &datasource.SchemaResponse{}
	d.Schema(context.Background(), datasource.SchemaRequest{}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp
}

func buildDSConfig(t *testing.T, sr *datasource.SchemaResponse, objectType, pipelineID string) tfsdk.Config {
	t.Helper()
	ctx := context.Background()
	objType, ok := sr.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatalf("schema root is not an object type")
	}
	raw := tftypes.NewValue(objType, map[string]tftypes.Value{
		"id":            tftypes.NewValue(tftypes.String, nil),
		"object_type":   tftypes.NewValue(tftypes.String, objectType),
		"pipeline_id":   tftypes.NewValue(tftypes.String, pipelineID),
		"label":         tftypes.NewValue(tftypes.String, nil),
		"display_order": tftypes.NewValue(tftypes.Number, nil),
		"archived":      tftypes.NewValue(tftypes.Bool, nil),
	})
	return tfsdk.Config{Schema: sr.Schema, Raw: raw}
}

func newDSState(t *testing.T, sr *datasource.SchemaResponse) tfsdk.State {
	t.Helper()
	return tfsdk.State{
		Schema: sr.Schema,
		Raw:    tftypes.NewValue(sr.Schema.Type().TerraformType(context.Background()), nil),
	}
}

func TestDataSource_Read_HappyPath(t *testing.T) {
	f, srv := newFakeHubSpot(t)
	d := &DataSource{client: newTestClient(srv)}
	sr := dsSchemaResponse(t)
	ctx := context.Background()

	f.mu["deals/777"] = client.Pipeline{
		ID:           "777",
		Label:        "Sales Pipeline",
		DisplayOrder: 3,
		Archived:     false,
	}

	cfg := buildDSConfig(t, sr, "deals", "777")
	resp := &datasource.ReadResponse{State: newDSState(t, sr)}
	d.Read(ctx, datasource.ReadRequest{Config: cfg}, resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
	}

	var got model
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatalf("state.Get: %v", diags)
	}
	if got.ID.ValueString() != "deals/777" {
		t.Errorf("ID=%q, want deals/777", got.ID.ValueString())
	}
	if got.Label.ValueString() != "Sales Pipeline" {
		t.Errorf("Label=%q, want Sales Pipeline", got.Label.ValueString())
	}
	if got.DisplayOrder.ValueInt64() != 3 {
		t.Errorf("DisplayOrder=%d, want 3", got.DisplayOrder.ValueInt64())
	}
	if got.Archived.ValueBool() {
		t.Errorf("Archived=true, want false")
	}
}

func TestDataSource_Read_NotFound_StructuredDiagnostic(t *testing.T) {
	_, srv := newFakeHubSpot(t)
	d := &DataSource{client: newTestClient(srv)}
	sr := dsSchemaResponse(t)
	ctx := context.Background()

	cfg := buildDSConfig(t, sr, "deals", "missing")
	resp := &datasource.ReadResponse{State: newDSState(t, sr)}
	d.Read(ctx, datasource.ReadRequest{Config: cfg}, resp)
	if !resp.Diagnostics.HasError() {
		t.Fatalf("expected diagnostic for missing pipeline")
	}
	first := resp.Diagnostics.Errors()[0]
	if first.Summary() != "Pipeline not found" {
		t.Errorf("summary=%q, want %q", first.Summary(), "Pipeline not found")
	}
	if !strings.Contains(first.Detail(), `"missing"`) {
		t.Errorf("detail should name the missing pipeline_id, got %q", first.Detail())
	}
	if !strings.Contains(first.Detail(), `"deals"`) {
		t.Errorf("detail should name the object_type, got %q", first.Detail())
	}
}

func TestDataSource_Schema_CarriesValidators(t *testing.T) {
	sr := dsSchemaResponse(t)

	objType, ok := sr.Schema.Attributes["object_type"].(dsschema.StringAttribute)
	if !ok {
		t.Fatal("object_type not a StringAttribute")
	}
	if !objType.Required {
		t.Errorf("object_type must be Required on datasource")
	}
	if len(objType.Validators) == 0 {
		t.Errorf("object_type must carry validators on datasource")
	}

	pid, ok := sr.Schema.Attributes["pipeline_id"].(dsschema.StringAttribute)
	if !ok {
		t.Fatal("pipeline_id not a StringAttribute")
	}
	if !pid.Required {
		t.Errorf("pipeline_id must be Required on datasource")
	}
}
