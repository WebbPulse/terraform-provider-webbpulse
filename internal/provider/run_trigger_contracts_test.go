package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	testRunTriggerID   = "rt-01JABCDEF0123456789ABCDEFG"
	testRunTriggerPath = "/api/v1/workspaces/ws-up/run-triggers"
)

// runTriggerFixture is an in-memory run trigger API that records each
// request's method and raw body.
type runTriggerFixture struct {
	t        *testing.T
	stored   *client.RunTrigger
	requests []string
	bodies   []string
}

// serve answers one request against the stored trigger.
func (f *runTriggerFixture) serve(w http.ResponseWriter, req *http.Request) {
	f.requests = append(f.requests, req.Method)
	var raw map[string]any
	if req.Body != nil && req.ContentLength != 0 {
		var body json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			f.t.Error(err)
		}
		f.bodies = append(f.bodies, string(body))
		if err := json.Unmarshal(body, &raw); err != nil {
			f.t.Error(err)
		}
	}
	itemPath := testRunTriggerPath + "/" + testRunTriggerID
	switch {
	case req.Method == http.MethodPost && req.URL.Path == testRunTriggerPath:
		downstream, _ := raw["downstream_workspace_id"].(string)
		f.stored = &client.RunTrigger{
			TriggerID: testRunTriggerID, UpstreamWorkspaceID: "ws-up", DownstreamWorkspaceID: downstream, CreatedAt: "created",
		}
		f.stored.WatchedOutputs = fixtureWatched(raw["watched_outputs"])
		w.WriteHeader(http.StatusCreated)
	case req.URL.Path != itemPath:
		f.t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		return
	case f.stored == nil:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"detail":"No such run trigger."}`))
		return
	case req.Method == http.MethodPatch:
		f.stored.WatchedOutputs = fixtureWatched(raw["watched_outputs"])
		updated := "updated"
		f.stored.UpdatedAt = &updated
	case req.Method == http.MethodDelete:
		f.stored = nil
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(f.stored)
}

// fixtureWatched stores watched outputs as the API does: sorted, or nil for any output.
func fixtureWatched(value any) []string {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	names := make([]string, 0, len(list))
	for _, name := range list {
		if s, isString := name.(string); isString {
			names = append(names, s)
		}
	}
	sort.Strings(names)
	return names
}

// watchedSet builds a watched_outputs set value.
func watchedSet(names ...string) types.Set {
	values := make([]attr.Value, 0, len(names))
	for _, name := range names {
		values = append(values, types.StringValue(name))
	}
	return types.SetValueMust(types.StringType, values)
}

// TestRunTriggerLifecycle checks create sends the downstream and watched
// outputs, update replaces them and sends an explicit null when they are
// removed, refresh follows the API, and delete then refresh drops the trigger.
func TestRunTriggerLifecycle(t *testing.T) {
	ctx := context.Background()
	fixture := &runTriggerFixture{t: t}
	r := &runTriggerResource{client: contractClient(t, fixture.serve)}

	model := runTriggerModel{
		ID:                    types.StringUnknown(),
		UpstreamWorkspaceID:   types.StringValue("ws-up"),
		DownstreamWorkspaceID: types.StringValue("ws-down"),
		WatchedOutputs:        watchedSet("vpc_id", "subnet_ids"),
		CreatedAt:             types.StringUnknown(),
		UpdatedAt:             types.StringUnknown(),
	}
	planned := tfsdk.Plan(resourceState(t, r, &model))
	created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	if want := `{"downstream_workspace_id":"ws-down","watched_outputs":["subnet_ids","vpc_id"]}`; fixture.bodies[0] != want {
		t.Fatalf("POST body = %s, want %s", fixture.bodies[0], want)
	}
	var got runTriggerModel
	if diags := created.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.ID.ValueString() != testRunTriggerID || got.CreatedAt.ValueString() != "created" || !got.UpdatedAt.IsNull() ||
		!got.WatchedOutputs.Equal(model.WatchedOutputs) {
		t.Fatalf("unexpected created state %+v", got)
	}

	state := created.State
	for _, step := range []struct {
		name        string
		watched     types.Set
		wantBody    string
		wantWatched types.Set
	}{
		{"replaced", watchedSet("cluster_arn"), `{"watched_outputs":["cluster_arn"]}`, watchedSet("cluster_arn")},
		{"removed", types.SetNull(types.StringType), `{"watched_outputs":null}`, types.SetNull(types.StringType)},
	} {
		var prior runTriggerModel
		if diags := state.Get(ctx, &prior); diags.HasError() {
			t.Fatal(diags)
		}
		next := prior
		next.WatchedOutputs = step.watched
		next.UpdatedAt = types.StringUnknown()
		updated := resource.UpdateResponse{State: state}
		r.Update(ctx, resource.UpdateRequest{State: state, Plan: tfsdk.Plan(resourceState(t, r, &next))}, &updated)
		if updated.Diagnostics.HasError() {
			t.Fatalf("%s: %v", step.name, updated.Diagnostics)
		}
		if body := fixture.bodies[len(fixture.bodies)-1]; body != step.wantBody {
			t.Fatalf("%s: PATCH body = %s, want %s", step.name, body, step.wantBody)
		}
		if diags := updated.State.Get(ctx, &got); diags.HasError() || !got.WatchedOutputs.Equal(step.wantWatched) ||
			got.UpdatedAt.ValueString() != "updated" || got.ID.ValueString() != testRunTriggerID {
			t.Fatalf("%s: state did not follow the response: %+v", step.name, got)
		}
		state = updated.State
	}

	read := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &read)
	if diags := read.State.Get(ctx, &got); read.Diagnostics.HasError() || diags.HasError() ||
		!got.WatchedOutputs.IsNull() || got.DownstreamWorkspaceID.ValueString() != "ws-down" {
		t.Fatalf("refresh did not follow the API: %v %+v", read.Diagnostics, got)
	}

	deleted := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &deleted)
	if deleted.Diagnostics.HasError() {
		t.Fatal(deleted.Diagnostics)
	}
	refreshed := resource.ReadResponse{State: state}
	r.Read(ctx, resource.ReadRequest{State: state}, &refreshed)
	if refreshed.Diagnostics.HasError() || !refreshed.State.Raw.IsNull() {
		t.Fatalf("a deleted trigger was not dropped from state: %v", refreshed.Diagnostics)
	}
	again := resource.DeleteResponse{State: state}
	r.Delete(ctx, resource.DeleteRequest{State: state}, &again)
	if again.Diagnostics.HasError() {
		t.Fatalf("a 404 on delete was not treated as gone: %v", again.Diagnostics)
	}
	if got := strings.Join(fixture.requests, " "); got != "POST PATCH PATCH GET DELETE GET DELETE" {
		t.Fatalf("unexpected requests %s", got)
	}
}

// TestRunTriggerCreateAnyOutput checks a trigger without watched outputs is
// created without the key and stays null in state.
func TestRunTriggerCreateAnyOutput(t *testing.T) {
	ctx := context.Background()
	fixture := &runTriggerFixture{t: t}
	r := &runTriggerResource{client: contractClient(t, fixture.serve)}

	planned := tfsdk.Plan(resourceState(t, r, &runTriggerModel{
		ID:                    types.StringUnknown(),
		UpstreamWorkspaceID:   types.StringValue("ws-up"),
		DownstreamWorkspaceID: types.StringValue("ws-down"),
		WatchedOutputs:        types.SetNull(types.StringType),
		CreatedAt:             types.StringUnknown(),
		UpdatedAt:             types.StringUnknown(),
	}))
	created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	if want := `{"downstream_workspace_id":"ws-down"}`; fixture.bodies[0] != want {
		t.Fatalf("POST body = %s, want %s", fixture.bodies[0], want)
	}
	var got runTriggerModel
	if diags := created.State.Get(ctx, &got); diags.HasError() || !got.WatchedOutputs.IsNull() {
		t.Fatalf("watched_outputs should stay null: %v %+v", diags, got)
	}
}

// TestRunTriggerCreateSurfacesRefusal checks an API refusal, such as a cycle,
// fails the create with its error code and writes no state.
func TestRunTriggerCreateSurfacesRefusal(t *testing.T) {
	ctx := context.Background()
	r := &runTriggerResource{client: contractClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail":{"message":"The trigger would close a cycle.","error_code":"RUN_TRIGGER_CYCLE"}}`))
	})}
	planned := tfsdk.Plan(resourceState(t, r, &runTriggerModel{
		ID:                    types.StringUnknown(),
		UpstreamWorkspaceID:   types.StringValue("ws-up"),
		DownstreamWorkspaceID: types.StringValue("ws-down"),
		WatchedOutputs:        types.SetNull(types.StringType),
		CreatedAt:             types.StringUnknown(),
		UpdatedAt:             types.StringUnknown(),
	}))
	created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, &created)
	if !created.Diagnostics.HasError() {
		t.Fatal("a refused create was accepted")
	}
	if detail := created.Diagnostics.Errors()[0].Detail(); !strings.Contains(detail, "RUN_TRIGGER_CYCLE") {
		t.Fatalf("the error code is missing from %q", detail)
	}
	if !created.State.Raw.IsNull() {
		t.Fatal("a refused create wrote state")
	}
}

