package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// contractClient confines resource operations to a local HTTP fixture.
func contractClient(t *testing.T, handler http.HandlerFunc) *client.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := client.New(server.URL, "synthetic-test-only", client.WithHTTPClient(server.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// resourceState encodes a model using the resource's real Terraform schema.
func resourceState(t *testing.T, r resource.Resource, model any) tfsdk.State {
	t.Helper()
	if ws, ok := model.(*workspaceModel); ok {
		fillWorkspaceNulls(ws)
	}
	var schema resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &schema)
	state := tfsdk.State{Schema: schema.Schema}
	if diags := state.Set(context.Background(), model); diags.HasError() {
		t.Fatal(diags)
	}
	return state
}

// fillWorkspaceNulls gives every untyped zero object and list in a workspace
// model its typed null, so a fixture need only set the fields it tests.
func fillWorkspaceNulls(m *workspaceModel) {
	ctx := context.Background()
	if len(m.RunRoleSetup.AttributeTypes(ctx)) == 0 {
		m.RunRoleSetup = types.ObjectNull(runRoleSetupAttrTypes())
	}
	if len(m.VCSRepo.AttributeTypes(ctx)) == 0 {
		m.VCSRepo = types.ObjectNull(vcsRepoAttrTypes())
	}
	if m.TriggerPatterns.ElementType(ctx) == nil {
		m.TriggerPatterns = types.ListNull(types.StringType)
	}
	if m.PlanAssumeRoleARNs.ElementType(ctx) == nil {
		m.PlanAssumeRoleARNs = types.SetNull(types.StringType)
	}
	if m.PlanSecretARNs.ElementType(ctx) == nil {
		m.PlanSecretARNs = types.SetNull(types.StringType)
	}
	if m.RunAPITokenScopes.ElementType(ctx) == nil {
		m.RunAPITokenScopes = types.SetNull(types.StringType)
	}
}

// TestWorkspaceUpdateMergePatch checks the PATCH body carries only changed
// fields and an explicit null for each clearable attribute removed from config.
func TestWorkspaceUpdateMergePatch(t *testing.T) {
	role := types.StringValue("arn:aws:iam::123456789012:role/example")
	for _, tc := range []struct {
		name string
		edit func(*workspaceModel)
		want string
	}{
		{"attach role", func(m *workspaceModel) { m.RunRoleARN = role }, `{"run_role_arn":"arn:aws:iam::123456789012:role/example"}`},
		{"no change", func(*workspaceModel) {}, `{}`},
		{"engine version", func(m *workspaceModel) { m.EngineVersion = types.StringValue("1.10.0") }, `{"engine_version":"1.10.0"}`},
		{"set description", func(m *workspaceModel) { m.Description = types.StringValue("new") }, `{"description":"new"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := workspaceModel{RunRoleARN: types.StringNull(), Description: types.StringValue(""), WorkingDirectory: types.StringValue("")}
			assertWorkspacePatch(t, prior, tc.edit, tc.want)
		})
	}
	for _, tc := range []struct {
		name string
		edit func(*workspaceModel)
		want string
	}{
		{"clear role", func(m *workspaceModel) { m.RunRoleARN = types.StringNull() }, `{"run_role_arn":null}`},
		{"clear working directory", func(m *workspaceModel) { m.WorkingDirectory = types.StringValue("") }, `{"working_directory":null}`},
		{"clear description", func(m *workspaceModel) { m.Description = types.StringValue("") }, `{"description":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := workspaceModel{RunRoleARN: role, Description: types.StringValue("old"), WorkingDirectory: types.StringValue("infra")}
			assertWorkspacePatch(t, prior, tc.edit, tc.want)
		})
	}
}

// assertWorkspacePatch runs one workspace Update from prior to the edited plan
// and checks the exact PATCH body and that state follows the response.
func assertWorkspacePatch(t *testing.T, prior workspaceModel, edit func(*workspaceModel), want string) {
	t.Helper()
	ctx := context.Background()
	prior.WorkspaceID = types.StringValue("ws-test")
	prior.Name = types.StringValue("example")
	prior.Engine = types.StringValue("terraform")
	prior.EngineVersion = types.StringValue("1.9.8")
	prior.RunRoleSetup = types.ObjectNull(runRoleSetupAttrTypes())
	prior.RunRoleCheckedAt = types.StringValue("old-check")
	prior.RunRoleAccountID = types.StringValue("123456789012")
	next := prior
	edit(&next)

	calls := 0
	r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
		calls++
		if req.Method != http.MethodPatch || req.URL.Path != "/api/v1/workspaces/ws-test" {
			t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
		}
		var body json.RawMessage
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if string(body) != want {
			t.Errorf("PATCH body = %s, want %s", body, want)
		}
		_ = json.NewEncoder(w).Encode(client.Workspace{
			WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: next.EngineVersion.ValueString(),
			RunRoleARN: next.RunRoleARN.ValueStringPointer(), WorkingDirectory: next.WorkingDirectory.ValueString(),
			Description: next.Description.ValueString(), CreatedAt: "created",
		})
	})}
	priorState := resourceState(t, r, &prior)
	planned := resourceState(t, r, &next)
	resp := resource.UpdateResponse{State: priorState}
	r.Update(ctx, resource.UpdateRequest{State: priorState, Plan: tfsdk.Plan(planned)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var got workspaceModel
	if diags := resp.State.Get(ctx, &got); diags.HasError() {
		t.Fatal(diags)
	}
	if calls != 1 || !got.RunRoleARN.Equal(next.RunRoleARN) || !got.Description.Equal(next.Description) ||
		!got.WorkingDirectory.Equal(next.WorkingDirectory) {
		t.Fatal("workspace state did not follow the PATCH response")
	}
}

// TestReadDropsDeletedResources checks a 404 on refresh removes the resource
// from state instead of failing the plan.
func TestReadDropsDeletedResources(t *testing.T) {
	ctx := context.Background()
	notFound := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not found.","error_code":"NOT_FOUND"}`))
	}

	ws := &workspaceResource{client: contractClient(t, notFound)}
	wsState := resourceState(t, ws, &workspaceModel{WorkspaceID: types.StringValue("ws-test"), RunRoleSetup: types.ObjectNull(runRoleSetupAttrTypes())})
	wsResp := resource.ReadResponse{State: wsState}
	ws.Read(ctx, resource.ReadRequest{State: wsState}, &wsResp)
	if wsResp.Diagnostics.HasError() || !wsResp.State.Raw.IsNull() {
		t.Fatalf("workspace 404 was not dropped from state: %v", wsResp.Diagnostics)
	}

	v := &variableResource{client: contractClient(t, notFound)}
	vState := resourceState(t, v, &variableModel{WorkspaceID: types.StringValue("ws-test"), Key: types.StringValue("example")})
	vResp := resource.ReadResponse{State: vState}
	v.Read(ctx, resource.ReadRequest{State: vState}, &vResp)
	if vResp.Diagnostics.HasError() || !vResp.State.Raw.IsNull() {
		t.Fatalf("variable 404 was not dropped from state: %v", vResp.Diagnostics)
	}
}

