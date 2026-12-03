package client

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// CustomObjectSchema represents a HubSpot custom object schema.
// See: https://developers.hubspot.com/docs/api/crm/crm-custom-objects
type CustomObjectSchema struct {
	Name                       string              `json:"name"`
	ObjectTypeID               string              `json:"objectTypeId"`
	FullyQualifiedName         string              `json:"fullyQualifiedName,omitempty"`
	Labels                     SchemaLabels        `json:"labels"`
	PrimaryDisplayProperty     string              `json:"primaryDisplayProperty,omitempty"`
	SecondaryDisplayProperties []string            `json:"secondaryDisplayProperties,omitempty"`
	RequiredProperties         []string            `json:"requiredProperties,omitempty"`
	SearchableProperties       []string            `json:"searchableProperties,omitempty"`
	Properties                 []Property          `json:"properties,omitempty"`
	Associations               []SchemaAssociation `json:"associations,omitempty"`
	AllowsSensitiveProperties  bool                `json:"allowsSensitiveProperties,omitempty"`
	Archived                   bool                `json:"archived,omitempty"`
}

// SchemaLabels is the singular/plural label pair shown in the UI.
type SchemaLabels struct {
	Singular string `json:"singular"`
	Plural   string `json:"plural"`
}

// SchemaAssociation represents an association between two object types on a
// custom object schema.
type SchemaAssociation struct {
	ID               string `json:"id,omitempty"`
	Name             string `json:"name,omitempty"`
	FromObjectTypeID string `json:"fromObjectTypeId"`
	ToObjectTypeID   string `json:"toObjectTypeId"`
}

// CustomObjectSchemaCreate is the POST payload. HubSpot requires at least one
// entry in `properties` plus a primary display property at create time.
type CustomObjectSchemaCreate struct {
	Name                       string           `json:"name"`
	Labels                     SchemaLabels     `json:"labels"`
	PrimaryDisplayProperty     string           `json:"primaryDisplayProperty"`
	SecondaryDisplayProperties []string         `json:"secondaryDisplayProperties,omitempty"`
	RequiredProperties         []string         `json:"requiredProperties"`
	SearchableProperties       []string         `json:"searchableProperties,omitempty"`
	Properties                 []PropertyCreate `json:"properties"`
	AssociatedObjects          []string         `json:"associatedObjects,omitempty"`
	// AllowsSensitiveProperties is required by the 2026-03 create payload.
	AllowsSensitiveProperties bool `json:"allowsSensitiveProperties"`
}

// CustomObjectSchemaUpdate is the PATCH payload. Only the small set of fields
// HubSpot allows mutating on an existing schema. Name, labels, primary/secondary
// display property, and the initial properties array cannot be patched.
type CustomObjectSchemaUpdate struct {
	RequiredProperties   []string `json:"requiredProperties,omitempty"`
	SearchableProperties []string `json:"searchableProperties,omitempty"`
}

