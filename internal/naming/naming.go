// Package naming implements the optional name versioning that
// hubspot_property and hubspot_property_group share.
//
// HubSpot has no rename for a property or a property group, so the name that
// HubSpot stores is the identity of the object. HubSpot also keeps a name after
// the object is gone: a DELETE on a property only archives it, and a new
// property cannot take the archived name. A group that has held properties
// cannot be deleted.
//
// Versioning gives a way out. Set `version` and the provider stores the object
// as "<name>_v<version>". To change a field that HubSpot does not let you
// change, raise the version: the provider creates a new object beside the old
// one. Leave `version` unset and the HubSpot name is `name` as written.
//
// Both resources use the same four attributes: name, version, unversioned
// (deprecated) and hubspot_name (computed).
package naming

import (
	"context"
	"regexp"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	attrName        = "name"
	attrVersion     = "version"
	attrUnversioned = "unversioned"
	attrHubspotName = "hubspot_name"
)

// UnversionedDeprecation is the deprecation message of the `unversioned`
// attribute.
const UnversionedDeprecation = "Remove `unversioned`. Leave `version` unset to use `name` as the " +
	"HubSpot name without a suffix. This attribute will be removed in a future release."

// versionSuffix matches the "_v<n>" suffix that Compose appends. Only a
// positive integer matches, so a name that ends in "_v0" is never split.
var versionSuffix = regexp.MustCompile(`_v([1-9][0-9]*)$`)

// Compose returns the name that HubSpot stores: "<name>_v<version>" when
// version is set, or name unchanged when version is null.
func Compose(name string, version types.Int64) string {
	if version.IsNull() || version.IsUnknown() {
		return name
	}
	return name + "_v" + strconv.FormatInt(version.ValueInt64(), 10)
}

// Split is the reverse of Compose. It splits a HubSpot name that ends in
// "_v<n>" into the base name and the version. ok is false, and base is the
// whole name, when the name has no such suffix.
func Split(hubspotName string) (base string, version int64, ok bool) {
	m := versionSuffix.FindStringSubmatch(hubspotName)
	if m == nil {
		return hubspotName, 0, false
	}
	v, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		// The digits do not fit in an int64. Treat the name as a plain name.
		return hubspotName, 0, false
	}
	return hubspotName[:len(hubspotName)-len(m[0])], v, true
}

// ValidateConfig checks that the deprecated `unversioned` agrees with
// `version`. A config that leaves `unversioned` unset is always valid.
func ValidateConfig(version types.Int64, unversioned types.Bool) diag.Diagnostics {
	var diags diag.Diagnostics
	if version.IsUnknown() || unversioned.IsUnknown() || unversioned.IsNull() {
		return diags
	}
	if unversioned.ValueBool() && !version.IsNull() {
		diags.AddAttributeError(
			path.Root(attrUnversioned),
			"version and unversioned are mutually exclusive",
			"`unversioned = true` means that the HubSpot name has no version suffix, but `version` "+
				"is set. Remove `unversioned`: it is deprecated.",
		)
	}
	if !unversioned.ValueBool() && version.IsNull() {
		diags.AddAttributeError(
			path.Root(attrUnversioned),
			"unversioned = false needs a version",
			"`unversioned = false` means that the HubSpot name has a version suffix, but `version` "+
				"is not set. Set `version`, or remove `unversioned`: it is deprecated.",
		)
	}
	return diags
}

// ModifyPlan puts the HubSpot name into the plan and asks for a replacement
// when that name changes.
//
// The test is the composed HubSpot name, not `name` or `version` alone. So a
// config that moves from `name = "score_v2"` to `name = "score"` and
// `version = 2` keeps the same HubSpot object, and the plan shows an in-place
// update that changes nothing in HubSpot.
func ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // Destroy.
	}

	var name types.String
	var version types.Int64
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(attrName), &name)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(attrVersion), &version)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if name.IsUnknown() || version.IsUnknown() {
		// The name is not known until apply. An existing object cannot be
		// renamed, so replace it, as a RequiresReplace modifier would.
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(attrHubspotName), types.StringUnknown())...)
		if !req.State.Raw.IsNull() {
			if name.IsUnknown() {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root(attrName))
			}
			if version.IsUnknown() {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root(attrVersion))
			}
		}
		return
	}

	planned := Compose(name.ValueString(), version)
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(attrHubspotName), planned)...)
	if req.State.Raw.IsNull() {
		return // Create.
	}

	prior, diags := StateName(ctx, req.State)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() || prior == planned {
		return
	}

	var priorName types.String
	var priorVersion types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(attrName), &priorName)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(attrVersion), &priorVersion)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !priorName.Equal(name) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root(attrName))
	}
	if !priorVersion.Equal(version) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root(attrVersion))
	}
}

// StateName returns the HubSpot name that a state records. It reads
// hubspot_name, and composes the name from name and version when a state
// written by an earlier release does not carry hubspot_name.
func StateName(ctx context.Context, state tfsdk.State) (string, diag.Diagnostics) {
	var diags diag.Diagnostics
	var hubspotName, name types.String
	var version types.Int64
	diags.Append(state.GetAttribute(ctx, path.Root(attrHubspotName), &hubspotName)...)
	if diags.HasError() {
		return "", diags
	}
	if s := hubspotName.ValueString(); s != "" {
		return s, diags
	}
	diags.Append(state.GetAttribute(ctx, path.Root(attrName), &name)...)
	diags.Append(state.GetAttribute(ctx, path.Root(attrVersion), &version)...)
	return Compose(name.ValueString(), version), diags
}
