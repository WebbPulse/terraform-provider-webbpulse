package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const readScope = "workspaces:read"

// TestRunAPITokenScopesUpdatePatch checks the PATCH body for each edit of the
// grant: a changed grant is sent, an emptied one clears with an explicit null,
// and an unchanged or unknown one is left out.
func TestRunAPITokenScopesUpdatePatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prior    []string
		plan     types.Set
		want     string
		response []string
	}{
		{name: "grant read", plan: stringSet(t, readScope), want: `{"run_api_token_scopes":["workspaces:read"]}`, response: []string{readScope}},
		{name: "empty clears", prior: []string{readScope}, plan: stringSet(t), want: `{"run_api_token_scopes":null}`},
		{name: "unchanged is omitted", prior: []string{readScope}, plan: stringSet(t, readScope), want: `{}`, response: []string{readScope}},
		{name: "unknown is omitted", prior: []string{readScope}, plan: types.SetUnknown(types.StringType), want: `{}`, response: []string{readScope}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			prior := baseWorkspaceModel(t)
			prior.RunAPITokenScopes = stringSet(t, tc.prior...)
			next := prior
			next.RunAPITokenScopes = tc.plan

			response := client.Workspace{
				WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created",
				RunAPITokenScopes: tc.response,
			}
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if string(body) != tc.want {
					t.Errorf("PATCH body = %s, want %s", body, tc.want)
				}
				_ = json.NewEncoder(w).Encode(response)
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
			if !got.RunAPITokenScopes.Equal(stringSet(t, tc.response...)) {
				t.Errorf("run_api_token_scopes = %v, want %v", got.RunAPITokenScopes, tc.response)
			}
		})
	}
}

// TestRunAPITokenScopesCreate checks a create never puts the grant in the
// create body, which does not take it, and follows with a PATCH only when a
// grant is configured.
func TestRunAPITokenScopesCreate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		planned types.Set
		patches []string
		want    []string
	}{
		{name: "configured", planned: stringSet(t, readScope), patches: []string{`{"run_api_token_scopes":["workspaces:read"]}`}, want: []string{readScope}},
		{name: "empty", planned: stringSet(t)},
		{name: "unset", planned: types.SetUnknown(types.StringType)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var patches []string
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
				workspace := client.Workspace{
					WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created",
				}
				var body map[string]json.RawMessage
				_ = json.NewDecoder(req.Body).Decode(&body)
				switch req.Method {
				case http.MethodPost:
					if _, ok := body["run_api_token_scopes"]; ok {
						t.Error("the create body carried run_api_token_scopes")
					}
					w.WriteHeader(http.StatusCreated)
				case http.MethodPatch:
					encoded, _ := json.Marshal(body)
					patches = append(patches, string(encoded))
					workspace.RunAPITokenScopes = []string{readScope}
				}
				_ = json.NewEncoder(w).Encode(workspace)
			})}
			model := baseWorkspaceModel(t)
			model.RunAPITokenScopes = tc.planned
			planned := resourceState(t, r, &model)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			if fmt.Sprint(patches) != fmt.Sprint(tc.patches) {
				t.Errorf("PATCH bodies = %v, want %v", patches, tc.patches)
			}
			var got workspaceModel
			if diags := resp.State.Get(ctx, &got); diags.HasError() {
				t.Fatal(diags)
			}
			if !got.RunAPITokenScopes.Equal(stringSet(t, tc.want...)) {
				t.Errorf("run_api_token_scopes = %v, want %v", got.RunAPITokenScopes, tc.want)
			}
		})
	}
}