// TestRunTriggerImport checks import takes <upstream_workspace_id>/<trigger_id>
// and refuses a malformed id without calling the API.
func TestRunTriggerImport(t *testing.T) {
	ctx := context.Background()
	updated := "updated"
	fixture := &runTriggerFixture{t: t, stored: &client.RunTrigger{
		TriggerID:             testRunTriggerID,
		UpstreamWorkspaceID:   "ws-up",
		DownstreamWorkspaceID: "ws-down",
		WatchedOutputs:        []string{"vpc_id"},
		CreatedAt:             "created",
		UpdatedAt:             &updated,
	}}
	r := &runTriggerResource{client: contractClient(t, fixture.serve)}
	var schemaResp resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schemaResp)

	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "ws-up/" + testRunTriggerID}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	var got runTriggerModel
	if diags := imported.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if got.ID.ValueString() != testRunTriggerID || got.UpstreamWorkspaceID.ValueString() != "ws-up" ||
		got.DownstreamWorkspaceID.ValueString() != "ws-down" || !got.WatchedOutputs.Equal(watchedSet("vpc_id")) ||
		got.UpdatedAt.ValueString() != "updated" {
		t.Fatalf("unexpected imported state %+v", got)
	}

	for _, id := range []string{testRunTriggerID, "ws-up/", "/" + testRunTriggerID, "ws-up/" + testRunTriggerID + "/extra"} {
		bad := resource.ImportStateResponse{State: tfsdk.State{Schema: schemaResp.Schema}}
		r.ImportState(ctx, resource.ImportStateRequest{ID: id}, &bad)
		if !bad.Diagnostics.HasError() {
			t.Errorf("import id %q was accepted", id)
		}
	}
	if len(fixture.requests) != 1 {
		t.Fatalf("got %d requests, want only the one import read", len(fixture.requests))
	}
}

