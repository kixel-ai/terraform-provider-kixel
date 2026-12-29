package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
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
	ProjectID    types.String           `tfsdk:"project_id"`
	ID           types.String           `tfsdk:"id"`
	Prefix       types.String           `tfsdk:"prefix"`
	Archive      *recordingArchiveModel `tfsdk:"archive"`
	HLS          *recordingHLSModel     `tfsdk:"hls"`
	Transcribe   types.Bool             `tfsdk:"transcribe"`
	Enabled      types.Bool             `tfsdk:"enabled"`
	ForceDestroy types.Bool             `tfsdk:"force_destroy"`
	CreatedAt    types.String           `tfsdk:"created_at"`
	UpdatedAt    types.String           `tfsdk:"updated_at"`
}

type recordingArchiveModel struct {
	RetentionDays types.Int64 `tfsdk:"retention_days"`
}

type recordingHLSModel struct {
	BucketID      types.String `tfsdk:"bucket_id"`
	RetentionDays types.Int64  `tfsdk:"retention_days"`
}

func newRecordingRuleResource() resource.Resource { return &recordingRuleResource{} }

func (r *recordingRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_recording_rule"
}

func (r *recordingRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Record broadcasts matching a path prefix into managed archive storage or a `kixel_bucket`. Set exactly one of `archive` or `hls`. Switching between them updates the rule in place.\n\nChanging `prefix` or `project_id` replaces the rule. With `force_destroy = true`, destroy or replacement disables the rule and deletes all of its recordings before deleting the rule.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"id":         schema.StringAttribute{MarkdownDescription: "Rule ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "Broadcast path prefix relative to the project (up to 200 bytes, no leading or trailing `/`). Defaults to `\"\"`, matching every path. Changing this replaces the rule and deletes its recordings when `force_destroy = true`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace,
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^$|^[^/](?:.*[^/])?$`), "must be empty or have no leading or trailing '/' (unlike kixel_bucket.prefix)")},
			},
			"archive": schema.SingleNestedAttribute{
				MarkdownDescription: "Managed archive storage. Set `archive = {}` for the default retention.",
				Optional:            true,
				Validators:          []validator.Object{objectvalidator.ExactlyOneOf(path.MatchRoot("hls"))},
				Attributes: map[string]schema.Attribute{
					"retention_days": schema.Int64Attribute{MarkdownDescription: "Days to keep recordings. Accepts `1`, `7`, `30`, `90`, `180`, or `365`. Defaults to `7`.", Optional: true, Computed: true, Default: int64default.StaticInt64(7)},
				},
			},
			"hls": schema.SingleNestedAttribute{
				MarkdownDescription: "HLS recordings in your own bucket.",
				Optional:            true,
				Attributes: map[string]schema.Attribute{
					"bucket_id":      schema.StringAttribute{MarkdownDescription: "ID of the `kixel_bucket` that stores the recordings.", Required: true},
					"retention_days": schema.Int64Attribute{MarkdownDescription: "Days to keep recordings, from `1` to `3650`. Omit or set to `null` to keep recordings until deleted.", Optional: true},
				},
			},
			"transcribe":    schema.BoolAttribute{MarkdownDescription: "Batch-transcribe completed recordings. Defaults to `false`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"enabled":       schema.BoolAttribute{MarkdownDescription: "Whether the rule records new broadcasts. Defaults to `true`.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
			"force_destroy": schema.BoolAttribute{MarkdownDescription: "On destroy or replacement, disable the rule and delete all recordings before deleting it. Defaults to `false`, which refuses while recordings remain. Changing this flag in the same apply as a `prefix` or `project_id` replacement is refused at plan time. Apply the flag alone first. Destroy and other forms of replacement still use the value from prior state. With a Project token, requires both `write:recording` and `write:recordings`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"created_at":    schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"updated_at":    schema.StringAttribute{MarkdownDescription: "Last update time, RFC 3339.", Computed: true},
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
	var planPrefix, statePrefix, planProject, stateProject types.String
	var planForce, stateForce types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("prefix"), &planPrefix)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("prefix"), &statePrefix)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("project_id"), &planProject)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("project_id"), &stateProject)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("force_destroy"), &planForce)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("force_destroy"), &stateForce)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Attribute-level replacement paths are merged after ModifyPlan returns.
	if (planForce.IsUnknown() || !planForce.Equal(stateForce)) && (!planPrefix.Equal(statePrefix) || !planProject.Equal(stateProject)) {
		detail := fmt.Sprintf("Terraform destroys the old rule using force_destroy = %t from prior state.", stateForce.ValueBool())
		if stateForce.ValueBool() {
			detail += " All recordings for the old rule would be deleted."
		}
		resp.Diagnostics.AddAttributeError(path.Root("force_destroy"), "Cannot change force_destroy during replacement",
			detail+" Apply force_destroy alone first, then change prefix or project_id.")
		return
	}

	// Keep unknown destinations as Terraform objects during planning.
	var planArchive, stateArchive, planHLS, stateHLS types.Object
	var planTranscribe, stateTranscribe, planEnabled, stateEnabled types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("archive"), &planArchive)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("archive"), &stateArchive)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("hls"), &planHLS)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("hls"), &stateHLS)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("transcribe"), &planTranscribe)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("transcribe"), &stateTranscribe)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("enabled"), &planEnabled)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("enabled"), &stateEnabled)...)
	var updatedAt types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("updated_at"), &updatedAt)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if planArchive.Equal(stateArchive) && planHLS.Equal(stateHLS) &&
		planTranscribe.Equal(stateTranscribe) && planEnabled.Equal(stateEnabled) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("updated_at"), updatedAt)...)
	}
}

func (m recordingRuleModel) destination(diags *diag.Diagnostics) (format string, bucketID types.String, retentionDays types.Int64) {
	if m.HLS != nil {
		return "hls", m.HLS.BucketID, m.HLS.RetentionDays
	}
	if m.Archive == nil {
		diags.AddError("Missing recording rule destination", "Set exactly one of archive or hls.")
		return "", types.StringNull(), types.Int64Null()
	}
	return "archive", types.StringNull(), m.Archive.RetentionDays
}

func (r *recordingRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	format, bucketID, retention := plan.destination(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.RecordingRuleInput{
		Prefix: plan.Prefix.ValueString(), Format: format,
		Transcribe: plan.Transcribe.ValueBool(), Enabled: plan.Enabled.ValueBool(),
		BucketID: bucketID.ValueStringPointer(), RetentionDays: retention.ValueInt64Pointer(),
	}
	var out client.RecordingRule
	err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(plan.ProjectID.ValueString(), "recording", "rules"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &out})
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
		err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(plan.ProjectID.ValueString(), "recording", "rules", out.ID)})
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
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "recording", "rules", state.ID.ValueString()), Out: &out})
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
	format, bucketID, retention := plan.destination(&resp.Diagnostics)
	oldFormat, oldBucketID, oldRetention := state.destination(&resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	patch := client.RecordingRulePatch{}
	if format != oldFormat {
		patch.Format = client.Set(format)
	}
	if !bucketID.Equal(oldBucketID) {
		patch.BucketID = client.SetPtr(bucketID.ValueStringPointer())
	}
	if format != oldFormat || !retention.Equal(oldRetention) {
		patch.RetentionDays = client.SetPtr(retention.ValueInt64Pointer())
	}
	if !plan.Transcribe.Equal(state.Transcribe) {
		patch.Transcribe = client.Set(plan.Transcribe.ValueBool())
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch.Enabled = client.Set(plan.Enabled.ValueBool())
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
	err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: projectPath(plan.ProjectID.ValueString(), "recording", "rules", plan.ID.ValueString()), Body: patch, Safe: true, Out: &out})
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
	rulePath := projectPath(state.ProjectID.ValueString(), "recording", "rules", state.ID.ValueString())
	if state.ForceDestroy.ValueBool() {
		err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: rulePath, Body: client.RecordingRulePatch{Enabled: client.Set(false)}, Safe: true})
		if client.IsNotFound(err) {
			return
		}
		if err != nil {
			addRuleAPIError(&resp.Diagnostics, "Disabling recording rule before force destroy", err, false)
			return
		}
		for {
			var deleted client.DeletingRecordings
			err = r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "recordings"), Query: url.Values{"rule": []string{state.ID.ValueString()}}, Safe: true, Out: &deleted})
			if client.IsNotFound(err) {
				return
			}
			if err != nil {
				addRuleDeleteError(&resp.Diagnostics, "Deleting recordings", err, true)
				return
			}
			if !deleted.More {
				break
			}
			if deleted.Pending == 0 {
				resp.Diagnostics.AddError("Deleting recordings", ruleDisabled+"The API reported more recordings but made no progress. Re-run terraform destroy after checking for a concurrent broadcast.")
				return
			}
		}
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: rulePath, Safe: true})
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		addRuleDeleteError(&resp.Diagnostics, "Deleting recording rule", err, state.ForceDestroy.ValueBool())
	}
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

const ruleRecovery = " Switch the rule back to a supported destination outside Terraform or upgrade to a provider that supports it. If the resource is already in state, you can also remove it with terraform state rm <resource-address>."

func ruleState(m *recordingRuleModel, rule *client.RecordingRule) diag.Diagnostics {
	retention := types.Int64PointerValue(rule.RetentionDays)
	switch {
	case rule.Format == "archive" && rule.BucketID == nil:
		m.Archive = &recordingArchiveModel{RetentionDays: retention}
		m.HLS = nil
	case rule.Format == "hls" && rule.BucketID != nil:
		m.Archive = nil
		m.HLS = &recordingHLSModel{BucketID: types.StringValue(*rule.BucketID), RetentionDays: retention}
	default:
		bucket := "null"
		if rule.BucketID != nil {
			bucket = fmt.Sprintf("%q", *rule.BucketID)
		}
		return diag.Diagnostics{diag.NewErrorDiagnostic("Unsupported recording rule destination",
			fmt.Sprintf("The provider does not support format %q with bucketId %s. Use archive without a bucket or hls with a bucket.", rule.Format, bucket))}
	}
	m.ID = types.StringValue(rule.ID)
	m.Prefix = types.StringValue(rule.Prefix)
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
		diags.AddError(summary, fmt.Sprintf("The API rejected this state transition. Resolve the active recording, payment method, readable bucket, or other prerequisite and retry. API error: %s", err))
		return
	}
	diags.AddError(summary, err.Error())
}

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
