package client

import (
	"context"
	"net/http"
	"net/url"
)

// MaxWatchedOutputs is how many output names one run trigger may watch.
const MaxWatchedOutputs = 50

// RunTriggerOutputNamePattern matches a Terraform output name a run trigger may watch.
const RunTriggerOutputNamePattern = `^[A-Za-z_][A-Za-z0-9_-]{0,127}$`

// RunTrigger is a stored run trigger as the API renders it. An apply on the
// upstream workspace that changes a watched output queues a run on the
// downstream workspace. A nil WatchedOutputs fires on any output change.
type RunTrigger struct {
	TriggerID             string   `json:"trigger_id"`
	UpstreamWorkspaceID   string   `json:"upstream_workspace_id"`
	DownstreamWorkspaceID string   `json:"downstream_workspace_id"`
	WatchedOutputs        []string `json:"watched_outputs"`
	CreatedAt             string   `json:"created_at"`
	UpdatedAt             *string  `json:"updated_at"`
}

// RunTriggerCreate is the body of a run trigger create. A nil WatchedOutputs
// is omitted, which fires the trigger on any output change.
type RunTriggerCreate struct {
	DownstreamWorkspaceID string   `json:"downstream_workspace_id"`
	WatchedOutputs        []string `json:"watched_outputs,omitempty"`
}

// RunTriggerUpdate replaces a run trigger's watched outputs. A nil
// WatchedOutputs encodes as an explicit null, which fires on any output change.
type RunTriggerUpdate struct {
	WatchedOutputs []string `json:"watched_outputs"`
}

// CreateRunTrigger adds a run trigger from the upstream workspace to a downstream one.
func (c *Client) CreateRunTrigger(ctx context.Context, upstreamWorkspaceID string, body RunTriggerCreate) (*RunTrigger, error) {
	var out RunTrigger
	if err := c.do(ctx, http.MethodPost, runTriggersPath(upstreamWorkspaceID), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetRunTrigger reads one run trigger of the upstream workspace.
func (c *Client) GetRunTrigger(ctx context.Context, upstreamWorkspaceID, triggerID string) (*RunTrigger, error) {
	var out RunTrigger
	if err := c.do(ctx, http.MethodGet, runTriggerPath(upstreamWorkspaceID, triggerID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateRunTrigger replaces the watched outputs of one run trigger.
func (c *Client) UpdateRunTrigger(ctx context.Context, upstreamWorkspaceID, triggerID string, body RunTriggerUpdate) (*RunTrigger, error) {
	var out RunTrigger
	if err := c.do(ctx, http.MethodPatch, runTriggerPath(upstreamWorkspaceID, triggerID), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteRunTrigger deletes one run trigger. A run it already queued is left to finish.
func (c *Client) DeleteRunTrigger(ctx context.Context, upstreamWorkspaceID, triggerID string) error {
	return c.do(ctx, http.MethodDelete, runTriggerPath(upstreamWorkspaceID, triggerID), nil, nil)
}

// runTriggersPath is the collection path of an upstream workspace's run triggers.
func runTriggersPath(upstreamWorkspaceID string) string {
	return workspacePath(upstreamWorkspaceID) + "/run-triggers"
}

// runTriggerPath is the path of one run trigger.
func runTriggerPath(upstreamWorkspaceID, triggerID string) string {
	return runTriggersPath(upstreamWorkspaceID) + "/" + url.PathEscape(triggerID)
}
