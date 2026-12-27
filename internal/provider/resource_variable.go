package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                     = (*variableResource)(nil)
	_ resource.ResourceWithConfigure        = (*variableResource)(nil)
	_ resource.ResourceWithImportState      = (*variableResource)(nil)
	_ resource.ResourceWithConfigValidators = (*variableResource)(nil)
)

type variableResource struct {
	client *client.Client
}

// NewVariableResource returns the webbpulse_variable resource.
func NewVariableResource() resource.Resource { return &variableResource{} }

type variableModel struct {
	WorkspaceID    types.String `tfsdk:"workspace_id"`
	Key            types.String `tfsdk:"key"`
	Value          types.String `tfsdk:"value"`
	ValueWO        types.String `tfsdk:"value_wo"`
	ValueWOVersion types.Int64  `tfsdk:"value_wo_version"`
	Category       types.String `tfsdk:"category"`
	Sensitive      types.Bool   `tfsdk:"sensitive"`
	HCL            types.Bool   `tfsdk:"hcl"`
	Description    types.String `tfsdk:"description"`
	CreatedAt      types.String `tfsdk:"created_at"`
	UpdatedAt      types.String `tfsdk:"updated_at"`
}

// Metadata sets the type name of the variable resource.
func (r *variableResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_variable"
}

// Schema defines the schema of the variable resource.
func (r *variableResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One variable on one workspace. The API never returns a sensitive value, so the " +
			"provider keeps the configured `value` in state and cannot detect a sensitive value changed outside " +
			"Terraform. Set `value_wo` and `value_wo_version` instead of `value` to keep the value out of the plan " +
			"and the state altogether; that needs Terraform 1.11 or later.",
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The workspace this variable belongs to. Changing it replaces the variable.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"key": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The variable name. Changing it replaces the variable.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"value": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				MarkdownDescription: "The variable value, stored in Terraform state. Marked sensitive at the schema " +
					"level so it is never printed, whatever `sensitive` is set to. Exactly one of `value` and " +
					"`value_wo` must be set.",
			},
			"value_wo": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
				MarkdownDescription: "The variable value as a write-only argument, never stored in this resource's " +
					"plan or state. Every create and in-place update sends the configured value, and a changed value " +
					"alone plans nothing, so change `value_wo_version` with it. Feed it from an ephemeral variable or " +
					"resource: Terraform records an ordinary input variable in a saved plan file. Needs Terraform " +
					"1.11 or later and `value_wo_version`. Exactly one of `value` and `value_wo` must be set.",
			},
			"value_wo_version": schema.Int64Attribute{
				Optional: true,
				MarkdownDescription: "A version for `value_wo`, kept in state since the value itself is not. Terraform " +
					"cannot see a change to a write-only value, so change this to send a new `value_wo`. Required " +
					"with `value_wo`, and only with it.",
			},
			"category": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(client.CategoryTerraform),
				MarkdownDescription: "`terraform` for a `-var` on the command line, `env` for a process " +
					"environment variable on the task.",
			},
			"sensitive": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Whether the value is sealed at rest and withheld from every read. " +
					"A sensitive value cannot be imported, since the API will not return it.",
			},
			"hcl": schema.BoolAttribute{
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				MarkdownDescription: "Whether `value` is an HCL expression, such as a list or a map, rather than a " +
					"literal string. Only a `terraform` category variable can be HCL, and the API refuses an " +
					"expression that cannot parse. Changing it updates the variable in place.",
			},
			"description": schema.StringAttribute{
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString(""),
				MarkdownDescription: "A description for this variable.",
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "When the variable was created.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "When the variable was last set.",
			},
		},
	}
}

// ConfigValidators makes value and value_wo mutually exclusive and ties
// value_wo_version to value_wo.
func (r *variableResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("value"), path.MatchRoot("value_wo")),
		resourcevalidator.RequiredTogether(path.MatchRoot("value_wo"), path.MatchRoot("value_wo_version")),
	}
}

// Configure stores the shared API client on the variable resource.
func (r *variableResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureClient(req.ProviderData, &r.client, &resp.Diagnostics)
}

// Create creates the variable, refusing a key that already exists since the PUT route upserts.
func (r *variableResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan variableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.client.GetVariable(ctx, plan.WorkspaceID.ValueString(), plan.Key.ValueString())
	if err == nil {
		resp.Diagnostics.AddError(
			"The variable already exists",
			fmt.Sprintf(
				"Variable %q already exists on workspace %q. The API's PUT route upserts, so creating it "+
					"would silently overwrite the stored value. Import it, or delete it first.",
				plan.Key.ValueString(), plan.WorkspaceID.ValueString(),
			),
		)
		return
	}
	if !client.IsNotFound(err) {
		resp.Diagnostics.Append(apiDiagnostic("Cannot check whether the variable exists", err))
		return
	}

	r.write(ctx, plan, req.Config, &resp.Diagnostics, func(state variableModel) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	})
}

