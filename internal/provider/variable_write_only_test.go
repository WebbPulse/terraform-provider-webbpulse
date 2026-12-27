package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// variableConfig builds a webbpulse_variable configuration from the given
// attribute values, leaving every other attribute null.
func variableConfig(t *testing.T, set map[string]tftypes.Value) tfsdk.Config {
	t.Helper()
	ctx := context.Background()
	var schemaResp resource.SchemaResponse
	(&variableResource{}).Schema(ctx, resource.SchemaRequest{}, &schemaResp)
	objectType, ok := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("variable schema is not an object")
	}
	values := map[string]tftypes.Value{}
	for name, attributeType := range objectType.AttributeTypes {
		values[name] = tftypes.NewValue(attributeType, nil)
	}
	values["workspace_id"] = tftypes.NewValue(tftypes.String, "ws-test")
	values["key"] = tftypes.NewValue(tftypes.String, "example")
	for name, value := range set {
		values[name] = value
	}
	return tfsdk.Config{Schema: schemaResp.Schema, Raw: tftypes.NewValue(objectType, values)}
}

// TestVariableSchemaMarksValueWOWriteOnly checks value_wo is write-only and
// sensitive while its version is an ordinary stored attribute.
func TestVariableSchemaMarksValueWOWriteOnly(t *testing.T) {
	var schemaResp resource.SchemaResponse
	(&variableResource{}).Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)
	wo, ok := schemaResp.Schema.Attributes["value_wo"].(rschema.StringAttribute)
	if !ok || !wo.WriteOnly || !wo.Sensitive || wo.Computed || wo.Required {
		t.Fatalf("value_wo must be optional, sensitive and write-only: %+v", wo)
	}
	version, ok := schemaResp.Schema.Attributes["value_wo_version"].(rschema.Int64Attribute)
	if !ok || version.WriteOnly || version.Required {
		t.Fatalf("value_wo_version must be an optional stored attribute: %+v", version)
	}
	value, ok := schemaResp.Schema.Attributes["value"].(rschema.StringAttribute)
	if !ok || value.Required || !value.Sensitive {
		t.Fatalf("value must be optional and sensitive: %+v", value)
	}
}

// TestVariableValueWOConfigValidators checks value and value_wo are mutually
// exclusive, one is required, and value_wo_version goes only with value_wo.
func TestVariableValueWOConfigValidators(t *testing.T) {
	value := tftypes.NewValue(tftypes.String, "synthetic-plain")
	wo := tftypes.NewValue(tftypes.String, "synthetic-write-only")
	version := tftypes.NewValue(tftypes.Number, 1)
	for _, tc := range []struct {
		name  string
		set   map[string]tftypes.Value
		valid bool
	}{
		{name: "value", set: map[string]tftypes.Value{"value": value}, valid: true},
		{name: "value_wo with version", set: map[string]tftypes.Value{"value_wo": wo, "value_wo_version": version}, valid: true},
		{name: "unknown value_wo with version", set: map[string]tftypes.Value{"value_wo": tftypes.NewValue(tftypes.String, tftypes.UnknownValue), "value_wo_version": version}, valid: true},
		{name: "neither"},
		{name: "both", set: map[string]tftypes.Value{"value": value, "value_wo": wo, "value_wo_version": version}},
		{name: "value_wo without version", set: map[string]tftypes.Value{"value_wo": wo}},
		{name: "version with value", set: map[string]tftypes.Value{"value": value, "value_wo_version": version}},
		{name: "version alone", set: map[string]tftypes.Value{"value_wo_version": version}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			config := variableConfig(t, tc.set)
			var errs []string
			for _, v := range (&variableResource{}).ConfigValidators(ctx) {
				out := &resource.ValidateConfigResponse{}
				v.ValidateResource(ctx, resource.ValidateConfigRequest{Config: config}, out)
				for _, d := range out.Diagnostics.Errors() {
					errs = append(errs, d.Summary())
				}
			}
			if tc.valid && len(errs) > 0 {
				t.Errorf("refused a valid configuration: %v", errs)
			}
			if !tc.valid && len(errs) == 0 {
				t.Error("accepted an invalid configuration")
			}
		})
	}
}