// TestVariableCreateRefusesAnExistingKey checks create does not silently
// overwrite a variable through the upserting PUT route.
func TestVariableCreateRefusesAnExistingKey(t *testing.T) {
	ctx := context.Background()
	r := &variableResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Errorf("unexpected %s after finding an existing variable", req.Method)
		}
		_ = json.NewEncoder(w).Encode(client.Variable{WorkspaceID: "ws-test", Key: "example", Category: "terraform", CreatedAt: "created"})
	})}
	planned := resourceState(t, r, &variableModel{WorkspaceID: types.StringValue("ws-test"), Key: types.StringValue("example"), Value: types.StringValue("v"), Category: types.StringValue("terraform"), Sensitive: types.BoolValue(false), Description: types.StringValue("")})
	resp := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("create over an existing variable was accepted")
	}
}

// TestSensitiveVariableLifecycle preserves configured values across redacted writes and reads.
func TestSensitiveVariableLifecycle(t *testing.T) {
	ctx := context.Background()
	var methods []string
	r := &variableResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
		methods = append(methods, req.Method)
		if req.URL.Path != "/api/v1/workspaces/ws-test/variables/example" {
			t.Errorf("unexpected path %s", req.URL.Path)
		}
		if len(methods) == 1 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such variable.","error_code":"NOT_FOUND"}`))
			return
		}
		if req.Method == http.MethodPut {
			var body client.VariableWrite
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if !body.Sensitive || body.Value == "" {
				t.Error("write lost its configured value or sensitive flag")
			}
		}
		_ = json.NewEncoder(w).Encode(client.Variable{WorkspaceID: "ws-test", Key: "example", Sensitive: true, Category: "env", CreatedAt: "created"})
	})}
	model := variableModel{WorkspaceID: types.StringValue("ws-test"), Key: types.StringValue("example"), Value: types.StringValue("synthetic-first"), Category: types.StringValue("env"), Sensitive: types.BoolValue(true), Description: types.StringValue("")}
	planned := resourceState(t, r, &model)
	created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	var got variableModel
	if diags := created.State.Get(ctx, &got); diags.HasError() || !got.Value.Equal(model.Value) {
		t.Fatal("create lost the configured value")
	}
	model.Value = types.StringValue("synthetic-replacement")
	planned = resourceState(t, r, &model)
	updated := resource.UpdateResponse{State: created.State}
	r.Update(ctx, resource.UpdateRequest{State: created.State, Plan: tfsdk.Plan(planned)}, &updated)
	if updated.Diagnostics.HasError() {
		t.Fatal(updated.Diagnostics)
	}
	read := resource.ReadResponse{State: updated.State}
	r.Read(ctx, resource.ReadRequest{State: updated.State}, &read)
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	if diags := read.State.Get(ctx, &got); diags.HasError() || !got.Value.Equal(model.Value) {
		t.Fatal("update or refresh lost the replacement value")
	}
	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "ws-test/example"}, &imported)
	if !imported.Diagnostics.HasError() {
		t.Fatal("sensitive import was accepted")
	}
	if strings.Join(methods, " ") != "GET PUT PUT GET GET" {
		t.Fatalf("unexpected lifecycle requests %v", methods)
	}
}

