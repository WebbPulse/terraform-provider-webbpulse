package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccProtoV6ProviderFactories serves this provider in process to the test
// framework, so an acceptance test needs no installed provider binary.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"webbpulse": providerserver.NewProtocol6WithError(testAccProvider()),
}

// testAccProvider is the provider under test. It reads the access gate value
// from the same environment variable a real configuration falls back to.
func testAccProvider() provider.Provider {
	return &webbpulseProvider{version: "test"}
}

// testAccPreCheck skips unless TF_ACC and both credentials are set. Acceptance
// tests create real workspaces, so CI leaves them off and they are never
// pointed at an environment whose resources matter.
func testAccPreCheck(t *testing.T) {
	t.Helper()

	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance tests are off: set TF_ACC=1 to run them")
	}
	for _, name := range []string{EnvHost, EnvToken} {
		if os.Getenv(name) == "" {
			t.Skipf("acceptance tests need %s", name)
		}
	}
}

// TestAccSweepStaleWorkspaces deletes tfacc- workspaces, then tfacc- projects,
// a failed earlier run left behind. The acceptance workflow never overlaps
// itself, so any such one older than ten minutes belongs to no running test.
func TestAccSweepStaleWorkspaces(t *testing.T) {
	testAccPreCheck(t)

	c, err := client.New(os.Getenv(EnvHost), os.Getenv(EnvToken), client.WithOriginVerify(os.Getenv(EnvOriginVerify)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	workspaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().Add(-10 * time.Minute)
	for _, ws := range workspaces {
		created, parseErr := time.Parse(time.RFC3339Nano, ws.CreatedAt)
		if !strings.HasPrefix(ws.Name, "tfacc-") || parseErr != nil || created.After(cutoff) {
			continue
		}
		if err := c.DeleteWorkspace(ctx, ws.WorkspaceID, true); err != nil && !client.IsNotFound(err) {
			t.Errorf("deleting stale workspace %s: %v", ws.Name, err)
			continue
		}
		t.Logf("deleted stale workspace %s", ws.Name)
	}

	projects, err := c.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, prj := range projects {
		if prj.IsDefault || prj.CreatedAt == nil || !strings.HasPrefix(prj.Name, "tfacc-") {
			continue
		}
		created, parseErr := time.Parse(time.RFC3339Nano, *prj.CreatedAt)
		if parseErr != nil || created.After(cutoff) {
			continue
		}
		if err := c.DeleteProject(ctx, prj.ProjectID); err != nil && !client.IsNotFound(err) {
			t.Errorf("deleting stale project %s: %v", prj.Name, err)
			continue
		}
		t.Logf("deleted stale project %s", prj.Name)
	}
}

func testAccName(prefix string) string {
	return fmt.Sprintf("tfacc-%s-%d", prefix, time.Now().UnixNano())
}

// TestAccWorkspace exercises the workspace lifecycle, clearing and import against a live API.
func TestAccWorkspace(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("workspace")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
  description    = "created by an acceptance test"
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("webbpulse_workspace.test", "name", name),
					resource.TestCheckResourceAttr("webbpulse_workspace.test", "engine", "terraform"),
					resource.TestCheckResourceAttrSet("webbpulse_workspace.test", "workspace_id"),
					resource.TestCheckResourceAttrSet("webbpulse_workspace.test", "created_at"),
					resource.TestCheckResourceAttrSet("webbpulse_workspace.test", "run_role_setup.external_id"),
					resource.TestCheckResourceAttrSet("webbpulse_workspace.test", "run_role_setup.role_name"),
				),
			},
			{
				Config: fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name              = %q
  engine_version    = "1.10.0"
  description       = "edited by an acceptance test"
  working_directory = "infra"
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("webbpulse_workspace.test", "engine_version", "1.10.0"),
					resource.TestCheckResourceAttr("webbpulse_workspace.test", "working_directory", "infra"),
				),
			},
			{
				Config: fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.10.0"
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("webbpulse_workspace.test", "description", ""),
					resource.TestCheckResourceAttr("webbpulse_workspace.test", "working_directory", ""),
					resource.TestCheckNoResourceAttr("webbpulse_workspace.test", "run_role_arn"),
				),
			},
			{
				ResourceName:                         "webbpulse_workspace.test",
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources["webbpulse_workspace.test"]
					if !ok {
						return "", fmt.Errorf("the workspace is not in state")
					}
					return rs.Primary.Attributes["workspace_id"], nil
				},
			},
		},
	})
}