// TestVariableWriteBody checks the PUT body takes value from the plan, or
// value_wo from the configuration when value_wo_version is set.
func TestVariableWriteBody(t *testing.T) {
	ctx := context.Background()
	base := variableModel{
		WorkspaceID: types.StringValue("ws-test"), Key: types.StringValue("example"),
		Category: types.StringValue("env"), Sensitive: types.BoolValue(true),
		HCL: types.BoolValue(false), Description: types.StringValue("note"),
	}

	plain := base
	plain.Value = types.StringValue("synthetic-plain")
	body, diags := variableWriteBody(ctx, plain, tfsdk.Config{})
	if diags.HasError() || body.Value != "synthetic-plain" || !body.Sensitive || body.Category != "env" || body.Description != "note" {
		t.Fatalf("plain body = %+v, %v", body, diags)
	}

	writeOnly := base
	writeOnly.Value = types.StringNull()
	writeOnly.ValueWOVersion = types.Int64Value(3)
	config := variableConfig(t, map[string]tftypes.Value{
		"value_wo":         tftypes.NewValue(tftypes.String, "synthetic-write-only"),
		"value_wo_version": tftypes.NewValue(tftypes.Number, 3),
	})
	body, diags = variableWriteBody(ctx, writeOnly, config)
	if diags.HasError() || body.Value != "synthetic-write-only" || !body.Sensitive || body.Category != "env" {
		t.Fatalf("write-only body = %+v, %v", body, diags)
	}

	missing := variableConfig(t, map[string]tftypes.Value{"value_wo_version": tftypes.NewValue(tftypes.Number, 3)})
	if _, diags = variableWriteBody(ctx, writeOnly, missing); !diags.HasError() {
		t.Fatal("a write-only plan with no value_wo in the configuration was accepted")
	}
}

// TestVariableWriteOnlyStateOmitsTheValue checks create and read leave value
// and value_wo null for a write-only variable, even when the API returns the
// value of a non-sensitive one.
func TestVariableWriteOnlyStateOmitsTheValue(t *testing.T) {
	ctx := context.Background()
	const secret = "synthetic-write-only"
	var sent []string
	r := &variableResource{client: contractClient(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			if len(sent) == 0 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"message":"No such variable.","error_code":"NOT_FOUND"}`))
				return
			}
		case http.MethodPut:
			var body client.VariableWrite
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			sent = append(sent, body.Value)
		}
		value := secret
		_ = json.NewEncoder(w).Encode(client.Variable{WorkspaceID: "ws-test", Key: "example", Value: &value, Category: "terraform", CreatedAt: "created"})
	})}
	model := variableModel{
		WorkspaceID: types.StringValue("ws-test"), Key: types.StringValue("example"),
		ValueWOVersion: types.Int64Value(1), Category: types.StringValue("terraform"),
		Sensitive: types.BoolValue(false), HCL: types.BoolValue(false), Description: types.StringValue(""),
	}
	planned := resourceState(t, r, &model)
	config := variableConfig(t, map[string]tftypes.Value{
		"value_wo":         tftypes.NewValue(tftypes.String, secret),
		"value_wo_version": tftypes.NewValue(tftypes.Number, 1),
	})
	created := resource.CreateResponse{State: tfsdk.State{Schema: planned.Schema}}
	r.Create(ctx, resource.CreateRequest{Plan: tfsdk.Plan(planned), Config: config}, &created)
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}
	read := resource.ReadResponse{State: created.State}
	r.Read(ctx, resource.ReadRequest{State: created.State}, &read)
	if read.Diagnostics.HasError() {
		t.Fatal(read.Diagnostics)
	}
	for name, state := range map[string]tfsdk.State{"create": created.State, "read": read.State} {
		var got variableModel
		if diags := state.Get(ctx, &got); diags.HasError() {
			t.Fatal(diags)
		}
		if !got.Value.IsNull() || !got.ValueWO.IsNull() || got.ValueWOVersion.ValueInt64() != 1 {
			t.Errorf("%s state carries the value: %+v", name, got)
		}
	}
	if len(sent) != 1 || sent[0] != secret {
		t.Fatalf("PUT values = %v", sent)
	}
}

// fakeVariableAPI stores variables in memory behind the variable routes,
// withholding a sensitive value on every read as the real API does.
type fakeVariableAPI struct {
	mu     sync.Mutex
	stored map[string]client.Variable
	puts   int
}

// ServeHTTP answers GET, PUT and DELETE on one variable.
func (f *fakeVariableAPI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimPrefix(req.URL.Path, "/api/v1/workspaces/ws-fake/variables/")
	current, ok := f.stored[key]
	switch req.Method {
	case http.MethodPut:
		var body client.VariableWrite
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.puts++
		value := body.Value
		current = client.Variable{
			WorkspaceID: "ws-fake", Key: key, Value: &value, Category: body.Category,
			Sensitive: body.Sensitive, HCL: body.HCL, Description: body.Description, CreatedAt: "created",
		}
		f.stored[key] = current
	case http.MethodDelete:
		delete(f.stored, key)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !ok && req.Method != http.MethodPut {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such variable.","error_code":"NOT_FOUND"}`))
		return
	}
	if current.Sensitive {
		current.Value = nil
	}
	_ = json.NewEncoder(w).Encode(current)
}

// value returns the stored value of one variable.
func (f *fakeVariableAPI) value(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.stored[key]; ok && v.Value != nil {
		return *v.Value
	}
	return ""
}

// secretsAbsent fails when any of the given strings appears in the JSON form
// of a plan or a state.
type secretsAbsent []string