// TestRunTriggerWatchedOutputsValidation checks watched_outputs refuses an
// empty set, more than the API's cap and a name that is not an output name.
func TestRunTriggerWatchedOutputsValidation(t *testing.T) {
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	(&runTriggerResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	attribute, ok := schemaResp.Schema.Attributes["watched_outputs"].(schema.SetAttribute)
	if !ok {
		t.Fatal("watched_outputs is not a set attribute")
	}

	tooMany := make([]string, 0, client.MaxWatchedOutputs+1)
	for i := range client.MaxWatchedOutputs + 1 {
		tooMany = append(tooMany, "out_"+strings.Repeat("x", i+1))
	}
	for _, tc := range []struct {
		name      string
		value     types.Set
		wantError bool
	}{
		{"unset", types.SetNull(types.StringType), false},
		{"names", watchedSet("vpc_id", "_private", "subnet-ids"), false},
		{"empty", watchedSet(), true},
		{"too many", watchedSet(tooMany...), true},
		{"leading digit", watchedSet("1st"), true},
		{"dotted", watchedSet("module.vpc_id"), true},
	} {
		var diags []string
		for _, v := range attribute.Validators {
			resp := validator.SetResponse{}
			v.ValidateSet(ctx, validator.SetRequest{Path: path.Root("watched_outputs"), ConfigValue: tc.value}, &resp)
			for _, d := range resp.Diagnostics.Errors() {
				diags = append(diags, d.Summary())
			}
		}
		if (len(diags) > 0) != tc.wantError {
			t.Errorf("%s: errors = %v, want error %v", tc.name, diags, tc.wantError)
		}
	}
}