// TestAccVariable exercises plain, sensitive and HCL variables against a live
// API, including an HCL list that round-trips, imports and changes in place.
func TestAccVariable(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("variable")
	const listAddress = "webbpulse_variable.list"
	config := func(region string, listHCL bool) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
}

resource "webbpulse_variable" "plain" {
  workspace_id = webbpulse_workspace.test.workspace_id
  key          = "region"
  value        = %q
  category     = "terraform"
}

resource "webbpulse_variable" "secret" {
  workspace_id = webbpulse_workspace.test.workspace_id
  key          = "API_TOKEN"
  value        = "not-a-real-token"
  category     = "env"
  sensitive    = true
}

resource "webbpulse_variable" "list" {
  workspace_id = webbpulse_workspace.test.workspace_id
  key          = "regions"
  value        = jsonencode(["us-west-2", "eu-west-1"])
  hcl          = %t
}
`, name, region, listHCL)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("us-west-2", true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("webbpulse_variable.plain", "value", "us-west-2"),
					resource.TestCheckResourceAttr("webbpulse_variable.plain", "hcl", "false"),
					resource.TestCheckResourceAttr("webbpulse_variable.secret", "sensitive", "true"),
					resource.TestCheckResourceAttr("webbpulse_variable.secret", "category", "env"),
					resource.TestCheckResourceAttr(listAddress, "hcl", "true"),
					resource.TestCheckResourceAttr(listAddress, "category", "terraform"),
					resource.TestCheckResourceAttr(listAddress, "value", `["us-west-2","eu-west-1"]`),
				),
			},
			{
				Config: config("eu-west-1", true),
				Check:  resource.TestCheckResourceAttr("webbpulse_variable.plain", "value", "eu-west-1"),
			},
			{
				Config:             config("eu-west-1", true),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				ResourceName:                         listAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "key",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources[listAddress]
					if !ok {
						return "", fmt.Errorf("the list variable is not in state")
					}
					return rs.Primary.Attributes["workspace_id"] + "/" + rs.Primary.Attributes["key"], nil
				},
			},
			{
				Config: config("eu-west-1", false),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(listAddress, plancheck.ResourceActionUpdate),
					},
				},
				Check: resource.TestCheckResourceAttr(listAddress, "hcl", "false"),
			},
		},
	})
}

// TestAccWorkspaceDataSource looks a workspace up by id and by name against a live API.
func TestAccWorkspaceDataSource(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("datasource")

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
}

data "webbpulse_workspace" "by_id" {
  workspace_id = webbpulse_workspace.test.workspace_id
}

data "webbpulse_workspace" "by_name" {
  name       = webbpulse_workspace.test.name
  depends_on = [webbpulse_workspace.test]
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.webbpulse_workspace.by_id", "name", name),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.by_name", "name", name),
					resource.TestCheckResourceAttrPair(
						"data.webbpulse_workspace.by_id", "workspace_id",
						"webbpulse_workspace.test", "workspace_id",
					),
				),
			},
		},
	})
}

// EnvAccVCSRepo names a GitHub owner/name the target environment's GitHub App
// is installed on. The VCS acceptance test skips without it, since connecting a
// repository needs an App installation the test cannot create.
const EnvAccVCSRepo = "WEBBPULSE_TF_ACC_VCS_REPO"

// TestAccWorkspaceTriggerSettings sets and clears the trigger settings against a live API.
func TestAccWorkspaceTriggerSettings(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("triggers")
	const address = "webbpulse_workspace.test"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name                  = %q
  engine_version        = "1.9.8"
  working_directory     = "infra"
  trigger_patterns      = ["/modules/**", "*.tf"]
  file_triggers_enabled = false
  speculative_enabled   = false
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "trigger_patterns.#", "2"),
					resource.TestCheckResourceAttr(address, "file_triggers_enabled", "false"),
					resource.TestCheckResourceAttr(address, "speculative_enabled", "false"),
					resource.TestCheckNoResourceAttr(address, "vcs_repo.identifier"),
				),
			},
			{
				Config: fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "trigger_patterns.#", "0"),
					resource.TestCheckResourceAttr(address, "file_triggers_enabled", "true"),
					resource.TestCheckResourceAttr(address, "speculative_enabled", "true"),
				),
			},
		},
	})
}

// TestAccWorkspacePRPlansIgnoreTriggers turns pr_plans_ignore_triggers on and
// off against a live API, and checks each apply leaves an empty plan.
func TestAccWorkspacePRPlansIgnoreTriggers(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("prplans")
	const address = "webbpulse_workspace.test"
	config := func(attribute string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s}
`, name, attribute)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check:  resource.TestCheckResourceAttr(address, "pr_plans_ignore_triggers", "false"),
			},
			{
				Config: config("  pr_plans_ignore_triggers = true\n"),
				Check:  resource.TestCheckResourceAttr(address, "pr_plans_ignore_triggers", "true"),
			},
			{
				Config: config("  pr_plans_ignore_triggers = false\n"),
				Check:  resource.TestCheckResourceAttr(address, "pr_plans_ignore_triggers", "false"),
			},
		},
	})
}

