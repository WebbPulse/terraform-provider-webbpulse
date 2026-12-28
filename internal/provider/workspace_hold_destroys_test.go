package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// holdDestroysWorkspace is the API's workspace with the guard at value, nil
// standing for an API that predates it.
func holdDestroysWorkspace(value *bool) client.Workspace {
	return client.Workspace{
		WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created",
		AutoApplyHoldDestroys: value,
	}
}

// TestHoldDestroysUpdatePatch checks the PATCH body for each edit of the guard
// and that state follows the response.
func TestHoldDestroysUpdatePatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prior    bool
		plan     bool
		want     string
		response *bool
	}{
		{name: "turn on", plan: true, want: `{"auto_apply_hold_destroys":true}`, response: boolPtr(true)},
		{name: "turn off", prior: true, want: `{"auto_apply_hold_destroys":false}`, response: boolPtr(false)},
		{name: "unchanged on is omitted", prior: true, plan: true, want: `{}`, response: boolPtr(true)},
		{name: "unchanged off on an older API", want: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			prior := baseWorkspaceModel(t)
			prior.AutoApplyHoldDestroys = types.BoolValue(tc.prior)
			next := prior
			next.AutoApplyHoldDestroys = types.BoolValue(tc.plan)
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if string(body) != tc.want {
					t.Errorf("PATCH body = %s, want %s", body, tc.want)
				}
				_ = json.NewEncoder(w).Encode(holdDestroysWorkspace(tc.response))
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
			if !got.AutoApplyHoldDestroys.Equal(types.BoolValue(tc.plan)) {
				t.Errorf("auto_apply_hold_destroys = %v, want %t", got.AutoApplyHoldDestroys, tc.plan)
			}
		})
	}
}

// TestHoldDestroysCreate checks a create sends the guard when it is on and
// omits it when it is off, so an API that predates it still accepts the body.
func TestHoldDestroysCreate(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			ctx := context.Background()
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				sent, ok := body["auto_apply_hold_destroys"]
				if ok != on || (on && sent != true) {
					t.Errorf("auto_apply_hold_destroys sent = %v (present %t), want %t", sent, ok, on)
				}
				var response *bool
				if on {
					response = boolPtr(true)
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(holdDestroysWorkspace(response))
			})}
			model := baseWorkspaceModel(t)
			model.AutoApplyHoldDestroys = types.BoolValue(on)
			planned := resourceState(t, r, &model)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			var got workspaceModel
			if diags := resp.State.Get(ctx, &got); diags.HasError() {
				t.Fatal(diags)
			}
			if !got.AutoApplyHoldDestroys.Equal(types.BoolValue(on)) {
				t.Errorf("auto_apply_hold_destroys = %v, want %t", got.AutoApplyHoldDestroys, on)
			}
		})
	}
}

// TestHoldDestroysRefusals checks a refused turn off reports the API's code and
// message, names the remedy for a missing step-up, and leaves the guard on in state.
func TestHoldDestroysRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   []string
	}{
		{
			name:   "stale sign in",
			status: http.StatusUnauthorized,
			body:   `{"detail":{"message":"A more recent authentication is required.","error_code":"STEP_UP_REQUIRED"}}`,
			want:   []string{"STEP_UP_REQUIRED", "A more recent authentication is required.", "Sign in again", "wpk_"},
		},
		{
			name:   "not an admin",
			status: http.StatusForbidden,
			body:   `{"detail":{"message":"This needs admin.","error_code":"FORBIDDEN"}}`,
			want:   []string{"FORBIDDEN", "This needs admin."},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			prior := baseWorkspaceModel(t)
			prior.AutoApplyHoldDestroys = types.BoolValue(true)
			next := prior
			next.AutoApplyHoldDestroys = types.BoolValue(false)
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})}

			priorState := resourceState(t, r, &prior)
			planned := resourceState(t, r, &next)
			resp := resource.UpdateResponse{State: priorState}
			r.Update(ctx, resource.UpdateRequest{State: priorState, Plan: tfsdk.Plan(planned)}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("a refused change was not reported")
			}
			detail := resp.Diagnostics.Errors()[0].Detail()
			for _, want := range tc.want {
				if !strings.Contains(detail, want) {
					t.Errorf("diagnostic = %q, want it to contain %q", detail, want)
				}
			}
			var got workspaceModel
			if diags := resp.State.Get(ctx, &got); diags.HasError() {
				t.Fatal(diags)
			}
			if !got.AutoApplyHoldDestroys.ValueBool() {
				t.Error("a refused turn off changed the state")
			}
		})
	}
}

// TestHoldDestroysLifecycle drives the unset default, turning the guard on,
// import, and its removal through real Terraform plans against the fake API.
func TestHoldDestroysLifecycle(t *testing.T) {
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
  name           = "holddestroys"
  engine_version = "1.9.8"
  auto_apply     = true
%s
}

data "webbpulse_workspace" "test" {
  workspace_id = webbpulse_workspace.test.workspace_id
}
`, server.URL, body)
	}
	const address = "webbpulse_workspace.test"
	const attribute = "auto_apply_hold_destroys"
	check := func(want string, stored any) tfresource.TestCheckFunc {
		return tfresource.ComposeAggregateTestCheckFunc(
			tfresource.TestCheckResourceAttr(address, attribute, want),
			tfresource.TestCheckResourceAttr("data."+address, attribute, want),
			func(_ *terraform.State) error {
				api.mu.Lock()
				defer api.mu.Unlock()
				if got := api.workspaces["ws-fake"][attribute]; got != stored {
					return fmt.Errorf("%s stored = %v, want %v", attribute, got, stored)
				}
				return nil
			},
		)
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{Config: config(""), Check: check("false", nil)},
			{
				Config: config("  auto_apply_hold_destroys = false"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop)},
				},
			},
			{
				Config: config("  auto_apply_hold_destroys = true"),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: check("true", true),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateId:                        "ws-fake",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateVerifyIgnore:              []string{"force_delete"},
			},
			{Config: config(""), Check: check("false", false)},
		},
	})
}
