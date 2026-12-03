package client

import (
	"context"
	"fmt"
	"net/url"
)

// PipelineStage represents a HubSpot pipeline stage.
// See: https://developers.hubspot.com/docs/api/crm/pipelines
type PipelineStage struct {
	ID           string            `json:"id"`
	Label        string            `json:"label"`
	DisplayOrder int64             `json:"displayOrder"`
	Metadata     map[string]string `json:"metadata"`
	Archived     bool              `json:"archived,omitempty"`
}

// PipelineStageCreate is the create payload.
type PipelineStageCreate struct {
	Label        string            `json:"label"`
	DisplayOrder int64             `json:"displayOrder"`
	Metadata     map[string]string `json:"metadata"`
}

// PipelineStageUpdate is the patch payload. Metadata is replaced wholesale
// when present; nil means "do not touch".
type PipelineStageUpdate struct {
	Label        *string           `json:"label,omitempty"`
	DisplayOrder *int64            `json:"displayOrder,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// CreatePipelineStage creates a stage on the given pipeline.
func (c *Client) CreatePipelineStage(ctx context.Context, objectType, pipelineID string, in PipelineStageCreate) (*PipelineStage, error) {
	defer c.LockPipeline(objectType, pipelineID)()
	var out PipelineStage
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s/stages",
		apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID))
	if err := c.Do(ctx, "POST", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListPipelineStages returns all stages on the given pipeline. Used by
// adopt-on-create to find an orphaned stage by label when a create collides
// with one HubSpot already has (the stages endpoint has no get-by-label, so we
// list and match client-side).
func (c *Client) ListPipelineStages(ctx context.Context, objectType, pipelineID string) ([]PipelineStage, error) {
	var out struct {
		Results []PipelineStage `json:"results"`
	}
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s/stages",
		apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// GetPipelineStage fetches a stage by id.
func (c *Client) GetPipelineStage(ctx context.Context, objectType, pipelineID, stageID string) (*PipelineStage, error) {
	var out PipelineStage
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s/stages/%s",
		apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID), url.PathEscape(stageID))
	if err := c.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdatePipelineStage patches mutable fields.
func (c *Client) UpdatePipelineStage(ctx context.Context, objectType, pipelineID, stageID string, in PipelineStageUpdate) (*PipelineStage, error) {
	defer c.LockPipeline(objectType, pipelineID)()
	var out PipelineStage
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s/stages/%s",
		apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID), url.PathEscape(stageID))
	if err := c.Do(ctx, "PATCH", path, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeletePipelineStage deletes a stage.
func (c *Client) DeletePipelineStage(ctx context.Context, objectType, pipelineID, stageID string) error {
	defer c.LockPipeline(objectType, pipelineID)()
	path := fmt.Sprintf("/crm/pipelines/%s/%s/%s/stages/%s",
		apiVersion, url.PathEscape(objectType), url.PathEscape(pipelineID), url.PathEscape(stageID))
	return c.Do(ctx, "DELETE", path, nil, nil)
}