// TestAccWorkspaceVCS connects, retargets and disconnects a repository against
// a live API, and checks a repository the App cannot see is refused.
func TestAccWorkspaceVCS(t *testing.T) {
	testAccPreCheck(t)
	repo := os.Getenv(EnvAccVCSRepo)
	if repo == "" {
		t.Skipf("the VCS acceptance test needs %s, a repository the environment's GitHub App is installed on", EnvAccVCSRepo)
	}

	name := testAccName("vcs")
	const address = "webbpulse_workspace.test"
	config := func(block string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s
}

data "webbpulse_workspace" "test" {
  workspace_id = webbpulse_workspace.test.workspace_id
}
`, name, block)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf(`
  vcs_repo {
    identifier = %q
  }
`, repo)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "vcs_repo.identifier", repo),
					resource.TestCheckResourceAttrSet(address, "vcs_repo.branch"),
					resource.TestCheckResourceAttrSet(address, "vcs_repo.repository_id"),
					resource.TestCheckResourceAttrSet(address, "vcs_repo.installation_id"),
					resource.TestCheckResourceAttrPair("data.webbpulse_workspace.test", "vcs_repo.branch", address, "vcs_repo.branch"),
				),
			},
			{
				Config: config(fmt.Sprintf(`
  vcs_repo {
    identifier = %q
    branch     = "tfacc-branch"
  }
`, repo)),
				Check: resource.TestCheckResourceAttr(address, "vcs_repo.branch", "tfacc-branch"),
			},
			{
				Config: config(fmt.Sprintf(`
  vcs_repo {
    identifier = %q
  }
`, "WebbPulse/tfacc-not-installed-"+name)),
				ExpectError: regexp.MustCompile(`VCS_REPO_NOT_INSTALLED`),
			},
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(address, "vcs_repo.identifier"),
					resource.TestCheckNoResourceAttr("data.webbpulse_workspace.test", "vcs_repo.identifier"),
				),
			},
		},
	})
}

// TestAccWorkspacePlanAssumeRoleARNs sets, replaces, empties, re-sets, removes
// and imports plan_assume_role_arns against a live API, reading it back through
// the data source. The ARNs are exact but name no real roles, which the API
// does not require.
func TestAccWorkspacePlanAssumeRoleARNs(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("planroles")
	const address = "webbpulse_workspace.test"
	const roleA = "arn:aws:iam::111122223333:role/tfacc-route53-reader"
	const roleB = "arn:aws:iam::444455556666:role/tfacc/dns-reader"
	config := func(arns string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s
}

data "webbpulse_workspace" "test" {
  workspace_id = webbpulse_workspace.test.workspace_id
}
`, name, arns)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf(`  plan_assume_role_arns = [%q, %q]`, roleA, roleB)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_assume_role_arns.#", "2"),
					resource.TestCheckTypeSetElemAttr(address, "plan_assume_role_arns.*", roleA),
					resource.TestCheckTypeSetElemAttr(address, "plan_assume_role_arns.*", roleB),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.test", "plan_assume_role_arns.#", "2"),
				),
			},
			{
				Config: config(fmt.Sprintf(`  plan_assume_role_arns = [%q]`, roleB)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_assume_role_arns.#", "1"),
					resource.TestCheckTypeSetElemAttr(address, "plan_assume_role_arns.*", roleB),
				),
			},
			{
				Config:      config(`  plan_assume_role_arns = ["arn:aws:iam::111122223333:role/tfacc-*"]`),
				ExpectError: planAssumeRoleARNWildcardError,
			},
			{
				Config: config(`  plan_assume_role_arns = []`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_assume_role_arns.#", "0"),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.test", "plan_assume_role_arns.#", "0"),
				),
			},
			{
				Config: config(fmt.Sprintf(`  plan_assume_role_arns = [%q]`, roleA)),
				Check:  resource.TestCheckTypeSetElemAttr(address, "plan_assume_role_arns.*", roleA),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources[address]
					if !ok {
						return "", fmt.Errorf("the workspace is not in state")
					}
					return rs.Primary.Attributes["workspace_id"], nil
				},
			},
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_assume_role_arns.#", "0"),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.test", "plan_assume_role_arns.#", "0"),
				),
			},
		},
	})
}

