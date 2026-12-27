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
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// optionalCap is a null number for 0 and the value otherwise.
func optionalCap(value int64) types.Int64 {
	if value == 0 {
		return types.Int64Null()
	}
	return types.Int64Value(value)
}

// TestSpeculativeCapUpdatePatch checks the PATCH body for each edit of the cap,
// including the explicit null a removed cap sends.
func TestSpeculativeCapUpdatePatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prior    int64
		plan     int64
		want     string
		response int64
	}{
		{name: "set", plan: 1, want: `{"max_concurrent_speculative_plans":1}`, response: 1},
		{name: "change", prior: 1, plan: 3, want: `{"max_concurrent_speculative_plans":3}`, response: 3},
		{name: "removal clears", prior: 2, want: `{"max_concurrent_speculative_plans":null}`},
		{name: "unchanged is omitted", prior: 2, plan: 2, want: `{}`, response: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			prior := baseWorkspaceModel(t)
			prior.MaxConcurrentSpeculativePlans = optionalCap(tc.prior)
			next := prior
			next.MaxConcurrentSpeculativePlans = optionalCap(tc.plan)

			response := client.Workspace{
				WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created",
			}
			if tc.response != 0 {
				response.MaxConcurrentSpeculativePlans = &tc.response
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
			if !got.MaxConcurrentSpeculativePlans.Equal(optionalCap(tc.response)) {
				t.Errorf("max_concurrent_speculative_plans = %v, want %d", got.MaxConcurrentSpeculativePlans, tc.response)
			}
		})
	}
}

// TestSpeculativeCapCreate checks a create sends a configured cap and omits an
// unset one.
func TestSpeculativeCapCreate(t *testing.T) {
	for _, tc := range []struct {
		name string
		cap  int64
	}{
		{name: "configured", cap: 1},
		{name: "unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			r := &workspaceResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(req.Body).Decode(&body)
				sent, ok := body["max_concurrent_speculative_plans"]
				if tc.cap == 0 && ok {
					t.Error("an unset cap was sent on create")
				}
				if tc.cap != 0 && sent != float64(tc.cap) {
					t.Errorf("max_concurrent_speculative_plans = %v", sent)
				}
				created := client.Workspace{
					WorkspaceID: "ws-test", Name: "example", Engine: "terraform", EngineVersion: "1.9.8", CreatedAt: "created",
				}
				if tc.cap != 0 {
					created.MaxConcurrentSpeculativePlans = &tc.cap
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(created)
			})}
			model := baseWorkspaceModel(t)
			model.MaxConcurrentSpeculativePlans = optionalCap(tc.cap)
			planned := resourceState(t, r, &model)
			resp := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned)}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			var got types.Int64
			if diags := resp.State.GetAttribute(ctx, path.Root("max_concurrent_speculative_plans"), &got); diags.HasError() {
				t.Fatal(diags)
			}
			if !got.Equal(optionalCap(tc.cap)) {
				t.Errorf("max_concurrent_speculative_plans = %v, want %d", got, tc.cap)
			}
		})
	}
}

// TestSpeculativeCapLifecycle drives set, change, removal, an out of range
// value and import through real Terraform plans against the fake API.
func TestSpeculativeCapLifecycle(t *testing.T) {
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
  name           = "speculativecap"
  engine_version = "1.9.8"
%s
}

data "webbpulse_workspace" "test" {
  workspace_id = webbpulse_workspace.test.workspace_id
}
`, server.URL, body)
	}
	const address = "webbpulse_workspace.test"
	const dataAddress = "data.webbpulse_workspace.test"
	stored := func(want int64) tfresource.TestCheckFunc {
		return func(_ *terraform.State) error {
			api.mu.Lock()
			defer api.mu.Unlock()
			got, ok := api.workspaces["ws-fake"]["max_concurrent_speculative_plans"]
			if want == 0 && ok {
				return fmt.Errorf("max_concurrent_speculative_plans stored = %v, want none", got)
			}
			if want != 0 && got != float64(want) {
				return fmt.Errorf("max_concurrent_speculative_plans stored = %v, want %d", got, want)
			}
			return nil
		}
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: config(`  max_concurrent_speculative_plans = 1`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "max_concurrent_speculative_plans", "1"),
					tfresource.TestCheckResourceAttr(dataAddress, "max_concurrent_speculative_plans", "1"),
					stored(1),
				),
			},
			{
				Config: config(`  max_concurrent_speculative_plans = 4`),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(address, "max_concurrent_speculative_plans", "4"),
					stored(4),
				),
			},
			{
				Config: config(""),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckNoResourceAttr(address, "max_concurrent_speculative_plans"),
					tfresource.TestCheckNoResourceAttr(dataAddress, "max_concurrent_speculative_plans"),
					stored(0),
				),
			},
			{
				Config:      config(`  max_concurrent_speculative_plans = 0`),
				ExpectError: regexp.MustCompile(`between\s+1\s+and\s+50`),
			},
			{
				Config:      config(`  max_concurrent_speculative_plans = 51`),
				ExpectError: regexp.MustCompile(`between\s+1\s+and\s+50`),
			},
			{
				Config: config(`  max_concurrent_speculative_plans = 2`),
				Check:  stored(2),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateId:                        "ws-fake",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateVerifyIgnore:              []string{"force_delete"},
			},
		},
	})
}
