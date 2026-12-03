package client

import (
	"context"
	"fmt"
	"net/url"
)

// PropertyGroup represents a HubSpot property group.
// See: https://developers.hubspot.com/docs/api/crm/properties
type PropertyGroup struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	DisplayOrder int64  `json:"displayOrder"`
	Archived     bool   `json:"archived,omitempty"`
	// HubspotDefined is true for HubSpot's built-in/stock groups (e.g.
	// "contactinformation"). Import generation uses it to flag stock groups
	// for review rather than silently bringing them under management.
	HubspotDefined bool `json:"hubspotDefined,omitempty"`
}

// PropertyGroupCreate is the create payload (no archived field).
type PropertyGroupCreate struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	DisplayOrder int64  `json:"displayOrder"`
}

// PropertyGroupUpdate is the patch payload. Name is immutable.
type PropertyGroupUpdate struct {
	Label        *string `json:"label,omitempty"`
	DisplayOrder *int64  `json:"displayOrder,omitempty"`
}

// CreatePropertyGroup creates a property group on the given object type.
func (c *Client) CreatePropertyGroup(ctx context.Context, objectType string, in PropertyGroupCreate) (*PropertyGroup, error) {
	var out PropertyGroup
	path := fmt.Sprintf("/crm/properties/%s/%s/groups", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "POST", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetPropertyGroup fetches a property group by name.
func (c *Client) GetPropertyGroup(ctx context.Context, objectType, name string) (*PropertyGroup, error) {
	var out PropertyGroup
	path := fmt.Sprintf("/crm/properties/%s/%s/groups/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(name))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPropertyGroups returns all (non-archived) groups on the given object
// type in one call (the groups list endpoint is not paginated).
func (c *Client) ListPropertyGroups(ctx context.Context, objectType string) ([]PropertyGroup, error) {
	var out struct {
		Results []PropertyGroup `json:"results"`
	}
	path := fmt.Sprintf("/crm/properties/%s/%s/groups", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// UpdatePropertyGroup patches mutable fields.
func (c *Client) UpdatePropertyGroup(ctx context.Context, objectType, name string, in PropertyGroupUpdate) (*PropertyGroup, error) {
	var out PropertyGroup
	path := fmt.Sprintf("/crm/properties/%s/%s/groups/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(name))
	if err := c.Do(ctx, "PATCH", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeletePropertyGroup archives the group. HubSpot does not hard-delete groups
// that contain properties; callers should check for that case.
func (c *Client) DeletePropertyGroup(ctx context.Context, objectType, name string) error {
	path := fmt.Sprintf("/crm/properties/%s/%s/groups/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(name))
	return c.Do(ctx, "DELETE", path, nil, nil)
}