// TestAccWorkspacePlanSecretARNs sets, replaces, empties, re-sets, removes and
// imports plan_secret_arns against a live API, reading it back through the data
// source. The patterns name no real secrets, which the API does not require.
func TestAccWorkspacePlanSecretARNs(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("plansecrets")
	const address = "webbpulse_workspace.test"
	const secretA = "arn:aws:secretsmanager:*:111122223333:secret:tfacc-app-*"
	const secretB = "arn:aws:secretsmanager:us-west-2:444455556666:secret:tfacc/platform-??????"
	config := func(arns string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s
}

data "webbpulse_workspace" "test" {
  workspace_id = webbpulse_workspace.test.workspace_id
}
`, name, arns)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf(`  plan_secret_arns = [%q, %q]`, secretA, secretB)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_secret_arns.#", "2"),
					resource.TestCheckTypeSetElemAttr(address, "plan_secret_arns.*", secretA),
					resource.TestCheckTypeSetElemAttr(address, "plan_secret_arns.*", secretB),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.test", "plan_secret_arns.#", "2"),
				),
			},
			{
				Config: config(fmt.Sprintf(`  plan_secret_arns = [%q]`, secretB)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_secret_arns.#", "1"),
					resource.TestCheckTypeSetElemAttr(address, "plan_secret_arns.*", secretB),
				),
			},
			{
				Config:      config(`  plan_secret_arns = ["arn:aws:secretsmanager:us-west-2:*:secret:tfacc"]`),
				ExpectError: regexp.MustCompile(`Secrets\s+Manager\s+ARN\s+pattern`),
			},
			{
				Config: config(`  plan_secret_arns = []`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_secret_arns.#", "0"),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.test", "plan_secret_arns.#", "0"),
				),
			},
			{
				Config: config(fmt.Sprintf(`  plan_secret_arns = [%q]`, secretA)),
				Check:  resource.TestCheckTypeSetElemAttr(address, "plan_secret_arns.*", secretA),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources[address]
					if !ok {
						return "", fmt.Errorf("the workspace is not in state")
					}
					return rs.Primary.Attributes["workspace_id"], nil
				},
			},
			{
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_secret_arns.#", "0"),
					resource.TestCheckResourceAttr("data.webbpulse_workspace.test", "plan_secret_arns.#", "0"),
				),
			},
		},
	})
}

// TestAccWorkspaceRunAPITokenScopes checks a workspace with no grant plans no
// diff, then sets, imports, leaves out and clears run_api_token_scopes against
// a live API. Changing the grant needs an admin key.
func TestAccWorkspaceRunAPITokenScopes(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("runapiscopes")
	const address = "webbpulse_workspace.test"
	config := func(scopes string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s
}
`, name, scopes)
	}
	noChange := resource.ConfigPlanChecks{
		PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop)},
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: config(""),
				Check:  resource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "0"),
			},
			{
				Config:           config(""),
				ConfigPlanChecks: noChange,
			},
			{
				Config: config(`  run_api_token_scopes = ["workspaces:read"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "1"),
					resource.TestCheckTypeSetElemAttr(address, "run_api_token_scopes.*", "workspaces:read"),
				),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources[address]
					if !ok {
						return "", fmt.Errorf("the workspace is not in state")
					}
					return rs.Primary.Attributes["workspace_id"], nil
				},
			},
			{
				Config:           config(""),
				ConfigPlanChecks: noChange,
				Check:            resource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "1"),
			},
			{
				Config: config(`  run_api_token_scopes = []`),
				Check:  resource.TestCheckResourceAttr(address, "run_api_token_scopes.#", "0"),
			},
		},
	})
}

// TestAccWorkspacePlanRoleARN sets, changes, removes, re-sets and imports
// plan_role_arn against a live API, reading it back through the data source.
// The roles do not exist, which the API does not require.
func TestAccWorkspacePlanRoleARN(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("planrole")
	const address = "webbpulse_workspace.test"
	const dataAddress = "data.webbpulse_workspace.test"
	const roleA = "arn:aws:iam::111122223333:role/tfacc-plan"
	const roleB = "arn:aws:iam::444455556666:role/tfacc/platform-plan"
	config := func(arn string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s
}

data "webbpulse_workspace" "test" {
  workspace_id = webbpulse_workspace.test.workspace_id
}
`, name, arn)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		PreCheck:                 func() { testAccPreCheck(t) },
		Steps: []resource.TestStep{
			{
				Config: config(fmt.Sprintf(`  plan_role_arn = %q`, roleA)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_role_arn", roleA),
					resource.TestCheckResourceAttr(dataAddress, "plan_role_arn", roleA),
				),
			},
			{
				Config: config(fmt.Sprintf(`  plan_role_arn = %q`, roleB)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "plan_role_arn", roleB),
					resource.TestCheckResourceAttr(dataAddress, "plan_role_arn", roleB),
				),
			},
			{
				Config:      config(`  plan_role_arn = "arn:aws:iam::111122223333:role/tfacc-*"`),
				ExpectError: regexp.MustCompile(`exact\s+IAM\s+role\s+ARN`),
			},
			{
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(address, "plan_role_arn"),
					resource.TestCheckNoResourceAttr(dataAddress, "plan_role_arn"),
				),
			},
			{
				Config: config(fmt.Sprintf(`  plan_role_arn = %q`, roleA)),
				Check:  resource.TestCheckResourceAttr(address, "plan_role_arn", roleA),
			},
			{
				ResourceName:                         address,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "workspace_id",
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources[address]
					if !ok {
						return "", fmt.Errorf("the workspace is not in state")
					}
					return rs.Primary.Attributes["workspace_id"], nil
				},
			},
		},
	})
}