// CreateCustomObjectSchema creates a custom object schema.
func (c *Client) CreateCustomObjectSchema(ctx context.Context, in CustomObjectSchemaCreate) (*CustomObjectSchema, error) {
	var out CustomObjectSchema
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas", apiVersion)
	if err := c.Do(ctx, "POST", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListCustomObjectSchemas returns the portal's *live* custom object schemas.
// The crm-object-schemas list endpoint returns full schemas - their properties
// and associations included inline - in one `results` array (no pagination).
//
// Archived schemas are NOT included: the endpoint's `archived` parameter
// defaults to false and selects one set or the other rather than widening the
// result. Callers that must see a half-deleted schema (an archive that landed
// but whose purge did not) have to ask for it explicitly via
// ListArchivedCustomObjectSchemas or GetCustomObjectSchema, which is not
// archived-filtered.
func (c *Client) ListCustomObjectSchemas(ctx context.Context) ([]CustomObjectSchema, error) {
	return c.listCustomObjectSchemas(ctx, false)
}

// ListArchivedCustomObjectSchemas returns the portal's archived custom object
// schemas. An archived schema still reserves its name and objectTypeId, so this
// is how a caller finds the wreckage of a partially-completed delete.
func (c *Client) ListArchivedCustomObjectSchemas(ctx context.Context) ([]CustomObjectSchema, error) {
	return c.listCustomObjectSchemas(ctx, true)
}

func (c *Client) listCustomObjectSchemas(ctx context.Context, archived bool) ([]CustomObjectSchema, error) {
	var out struct {
		Results []CustomObjectSchema `json:"results"`
	}
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas?archived=%t", apiVersion, archived)
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// GetCustomObjectSchema fetches a schema by objectType (name or objectTypeId).
func (c *Client) GetCustomObjectSchema(ctx context.Context, objectType string) (*CustomObjectSchema, error) {
	var out CustomObjectSchema
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas/%s", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateCustomObjectSchema patches mutable fields.
func (c *Client) UpdateCustomObjectSchema(ctx context.Context, objectType string, in CustomObjectSchemaUpdate) (*CustomObjectSchema, error) {
	var out CustomObjectSchema
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas/%s", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "PATCH", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCustomObjectSchema archives a schema. HubSpot retains the schema and
// its objectTypeId after archive; a hard purge requires a separate call.
func (c *Client) DeleteCustomObjectSchema(ctx context.Context, objectType string) error {
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas/%s", apiVersion, url.PathEscape(objectType))
	return c.Do(ctx, "DELETE", path, nil, nil)
}

// PurgeCustomObjectSchema hard-deletes an already-archived schema, freeing its
// name for re-use. HubSpot returns 405 / 400 if the schema is not archived
// first.
//
// The hard delete is the `archived=true` form of the ordinary schema DELETE -
// the same route, told to act on the archived copy. The older
// `/schemas/{type}/purge` route this used to call is not part of the pinned API
// generation (it is absent from CRM_Schemas_<apiVersion>.json) and HubSpot has
// deprecated it. That mattered more than it looks: a request to a route that no
// longer exists answers 404, callers were treating 404 as "already gone", and
// so a purge that never happened reported success while the schema went on
// reserving its name - the exact failure the purge is meant to prevent.
//
// Hence the read-back. A 404 from the DELETE itself is still success (the
// schema is gone, which is all anyone wanted), but a 204 is only believed once
// a GET confirms the schema no longer resolves. Anything else is reported as a
// failed purge, because from the caller's position it is one.
//
// The read-back is polled rather than fired once, because the hard delete is
// asynchronous: on a production portal the purge of a custom
// object answered 204, still resolved on the GET immediately after - so
// the single-shot read-back called it a failure - and had genuinely gone by the
// time the operator re-ran the command. A destructive tool that reports failure
// on a success it merely outran is worse than one that waits.
func (c *Client) PurgeCustomObjectSchema(ctx context.Context, objectType string) error {
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas/%s?archived=true", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "DELETE", path, nil, nil); err != nil {
		if IsNotFound(err) || IsInvalidObjectType(err) {
			return nil
		}
		return err
	}

	delays := c.purgeVerifyDelays
	if len(delays) == 0 {
		delays = defaultPurgeVerifyDelays
	}
	for _, wait := range delays {
		if wait > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		}
		// A purged object type reads back as 404, or as the 400 "Invalid object
		// or event type id" HubSpot answers for a type id it can no longer
		// resolve.
		_, err := c.GetCustomObjectSchema(ctx, objectType)
		switch {
		case err == nil:
			continue // not gone yet - wait out the rest of the schedule
		case IsNotFound(err), IsInvalidObjectType(err):
			return nil
		default:
			return fmt.Errorf("verify purge of %s: %w", objectType, err)
		}
	}

	return fmt.Errorf(
		"hubspot accepted the purge of %s but the schema still resolves %s later. "+
			"The hard delete is asynchronous and may yet land, but until it does the schema "+
			"remains archived and continues to reserve its name",
		objectType, sumDelays(delays))
}

// defaultPurgeVerifyDelays is how long PurgeCustomObjectSchema waits before
// each read-back of a purged schema (~30s in total). The first is zero so the
// common case - a purge HubSpot has already applied - costs one extra GET and
// no wall-clock.
var defaultPurgeVerifyDelays = []time.Duration{
	0, 1 * time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 15 * time.Second,
}

func sumDelays(delays []time.Duration) time.Duration {
	var total time.Duration
	for _, d := range delays {
		total += d
	}
	return total
}

// CreateSchemaAssociation adds an association definition to an existing schema.
func (c *Client) CreateSchemaAssociation(ctx context.Context, objectType string, in SchemaAssociation) (*SchemaAssociation, error) {
	var out SchemaAssociation
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas/%s/associations", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "POST", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSchemaAssociation removes an association definition by id.
func (c *Client) DeleteSchemaAssociation(ctx context.Context, objectType, associationID string) error {
	path := fmt.Sprintf("/crm-object-schemas/%s/schemas/%s/associations/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(associationID))
	return c.Do(ctx, "DELETE", path, nil, nil)
}