// TestHCLVariableLifecycle checks hcl is sent on every write, round-trips on
// read, is kept on import, and changes in place rather than by replacement.
func TestHCLVariableLifecycle(t *testing.T) {
	ctx := context.Background()
	const listValue = `["us-west-2", "eu-west-1"]`
	stored := client.Variable{WorkspaceID: "ws-test", Key: "regions", Value: nil, Category: "terraform", CreatedAt: "created"}
	var writes []client.VariableWrite
	r := &variableResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/api/v1/workspaces/ws-test/variables/regions" {
			t.Errorf("unexpected path %s", req.URL.Path)
		}
		switch req.Method {
		case http.MethodGet:
			if stored.Value == nil {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such variable.","error_code":"NOT_FOUND"}`))
				return
			}
		case http.MethodPut:
			var raw map[string]any
			if err := json.NewDecoder(req.Body).Decode(&raw); err != nil {
				t.Fatal(err)
			}
			if _, ok := raw["hcl"]; !ok {
				t.Error("write omitted hcl, so turning it off would not reach the API")
			}
			body := client.VariableWrite{Value: raw["value"].(string), Category: raw["category"].(string), HCL: raw["hcl"].(bool)}
			writes = append(writes, body)
			value := body.Value
			stored.Value, stored.HCL = &value, body.HCL
		default:
			t.Errorf("unexpected %s", req.Method)
		}
		_ = json.NewEncoder(w).Encode(stored)
	})}

	model := variableModel{WorkspaceID: types.StringValue("ws-test"), Key: types.StringValue("regions"), Value: types.StringValue(listValue), Category: types.StringValue("terraform"), Sensitive: types.BoolValue(false), HCL: types.BoolValue(true), Description: types.StringValue("")}
	planned := resourceState(t, r, &model)
	created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}

	read := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &read)
	var got variableModel
	if diags := read.State.Get(ctx, &got); diags.HasError() || !got.HCL.ValueBool() || got.Value.ValueString() != listValue {
		t.Fatalf("read lost hcl or the expression: %+v", got)
	}

	imported := resource.ImportStateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "ws-test/regions"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatal(imported.Diagnostics)
	}
	if diags := imported.State.Get(ctx, &got); diags.HasError() || !got.HCL.ValueBool() {
		t.Fatal("import dropped hcl")
	}

	model.HCL = types.BoolValue(false)
	planned = resourceState(t, r, &model)
	updated := resource.UpdateResponse{State: read.State}
	r.Update(ctx, resource.UpdateRequest{State: read.State, Plan: tfsdk.Plan(planned)}, &updated)
	if updated.Diagnostics.HasError() {
		t.Fatal(updated.Diagnostics)
	}
	if diags := updated.State.Get(ctx, &got); diags.HasError() || got.HCL.ValueBool() {
		t.Fatal("update did not turn hcl off")
	}
	if len(writes) != 2 || !writes[0].HCL || writes[1].HCL {
		t.Fatalf("unexpected writes %+v", writes)
	}

	var schema resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &schema)
	if mods := schema.Schema.Attributes["hcl"].(rschema.BoolAttribute).PlanModifiers; len(mods) != 0 {
		t.Fatal("hcl must change in place, since the PUT route rewrites it")
	}
}

