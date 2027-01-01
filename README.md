# terraform-provider-webbpulse

Terraform provider for [WebbPulse Terraform](https://github.com/WebbPulse/WebbPulse-Terraform),
a self-hosted Terraform control plane. It is for teams that run that control plane and
want its setup in code, the way the `tfe` provider does for HCP Terraform.

It manages projects, workspaces with their variables, output sharing between
workspaces, run notifications, run triggers, and private registry modules and
providers. It reads the same objects, another workspace's outputs, and a workspace's
run role check.

The provider only talks to a WebbPulse Terraform control plane, and you need a token
for one. WebbPulse uses it to manage its own workspaces. It is before 1.0, so a minor
version can change behavior; [CHANGELOG.md](CHANGELOG.md) and the GitHub releases list
the changes.

The reference for each resource is in [`docs/`](docs/index.md), generated with
`tfplugindocs generate` from the schema and `examples/`. The provider is built on the
HashiCorp Terraform Plugin Framework, protocol 6.

## Install

Stable versions publish to the production registry and prereleases to the staging one.
Both need a login: run `terraform login terraform.webbpulse.com`, or set
`TF_TOKEN_terraform_webbpulse_com` to a `wpk_` key with `registry:read`. Then:

```hcl
terraform {
  required_providers {
    webbpulse = {
      source  = "terraform.webbpulse.com/WebbPulse/webbpulse"
      version = "~> 0.5.0"
    }
  }
}
```

For a prerelease, log in to `staging.terraform.webbpulse.com` instead, use
`staging.terraform.webbpulse.com/WebbPulse/webbpulse` as the source, and pin the exact
version, such as `0.2.0-rc.13`.

For a local build, use `go build -o "$(go env GOPATH)/bin/terraform-provider-webbpulse"`
and a `dev_overrides` block for `WebbPulse/webbpulse` in `~/.terraformrc`.

## Configure

```hcl
provider "webbpulse" {
  host  = "https://api.terraform.webbpulse.com"
  token = var.webbpulse_token
}
```

| Attribute | Environment variable | Notes |
| --- | --- | --- |
| `host` | `WEBBPULSE_TF_HOST` | Base URL. The `/api/v1` suffix is added when absent. Required, no default. |
| `token` | `WEBBPULSE_TF_TOKEN` | A bearer token: an agent API key (`wpk_` prefix) or a user JWT. Marked sensitive. |
| `origin_verify` | `WEBBPULSE_TF_ORIGIN_VERIFY` | The edge access gate value, sent as `x-origin-verify` on every API request. Optional and marked sensitive; unset sends no header. |
| `origin_verify_ssm_parameter` | `WEBBPULSE_TF_ORIGIN_VERIFY_SSM_PARAMETER` | Name or ARN of the SSM parameter holding the gate value. Read with decryption using the ambient AWS credentials when no direct `origin_verify` value is set. |

Set the token through the environment rather than in a configuration file, so
it stays out of version control and out of the state file.

Staging and production sit behind an edge access gate: API Gateway answers 403
to any request without the `x-origin-verify` header or a gate cookie, so a
provider driven by a `wpk_` key needs `origin_verify`. The value lives in the
environment's SSM parameter held by the gate module. Either name that
parameter in `origin_verify_ssm_parameter` (or
`WEBBPULSE_TF_ORIGIN_VERIFY_SSM_PARAMETER`) and let the provider read it, or
resolve it in the calling pipeline and pass it through `origin_verify` or
`WEBBPULSE_TF_ORIGIN_VERIFY`.

The provider reads the parameter once per configure with `ssm:GetParameter`
and decryption, using the ambient AWS credential chain and region (environment,
shared profile, container or instance role); a parameter named by its full ARN
is read in the ARN's region. The credentials also need `kms:Decrypt` on the
parameter's key. A direct value, from the attribute or its environment
variable, wins and the parameter is then never read. A failed read is an error
naming the parameter, never a silent fallback to no header. The value is held
in memory only: it is not written to state, plan output or logs.

## Resources

### `webbpulse_workspace`

Creates, reads, updates and deletes one workspace. Imports by workspace id. `name`
and `engine_version` are required.

The name is not editable, so changing it replaces the workspace. `run_role_arn`
is optional on create on purpose: the role's trust policy names the workspace
id as its external id, so the role cannot exist until the workspace does. Create
the workspace, build the role from the computed `run_role_setup`, then set
`run_role_arn` in a second apply.

Updates are a JSON Merge Patch that carries only the changed attributes.
Removing `run_role_arn`, `working_directory` or `description` from the
configuration sends an explicit JSON null, which clears the field on the API;
clearing `run_role_arn` also drops the recorded check outcome.

Deleting a workspace is refused with a 409 carrying
`WORKSPACE_MANAGES_RESOURCES` while its state tracks any resource (a state the
API cannot parse counts as tracking some), so a destroy never strands running
infrastructure. Destroy those resources first with a destroy run on the
workspace, or set `force_delete = true` to delete it anyway and leave them
unmanaged. As with the tfe provider's `force_delete`, the flag is read from
state, so apply it before the destroy. It sends `?force=true` and skips only
that check: a workspace with an unfinished run is refused with
`WORKSPACE_HAS_ACTIVE_RUN` either way. Both refusals surface as diagnostics
naming the code.

Optional:

| Argument | Default | Effect |
| --- | --- | --- |
| `description` | | A description for the workspace. |
| `engine` | `terraform` | `terraform` or `tofu`. |
| `working_directory` | | The directory the engine runs in. |
| `auto_apply` | `false` | Apply a run that has changes without a confirmation. Plan only and pull request runs never apply. Changing it needs `admin`. |
| `file_triggers_enabled`, `trigger_patterns`, `speculative_enabled`, `vcs_repo` | `true`, `[]`, `true`, none | See [VCS connection](#vcs-connection). |
| `pr_plans_ignore_triggers` | `false` | Plan every pull request into the tracked branch, whatever it changed, so a required check always reflects a real plan. Pushes still follow the triggers. |
| `max_concurrent_speculative_plans` | no limit | How many plan only runs may execute at once, 1 to 50. Runs that can apply never wait on it. |
| `run_role_arn` | | The role the runner assumes. |
| `plan_role_arn`, `plan_assume_role_arns`, `plan_secret_arns` | none | What a plan session may use; described below. |
| `run_api_token_scopes` | left as the API holds it | The scopes a run's own API token gets, such as `["workspaces:read"]`. Most changes need `admin`. |
| `project_id` | `prj-default` | The project the workspace sits in. |
| `force_delete` | `false` | Delete even while state tracks resources. |

`project_id` places the workspace in a project. Unset, or `prj-default`, means
the default project, so existing workspaces plan no change. Changing it moves
the workspace in place, and a project that does not exist is refused with a 422
carrying `PROJECT_NOT_FOUND`, surfaced on `project_id`. A create in the default
project leaves `project_id` out of the request.

`plan_assume_role_arns` is a set of IAM role ARNs a plan session may assume beside
its read only access, such as a Route 53 reader role in another account; an apply
is not limited by it. The validators mirror the API: at most 25 ARNs, each up to
120 characters and of the form `arn:aws:iam::<12 digit account id or *>:role/<name>`.
The account may be `*`, to name one role in every account, which the API bounds to
the organization with an `aws:ResourceOrgID` condition. The role name and path take
no wildcards. The real limit is the plan's session policy size, which the API
checks on apply. It updates in place and the PATCH replaces the whole list. Removing
it or setting `[]` sends an explicit null, which clears it. The data source returns
it too.

`plan_secret_arns` is a set of Secrets Manager ARN patterns whose values a plan
session may read. When it is empty, a confirmable plan may read any secret and a
speculative plan (`plan_only` or a pull request plan) may read none, so a
workspace whose pull request plans refresh secrets has to name them. The
validators mirror the API: at most 10 patterns, each up to 200 characters and
of the form `arn:aws:secretsmanager:<region or *>:<12 digit account
id>:secret:<name pattern>`, with `*` and `?` allowed in the name. An apply is
not limited by it. Setting it, like `plan_assume_role_arns`, needs `admin` or a
run token holding the factory grant (`workspaces:factory`), plus a recent sign
in for a person, and the reader roles and secret patterns together must fit the
plan's session policy or the API refuses with `PLAN_SESSION_POLICY_TOO_LARGE`.
It updates in place, the PATCH replaces the whole list, and removing it or
setting `[]` sends an explicit null. The data source returns it too.

`plan_role_arn` is the read only role a plan session assumes in place of the
run role. Unset, a plan uses the run role narrowed to read only access; an
apply is not limited by it. The validators mirror the API: one exact IAM role
ARN of 20 to 140 characters, of the form
`arn:aws:iam::<12 digit account id>:role/<name>`, with no wildcards. Setting or
changing it needs `admin` or the factory grant, plus a recent sign in for a
person, like `plan_secret_arns`. It updates in place, and removing it sends an
explicit null, which clears it. Quick setup can also set it, so a workspace
connected that way and managed here should name the role, or the next apply
clears it. The data source returns it too.

Computed: `workspace_id`, `created_at`, `updated_at`, `run_role_setup`
(`principal_arn`, `principal_arns`, `external_id`, `role_name`),
`run_role_checked_at`, `run_role_account_id`.

```sh
terraform import webbpulse_workspace.example ws-01JABCDEF0123456789ABCDEF
```

#### VCS connection

The `vcs_repo` block connects the workspace to a GitHub repository through the
environment's GitHub App, following the shape of `tfe_workspace`:

```hcl
resource "webbpulse_workspace" "example" {
  name                  = "example"
  engine_version        = "1.9.8"
  working_directory     = "infra"
  trigger_patterns      = ["/modules/**/*.tf"]
  file_triggers_enabled = true
  speculative_enabled   = true

  vcs_repo {
    identifier = "WebbPulse/example-infra"
    branch     = "main"
  }
}
```

- `identifier` is the repository as `owner/name` and is required inside the
  block. The API records GitHub's canonical spelling; a configured spelling
  that differs only in case is kept, so it causes no diff.
- `branch` is optional and computed. Left out, the API fills in the
  repository's default branch when the repository is connected. It stays
  unchanged while `identifier` names the same repository, so removing a
  configured `branch` keeps the current branch rather than resetting it. Set it
  explicitly to change it.
- `repository_id` and `installation_id` are computed: GitHub's repository id,
  which keeps the connection through a rename, and the App installation that
  covered it. Both are null when the environment has no GitHub App, in which
  case the first upload records the id.
- Removing the block disconnects the repository: the update sends an explicit
  null for both `vcs_repo` and `tracked_branch`.

`working_directory`, `trigger_patterns`, `file_triggers_enabled` and
`speculative_enabled` are top level, as on `tfe_workspace`. An upload starts a
run only when a changed path is under `working_directory` or matches a
`trigger_patterns` glob; `file_triggers_enabled = false` starts a run on every
push to the tracked branch. `speculative_enabled` maps to the API's
`speculative_plans` and controls whether a pull request starts a plan only run.

Connecting a repository the App is not installed on, or whose installation does
not grant it, is a 422 carrying `VCS_REPO_NOT_INSTALLED`, which surfaces as an
error on `vcs_repo.identifier` telling you to install the App on the
repository. A `GITHUB_UNAVAILABLE` error means the API could not reach GitHub
and the apply can be retried.

### `webbpulse_project`

Creates, reads, updates and deletes one project, like `tfe_project`. Imports by
project id. `name` (up to 40 letters, digits, single spaces, hyphens and
underscores) renames in place and is unique ignoring case, so a taken name is a
409 carrying `PROJECT_NAME_TAKEN`; `Default Project` is reserved. `description`
(up to 256 characters) defaults to empty, and removing it clears it.
`workspace_count` is computed.

A project is deleted only once it is empty: a destroy while it still holds
workspaces is a 409 carrying `PROJECT_NOT_EMPTY`, and nothing is moved for you.
The default project, `prj-default`, is built in, so importing it is refused
and an edit or a delete of it is a 409 carrying `DEFAULT_PROJECT_READ_ONLY`.
Read it with the data source instead.

```sh
terraform import webbpulse_project.platform prj-01JABCDEF0123456789ABCDEFG
```

### `webbpulse_variable`

Creates, reads, updates and deletes one variable. Imports by
`<workspace_id>/<key>`.

`category` is `terraform` for a `-var` on the command line or `env` for a
process environment variable on the task. `value` is marked sensitive at the
schema level whatever `sensitive` is set to.

`hcl` (default `false`) sends `value` as an HCL expression, which is how a list
or map input is set, for example `value = jsonencode(["a", "b"])` with
`hcl = true`. Only a `terraform` variable can be HCL; the API refuses an `env`
one and an expression that cannot parse, with a 422. `hcl` round-trips on read
and import, and changing it updates the variable in place, since the PUT route
rewrites it.

The API never returns a sensitive value, on any route. The provider therefore
keeps the configured value in state and does not overwrite it with the null the
API returns, which is what stops a permanent diff. Two consequences follow: a
sensitive value changed outside Terraform cannot be detected, and a sensitive
variable cannot be imported, so the import is refused with an explanation
rather than silently producing an empty value.

Terraform still stores `value` in state. The sensitive marker hides normal CLI
output; it does not encrypt state. Protect the state backend accordingly, or use
the write-only form.

`value_wo` with `value_wo_version` sets the value without it landing in this
resource's plan or state. It needs Terraform 1.11 or later, and exactly one of
`value` and `value_wo` must be set. Terraform cannot see a change to a write-only
value, so change `value_wo_version` to send a new one. Feed it from an ephemeral
variable or resource, because Terraform records an ordinary input variable in a
saved plan file:

```hcl
resource "webbpulse_variable" "api_token" {
  workspace_id     = webbpulse_workspace.example.workspace_id
  key              = "API_TOKEN"
  category         = "env"
  sensitive        = true
  value_wo         = var.api_token
  value_wo_version = 1
}
```

```sh
terraform import webbpulse_variable.example ws-01JABCDEF0123456789ABCDEF/region
```

### `webbpulse_workspace_remote_state_sharing`

Sets which workspaces' runs may read one workspace's non-sensitive outputs through
the `webbpulse_workspace_outputs` data source, like remote state sharing on HCP
Terraform. List up to 100 workspaces in `remote_state_consumer_ids`, or set
`global_remote_state = true` to share with every workspace. A workspace always
shares with itself. Keep one of these per workspace; destroying it stops the
sharing. Imports by workspace id.

```sh
terraform import webbpulse_workspace_remote_state_sharing.network ws-01JABCDEF0123456789ABCDEF
```

### `webbpulse_notification_configuration`

Creates, reads, updates and deletes one run notification configuration, like
`tfe_notification_configuration`. Imports by `<workspace_id>/<notification_id>`.

`destination_type` is `slack` (an incoming webhook on `hooks.slack.com`),
`discord` (a channel webhook on `discord.com`) or `generic` (any HTTPS URL,
which receives HCP Terraform's version 1 payload). `triggers` is a set of
`run:created`, `run:planning`, `run:needs_attention`, `run:applying`,
`run:completed` and `run:errored` (default `[]`), and `enabled` defaults to
`true`. Only a `generic` destination takes `token`, which signs each body into
`X-TFE-Notification-Signature`; a token on another destination fails validation.

`url` and `token` are sensitive and write only. The API never returns them, so
the provider keeps the configured values in state, as with a sensitive
variable, and a URL or token changed outside Terraform is not detected. The
computed `url_masked` shows the scheme and host and `has_token` whether a token
is set. Updates send only the changed attributes; a change of
`destination_type` resends `url`, which the API requires, and removing `token`
sends an explicit null, which clears it. An imported configuration has no `url`
or `token` in state, so the first apply after an import writes the configured
values.

Writes need `workspaces:write` and a recent login, which a `wpk_` key passes. A
workspace holds at most 50 configurations (a 409), and a refused field is a 422
whose message never quotes the URL.

```sh
terraform import webbpulse_notification_configuration.slack ws-01JABCDEF0123456789ABCDEF/nc-01JABCDEF0123456789ABCDEFG
```

### `webbpulse_run_trigger`

Creates, reads, updates and deletes one run trigger, like `tfe_run_trigger` but
declared on the upstream side. An apply on `upstream_workspace_id` that changes
one of `watched_outputs` queues a run on `downstream_workspace_id`, which plans
the newest commit of its tracked branch; while one triggered run is waiting,
later triggers fold into it. Leave `watched_outputs` unset to fire on any output
change; set, it holds 1 to 50 output names. Changing `watched_outputs` updates
the trigger in place, and removing it sends an explicit null. Changing either
workspace replaces the trigger. Imports by `<upstream_workspace_id>/<trigger_id>`.

The downstream needs a connected repository and tracked branch, and a trigger
that would lead an apply back to its own workspace is refused: both are a 422
(`RUN_TRIGGER_DOWNSTREAM_INVALID`, `RUN_TRIGGER_CYCLE`). A workspace triggers at
most 20 others, and one pair at most once: both are a 409 (`RUN_TRIGGER_LIMIT`,
`RUN_TRIGGER_DUPLICATE`). Writes need `workspaces:write` with a recent login,
which a `wpk_` key passes, and create and update also need `runs:write`. A run's
API token without `workspaces:factory` is refused every trigger write, and since
`runs:write` is not a scope a workspace can grant its runs, one with it can delete
a trigger but not create or update one. Use a `wpk_` key for those.

```sh
terraform import webbpulse_run_trigger.network_to_app ws-01JABCDEF0123456789ABCDEF/rt-01JABCDEF0123456789ABCDEFG
```

### `webbpulse_registry_module`

Connects a GitHub repository the environment's GitHub App sees as a private
module, like `tfe_registry_module` with `vcs_repo`. Each `vX.Y.Z` or `X.Y.Z` tag
publishes that version through the push webhook. `name` and `module_provider`
default from a `terraform-<provider>-<name>` repository name and are required
otherwise; changing either, or `vcs_repo.identifier`, replaces the module.
`import_tags` (default `true`) is read on create only. There is no update route,
so the only in place change is `resync_triggers`: changing its values queues a
resync of every tag. Delete removes the module and every version. Imports by
`namespace/name/provider`.

### `webbpulse_registry_provider`

The same for a private provider. The repository must be named
`terraform-provider-<type>`, and each published GitHub release carrying signed
GoReleaser artifacts publishes that version. `import_releases` defaults to
`true`. Imports by `namespace/type`.

Connecting and deleting are step-up gated for a user session, which surfaces as
`STEP_UP_REQUIRED`; a `wpk_` key is exempt, so run these with a key.

## Data sources

- `webbpulse_workspace` reads one workspace by `workspace_id` or by `name`.
  Exactly one of the two is set. A lookup by name lists every workspace and
  filters in the provider. It returns the
  same attributes as the resource, with `vcs_repo` as a computed object that is
  null when no repository is connected.
- `webbpulse_project` reads one project by `name`, ignoring case, and returns
  its `id`, `description`, `is_default`, `workspace_count` and timestamps. The
  default project answers to `Default Project`, with `id` `prj-default` and null
  timestamps. Like the workspace lookup, it lists every project and filters in
  the provider.
- `webbpulse_workspaces` returns every workspace's `ids` and `names`. It takes no
  filters.
- `webbpulse_workspace_outputs` returns the non-sensitive outputs of another
  workspace's current state in `values`, like `tfe_outputs`. Sensitive outputs are
  listed by name only, in `sensitive_output_names`. Inside a run, the other
  workspace has to share its outputs with the run's workspace.
- `webbpulse_registry_module` and `webbpulse_registry_provider` read one
  registry entry by address and return its repository, `published_versions`
  and every version with its status, error, tag or release and commit sha;
  provider versions also carry protocols, the signing key id and platforms.
- `webbpulse_run_role_check` reports whether the runner has assumed a
  workspace's run role and returns `status`, `connected`, `account_id`,
  `error`, `run_id` and `checked_at`.

## The run role check

The `webbpulse_run_role_check` data source calls
`GET /workspaces/{id}/run-role/check`, which records nothing, so a plan or
refresh never changes the workspace. It needs the `workspaces:read` scope. The
`POST` form of the same route, which stamps the outcome on the workspace for the
web UI, is deliberately not used.

The API never calls STS. The answer comes from the runner's own record: the
outcome of the AssumeRole in the newest run made with the current role ARN.
`status` is one of:

- `connected`: that run assumed the role. `account_id`, `run_id` and
  `checked_at` name the account and the run that proved it.
- `failed`: that run was refused. `error` carries the reason and `run_id` the
  run.
- `unverified`: no plan has run on this role yet, so there is nothing to report
  and `run_id` and `checked_at` are null. A plan-only run is the check.

By default every status is data, not an error, because the trust policy may
simply not be in place yet. Set `fail_if_not_connected = true` to fail the read
on anything other than `connected`, including `unverified`. A workspace with no
role at all is a 400 carrying `RUN_ROLE_MISSING`, which surfaces as an error
naming `run_role_arn`.

## Errors

The client keeps the API's own error envelope. A 404 on a resource read removes
the resource from state, so a workspace, variable or notification configuration
deleted outside Terraform is planned for re-creation; every other status becomes a
diagnostic carrying the API's `message`, its `error_code` and the request id, so a
failure can be traced back to one request in the control plane's logs.
Unstructured response bodies and validation detail payloads are not copied into
diagnostics because they can contain submitted values.

## Development

```sh
go build ./...
go vet ./...
gofmt -l .
go test ./...
golangci-lint run
```

CI runs these on every pull request, with the race detector on, and also checks that
`go mod tidy` leaves no diff. `go.mod` names the Go version. The code is in
`internal/provider` (resources and data sources) and `internal/client` (the API
client).

Acceptance tests are guarded by `TF_ACC` and skip unless `WEBBPULSE_TF_HOST`
and `WEBBPULSE_TF_TOKEN` are both set. The provider under test reads the gate
value from `WEBBPULSE_TF_ORIGIN_VERIFY` like any configuration.
`WEBBPULSE_TF_ACC_VCS_REPO` (an `owner/name` the App is installed on) enables the workspace VCS and registry module tests, and
`WEBBPULSE_TF_ACC_REGISTRY_PROVIDER` (`namespace/type` of an existing provider)
enables the registry provider test, which reads and imports without persisting.

The `acceptance` workflow (manual dispatch, `staging-acceptance` environment)
runs them against staging: it assumes the
`webbpulse-terraform-staging-provider-acceptance` role, reads the gate value
from SSM into `WEBBPULSE_TF_ORIGIN_VERIFY`,
mints a KMS signed admin token, creates an ephemeral `e2e-` user and a `wpk_`
key, runs `go test -run TestAcc`, then revokes the key and deletes the user.
The role lives in WebbPulse-Terraform `terraform/provider_acceptance.tf`.

The `*Lifecycle` tests drive the same flows through real Terraform plans
against an in-memory fake API, so they run in `go test ./...` with no
credentials. They need a Terraform CLI: CI installs the version and SHA-256
pinned in `.github/actions/install-terraform` and passes it as
`TF_ACC_TERRAFORM_PATH`. Locally they use `terraform` from your `PATH`, and
download the latest release if there is none.

## Releases

A release is a squash-merged pull request into `main` whose title ends in
`, release X.Y.Z`, such as `TF-300: Add the widget resource, release 0.4.0`.
Its merge runs `release-tag.yml`, which calls the org `release-tag.yml` workflow:
it reads the commit subject and creates the annotated `vX.Y.Z` tag on the merge
commit as the WebbPulse Release GitHub App. A commit whose subject has no
release suffix tags nothing. The App's client id and private key come from the
`release-tag` Environment (`RELEASE_TAG_APP_CLIENT_ID`,
`RELEASE_TAG_APP_PRIVATE_KEY`), and the job fails with an error naming the
missing value when either is absent. The App creates no GitHub release;
GoReleaser does.

A pushed `vX.Y.Z` tag runs `release.yml`, which builds with GoReleaser and
publishes a GitHub release in the Terraform registry layout: one
`terraform-provider-webbpulse_<version>_<os>_<arch>.zip` per platform,
`_SHA256SUMS`, its detached signature `_SHA256SUMS.sig` and `_manifest.json`
(protocol 6.0). A prerelease tag (`v0.1.0-rc.1`) signs with the staging key in
the `staging` environment and is marked a prerelease; a plain tag signs with the
production key in the `production` environment. The workflow checks the
signature and the sums before it finishes, and keeps the zips, sums and manifest
as the `provider-build-<tag>` run artifact for 90 days.

Release rules:

- Only the WebbPulse Release App and repository admins can create, move or
  delete `v*` tags (the `release-tags` tag ruleset). Release suffixes carry
  only `X.Y.Z`, so a prerelease tag such as `v0.2.0-rc.7` is still pushed by a
  repository admin until the org workflow accepts prerelease versions.
- The tag must point at a commit on `main`. The workflow checks this before it
  signs anything and fails otherwise, so merge first, then tag the
  merge commit.
- GoReleaser is pinned to an exact version in `release.yml`.

To publish a prerelease to the production registry, dispatch `release.yml` from
`main` with the tag and `environment: production`. It does not rebuild: it
downloads the tag run's build artifact, checks that its `SHA256SUMS` is
byte-identical to the GitHub release's, re-signs those sums with the target
key and uploads the same zips. Registry and GitHub release hashes therefore
match. A tag pushed before this rule has no artifact and cannot be promoted;
cut a new tag.

```sh
git tag v0.2.0-rc.7 origin/main && git push origin v0.2.0-rc.7
gh workflow run release.yml --ref main -f tag=v0.2.0-rc.7 -f environment=production
```

Each environment signs with its own asymmetric KMS key (RSA_4096,
SIGN_VERIFY), `alias/webbpulse-terraform-<env>-provider-signing` in that
environment's WebbPulse-Terraform account. The private half never leaves KMS.
The key policy denies `kms:Sign` to everyone but the
`webbpulse-terraform-<env>-provider-release` role, which trusts only its one
environment of this repository. `cmd/kms-openpgp` turns the key into an OpenPGP
v4 RSA key: `public-key` writes an armored certificate self-signed through
`kms:Sign`, and `sign` writes the binary detached signature GoReleaser and the
promotion path attach as `_SHA256SUMS.sig`. The OpenPGP creation time is the KMS
key's creation date and PKCS #1 v1.5 signing is deterministic, so one KMS key
always gives the same certificate and key id. Every release run writes that
certificate and its long key id to the SSM String parameters
`/webbpulse-terraform-<env>/provider-signing/public-key` and `.../key-id`, where
the registry reads them, when they differ from what is there. The key, alias,
role and parameters live in WebbPulse-Terraform `terraform/provider_signing.tf`.
`<env>` is `staging` or `prod`.

Environment variables on the `staging` and `production` environments:
`SIGNING_KEY_ROLE_ARN`, `SIGNING_KMS_KEY_ID` (the alias ARN, the
`provider_signing_kms_key_alias_arn` output), `SIGNING_KEY_PARAMETER_PREFIX`,
`REGISTRY_UPLOAD_BUCKET` and `REGISTRY_UPLOAD_KMS_KEY_ARN`.

### Rotating the signing key

The registry stores the key id and armored key with each version it publishes,
so a rotation only changes the key that signs new versions. Consumers re-lock
only when they bump the version they pin, for example WebbPulse-Platform's
`terraform.webbpulse.com/webbpulse/webbpulse` pin in `versions.tf`; the lock
holds hashes, not the key id, so nothing else changes for them. Terraform prints
the new key id on the next `init` of a bumped version.

To rotate an environment's signing key:

1. Apply WebbPulse-Terraform so the KMS key and the release role's
   `kms:Sign`, `kms:GetPublicKey`, `kms:DescribeKey` and SSM write grants exist.
   To rotate an existing KMS key, replace it in Terraform with a new alias
   target; the old key stays scheduled for deletion for 30 days.
2. Set `SIGNING_KMS_KEY_ID` and `SIGNING_KEY_PARAMETER_PREFIX` on the
   environment.
3. Release a new version in that environment (a new rc tag for staging, a plain
   tag or a production dispatch for production). The run publishes the new
   certificate and key id to SSM before it signs, and the registry checks the
   upload against it.
4. Check the run summary for the new key id, then `terraform init` a root that
   pins the new version against that registry.

After a version publishes, refresh the lock file of every root that pins it, with
hashes taken from the registry:

```sh
terraform login terraform.webbpulse.com
terraform providers lock -platform=linux_amd64 -platform=darwin_arm64
```

Use `staging.terraform.webbpulse.com` for a prerelease. `terraform login` stores a
`registry:read` key in `~/.terraform.d/credentials.tfrc.json`. A `wp-tf login`
access token in `TF_TOKEN_terraform_webbpulse_com` also works, but it expires
within the hour. The lock records an `h1:` hash per platform and the `zh:` hashes
from the registry's signed `SHA256SUMS`. Commit `.terraform.lock.hcl` with the
version bump.

To check a release by hand:

```sh
aws ssm get-parameter --name /webbpulse-terraform-staging/provider-signing/public-key \
  --query Parameter.Value --output text | gpg --import
gpg --verify terraform-provider-webbpulse_<version>_SHA256SUMS.sig \
  terraform-provider-webbpulse_<version>_SHA256SUMS
```

## Backlog

- No runs resource or data source. `POST /workspaces/{id}/config-versions`
  exists, but the runs domain is not wrapped here yet, so a run cannot be
  queued from Terraform.
- No live create in the registry provider acceptance test: the only
  `terraform-provider-<type>` repository the staging App sees is this one,
  already connected.
- `GET /workspaces` takes `project_id`, `search` and `sort`, but the provider uses
  none of them: `webbpulse_workspaces` returns everything and a lookup by name
  filters client side. That is fine at the current scale and will not stay fine.
- No bulk variable write, so a workspace with many variables makes one request
  per variable.
- No ETag or version on a workspace, so an update cannot be made conditional
  and a concurrent edit is last write wins.

## License

[PolyForm Strict License 1.0.0](LICENSE). The source is public to read and may be used
for noncommercial purposes; changes and redistribution are not permitted.
