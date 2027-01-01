package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var _ resource.ResourceWithConfigure = &recordingRuleResource{}
var _ resource.ResourceWithImportState = &recordingRuleResource{}
var _ resource.ResourceWithModifyPlan = &recordingRuleResource{}

type recordingRuleResource struct{ client *client.Client }

type recordingRuleModel struct {
	ProjectID     types.String `tfsdk:"project_id"`
	ID            types.String `tfsdk:"id"`
	Prefix        types.String `tfsdk:"prefix"`
	Name          types.String `tfsdk:"name"`
	Description   types.String `tfsdk:"description"`
	RetentionDays types.Int64  `tfsdk:"retention_days"`
	Transcribe    types.Bool   `tfsdk:"transcribe"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	ForceDestroy  types.Bool   `tfsdk:"force_destroy"`
	CreatedAt     types.String `tfsdk:"created_at"`
	UpdatedAt     types.String `tfsdk:"updated_at"`
}

func newRecordingRuleResource() resource.Resource { return &recordingRuleResource{} }

func (r *recordingRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_recording_rule"
}

func (r *recordingRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Record broadcasts matching a path prefix into managed archive storage.\n\nChanging `prefix` or `project_id` replaces the rule. With `force_destroy = true`, destroy or replacement disables the rule and deletes all of its recordings before deleting the rule.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"id":         schema.StringAttribute{MarkdownDescription: "Rule ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "Broadcast path prefix relative to the project (up to 200 bytes, no leading or trailing `/` or whitespace). Defaults to `\"\"`, matching every path. Changing this replaces the rule and deletes its recordings when `force_destroy = true`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace,
				Validators: []validator.String{
					trimmedStringValidator{name: "prefix"},
					stringvalidator.RegexMatches(regexp.MustCompile(`(?s)^$|^[^/](?:.*[^/])?$`), "must be empty or have no leading or trailing '/'"),
				},
			},
			"name":           schema.StringAttribute{MarkdownDescription: "Optional name for the recording rule. Defaults to `\"\"`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{trimmedStringValidator{name: "name"}}},
			"description":    schema.StringAttribute{MarkdownDescription: "Optional description for the recording rule. Defaults to `\"\"`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{trimmedStringValidator{name: "description"}}},
			"retention_days": schema.Int64Attribute{MarkdownDescription: "Days to keep recordings in managed archive storage. Accepts `1`, `7`, `30`, `90`, `180`, or `365`. Defaults to `7`.", Optional: true, Computed: true, Default: int64default.StaticInt64(7)},
			"transcribe":     schema.BoolAttribute{MarkdownDescription: "Batch-transcribe completed recordings. Defaults to `false`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"enabled":        schema.BoolAttribute{MarkdownDescription: "Whether the rule records new broadcasts. Defaults to `true`.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
			"force_destroy":  schema.BoolAttribute{MarkdownDescription: "On destroy or replacement, disable the rule and delete all recordings before deleting it. Defaults to `false`, which refuses while recordings remain. Changing this flag in the same apply as a `prefix` or `project_id` replacement is refused at plan time. Apply the flag alone first. Destroy and other forms of replacement still use the value from prior state. With a Project token, requires both `write:recording` and `write:recordings`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"created_at":     schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"updated_at":     schema.StringAttribute{MarkdownDescription: "Last update time, RFC 3339.", Computed: true},
		},
	}
}

func (r *recordingRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *recordingRuleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Attribute-level replacement paths are merged after ModifyPlan returns.
	if (plan.ForceDestroy.IsUnknown() || !plan.ForceDestroy.Equal(state.ForceDestroy)) && (!plan.Prefix.Equal(state.Prefix) || !plan.ProjectID.Equal(state.ProjectID)) {
		detail := fmt.Sprintf("Terraform destroys the old rule using force_destroy = %t from prior state.", state.ForceDestroy.ValueBool())
		if state.ForceDestroy.ValueBool() {
			detail += " All recordings for the old rule would be deleted."
		}
		resp.Diagnostics.AddAttributeError(path.Root("force_destroy"), "Cannot change force_destroy during replacement",
			detail+" Apply force_destroy alone first, then change prefix or project_id.")
		return
	}

	if plan.RetentionDays.Equal(state.RetentionDays) && plan.Transcribe.Equal(state.Transcribe) && plan.Enabled.Equal(state.Enabled) && plan.Name.Equal(state.Name) && plan.Description.Equal(state.Description) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("updated_at"), state.UpdatedAt)...)
	}
}

