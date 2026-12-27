package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/WebbPulse/terraform-provider-webbpulse/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = (*runTriggerResource)(nil)
	_ resource.ResourceWithConfigure   = (*runTriggerResource)(nil)
	_ resource.ResourceWithImportState = (*runTriggerResource)(nil)
)

// runTriggerOutputName matches an output name the API accepts in watched_outputs.
var runTriggerOutputName = regexp.MustCompile(client.RunTriggerOutputNamePattern)

// runTriggerResource is the webbpulse_run_trigger resource.
type runTriggerResource struct {
	client *client.Client
}

// NewRunTriggerResource returns the webbpulse_run_trigger resource.
func NewRunTriggerResource() resource.Resource {
	return &runTriggerResource{}
}

// runTriggerModel is the Terraform state of one run trigger.
type runTriggerModel struct {
	ID                    types.String `tfsdk:"id"`
	UpstreamWorkspaceID   types.String `tfsdk:"upstream_workspace_id"`
	DownstreamWorkspaceID types.String `tfsdk:"downstream_workspace_id"`
	WatchedOutputs        types.Set    `tfsdk:"watched_outputs"`
	CreatedAt             types.String `tfsdk:"created_at"`
	UpdatedAt             types.String `tfsdk:"updated_at"`
}

// Metadata sets the type name of the run trigger resource.
func (r *runTriggerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_run_trigger"
}

// Schema defines the schema of the run trigger resource.
func (r *runTriggerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "One run trigger: an apply on the upstream workspace that changes a watched output " +
			"queues a run on the downstream workspace, planning the newest commit of its tracked branch. While " +
			"one triggered run is still waiting, later triggers fold into it. A workspace triggers at most 20 others.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The trigger id, such as `rt-01JABCDEF0123456789ABCDEFG`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"upstream_workspace_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The workspace whose apply fires the trigger. Changing it replaces the trigger.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"downstream_workspace_id": schema.StringAttribute{
				Required: true,
				MarkdownDescription: "The workspace a fired trigger queues a run on. It needs a connected repository " +
					"and tracked branch, and must not lead back to the upstream workspace. Changing it replaces the trigger.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"watched_outputs": schema.SetAttribute{
				Optional:    true,
				ElementType: types.StringType,
				MarkdownDescription: fmt.Sprintf("The upstream output names whose change fires the trigger, from 1 "+
					"to %d. Leave it unset to fire on any output change. Changing it updates the trigger in place.",
					client.MaxWatchedOutputs),
				Validators: []validator.Set{
					setvalidator.SizeBetween(1, client.MaxWatchedOutputs),
					setvalidator.ValueStringsAre(stringvalidator.RegexMatches(runTriggerOutputName,
						"must be a Terraform output name")),
				},
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "When the trigger was created.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "When the watched outputs last changed, or null if they never have.",
			},
		},
	}
}

// Configure stores the shared API client on the run trigger resource.
func (r *runTriggerResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	configureClient(req.ProviderData, &r.client, &resp.Diagnostics)
}

// Create adds the run trigger to its upstream workspace.
func (r *runTriggerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan runTriggerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	watched, diags := setStrings(ctx, plan.WatchedOutputs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.RunTriggerCreate{
		DownstreamWorkspaceID: plan.DownstreamWorkspaceID.ValueString(),
		WatchedOutputs:        watched,
	}

	created, err := r.client.CreateRunTrigger(ctx, plan.UpstreamWorkspaceID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.Append(apiDiagnostic("Cannot create the run trigger", err))
		return
	}

	var state runTriggerModel
	resp.Diagnostics.Append(applyRunTrigger(ctx, created, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Read refreshes the run trigger, dropping it from state on a 404.
func (r *runTriggerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state runTriggerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	found, err := r.client.GetRunTrigger(ctx, state.UpstreamWorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.Append(apiDiagnostic("Cannot read the run trigger", err))
		return
	}

	resp.Diagnostics.Append(applyRunTrigger(ctx, found, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update replaces the watched outputs, sending an explicit null when they are unset.
func (r *runTriggerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state runTriggerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	watched, diags := setStrings(ctx, plan.WatchedOutputs)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.client.UpdateRunTrigger(ctx, state.UpstreamWorkspaceID.ValueString(), state.ID.ValueString(),
		client.RunTriggerUpdate{WatchedOutputs: watched})
	if err != nil {
		resp.Diagnostics.Append(apiDiagnostic("Cannot update the run trigger", err))
		return
	}

	var next runTriggerModel
	resp.Diagnostics.Append(applyRunTrigger(ctx, updated, &next)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &next)...)
}

// Delete deletes the run trigger, treating a 404 as already gone.
func (r *runTriggerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state runTriggerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteRunTrigger(ctx, state.UpstreamWorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.Append(apiDiagnostic("Cannot delete the run trigger", err))
	}
}

// ImportState imports a run trigger by <upstream_workspace_id>/<trigger_id>.
func (r *runTriggerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	workspaceID, triggerID, ok := strings.Cut(req.ID, "/")
	if !ok || workspaceID == "" || triggerID == "" || strings.Contains(triggerID, "/") {
		resp.Diagnostics.AddError(
			"Unexpected import id",
			fmt.Sprintf("Expected <upstream_workspace_id>/<trigger_id>, got %q.", req.ID),
		)
		return
	}

	found, err := r.client.GetRunTrigger(ctx, workspaceID, triggerID)
	if err != nil {
		resp.Diagnostics.Append(apiDiagnostic("Cannot import the run trigger", err))
		return
	}

	var state runTriggerModel
	resp.Diagnostics.Append(applyRunTrigger(ctx, found, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// applyRunTrigger copies one API run trigger onto a state model. Watched
// outputs the API returns as null stay null, which means any output.
func applyRunTrigger(ctx context.Context, from *client.RunTrigger, into *runTriggerModel) diag.Diagnostics {
	into.ID = types.StringValue(from.TriggerID)
	into.UpstreamWorkspaceID = types.StringValue(from.UpstreamWorkspaceID)
	into.DownstreamWorkspaceID = types.StringValue(from.DownstreamWorkspaceID)
	into.CreatedAt = types.StringValue(from.CreatedAt)
	into.UpdatedAt = optionalString(from.UpdatedAt)
	if from.WatchedOutputs == nil {
		into.WatchedOutputs = types.SetNull(types.StringType)
		return nil
	}
	set, diags := types.SetValueFrom(ctx, types.StringType, from.WatchedOutputs)
	into.WatchedOutputs = set
	return diags
}
