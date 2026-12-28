package client

// RunRoleSetup is everything a caller needs to build one workspace's run role.
type RunRoleSetup struct {
	PrincipalARN  string   `json:"principal_arn"`
	PrincipalARNs []string `json:"principal_arns"`
	ExternalID    string   `json:"external_id"`
	RoleName      string   `json:"role_name"`
}

// Workspace is a stored workspace as the API renders it. SpeculativePlans and
// FileTriggersEnabled are nil from an API that predates them, which a caller
// reads as their default of true, PRPlansIgnoreTriggers is nil from an API that
// predates it, which a caller reads as its default of false, and ProjectID is
// empty from an API that predates projects, which a caller reads as the default
// project.
type Workspace struct {
	WorkspaceID                   string       `json:"workspace_id"`
	Name                          string       `json:"name"`
	Engine                        string       `json:"engine"`
	EngineVersion                 string       `json:"engine_version"`
	RunRoleARN                    *string      `json:"run_role_arn"`
	WorkingDirectory              string       `json:"working_directory"`
	Description                   string       `json:"description"`
	CreatedAt                     string       `json:"created_at"`
	UpdatedAt                     *string      `json:"updated_at"`
	RunRoleSetup                  RunRoleSetup `json:"run_role_setup"`
	RunRoleCheckedAt              *string      `json:"run_role_checked_at"`
	RunRoleAccountID              *string      `json:"run_role_account_id"`
	VCSRepo                       *string      `json:"vcs_repo"`
	TrackedBranch                 *string      `json:"tracked_branch"`
	TriggerPatterns               []string     `json:"trigger_patterns"`
	SpeculativePlans              *bool        `json:"speculative_plans"`
	FileTriggersEnabled           *bool        `json:"file_triggers_enabled"`
	PRPlansIgnoreTriggers         *bool        `json:"pr_plans_ignore_triggers"`
	VCSRepositoryID               *string      `json:"vcs_repository_id"`
	VCSInstallationID             *string      `json:"vcs_installation_id"`
	PlanAssumeRoleARNs            []string     `json:"plan_assume_role_arns"`
	PlanSecretARNs                []string     `json:"plan_secret_arns"`
	PlanRoleARN                   *string      `json:"plan_role_arn"`
	AutoApply                     *bool        `json:"auto_apply"`
	AutoApplyHoldDestroys         *bool        `json:"auto_apply_hold_destroys"`
	ProjectID                     string       `json:"project_id"`
	MaxConcurrentSpeculativePlans *int64       `json:"max_concurrent_speculative_plans"`
	RunAPITokenScopes             []string     `json:"run_api_token_scopes"`
}

// WorkspaceCreate is the body of a workspace create.
type WorkspaceCreate struct {
	Name                          string   `json:"name"`
	Engine                        string   `json:"engine,omitempty"`
	EngineVersion                 string   `json:"engine_version"`
	RunRoleARN                    *string  `json:"run_role_arn,omitempty"`
	WorkingDirectory              string   `json:"working_directory,omitempty"`
	Description                   string   `json:"description,omitempty"`
	VCSRepo                       *string  `json:"vcs_repo,omitempty"`
	TrackedBranch                 *string  `json:"tracked_branch,omitempty"`
	TriggerPatterns               []string `json:"trigger_patterns,omitempty"`
	SpeculativePlans              *bool    `json:"speculative_plans,omitempty"`
	FileTriggersEnabled           *bool    `json:"file_triggers_enabled,omitempty"`
	PRPlansIgnoreTriggers         *bool    `json:"pr_plans_ignore_triggers,omitempty"`
	PlanAssumeRoleARNs            []string `json:"plan_assume_role_arns,omitempty"`
	PlanSecretARNs                []string `json:"plan_secret_arns,omitempty"`
	PlanRoleARN                   *string  `json:"plan_role_arn,omitempty"`
	AutoApply                     *bool    `json:"auto_apply,omitempty"`
	AutoApplyHoldDestroys         *bool    `json:"auto_apply_hold_destroys,omitempty"`
	ProjectID                     string   `json:"project_id,omitempty"`
	MaxConcurrentSpeculativePlans *int64   `json:"max_concurrent_speculative_plans,omitempty"`
}

