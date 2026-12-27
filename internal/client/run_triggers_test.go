package client

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// TestRunTriggerWireFormat checks each run trigger call's method, path and
// body: a create omits absent watched outputs, and an update sends them as an
// explicit null, which the API reads as any output.
func TestRunTriggerWireFormat(t *testing.T) {
	t.Parallel()

	const collection = "/api/v1/workspaces/ws-up/run-triggers"
	const item = collection + "/rt-01JABCDEF0123456789ABCDEFG"
	for _, tc := range []struct {
		name       string
		call       func(*Client) error
		wantMethod string
		wantPath   string
		wantBody   string
	}{
		{"create any output", func(c *Client) error {
			_, err := c.CreateRunTrigger(context.Background(), "ws-up", RunTriggerCreate{DownstreamWorkspaceID: "ws-down"})
			return err
		}, http.MethodPost, collection, `{"downstream_workspace_id":"ws-down"}`},
		{"create watched", func(c *Client) error {
			_, err := c.CreateRunTrigger(context.Background(), "ws-up", RunTriggerCreate{DownstreamWorkspaceID: "ws-down", WatchedOutputs: []string{"vpc_id"}})
			return err
		}, http.MethodPost, collection, `{"downstream_workspace_id":"ws-down","watched_outputs":["vpc_id"]}`},
		{"read", func(c *Client) error {
			_, err := c.GetRunTrigger(context.Background(), "ws-up", "rt-01JABCDEF0123456789ABCDEFG")
			return err
		}, http.MethodGet, item, ``},
		{"update to any output", func(c *Client) error {
			_, err := c.UpdateRunTrigger(context.Background(), "ws-up", "rt-01JABCDEF0123456789ABCDEFG", RunTriggerUpdate{})
			return err
		}, http.MethodPatch, item, `{"watched_outputs":null}`},
		{"update watched", func(c *Client) error {
			_, err := c.UpdateRunTrigger(context.Background(), "ws-up", "rt-01JABCDEF0123456789ABCDEFG", RunTriggerUpdate{WatchedOutputs: []string{"a", "b"}})
			return err
		}, http.MethodPatch, item, `{"watched_outputs":["a","b"]}`},
		{"delete", func(c *Client) error {
			return c.DeleteRunTrigger(context.Background(), "ws-up", "rt-01JABCDEF0123456789ABCDEFG")
		}, http.MethodDelete, item, ``},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != tc.wantMethod || r.URL.Path != tc.wantPath {
					t.Errorf("request = %s %s, want %s %s", r.Method, r.URL.Path, tc.wantMethod, tc.wantPath)
				}
				var body json.RawMessage
				if r.ContentLength != 0 {
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
				}
				if string(body) != tc.wantBody {
					t.Errorf("body = %s, want %s", body, tc.wantBody)
				}
				if r.Method == http.MethodDelete {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, _ = w.Write([]byte(`{"trigger_id":"rt-01JABCDEF0123456789ABCDEFG","upstream_workspace_id":"ws-up","downstream_workspace_id":"ws-down","watched_outputs":null,"created_at":"created","updated_at":null}`))
			}))
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
		})
	}
}