// CheckPlan fails when the planned values, resource changes or prior state
// contain a secret. The plan's copy of the configuration is left out: it
// repeats the test's literal configuration, which no plan can avoid.
func (s secretsAbsent) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan == nil {
		resp.Error = errors.New("no plan to check")
		return
	}
	resp.Error = s.scan("plan", []any{req.Plan.PlannedValues, req.Plan.ResourceChanges, req.Plan.PriorState, req.Plan.OutputChanges})
}

// CheckState fails when the state contains a secret.
func (s secretsAbsent) CheckState(_ context.Context, req statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	resp.Error = s.scan("state", req.State)
}

// scan marshals v and reports the first secret found in it.
func (s secretsAbsent) scan(what string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	for _, secret := range s {
		if strings.Contains(string(raw), secret) {
			return fmt.Errorf("the %s contains a write-only value", what)
		}
	}
	return nil
}

// TestVariableValueWOLifecycle drives value_wo through real Terraform plans
// against a fake API: a variable moves from value to value_wo in place, the
// value reaches the API on that move and on a version bump, a changed value alone plans nothing, and no plan or state ever holds
// it, for a sensitive and a non-sensitive variable alike.
func TestVariableValueWOLifecycle(t *testing.T) {
	api := &fakeVariableAPI{stored: map[string]client.Variable{}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)

	config := func(value string, version int, extra string) string {
		return fmt.Sprintf(`
provider "webbpulse" {
  host  = %[1]q
  token = "synthetic-test-only"
}

resource "webbpulse_variable" "secret" {
  workspace_id     = "ws-fake"
  key              = "secret"
  value_wo         = "%[2]s-secret"
  value_wo_version = %[3]d
  category         = "env"
  sensitive        = true
%[4]s
}

resource "webbpulse_variable" "plain" {
  workspace_id     = "ws-fake"
  key              = "plain"
  value_wo         = "%[2]s-plain"
  value_wo_version = %[3]d
}
`, server.URL, value, version, extra)
	}
	legacy := fmt.Sprintf(`
provider "webbpulse" {
  host  = %q
  token = "synthetic-test-only"
}

resource "webbpulse_variable" "secret" {
  workspace_id = "ws-fake"
  key          = "secret"
  value        = "synthetic-legacy-secret"
  category     = "env"
  sensitive    = true
}

resource "webbpulse_variable" "plain" {
  workspace_id = "ws-fake"
  key          = "plain"
  value        = "synthetic-legacy-plain"
}
`, server.URL)
	const first, second = "synthetic-wo-first", "synthetic-wo-second"
	absent := secretsAbsent{first, second}
	stored := func(want string) tfresource.TestCheckFunc {
		return func(_ *terraform.State) error {
			for _, key := range []string{"secret", "plain"} {
				if got := api.value(key); got != want+"-"+key {
					return fmt.Errorf("API holds %q for %s, want %q", got, key, want+"-"+key)
				}
			}
			return nil
		}
	}
	nothingStored := func(address string) tfresource.TestCheckFunc {
		return tfresource.ComposeAggregateTestCheckFunc(
			tfresource.TestCheckNoResourceAttr(address, "value"),
			tfresource.TestCheckNoResourceAttr(address, "value_wo"),
		)
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config:      config(first, 1, `  value = "synthetic-conflict"`),
				ExpectError: regexp.MustCompile(`Invalid Attribute Combination`),
			},
			{
				Config: legacy,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					stored("synthetic-legacy"),
					tfresource.TestCheckResourceAttr("webbpulse_variable.plain", "value", "synthetic-legacy-plain"),
				),
			},
			{
				Config: config(first, 1, ""),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("webbpulse_variable.secret", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("webbpulse_variable.plain", plancheck.ResourceActionUpdate),
					absent,
				}},
				ConfigStateChecks: []statecheck.StateCheck{absent},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					stored(first),
					nothingStored("webbpulse_variable.secret"),
					nothingStored("webbpulse_variable.plain"),
					tfresource.TestCheckResourceAttr("webbpulse_variable.secret", "value_wo_version", "1"),
				),
			},
			{
				Config: config(second, 1, ""),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(), absent,
				}},
				ConfigStateChecks: []statecheck.StateCheck{absent},
				Check:             stored(first),
			},
			{
				Config: config(second, 2, ""),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("webbpulse_variable.secret", plancheck.ResourceActionUpdate),
					plancheck.ExpectResourceAction("webbpulse_variable.plain", plancheck.ResourceActionUpdate),
					absent,
				}},
				ConfigStateChecks: []statecheck.StateCheck{absent},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					stored(second),
					nothingStored("webbpulse_variable.secret"),
					nothingStored("webbpulse_variable.plain"),
					tfresource.TestCheckResourceAttr("webbpulse_variable.plain", "value_wo_version", "2"),
				),
			},
			{
				Config: config(second, 2, `  description = "edited"`),
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("webbpulse_variable.secret", plancheck.ResourceActionUpdate),
					absent,
				}},
				ConfigStateChecks: []statecheck.StateCheck{absent},
				Check:             stored(second),
			},
		},
	})
	if api.puts != 7 {
		t.Errorf("PUT count = %d, want 7", api.puts)
	}
}
