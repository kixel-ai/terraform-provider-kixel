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

func (m recordingRuleModel) destination() (format string, bucketID types.String, retentionDays types.Int64) {
	if m.HLS != nil {
		return "hls", m.HLS.BucketID, m.HLS.RetentionDays
	}
	return "archive", types.StringNull(), m.Archive.RetentionDays
}

func (r *recordingRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	format, bucketID, retention := plan.destination()
	body := map[string]any{"prefix": plan.Prefix.ValueString(), "format": format, "transcribe": plan.Transcribe.ValueBool(), "enabled": plan.Enabled.ValueBool()}
	if !bucketID.IsNull() {
		body["bucketId"] = bucketID.ValueString()
	}
	if !retention.IsNull() {
		body["retentionDays"] = retention.ValueInt64()
	}
	var out client.RecordingRule
	err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(plan.ProjectID.ValueString(), "recording", "rules"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &out})
	if err != nil {
		addRuleAPIError(&resp.Diagnostics, "Creating recording rule", err, plan.Transcribe.ValueBool())
		return
	}
	ruleState(&plan, &out)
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
	ruleState(&state, &out)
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
	format, bucketID, retention := plan.destination()
	oldFormat, oldBucketID, oldRetention := state.destination()
	patch := map[string]any{}
	if format != oldFormat {
		patch["format"] = format
	}
	if !bucketID.Equal(oldBucketID) {
		patch["bucketId"] = bucketID.ValueStringPointer()
	}
	if format != oldFormat || !retention.Equal(oldRetention) {
		patch["retentionDays"] = retention.ValueInt64Pointer()
	}
	if !plan.Transcribe.Equal(state.Transcribe) {
		patch["transcribe"] = plan.Transcribe.ValueBool()
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch["enabled"] = plan.Enabled.ValueBool()
	}
	if len(patch) == 0 {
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
	ruleState(&plan, &out)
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
		err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: rulePath, Body: map[string]any{"enabled": false}, Safe: true})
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
			if client.HasCode(err, "forbidden") {
				resp.Diagnostics.AddError("Deleting recordings", fmt.Sprintf("The rule was disabled before recording deletion failed. For force_destroy, use a Project token with both write:recording and write:recordings or an Organization token. API error: %s", err))
				return
			}
			if err != nil {
				addRuleDeleteError(&resp.Diagnostics, err, true)
				return
			}
			if !deleted.More {
				break
			}
			if deleted.Pending == 0 {
				resp.Diagnostics.AddError("Deleting recording rule recordings", "The API reported more recordings but made no progress. Re-run terraform destroy after checking for a concurrent broadcast.")
				return
			}
		}
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: rulePath, Safe: true})
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		addRuleDeleteError(&resp.Diagnostics, err, state.ForceDestroy.ValueBool())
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

func ruleState(m *recordingRuleModel, rule *client.RecordingRule) {
	m.ID = types.StringValue(rule.ID)
	m.Prefix = types.StringValue(rule.Prefix)
	retention := types.Int64PointerValue(rule.RetentionDays)
	if rule.BucketID == nil {
		m.Archive = &recordingArchiveModel{RetentionDays: retention}
		m.HLS = nil
	} else {
		m.Archive = nil
		m.HLS = &recordingHLSModel{BucketID: types.StringValue(*rule.BucketID), RetentionDays: retention}
	}
	m.Transcribe = types.BoolValue(rule.Transcribe)
	m.Enabled = types.BoolValue(rule.Enabled)
	m.CreatedAt = types.StringValue(rule.CreatedAt)
	m.UpdatedAt = types.StringValue(rule.UpdatedAt)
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

func addRuleDeleteError(diags *diag.Diagnostics, err error, force bool) {
	if client.HasCode(err, "invalid_state") {
		if force {
			diags.AddError("Deleting recording rule", fmt.Sprintf("A concurrent broadcast created a recording while force_destroy was draining. Re-run terraform destroy. API error: %s", err))
		} else {
			diags.AddError("Deleting recording rule", fmt.Sprintf("The rule still holds recordings. Remove them first, or apply force_destroy = true successfully before retrying destroy or changing prefix. A same-apply change cannot affect this operation. API error: %s", err))
		}
		return
	}
	diags.AddError("Deleting recording rule", err.Error())
}