// TestAccProject creates, renames, clears and imports a project against a live
// API, moves a workspace into it and back to the default, looks both projects
// up by name and checks a name taken ignoring case is refused.
func TestAccProject(t *testing.T) {
	testAccPreCheck(t)

	name := testAccName("prj")
	renamed := name + "-b"
	const address = "webbpulse_project.test"
	const workspace = "webbpulse_workspace.test"
	config := func(projectName, description, projectID, extra string) string {
		return fmt.Sprintf(`
resource "webbpulse_project" "test" {
  name = %q
%s
}

resource "webbpulse_workspace" "test" {
  name           = %q
  engine_version = "1.9.8"
%s
}

data "webbpulse_project" "default" {
  name = "Default Project"
}
%s
`, projectName, description, name, projectID, extra)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(name, `  description = "created by an acceptance test"`, "", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(address, "id", regexp.MustCompile(projectIDPattern)),
					resource.TestCheckResourceAttr(address, "name", name),
					resource.TestCheckResourceAttr(address, "description", "created by an acceptance test"),
					resource.TestCheckResourceAttr(address, "workspace_count", "0"),
					resource.TestCheckResourceAttrSet(address, "created_at"),
					resource.TestCheckResourceAttr(workspace, "project_id", client.DefaultProjectID),
					resource.TestCheckResourceAttr("data.webbpulse_project.default", "id", client.DefaultProjectID),
					resource.TestCheckResourceAttr("data.webbpulse_project.default", "is_default", "true"),
				),
			},
			{
				Config: config(renamed, "", "  project_id     = webbpulse_project.test.id", `
data "webbpulse_project" "by_name" {
  name       = upper(webbpulse_project.test.name)
  depends_on = [webbpulse_workspace.test]
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "name", renamed),
					resource.TestCheckResourceAttr(address, "description", ""),
					resource.TestCheckResourceAttrPair(workspace, "project_id", address, "id"),
					resource.TestCheckResourceAttrPair("data.webbpulse_project.by_name", "id", address, "id"),
					resource.TestCheckResourceAttr("data.webbpulse_project.by_name", "workspace_count", "1"),
					resource.TestCheckResourceAttr("data.webbpulse_project.by_name", "is_default", "false"),
				),
			},
			{
				ResourceName:            address,
				ImportState:             true,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"workspace_count", "updated_at"},
			},
			{
				Config: config(renamed, "", "  project_id     = webbpulse_project.test.id", fmt.Sprintf(`
resource "webbpulse_project" "taken" {
  name = %q
}
`, strings.ToUpper(renamed))),
				ExpectError: regexp.MustCompile(client.ProjectNameTakenCode),
			},
			{
				Config: config(renamed, "", "", ""),
				Check:  resource.TestCheckResourceAttr(workspace, "project_id", client.DefaultProjectID),
			},
			{
				ResourceName:  address,
				ImportState:   true,
				ImportStateId: client.DefaultProjectID,
				ExpectError:   regexp.MustCompile(`default project cannot be managed`),
			},
		},
	})
}

// TestAccRunTrigger creates a run trigger between two workspaces against a live
// API, replaces and then removes its watched outputs in place, and imports it.
// The downstream needs a connected repository, so it skips without one.
func TestAccRunTrigger(t *testing.T) {
	testAccPreCheck(t)
	repo := os.Getenv(EnvAccVCSRepo)
	if repo == "" {
		t.Skipf("the run trigger acceptance test needs %s, a repository the environment's GitHub App is installed on", EnvAccVCSRepo)
	}

	upstream := testAccName("rtup")
	downstream := testAccName("rtdown")
	const address = "webbpulse_run_trigger.test"
	config := func(watched string) string {
		return fmt.Sprintf(`
resource "webbpulse_workspace" "upstream" {
  name           = %q
  engine_version = "1.9.8"
}

resource "webbpulse_workspace" "downstream" {
  name           = %q
  engine_version = "1.9.8"
  vcs_repo {
    identifier = %q
  }
}

resource "webbpulse_run_trigger" "test" {
  upstream_workspace_id   = webbpulse_workspace.upstream.workspace_id
  downstream_workspace_id = webbpulse_workspace.downstream.workspace_id
%s
}
`, upstream, downstream, repo, watched)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`  watched_outputs = ["vpc_id", "subnet_ids"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(address, "id", regexp.MustCompile(`^rt-`)),
					resource.TestCheckResourceAttrPair(address, "upstream_workspace_id", "webbpulse_workspace.upstream", "workspace_id"),
					resource.TestCheckResourceAttrPair(address, "downstream_workspace_id", "webbpulse_workspace.downstream", "workspace_id"),
					resource.TestCheckResourceAttr(address, "watched_outputs.#", "2"),
					resource.TestCheckTypeSetElemAttr(address, "watched_outputs.*", "vpc_id"),
					resource.TestCheckResourceAttrSet(address, "created_at"),
				),
			},
			{
				Config: config(`  watched_outputs = ["cluster_arn"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "watched_outputs.#", "1"),
					resource.TestCheckTypeSetElemAttr(address, "watched_outputs.*", "cluster_arn"),
					resource.TestCheckResourceAttrSet(address, "updated_at"),
				),
			},
			{
				Config: config(""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
				},
				Check: resource.TestCheckNoResourceAttr(address, "watched_outputs.#"),
			},
			{
				ResourceName:      address,
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: func(state *terraform.State) (string, error) {
					rs, ok := state.RootModule().Resources[address]
					if !ok {
						return "", fmt.Errorf("the run trigger is not in state")
					}
					return rs.Primary.Attributes["upstream_workspace_id"] + "/" + rs.Primary.ID, nil
				},
			},
		},
	})
}