// Read refreshes the variable, keeping a sensitive value from state and dropping the resource on a 404.
func (r *variableResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state variableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := r.client.GetVariable(ctx, state.WorkspaceID.ValueString(), state.Key.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.Append(apiDiagnostic("Cannot read the variable", err))
		return
	}

	applyVariable(found, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update rewrites the variable through the upserting PUT route.
func (r *variableResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan variableModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.write(ctx, plan, req.Config, &resp.Diagnostics, func(state variableModel) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	})
}

// Delete deletes the variable resource, treating a 404 as already gone.
func (r *variableResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state variableModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteVariable(ctx, state.WorkspaceID.ValueString(), state.Key.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.Append(apiDiagnostic("Cannot delete the variable", err))
	}
}

// ImportState imports a variable by <workspace_id>/<key>, refusing a sensitive one.
func (r *variableResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceID, key, ok := strings.Cut(req.ID, "/")
	if !ok || workspaceID == "" || key == "" {
		resp.Diagnostics.AddError(
			"Unexpected import id",
			fmt.Sprintf("Expected <workspace_id>/<key>, got %q.", req.ID),
		)
		return
	}

	found, err := r.client.GetVariable(ctx, workspaceID, key)
	if err != nil {
		resp.Diagnostics.Append(apiDiagnostic("Cannot import the variable", err))
		return
	}
	if found.Sensitive {
		resp.Diagnostics.AddError(
			"Cannot import a sensitive variable",
			fmt.Sprintf(
				"Variable %q on workspace %q is sensitive, and the API never returns a sensitive value. "+
					"Importing it would leave the value empty in state and rewrite it on the next apply. "+
					"Recreate it through Terraform instead.",
				key, workspaceID,
			),
		)
		return
	}

	state := variableModel{}
	applyVariable(found, &state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// write sends one variable to the PUT route, which upserts, and hands the
// resulting state to onSuccess. The state never carries value_wo.
func (r *variableResource) write(
	ctx context.Context,
	plan variableModel,
	config tfsdk.Config,
	diags *diag.Diagnostics,
	onSuccess func(variableModel),
) {
	body, bodyDiags := variableWriteBody(ctx, plan, config)
	diags.Append(bodyDiags...)
	if diags.HasError() {
		return
	}

	stored, err := r.client.PutVariable(ctx, plan.WorkspaceID.ValueString(), plan.Key.ValueString(), body)
	if err != nil {
		diags.Append(apiDiagnostic("Cannot set the variable", err))
		return
	}

	state := plan
	applyVariable(stored, &state)
	onSuccess(state)
}

// variableWriteBody builds the PUT body for a planned variable. A variable
// managed through value_wo, which value_wo_version marks, takes its value from
// the configuration, since Terraform always plans a write-only value as null.
func variableWriteBody(ctx context.Context, plan variableModel, config tfsdk.Config) (client.VariableWrite, diag.Diagnostics) {
	body := client.VariableWrite{
		Value:       plan.Value.ValueString(),
		Category:    plan.Category.ValueString(),
		Sensitive:   plan.Sensitive.ValueBool(),
		HCL:         plan.HCL.ValueBool(),
		Description: plan.Description.ValueString(),
	}
	if plan.ValueWOVersion.IsNull() {
		return body, nil
	}

	var writeOnly types.String
	diags := config.GetAttribute(ctx, path.Root("value_wo"), &writeOnly)
	if diags.HasError() {
		return body, diags
	}
	if writeOnly.IsNull() || writeOnly.IsUnknown() {
		diags.AddAttributeError(
			path.Root("value_wo"),
			"Missing write-only value",
			"value_wo_version is set, so the value must come from value_wo, but the configuration has no "+
				"known value_wo. Set value_wo to a value known at apply time.",
		)
		return body, diags
	}
	body.Value = writeOnly.ValueString()
	return body, diags
}

// applyVariable copies one API variable onto a state model. The value is taken
// from the response only when the API returned one: a sensitive value always
// comes back null, and overwriting the configured value with null would show a
// permanent diff on every plan. A variable managed through value_wo, which
// value_wo_version marks, never takes the value, so a non-sensitive value the
// API does return stays out of state too.
func applyVariable(from *client.Variable, into *variableModel) {
	into.WorkspaceID = types.StringValue(from.WorkspaceID)
	into.Key = types.StringValue(from.Key)
	into.ValueWO = types.StringNull()
	if into.ValueWOVersion.IsNull() && !from.Sensitive && from.Value != nil {
		into.Value = types.StringValue(*from.Value)
	}
	into.Category = types.StringValue(from.Category)
	into.Sensitive = types.BoolValue(from.Sensitive)
	into.HCL = types.BoolValue(from.HCL)
	into.Description = types.StringValue(from.Description)
	into.CreatedAt = types.StringValue(from.CreatedAt)
	into.UpdatedAt = optionalString(from.UpdatedAt)
}
