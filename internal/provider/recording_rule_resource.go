package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var _ resource.ResourceWithConfigure = &recordingRuleResource{}
var _ resource.ResourceWithImportState = &recordingRuleResource{}
var _ resource.ResourceWithValidateConfig = &recordingRuleResource{}
var _ resource.ResourceWithModifyPlan = &recordingRuleResource{}

type recordingRuleResource struct{ client *client.Client }

type recordingRuleModel struct {
	ProjectID     types.String `tfsdk:"project_id"`
	ID            types.String `tfsdk:"id"`
	Prefix        types.String `tfsdk:"prefix"`
	Format        types.String `tfsdk:"format"`
	BucketID      types.String `tfsdk:"bucket_id"`
	RetentionDays types.Int64  `tfsdk:"retention_days"`
	Transcribe    types.Bool   `tfsdk:"transcribe"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	ForceDestroy  types.Bool   `tfsdk:"force_destroy"`
	Refusal       types.Object `tfsdk:"refusal"`
	CreatedAt     types.String `tfsdk:"created_at"`
	UpdatedAt     types.String `tfsdk:"updated_at"`
}

var refusalTypes = map[string]attr.Type{"reason": types.StringType, "by": types.StringType, "since": types.StringType}

func newRecordingRuleResource() resource.Resource { return &recordingRuleResource{} }

func (r *recordingRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_recording_rule"
}

func (r *recordingRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Record broadcasts matching a path prefix into managed archive storage or a first-class `kixel_bucket`. Changing `prefix` or `project_id` replaces the rule. With `force_destroy = true`, destroy or replacement disables the rule and deletes all of its recordings before deleting the rule.",
		Attributes: map[string]schema.Attribute{
			"project_id":     schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true, PlanModifiers: replace},
			"id":             schema.StringAttribute{MarkdownDescription: "Rule ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"prefix":         schema.StringAttribute{MarkdownDescription: "Broadcast path prefix relative to the project. Empty matches every path. Changing the prefix replaces the rule and deletes its recordings when `force_destroy = true`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace, Validators: []validator.String{stringvalidator.LengthAtMost(200), stringvalidator.RegexMatches(regexp.MustCompile(`^(|[^/](?:.*[^/])?)$`), "must be empty or must not begin or end with `/")}},
			"format":         schema.StringAttribute{MarkdownDescription: "The API-selected format: `archive` without a bucket, or `hls` with a bucket.", Computed: true},
			"bucket_id":      schema.StringAttribute{MarkdownDescription: "A `kixel_bucket` ID for HLS recordings, or null for managed archive storage.", Optional: true},
			"retention_days": schema.Int64Attribute{MarkdownDescription: "Managed archive retention is 1, 7, 30, 90, 180, or 365 days. HLS accepts 1 to 3650 days or null to keep recordings until deleted.", Optional: true, Computed: true, Validators: []validator.Int64{int64validator.Between(1, 3650)}},
			"transcribe":     schema.BoolAttribute{MarkdownDescription: "Batch-transcribe completed recordings.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"enabled":        schema.BoolAttribute{MarkdownDescription: "Whether the rule records new broadcasts.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
			"force_destroy":  schema.BoolAttribute{MarkdownDescription: "On destroy or replacement, disable the rule and delete all recordings before deleting it. Defaults to false, which refuses while recordings remain. Apply any change to this flag successfully before destroying or replacing the rule, including before changing `prefix`; a same-apply change cannot affect that operation.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"refusal": schema.SingleNestedAttribute{MarkdownDescription: "The first refusal that stopped a recording, or null.", Computed: true, Attributes: map[string]schema.Attribute{
				"reason": schema.StringAttribute{MarkdownDescription: "Why recording was refused.", Computed: true},
				"by":     schema.StringAttribute{MarkdownDescription: "`source` or `bucket`.", Computed: true},
				"since":  schema.StringAttribute{MarkdownDescription: "When the refusal began, RFC 3339.", Computed: true},
			}},
			"created_at": schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"updated_at": schema.StringAttribute{MarkdownDescription: "Last update time, RFC 3339.", Computed: true},
		},
	}
}

func (r *recordingRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *recordingRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config recordingRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.BucketID.IsUnknown() {
		return
	}
	hasBucket := !config.BucketID.IsNull()
	if config.RetentionDays.IsUnknown() || config.RetentionDays.IsNull() {
		return
	}
	days := config.RetentionDays.ValueInt64()
	if !hasBucket {
		switch days {
		case 1, 7, 30, 90, 180, 365:
		default:
			resp.Diagnostics.AddAttributeError(path.Root("retention_days"), "Invalid archive retention", "Managed archive retention_days must be one of 1, 7, 30, 90, 180, or 365.")
		}
	} else if days < 1 || days > 3650 {
		resp.Diagnostics.AddAttributeError(path.Root("retention_days"), "Invalid HLS retention", "HLS retention_days must be between 1 and 3650, or null.")
	}
}

