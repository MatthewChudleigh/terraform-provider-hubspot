package client

import (
	"context"
	"fmt"
	"net/url"
)

// Pipeline represents a HubSpot pipeline.
// See: https://developers.hubspot.com/docs/api/crm/pipelines
type Pipeline struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	DisplayOrder int64  `json:"displayOrder"`
	Archived     bool   `json:"archived,omitempty"`
}

// PipelineCreate is the create payload. Stages are managed by a separate
// resource and are omitted here (HubSpot accepts an empty stages array on
// create, then returns a single auto-created stage we ignore).
type PipelineCreate struct {
	Label        string         `json:"label"`
	DisplayOrder int64          `json:"displayOrder"`
	Stages       []PipelineStub `json:"stages"`
}

// PipelineStub is the minimum stage payload required by HubSpot's create
// endpoint. The stage resource owns stage lifecycle; this exists only to
// satisfy the create contract.
type PipelineStub struct {
	Label        string            `json:"label"`
	DisplayOrder int64             `json:"displayOrder"`
	Metadata     map[string]string `json:"metadata"`
}

// PipelineUpdate is the patch payload.
type PipelineUpdate struct {
	Label        *string `json:"label,omitempty"`
	DisplayOrder *int64  `json:"displayOrder,omitempty"`
}

// CreatePipeline creates a pipeline on the given object type.
func (c *Client) CreatePipeline(ctx context.Context, objectType string, in PipelineCreate) (*Pipeline, error) {
	var out Pipeline
	path := fmt.Sprintf("/crm/pipelines/%s/%s", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "POST", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetPipeline fetches a pipeline by id.
func (c *Client) GetPipeline(ctx context.Context, objectType, pipelineID string) (*Pipeline, error) {
	var out Pipeline
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPipelines returns all pipelines on the given object type in one call
// (the pipelines list endpoint is not paginated).
func (c *Client) ListPipelines(ctx context.Context, objectType string) ([]Pipeline, error) {
	var out struct {
		Results []Pipeline `json:"results"`
	}
	path := fmt.Sprintf("/crm/pipelines/%s/%s", apiVersion, url.PathEscape(objectType))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// UpdatePipeline patches mutable fields. It takes the same per-pipeline lock as
// the stage mutations: HubSpot stores a pipeline and its stages as one document
// and patches it via read-modify-write, so a pipeline update racing a concurrent
// stage write on the same pipeline can clobber the other's changes. See
// Client.LockPipeline.
func (c *Client) UpdatePipeline(ctx context.Context, objectType, pipelineID string, in PipelineUpdate) (*Pipeline, error) {
	defer c.LockPipeline(objectType, pipelineID)()
	var out Pipeline
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID))
	if err := c.Do(ctx, "PATCH", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeletePipeline deletes a pipeline. HubSpot refuses to delete the
// object-type's default pipeline; callers should surface that.
func (c *Client) DeletePipeline(ctx context.Context, objectType, pipelineID string) error {
	defer c.LockPipeline(objectType, pipelineID)()
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s", apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID))
	return c.Do(ctx, "DELETE", path, nil, nil)
}