// WorkspaceUpdate omits nil fields; a pointer to a nil string, number or slice
// clears a nullable field.
type WorkspaceUpdate struct {
	Engine                        *string   `json:"engine,omitempty"`
	EngineVersion                 *string   `json:"engine_version,omitempty"`
	RunRoleARN                    **string  `json:"run_role_arn,omitempty"`
	WorkingDirectory              **string  `json:"working_directory,omitempty"`
	Description                   **string  `json:"description,omitempty"`
	VCSRepo                       **string  `json:"vcs_repo,omitempty"`
	TrackedBranch                 **string  `json:"tracked_branch,omitempty"`
	TriggerPatterns               *[]string `json:"trigger_patterns,omitempty"`
	SpeculativePlans              *bool     `json:"speculative_plans,omitempty"`
	FileTriggersEnabled           *bool     `json:"file_triggers_enabled,omitempty"`
	PRPlansIgnoreTriggers         *bool     `json:"pr_plans_ignore_triggers,omitempty"`
	PlanAssumeRoleARNs            *[]string `json:"plan_assume_role_arns,omitempty"`
	PlanSecretARNs                *[]string `json:"plan_secret_arns,omitempty"`
	PlanRoleARN                   **string  `json:"plan_role_arn,omitempty"`
	AutoApply                     *bool     `json:"auto_apply,omitempty"`
	AutoApplyHoldDestroys         *bool     `json:"auto_apply_hold_destroys,omitempty"`
	ProjectID                     *string   `json:"project_id,omitempty"`
	MaxConcurrentSpeculativePlans **int64   `json:"max_concurrent_speculative_plans,omitempty"`
	RunAPITokenScopes             *[]string `json:"run_api_token_scopes,omitempty"`
}

// WorkspaceList is the envelope every workspace listing returns.
type WorkspaceList struct {
	Items []Workspace `json:"items"`
}

// Variable is a stored variable as the API renders it. Value is nil for a
// sensitive variable on every route.
type Variable struct {
	WorkspaceID string  `json:"workspace_id"`
	Key         string  `json:"key"`
	Value       *string `json:"value"`
	Category    string  `json:"category"`
	Sensitive   bool    `json:"sensitive"`
	HCL         bool    `json:"hcl"`
	Description string  `json:"description"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   *string `json:"updated_at"`
}

// VariableWrite is the body of a variable set.
type VariableWrite struct {
	Value       string `json:"value"`
	Category    string `json:"category,omitempty"`
	Sensitive   bool   `json:"sensitive"`
	HCL         bool   `json:"hcl"`
	Description string `json:"description,omitempty"`
}

// VariableList is the envelope every variable listing returns.
type VariableList struct {
	Items []Variable `json:"items"`
}

// RunRoleCheck is the runner's record of its newest AssumeRole against a
// workspace's current run role. The API never calls STS itself.
type RunRoleCheck struct {
	Connected bool    `json:"connected"`
	Status    string  `json:"status"`
	AccountID *string `json:"account_id"`
	Error     *string `json:"error"`
	RunID     *string `json:"run_id"`
	CheckedAt *string `json:"checked_at"`
}

// Run role check status values. Unverified means no run has tried the current
// role yet, so a plan-only run is the check.
const (
	RunRoleStatusConnected  = "connected"
	RunRoleStatusFailed     = "failed"
	RunRoleStatusUnverified = "unverified"
)

// Engine values a workspace may carry.
const (
	EngineTerraform = "terraform"
	EngineTofu      = "tofu"
)

// Variable category values. The API spells the process environment category
// "env", not "environment".
const (
	CategoryTerraform = "terraform"
	CategoryEnv       = "env"
)