// TestRunAPITokenScopesCreateRefusal checks a refused grant after a create
// reports the API's error code and keeps the created workspace in state.
func TestRunAPITokenScopesCreateRefusal(t *testing.T) {
	ctx := context.Background()
	r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPatch {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"detail":{"message":"A factory run token may set run_api_token_scopes only to a subset of [\"workspaces:read\"].","error_code":"RUN_API_SCOPES_FACTORY_READ_ONLY"}}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(client.Workspace{
			WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created",
		})
	})}
	model := baseWorkspaceModel(t)
	model.RunAPITokenScopes = stringSet(t, "workspaces:write")
	planned := resourceState(t, r, &model)
	resp := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("a refused grant was not reported")
	}
	if detail := resp.Diagnostics.Errors()[0].Detail(); !regexp.MustCompile(`RUN_API_SCOPES_FACTORY_READ_ONLY`).MatchString(detail) {
		t.Errorf("diagnostic = %q, want the API's error code", detail)
	}
	var id types.String
	if diags := resp.State.GetAttribute(ctx, path.Root("workspace_id"), &id); diags.HasError() || id.ValueString() != "ws-test" {
		t.Errorf("workspace_id in state = %v, want ws-test", id)
	}
}

// TestRunAPITokenScopesValidators checks the schema refuses scopes the API does not know.
func TestRunAPITokenScopesValidators(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scopes []string
		valid  bool
	}{
		{name: "read", scopes: []string{readScope}, valid: true},
		{name: "every scope", scopes: runAPITokenScopes, valid: true},
		{name: "empty", scopes: []string{}, valid: true},
		{name: "unknown scope", scopes: []string{"workspaces:admin"}},
		{name: "upper case", scopes: []string{"WORKSPACES:READ"}},
		{name: "padded", scopes: []string{" workspaces:read"}},
		{name: "runs apply", scopes: []string{"runs:apply"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			value := stringSet(t, tc.scopes...)
			var diags []string
			for _, v := range runAPITokenScopesValidators() {
				out := &validator.SetResponse{}
				v.ValidateSet(ctx, validator.SetRequest{Path: path.Root("run_api_token_scopes"), ConfigValue: value}, out)
				for _, d := range out.Diagnostics.Errors() {
					diags = append(diags, d.Detail())
				}
			}
			if tc.valid && len(diags) > 0 {
				t.Errorf("refused a valid set: %v", diags)
			}
			if !tc.valid && len(diags) == 0 {
				t.Error("accepted an invalid set")
			}
		})
	}
}

// TestRunAPITokenScopesLifecycle drives a workspace with no grant, a read
// grant, its removal from configuration, an explicit clear and an import
// through real Terraform plans against the fake API.
func TestRunAPITokenScopesLifecycle(t *testing.T) {
	api := &fakeWorkspaceAPI{workspaces: map[string]map[string]any{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)

	config := func(body string) string {
		return fmt.Sprintf(`
provider "webbpulse" {
  host  = %q
  token = "synthetic-test-only"
}

resource "webbpulse_workspace" "test" {
  name           = "scopes"
  engine_version = "1.9.8"
%s
}
`, server.URL, body)
	}
	const address = "webbpulse_workspace.test"
	stored := func(want bool) tfresource.TestCheckFunc {
		return func(_ *terraform.State) error {
			api.mu.Lock()
			defer api.mu.Unlock()
			_, ok := api.workspaces["ws-fake"]["run_api_token_scopes"]
			if ok != want {
				return fmt.Errorf("run_api_token_scopes stored = %v, want %v", ok, want)
			}
			return nil
		}
	}
	noChange := tfresource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop)},
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: config(""),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "0"),
					stored(false),
				),
			},
			{
				Config:           config(""),
				ConfigPlanChecks: noChange,
			},
			{
				Config: config(`  run_api_token_scopes = ["workspaces:read"]`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "1"),
					tfresource.TestCheckTypeSetElemAttr(address, "run_api_token_scopes.*", readScope),
					stored(true),
				),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateId:                        "ws-fake",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateVerifyIgnore:              []string{"force_delete"},
			},
			{
				Config:           config(""),
				ConfigPlanChecks: noChange,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "1"),
					stored(true),
				),
			},
			{
				Config:      config(`  run_api_token_scopes = ["workspaces:admin"]`),
				ExpectError: regexp.MustCompile(`workspaces:read`),
			},
			{
				Config: config(`  run_api_token_scopes = []`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "0"),
					stored(false),
				),
			},
		},
	})
}
