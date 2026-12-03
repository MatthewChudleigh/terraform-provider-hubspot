package client

import (
	"context"
	"fmt"
	"net/url"
)

// AssociationLabel is the read model for a label on an association between
// two object types (the API's AssociationSpecWithLabel). Note the list/create
// responses carry only category/typeId/label - the user-supplied `name` and
// `inverseLabel` sent on create are NOT readable back.
// See: /crm/associations/2026-03/{fromObjectType}/{toObjectType}/labels
type AssociationLabel struct {
	Category string `json:"category"`
	TypeID   int64  `json:"typeId"`
	Label    string `json:"label"`
}

// AssociationLabelCreate is the POST payload. `name` is a user-supplied
// required identifier. A non-empty InverseLabel creates an asymmetric pair
// (e.g. "Manager" / "Reports to"); the response then contains a spec for each
// direction.
type AssociationLabelCreate struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	InverseLabel string `json:"inverseLabel,omitempty"`
}

// AssociationLabelUpdate is the PUT payload (responds 204, no body).
type AssociationLabelUpdate struct {
	AssociationTypeID int64  `json:"associationTypeId"`
	Label             string `json:"label"`
	InverseLabel      string `json:"inverseLabel,omitempty"`
}

// AssociationConfiguration is the read model for a per-type cardinality
// configuration (the API's PublicAssociationDefinitionUserConfiguration).
type AssociationConfiguration struct {
	Category                   string `json:"category"`
	TypeID                     int64  `json:"typeId"`
	Label                      string `json:"label,omitempty"`
	UserEnforcedMaxToObjectIDs int64  `json:"userEnforcedMaxToObjectIds,omitempty"`
}

// AssociationConfigurationWrite is one input of the configuration
// batch create/update payloads.
type AssociationConfigurationWrite struct {
	TypeID         int64  `json:"typeId"`
	Category       string `json:"category"`
	MaxToObjectIDs int64  `json:"maxToObjectIds"`
}

// AssociationSpec identifies one association type; used by the configuration
// batch purge payload.
type AssociationSpec struct {
	Category string `json:"category"`
	TypeID   int64  `json:"typeId"`
}

func associationLabelsPath(from, to string) string {
	return fmt.Sprintf("/crm/associations/%s/%s/%s/labels", apiVersion, url.PathEscape(from), url.PathEscape(to))
}

func associationConfigurationsPath(from, to string) string {
	return fmt.Sprintf("/crm/associations/%s/definitions/configurations/%s/%s", apiVersion, url.PathEscape(from), url.PathEscape(to))
}

// CreateAssociationLabel creates a custom label between two object types.
// The response lists the created spec(s): one for a symmetric label, two
// (forward + inverse) when InverseLabel is set - callers pick the direction
// they need by matching Label.
func (c *Client) CreateAssociationLabel(ctx context.Context, from, to string, in AssociationLabelCreate) ([]AssociationLabel, error) {
	var out struct {
		Results []AssociationLabel `json:"results"`
	}
	if err := c.Do(ctx, "POST", associationLabelsPath(from, to), in, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// ListAssociationLabels returns all labels between two object types,
// including HubSpot-defined ones (category HUBSPOT_DEFINED).
func (c *Client) ListAssociationLabels(ctx context.Context, from, to string) ([]AssociationLabel, error) {
	var out struct {
		Results []AssociationLabel `json:"results"`
	}
	if err := c.Do(ctx, "GET", associationLabelsPath(from, to), nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// UpdateAssociationLabel updates the label (and inverse label) of an existing
// association type. The API responds 204 with no body.
func (c *Client) UpdateAssociationLabel(ctx context.Context, from, to string, in AssociationLabelUpdate) error {
	return c.Do(ctx, "PUT", associationLabelsPath(from, to), in, nil)
}

// DeleteAssociationLabel deletes a custom association label by its type id.
func (c *Client) DeleteAssociationLabel(ctx context.Context, from, to string, typeID int64) error {
	path := fmt.Sprintf("%s/%d", associationLabelsPath(from, to), typeID)
	return c.Do(ctx, "DELETE", path, nil, nil)
}

// ListAssociationConfigurations returns the user-enforced cardinality
// configurations between two object types.
func (c *Client) ListAssociationConfigurations(ctx context.Context, from, to string) ([]AssociationConfiguration, error) {
	var out struct {
		Results []AssociationConfiguration `json:"results"`
	}
	if err := c.Do(ctx, "GET", associationConfigurationsPath(from, to), nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// CreateAssociationConfigurations sets cardinality limits for association
// types that have none yet.
func (c *Client) CreateAssociationConfigurations(ctx context.Context, from, to string, inputs []AssociationConfigurationWrite) error {
	body := struct {
		Inputs []AssociationConfigurationWrite `json:"inputs"`
	}{Inputs: inputs}
	return c.Do(ctx, "POST", associationConfigurationsPath(from, to)+"/batch/create", body, nil)
}

// UpdateAssociationConfigurations changes existing cardinality limits.
func (c *Client) UpdateAssociationConfigurations(ctx context.Context, from, to string, inputs []AssociationConfigurationWrite) error {
	body := struct {
		Inputs []AssociationConfigurationWrite `json:"inputs"`
	}{Inputs: inputs}
	return c.Do(ctx, "POST", associationConfigurationsPath(from, to)+"/batch/update", body, nil)
}

// PurgeAssociationConfigurations removes cardinality limits (the association
// types revert to unlimited).
func (c *Client) PurgeAssociationConfigurations(ctx context.Context, from, to string, specs []AssociationSpec) error {
	body := struct {
		Inputs []AssociationSpec `json:"inputs"`
	}{Inputs: specs}
	return c.Do(ctx, "POST", associationConfigurationsPath(from, to)+"/batch/purge", body, nil)
}
