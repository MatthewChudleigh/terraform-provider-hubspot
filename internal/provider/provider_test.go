package provider

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// TestResourceSchemas_NoUseStateForUnknown fails when a resource attribute uses
// the framework's UseStateForUnknown plan modifier. Use
// UseNonNullStateForUnknown instead.
//
// Since terraform-plugin-framework v1.15, UseStateForUnknown also copies a
// NULL prior value into the plan when the resource already exists. A new
// element of a nested list has no prior value, so its Computed attributes are
// planned as null instead of unknown. HubSpot then returns a value (an option
// with no description comes back as ""), and the apply fails with "Provider
// produced inconsistent result after apply". This happened on the first apply
// with framework v1.19.0, which added an option to nine enumeration
// properties. UseNonNullStateForUnknown is what UseStateForUnknown did up to
// v1.14.
func TestResourceSchemas_NoUseStateForUnknown(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	for _, factory := range p.Resources(ctx) {
		r := factory()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "hubspot"}, &meta)
		var resp resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("%s: schema: %v", meta.TypeName, resp.Diagnostics)
		}
		for name, attr := range resp.Schema.Attributes {
			checkPlanModifiers(t, meta.TypeName+"."+name, reflect.ValueOf(attr))
		}
	}
}

// checkPlanModifiers inspects the PlanModifiers of one attribute and recurses
// into its nested attributes. It uses reflection because every attribute type
// has its own PlanModifiers element type.
func checkPlanModifiers(t *testing.T, at string, v reflect.Value) {
	t.Helper()
	for v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return
	}
	if mods := v.FieldByName("PlanModifiers"); mods.IsValid() && mods.Kind() == reflect.Slice {
		for i := 0; i < mods.Len(); i++ {
			typeName := reflect.TypeOf(mods.Index(i).Interface()).String()
			if strings.Contains(typeName, "useStateForUnknown") {
				t.Errorf("%s: uses %s; use UseNonNullStateForUnknown", at, typeName)
			}
		}
	}
	// SingleNestedAttribute holds Attributes; the list, set and map nested
	// attributes hold a NestedObject with its own Attributes and PlanModifiers.
	if nested := v.FieldByName("NestedObject"); nested.IsValid() {
		checkPlanModifiers(t, at+"[*]", nested)
	}
	if attrs := v.FieldByName("Attributes"); attrs.IsValid() && attrs.Kind() == reflect.Map {
		iter := attrs.MapRange()
		for iter.Next() {
			checkPlanModifiers(t, at+"."+iter.Key().String(), iter.Value())
		}
	}
}