func (r *recordingRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.RecordingRuleInput{
		Prefix: plan.Prefix.ValueStringPointer(), Format: new("archive"),
		Name: plan.Name.ValueStringPointer(), Description: plan.Description.ValueStringPointer(),
		Transcribe: plan.Transcribe.ValueBoolPointer(), Enabled: plan.Enabled.ValueBoolPointer(),
		RetentionDays: plan.RetentionDays.ValueInt64Pointer(),
	}
	var out client.RecordingRule
	err := r.client.CreateRecordingRule(ctx, plan.ProjectID.ValueString(), body, &out)
	if err != nil {
		addRuleAPIError(&resp.Diagnostics, "Creating recording rule", err, plan.Transcribe.ValueBool())
		return
	}
	if diags := ruleState(&plan, &out); diags.HasError() {
		detail := diags[0].Detail()
		if out.ID == "" {
			resp.Diagnostics.AddError("Creating recording rule", detail+" The API omitted the rule ID. Check the project's recording rules and remove the new rule manually.")
			return
		}
		err := r.client.DeleteRecordingRule(ctx, plan.ProjectID.ValueString(), out.ID)
		if err != nil && !client.IsNotFound(err) {
			resp.Diagnostics.AddError("Creating recording rule", detail+fmt.Sprintf(" Cleanup failed for rule %q. Delete it manually before retrying. API error: %s", out.ID, err))
			return
		}
		resp.Diagnostics.AddError("Creating recording rule", detail+fmt.Sprintf(" Rule %q was removed during cleanup.", out.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *recordingRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state recordingRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out client.RecordingRule
	err := r.client.GetRecordingRule(ctx, state.ProjectID.ValueString(), state.ID.ValueString(), &out)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading recording rule", err.Error())
		return
	}
	if diags := ruleState(&state, &out); diags.HasError() {
		resp.Diagnostics.AddError("Reading recording rule", diags[0].Detail()+ruleRecovery)
		return
	}
	if state.ForceDestroy.IsNull() {
		state.ForceDestroy = types.BoolValue(false)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *recordingRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	patch := client.RecordingRulePatch{}
	if !plan.RetentionDays.Equal(state.RetentionDays) {
		patch.RetentionDays = client.Set(plan.RetentionDays.ValueInt64())
	}
	if !plan.Transcribe.Equal(state.Transcribe) {
		patch.Transcribe = client.Set(plan.Transcribe.ValueBool())
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch.Enabled = client.Set(plan.Enabled.ValueBool())
	}
	if !plan.Name.Equal(state.Name) {
		patch.Name = client.Set(plan.Name.ValueString())
	}
	if !plan.Description.Equal(state.Description) {
		patch.Description = client.Set(plan.Description.ValueString())
	}
	if patch == (client.RecordingRulePatch{}) {
		state.ForceDestroy = plan.ForceDestroy
		if state.ForceDestroy.IsNull() {
			state.ForceDestroy = types.BoolValue(false)
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	var out client.RecordingRule
	err := r.client.UpdateRecordingRule(ctx, plan.ProjectID.ValueString(), plan.ID.ValueString(), patch, &out)
	if err != nil {
		addRuleAPIError(&resp.Diagnostics, "Updating recording rule", err, plan.Transcribe.ValueBool())
		return
	}
	if diags := ruleState(&plan, &out); diags.HasError() {
		resp.Diagnostics.AddError("Updating recording rule", "The API accepted the update, but Terraform state was left unchanged. "+diags[0].Detail()+ruleRecovery)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *recordingRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state recordingRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid, id := state.ProjectID.ValueString(), state.ID.ValueString()
	if state.ForceDestroy.ValueBool() {
		err := r.client.UpdateRecordingRule(ctx, pid, id, client.RecordingRulePatch{Enabled: client.Set(false)}, nil)
		if client.IsNotFound(err) {
			return
		}
		if err != nil {
			addRuleAPIError(&resp.Diagnostics, "Disabling recording rule before force destroy", err, false)
			return
		}
		if gone := r.drain(ctx, pid, id, &resp.Diagnostics); gone || resp.Diagnostics.HasError() {
			return
		}
	}
	err := r.client.DeleteRecordingRule(ctx, pid, id)
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		addRuleDeleteError(&resp.Diagnostics, "Deleting recording rule", err, state.ForceDestroy.ValueBool())
	}
}

// drain deletes a disabled rule's recordings in batches. It reports whether the
// rule itself is already gone.
func (r *recordingRuleResource) drain(ctx context.Context, pid, id string, diags *diag.Diagnostics) (gone bool) {
	const summary = "Deleting recordings"
	for range maxDrainBatches {
		if err := ctx.Err(); err != nil {
			diags.AddError(summary, ruleDisabled+fmt.Sprintf("The operation stopped before every recording was deleted. Re-run terraform destroy to continue: %s", err))
			return false
		}
		var deleted client.DeletingRecordings
		err := r.client.DeleteRuleRecordings(ctx, pid, id, &deleted)
		if client.IsNotFound(err) {
			return true
		}
		if err != nil {
			addRuleDeleteError(diags, summary, err, true)
			return false
		}
		if deleted.More == nil || !*deleted.More {
			return false
		}
		if deleted.Pending == 0 {
			diags.AddError(summary, ruleDisabled+"The API reported more recordings but made no progress. Re-run terraform destroy after checking for a concurrent broadcast.")
			return false
		}
	}
	diags.AddError(summary, ruleDisabled+fmt.Sprintf("The API still reported more recordings after %d batches. Re-run terraform destroy to continue. If the count never runs out, check for a concurrent broadcast.", maxDrainBatches))
	return false
}

func (r *recordingRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

const ruleRecovery = " Switch the rule back to managed archive storage outside Terraform or upgrade to a provider that supports it. If the resource is already in state, you can also remove it with terraform state rm <resource-address>."

func ruleState(m *recordingRuleModel, rule *client.RecordingRule) diag.Diagnostics {
	if rule.Format != "archive" {
		return diag.Diagnostics{diag.NewErrorDiagnostic("Unsupported recording rule format", fmt.Sprintf("The API returned format %q. Only managed archive recording is supported.", rule.Format))}
	}
	m.RetentionDays = types.Int64PointerValue(rule.RetentionDays)
	m.ID = types.StringValue(rule.ID)
	m.Prefix = types.StringValue(rule.Prefix)
	m.Name = types.StringValue(rule.Name)
	m.Description = types.StringValue(rule.Description)
	m.Transcribe = types.BoolValue(rule.Transcribe)
	m.Enabled = types.BoolValue(rule.Enabled)
	m.CreatedAt = types.StringValue(rule.CreatedAt)
	m.UpdatedAt = types.StringValue(rule.UpdatedAt)
	return nil
}

func addRuleAPIError(diags *diag.Diagnostics, summary string, err error, transcribe bool) {
	var apiErr *client.Error
	if transcribe && errors.As(err, &apiErr) && apiErr.Status == http.StatusNotImplemented {
		diags.AddError(summary, fmt.Sprintf("Transcription may be disabled on this deployment. Choose an endpoint with transcription enabled or set transcribe = false. API error: %s", err))
		return
	}
	if client.HasCode(err, "invalid_state") {
		diags.AddError(summary, fmt.Sprintf("The API rejected this state transition. Resolve the active recording, payment method, or other prerequisite and retry. API error: %s", err))
		return
	}
	diags.AddError(summary, err.Error())
}

// maxDrainBatches bounds a force destroy when the API never stops reporting
// more recordings. At the API's 100 recordings per batch it covers 100,000.
const maxDrainBatches = 1000

const ruleDisabled = "The rule was disabled. Recording deletion may already be in progress. "

func addRuleDeleteError(diags *diag.Diagnostics, summary string, err error, disabled bool) {
	detail := ""
	if disabled {
		detail = ruleDisabled
		var apiErr *client.Error
		switch {
		case errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden:
			detail += "For force_destroy, use a Project token with both write:recording and write:recordings or an Organization token. "
		case client.HasCode(err, "invalid_state"):
			detail += "Check for a concurrent broadcast and re-run terraform destroy. "
		}
	} else if client.HasCode(err, "invalid_state") {
		detail = "The rule still holds recordings. Remove them first, or apply force_destroy = true successfully before retrying destroy or changing prefix. A same-apply change cannot affect this operation. "
	}
	diags.AddError(summary, fmt.Sprintf("%sAPI error: %s", detail, err))
}