// TestVariableMapping respects redaction and still detects nonsensitive drift.
func TestVariableMapping(t *testing.T) {
	for _, sensitive := range []bool{true, false} {
		model := variableModel{Value: types.StringValue("configured")}
		returned := "remote"
		applyVariable(&client.Variable{Sensitive: sensitive, Value: &returned}, &model)
		want := "remote"
		if sensitive {
			want = "configured"
		}
		if model.Value.ValueString() != want {
			t.Fatal("value mapping violated sensitivity or drift semantics")
		}
	}
}

// TestWorkspaceDeleteHonoursForceAndExplainsRefusals checks force_delete maps
// to force=true and each 409 names its code and the way out.
func TestWorkspaceDeleteHonoursForceAndExplainsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name      string
		force     bool
		code      string
		wantQuery string
		wantParts []string
	}{
		{"default", false, "", "", nil},
		{"forced", true, "", "force=true", nil},
		{"manages resources", false, client.WorkspaceManagesResourcesCode, "", []string{client.WorkspaceManagesResourcesCode, "Destroy them first", "force_delete"}},
		{"active run", true, client.WorkspaceHasActiveRunCode, "force=true", []string{client.WorkspaceHasActiveRunCode, "has not finished"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			calls := 0
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
				calls++
				if req.Method != http.MethodDelete || req.URL.Path != "/api/v1/workspaces/ws-test" || req.URL.RawQuery != tc.wantQuery {
					t.Errorf("unexpected request %s %s?%s", req.Method, req.URL.Path, req.URL.RawQuery)
				}
				if tc.code == "" {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"status":409,"message":"Refused.","error_code":"` + tc.code + `","request_id":"req-delete"}`))
			})}
			state := resourceState(t, r, &workspaceModel{
				WorkspaceID:  types.StringValue("ws-test"),
				RunRoleSetup: types.ObjectNull(runRoleSetupAttrTypes()),
				ForceDelete:  types.BoolValue(tc.force),
			})
			resp := resource.DeleteResponse{State: state}
			r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
			if calls != 1 {
				t.Fatalf("got %d requests, want one delete", calls)
			}
			if len(tc.wantParts) == 0 {
				if resp.Diagnostics.HasError() {
					t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
				}
				return
			}
			if !resp.Diagnostics.HasError() {
				t.Fatal("a refused delete raised no error")
			}
			detail := resp.Diagnostics[0].Detail()
			for _, part := range append(tc.wantParts, "req-delete") {
				if !strings.Contains(detail, part) {
					t.Errorf("diagnostic %q omits %q", detail, part)
				}
			}
		})
	}
}

// TestWorkspaceForceDeleteSurvivesRefreshAndImport checks a refresh keeps the
// configured flag and an import settles on the default instead of null.
func TestWorkspaceForceDeleteSurvivesRefreshAndImport(t *testing.T) {
	ctx := context.Background()
	r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(client.Workspace{WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created"})
	})}
	for _, tc := range []struct {
		prior types.Bool
		want  bool
	}{
		{types.BoolValue(true), true},
		{types.BoolNull(), false},
	} {
		state := resourceState(t, r, &workspaceModel{WorkspaceID: types.StringValue("ws-test"), RunRoleSetup: types.ObjectNull(runRoleSetupAttrTypes()), ForceDelete: tc.prior})
		resp := resource.ReadResponse{State: state}
		r.Read(ctx, resource.ReadRequest{State: state}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		var got workspaceModel
		if diags := resp.State.Get(ctx, &got); diags.HasError() {
			t.Fatal(diags)
		}
		if got.ForceDelete.IsNull() || got.ForceDelete.ValueBool() != tc.want {
			t.Errorf("force_delete after refresh = %v, want %v", got.ForceDelete, tc.want)
		}
	}
}
