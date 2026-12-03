package client

import (
	"context"
	"fmt"
	"net/url"
)

// Property represents a HubSpot property on a CRM object type.
// See: https://developers.hubspot.com/docs/api/crm/properties
type Property struct {
	Name               string           `json:"name"`
	Label              string           `json:"label"`
	Type               string           `json:"type"`
	FieldType          string           `json:"fieldType"`
	GroupName          string           `json:"groupName"`
	Description        string           `json:"description,omitempty"`
	DisplayOrder       int64            `json:"displayOrder"`
	HasUniqueValue     bool             `json:"hasUniqueValue,omitempty"`
	Hidden             bool             `json:"hidden,omitempty"`
	FormField          bool             `json:"formField,omitempty"`
	Options            []PropertyOption `json:"options,omitempty"`
	Archived           bool             `json:"archived,omitempty"`
	CalculationFormula string           `json:"calculationFormula,omitempty"`
	// Calculated is true for computed properties (fieldType
	// calculation_equation). Read-only; set by the API.
	Calculated bool `json:"calculated,omitempty"`
	// HubspotDefined is true for HubSpot's built-in/stock properties. Import
	// generation uses it to skip the hundreds of default properties and emit
	// only portal-created (custom) ones. Read-only; set by the API.
	HubspotDefined bool `json:"hubspotDefined,omitempty"`
}

// PropertyOption is one enumeration option (for type=enumeration).
type PropertyOption struct {
	Label        string `json:"label"`
	Value        string `json:"value"`
	Description  string `json:"description,omitempty"`
	DisplayOrder int64  `json:"displayOrder"`
	Hidden       bool   `json:"hidden,omitempty"`
}

// PropertyCreate is the POST payload. Immutable fields included.
type PropertyCreate struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Type      string `json:"type"`
	FieldType string `json:"fieldType"`
	// GroupName is omitted when empty: HubSpot's schema-create rejects an empty
	// groupName ("There was a problem with the request."), whereas omitting it
	// lets HubSpot assign the object's default group. The standalone
	// hubspot_property resource always sends a non-empty group (group_name is
	// Required there), so omitempty only affects the custom-object seed path
	// where group_name is null.
	GroupName          string           `json:"groupName,omitempty"`
	Description        string           `json:"description,omitempty"`
	DisplayOrder       int64            `json:"displayOrder"`
	HasUniqueValue     bool             `json:"hasUniqueValue,omitempty"`
	Hidden             bool             `json:"hidden,omitempty"`
	FormField          bool             `json:"formField,omitempty"`
	Options            []PropertyOption `json:"options,omitempty"`
	CalculationFormula string           `json:"calculationFormula,omitempty"`
}

// PropertyUpdate is the PATCH payload. Name, type, fieldType, hasUniqueValue
// are immutable server-side and must be omitted.
type PropertyUpdate struct {
	Label        *string          `json:"label,omitempty"`
	GroupName    *string          `json:"groupName,omitempty"`
	Description  *string          `json:"description,omitempty"`
	DisplayOrder *int64           `json:"displayOrder,omitempty"`
	Hidden       *bool            `json:"hidden,omitempty"`
	FormField    *bool            `json:"formField,omitempty"`
	Options      []PropertyOption `json:"options,omitempty"`
	// CalculationFormula is only meaningful for fieldType
	// calculation_equation; field_type is ForceNew on the resource, so it is
	// always present for calculated properties and omitted otherwise.
	CalculationFormula *string `json:"calculationFormula,omitempty"`
}

// CreateProperty creates a property on the given object type.
func (c *Client) CreateProperty(ctx context.Context, objectType string, in PropertyCreate) (*Property, error) {
	var out Property
	path := fmt.Sprintf("/crm/properties/%s/%s", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "POST", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetProperty fetches a property by name. HubSpot's `archived` query param is
// a filter - `archived=true` returns ONLY archived properties, not "include
// archived" - so to find both live and archived we have to make two calls:
// the active lookup first (the common case), then a fallback against the
// archived bucket. The returned Property's Archived field tells the caller
// which bucket it came from.
func (c *Client) GetProperty(ctx context.Context, objectType, name string) (*Property, error) {
	var out Property
	livePath := fmt.Sprintf("/crm/properties/%s/%s/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(name))
	err := c.Do(ctx, "GET", livePath, nil, &out)
	if err == nil {
		return &out, nil
	}
	if !IsNotFound(err) {
		return nil, err
	}

	// Not in the live bucket - try archived so callers can detect archival
	// drift instead of treating it as a hard 404.
	archivedPath := livePath + "?archived=true"
	if err := c.Do(ctx, "GET", archivedPath, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListProperties returns all (non-archived) properties on the given object
// type. The CRM properties list endpoint returns the full set in one
// `results` array (no pagination). Used by the import generator to discover
// what already exists in the portal.
func (c *Client) ListProperties(ctx context.Context, objectType string) ([]Property, error) {
	var out struct {
		Results []Property `json:"results"`
	}
	path := fmt.Sprintf("/crm/properties/%s/%s", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// UpdateProperty patches mutable fields.
func (c *Client) UpdateProperty(ctx context.Context, objectType, name string, in PropertyUpdate) (*Property, error) {
	var out Property
	path := fmt.Sprintf("/crm/properties/%s/%s/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(name))
	if err := c.Do(ctx, "PATCH", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteProperty archives the property. HubSpot does not hard-delete
// properties via this API; DELETE sets archived=true.
func (c *Client) DeleteProperty(ctx context.Context, objectType, name string) error {
	path := fmt.Sprintf("/crm/properties/%s/%s/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(name))
	return c.Do(ctx, "DELETE", path, nil, nil)
}