func (r *recordingRuleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var config recordingRuleModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.BucketID.IsUnknown() || plan.BucketID.IsUnknown() {
		// An unknown bucket can change both the API-selected format and the
		// default retention. Do not carry computed values from prior state into
		// apply while that choice is unresolved.
		if config.RetentionDays.IsNull() {
			plan.RetentionDays = types.Int64Unknown()
		}
		if config.Format.IsNull() || config.Format.IsUnknown() {
			plan.Format = types.StringUnknown()
		}
		plan.UpdatedAt = types.StringUnknown()
		plan.Refusal = types.ObjectUnknown(refusalTypes)
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
		return
	}
	hasBucket := !plan.BucketID.IsNull()
	if hasBucket {
		plan.Format = types.StringValue("hls")
	} else {
		plan.Format = types.StringValue("archive")
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("format"), plan.Format)...)
	effective := types.Int64Null()
	if !hasBucket {
		effective = types.Int64Value(7)
	}
	if !config.RetentionDays.IsNull() && !config.RetentionDays.IsUnknown() {
		effective = config.RetentionDays
	}
	if config.RetentionDays.IsUnknown() {
		return
	}
	changed := !plan.RetentionDays.Equal(effective)
	if changed {
		plan.RetentionDays = effective
		plan.UpdatedAt = types.StringUnknown()
		plan.Refusal = types.ObjectUnknown(refusalTypes)
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	}
	if req.State.Raw.IsNull() {
		return
	}
	var state recordingRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !state.RetentionDays.IsNull() && !state.RetentionDays.IsUnknown() && !state.RetentionDays.Equal(effective) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("updated_at"), types.StringUnknown())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("refusal"), types.ObjectUnknown(refusalTypes))...)
	}
}

// recordingFormatForBucket derives the API format from the apply-time bucket
// value. A bucket reference can be unknown during planning and known only when
// Terraform applies the rule.
func recordingFormatForBucket(bucketID types.String) (string, bool) {
	if bucketID.IsUnknown() {
		return "", false
	}
	if bucketID.IsNull() {
		return "archive", true
	}
	return "hls", true
}

func recordingRetentionForBucket(retention types.Int64, bucketID types.String) (types.Int64, bool) {
	if bucketID.IsUnknown() {
		return types.Int64Unknown(), false
	}
	if !retention.IsNull() && !retention.IsUnknown() {
		return retention, true
	}
	if bucketID.IsNull() {
		return types.Int64Value(7), true
	}
	return types.Int64Null(), true
}

// recordingRetentionForUpdate resolves an omitted retention after Terraform
// has resolved the bucket reference. ModifyPlan intentionally marks an
// omitted retention unknown when bucket_id is unknown, so Update must derive
// the wire value again from the now-known bucket kind.
func recordingRetentionForUpdate(retention types.Int64, bucketID types.String) (types.Int64, bool) {
	resolved, ok := recordingRetentionForBucket(retention, bucketID)
	if ok || !retention.IsUnknown() {
		return resolved, ok
	}
	return recordingRetentionForBucket(types.Int64Null(), bucketID)
}

func (r *recordingRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan recordingRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	format, ok := recordingFormatForBucket(plan.BucketID)
	if !ok {
		resp.Diagnostics.AddAttributeError(path.Root("bucket_id"), "Unknown recording bucket", "The bucket_id must be known before creating a recording rule.")
		return
	}
	body := map[string]any{"prefix": plan.Prefix.ValueString(), "format": format, "transcribe": plan.Transcribe.ValueBool(), "enabled": plan.Enabled.ValueBool()}
	if !plan.BucketID.IsNull() {
		body["bucketId"] = plan.BucketID.ValueString()
	}
	retention, retentionKnown := recordingRetentionForBucket(plan.RetentionDays, plan.BucketID)
	if !retentionKnown {
		resp.Diagnostics.AddAttributeError(path.Root("bucket_id"), "Unknown recording bucket", "The bucket_id must be known before creating a recording rule.")
		return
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
	ruleState(&plan, &out, &resp.Diagnostics)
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
	ruleState(&state, &out, &resp.Diagnostics)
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
	desiredFormat, formatKnown := recordingFormatForBucket(plan.BucketID)
	if !formatKnown {
		resp.Diagnostics.AddAttributeError(path.Root("bucket_id"), "Unknown recording bucket", "The bucket_id must be known before updating a recording rule.")
		return
	}
	desiredRetention, retentionKnown := recordingRetentionForUpdate(plan.RetentionDays, plan.BucketID)
	if !retentionKnown {
		resp.Diagnostics.AddAttributeError(path.Root("bucket_id"), "Unknown recording bucket", "The bucket_id must be known before updating a recording rule.")
		return
	}
	patch := map[string]any{}
	if desiredFormat != state.Format.ValueString() {
		patch["format"] = desiredFormat
	}
	if !plan.BucketID.Equal(state.BucketID) {
		if plan.BucketID.IsNull() {
			patch["bucketId"] = nil
		} else {
			patch["bucketId"] = plan.BucketID.ValueString()
		}
	}
	if !desiredRetention.Equal(state.RetentionDays) {
		if desiredRetention.IsNull() {
			patch["retentionDays"] = nil
		} else {
			patch["retentionDays"] = desiredRetention.ValueInt64()
		}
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
	ruleState(&plan, &out, &resp.Diagnostics)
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

func ruleState(m *recordingRuleModel, rule *client.RecordingRule, diags *diag.Diagnostics) {
	m.ID = types.StringValue(rule.ID)
	m.Prefix = types.StringValue(rule.Prefix)
	m.Format = types.StringValue(rule.Format)
	m.BucketID = optionalString(rule.BucketID)
	if rule.RetentionDays == nil {
		m.RetentionDays = types.Int64Null()
	} else {
		m.RetentionDays = types.Int64Value(*rule.RetentionDays)
	}
	m.Transcribe = types.BoolValue(rule.Transcribe)
	m.Enabled = types.BoolValue(rule.Enabled)
	if rule.Refusal == nil {
		m.Refusal = types.ObjectNull(refusalTypes)
	} else {
		obj, d := types.ObjectValue(refusalTypes, map[string]attr.Value{"reason": types.StringValue(rule.Refusal.Reason), "by": types.StringValue(rule.Refusal.By), "since": types.StringValue(rule.Refusal.Since)})
		diags.Append(d...)
		m.Refusal = obj
	}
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
