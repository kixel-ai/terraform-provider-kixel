package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var _ resource.ResourceWithConfigure = &transformResource{}
var _ resource.ResourceWithImportState = &transformResource{}
var _ resource.ResourceWithModifyPlan = &transformResource{}

type transformResource struct{ client *client.Client }

type transformModel struct {
	ProjectID   types.String `tfsdk:"project_id"`
	ID          types.String `tfsdk:"id"`
	Kind        types.String `tfsdk:"kind"`
	Prefix      types.String `tfsdk:"prefix"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
	Trigger     types.String `tfsdk:"trigger"`
	Enabled     types.Bool   `tfsdk:"enabled"`
	Transcribe  types.Object `tfsdk:"transcribe"`
	CreatedAt   types.String `tfsdk:"created_at"`
	UpdatedAt   types.String `tfsdk:"updated_at"`
}

type transcribeModel struct {
	Language       types.String `tfsdk:"language"`
	Diarize        types.Bool   `tfsdk:"diarize"`
	Redact         types.Bool   `tfsdk:"redact"`
	DetectEntities types.Bool   `tfsdk:"detect_entities"`
	Keyterms       types.Set    `tfsdk:"keyterms"`
	DubTargets     types.Set    `tfsdk:"dub_targets"`
}

func newTransformResource() resource.Resource { return &transformResource{} }

func (r *transformResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_transform"
}

func (r *transformResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	stable := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Generate live captions for broadcasts matching a project path prefix. Set `transcribe = {}` for automatic language detection with no add-ons. Changing the project replaces the transform. All other settings update in place.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"id":         schema.StringAttribute{MarkdownDescription: "Transform ID.", Computed: true, PlanModifiers: stable},
			"kind":       schema.StringAttribute{MarkdownDescription: "Transform kind, currently `transcribe`.", Computed: true, PlanModifiers: stable},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "Broadcast path prefix relative to the project, without leading or trailing slashes or whitespace. Defaults to `\"\"`, matching every path. Use a unique prefix per project.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{trimmedStringValidator{name: "prefix"}, stringvalidator.RegexMatches(regexp.MustCompile(`(?s)^$|^[^/](?:.*[^/])?$`), "must be empty or have no leading or trailing '/'")},
			},
			"name":        schema.StringAttribute{MarkdownDescription: "Display name. Defaults to `\"\"`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{trimmedStringValidator{name: "name"}}},
			"description": schema.StringAttribute{MarkdownDescription: "Description of the transform. Defaults to `\"\"`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{trimmedStringValidator{name: "description"}}},
			"trigger":     schema.StringAttribute{MarkdownDescription: "When to start work on a matching broadcast. Defaults to `on_subscribe`.", Optional: true, Computed: true, Default: stringdefault.StaticString("on_subscribe")},
			"enabled":     schema.BoolAttribute{MarkdownDescription: "Enable processing. Defaults to `true`, which requires billing eligibility. Set to `false` to configure captions without starting work or checking billing.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
			"transcribe": schema.SingleNestedAttribute{
				MarkdownDescription: "Live caption settings. Required while transcription is the only supported kind. The deployment must support transcription even when disabled.",
				Optional:            true, Validators: []validator.Object{objectvalidator.ExactlyOneOf(path.MatchRoot("transcribe"))},
				Attributes: map[string]schema.Attribute{
					"language":        schema.StringAttribute{MarkdownDescription: "BCP 47 language tag, stored with the supplied case. Omit or set to `null` to auto-detect.", Optional: true},
					"diarize":         schema.BoolAttribute{MarkdownDescription: "Label speaker changes. Defaults to `false`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
					"redact":          schema.BoolAttribute{MarkdownDescription: "Redact personal information. Requires an explicit English language tag. Defaults to `false`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
					"detect_entities": schema.BoolAttribute{MarkdownDescription: "Label entity spans. Requires an explicit English language tag. Defaults to `false`.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
					"keyterms":        schema.SetAttribute{MarkdownDescription: "Domain vocabulary, stored as supplied. A nonempty set counts as one add-on. Defaults to `[]`.", ElementType: types.StringType, Optional: true, Computed: true, Default: setdefault.StaticValue(stringSet(nil))},
					"dub_targets":     schema.SetAttribute{MarkdownDescription: "Target languages for live audio dubbing, stored as supplied. Nonempty sets require deployment support for dubbing and, when enabled, dubbing billing eligibility. Defaults to `[]`.", ElementType: types.StringType, Optional: true, Computed: true, Default: setdefault.StaticValue(stringSet(nil))},
				},
			},
			"created_at": schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: stable},
			"updated_at": schema.StringAttribute{MarkdownDescription: "Last update time, RFC 3339.", Computed: true},
		},
	}
}

func (r *transformResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

// Compare the whole object without unpacking potentially unknown nested values.
func (m transformModel) matches(plan transformModel) bool {
	return m.ProjectID.Equal(plan.ProjectID) && m.ID.Equal(plan.ID) && m.Kind.Equal(plan.Kind) &&
		m.Prefix.Equal(plan.Prefix) && m.Name.Equal(plan.Name) && m.Description.Equal(plan.Description) &&
		m.Trigger.Equal(plan.Trigger) && m.Enabled.Equal(plan.Enabled) && m.Transcribe.Equal(plan.Transcribe)
}

func (r *transformResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state transformModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if !resp.Diagnostics.HasError() && state.matches(plan) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("updated_at"), state.UpdatedAt)...)
	}
}

func (r *transformResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan transformModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var config transcribeModel
	resp.Diagnostics.Append(plan.Transcribe.As(ctx, &config, basetypes.ObjectAsOptions{})...)
	body := client.TransformInput{Transcribe: &client.TransformInputTranscribe{
		Prefix: plan.Prefix.ValueStringPointer(), Name: plan.Name.ValueStringPointer(), Description: plan.Description.ValueStringPointer(),
		Trigger: plan.Trigger.ValueStringPointer(), Enabled: plan.Enabled.ValueBoolPointer(),
		Config: client.TranscribeTransformConfig{
			Language: config.Language.ValueStringPointer(), Diarize: config.Diarize.ValueBoolPointer(), Redact: config.Redact.ValueBoolPointer(),
			DetectEntities: config.DetectEntities.ValueBoolPointer(), Keyterms: setStrings(ctx, config.Keyterms, &resp.Diagnostics), DubTargets: setStrings(ctx, config.DubTargets, &resp.Diagnostics),
		},
	}}
	if resp.Diagnostics.HasError() {
		return
	}
	var out client.Transform
	pid := plan.ProjectID.ValueString()
	if err := r.client.CreateTransform(ctx, pid, body, &out); err != nil {
		addTransformError(&resp.Diagnostics, "Creating transform", err)
		return
	}
	if err := plan.load(ctx, out); err != nil {
		resp.Diagnostics.AddError("Creating transform", "The API created a transform with an unusable response ("+err.Error()+"). "+r.cleanup(ctx, pid, out))
		return
	}
	resp.Diagnostics.Append(plan.save(ctx, &resp.State, resp.Private.SetKey, out.Transcribe.Revision)...)
}

func (r *transformResource) cleanup(ctx context.Context, pid string, out client.Transform) string {
	var identity struct {
		ID string `json:"id"`
	}
	if out.Transcribe != nil {
		identity.ID = out.Transcribe.ID
	} else if err := json.Unmarshal(out.Unknown, &identity); err != nil {
		return "Could not decode the transform ID. Remove the new transform manually."
	}
	if !singlePathSegment(identity.ID) {
		return "The API omitted a usable transform ID. Remove the new transform manually."
	}
	if err := r.client.DeleteTransform(ctx, pid, identity.ID); err != nil && !client.IsNotFound(err) {
		// Neither the returned ID nor an error containing its request path
		// is safe to echo. Only API refusal envelopes have sanitized text.
		const detail = "Cleanup failed. Delete the new transform manually before retrying."
		if apiErr, ok := errors.AsType[*client.Error](err); ok {
			return detail + " " + apiErr.Error()
		}
		return detail
	}
	return "The new transform was removed during cleanup."
}

const transformRecovery = " Upgrade the provider or remove this resource from state with terraform state rm <resource-address>."

func (r *transformResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state transformModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out client.Transform
	err := r.client.GetTransform(ctx, state.ProjectID.ValueString(), state.ID.ValueString(), &out)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		addTransformError(&resp.Diagnostics, "Reading transform", err)
		return
	}
	if err := state.load(ctx, out); err != nil {
		resp.Diagnostics.AddError("Reading transform", "Cannot refresh this transform ("+err.Error()+")."+transformRecovery)
		return
	}
	resp.Diagnostics.Append(state.save(ctx, &resp.State, resp.Private.SetKey, out.Transcribe.Revision)...)
}

func (plan transformModel) patch(ctx context.Context, state transformModel, diags *diag.Diagnostics) client.TransformPatch {
	var patch client.TransformPatch
	if !plan.Prefix.Equal(state.Prefix) {
		patch.Prefix = client.Set(plan.Prefix.ValueString())
	}
	if !plan.Name.Equal(state.Name) {
		patch.Name = client.Set(plan.Name.ValueString())
	}
	if !plan.Description.Equal(state.Description) {
		patch.Description = client.Set(plan.Description.ValueString())
	}
	if !plan.Trigger.Equal(state.Trigger) {
		patch.Trigger = client.Set(plan.Trigger.ValueString())
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch.Enabled = client.Set(plan.Enabled.ValueBool())
	}
	if plan.Transcribe.Equal(state.Transcribe) {
		return patch
	}
	var before, after transcribeModel
	diags.Append(state.Transcribe.As(ctx, &before, basetypes.ObjectAsOptions{})...)
	diags.Append(plan.Transcribe.As(ctx, &after, basetypes.ObjectAsOptions{})...)
	var config client.TransformConfig0
	if !after.Language.Equal(before.Language) {
		config.Language = client.SetPtr(after.Language.ValueStringPointer())
	}
	if !after.Diarize.Equal(before.Diarize) {
		config.Diarize = client.Set(after.Diarize.ValueBool())
	}
	if !after.Redact.Equal(before.Redact) {
		config.Redact = client.Set(after.Redact.ValueBool())
	}
	if !after.DetectEntities.Equal(before.DetectEntities) {
		config.DetectEntities = client.Set(after.DetectEntities.ValueBool())
	}
	if !after.Keyterms.Equal(before.Keyterms) {
		config.Keyterms = client.Set(setStrings(ctx, after.Keyterms, diags))
	}
	if !after.DubTargets.Equal(before.DubTargets) {
		config.DubTargets = client.Set(setStrings(ctx, after.DubTargets, diags))
	}
	patch.Config = client.Set(client.TransformConfig{Variant0: &config})
	return patch
}

func (r *transformResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state transformModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	raw, diags := req.Private.GetKey(ctx, "revision")
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	var revision string
	if json.Unmarshal(raw, &revision) != nil || revision == "" {
		resp.Diagnostics.AddError("Missing transform revision", "Run terraform plan to refresh the transform and terraform apply to retry.")
		return
	}
	patch := plan.patch(ctx, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if patch == (client.TransformPatch{}) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}
	patch.Revision = revision
	pid, id := state.ProjectID.ValueString(), state.ID.ValueString()
	var out client.Transform
	err := r.client.UpdateTransform(ctx, pid, id, patch, &out)
	switch {
	case client.HasCode(err, "invalid_state"):
		// A retry after a lost success response also sees a stale revision.
		// Adopt only a complete match, including fields absent from the patch.
		current := state
		if getErr := r.client.GetTransform(ctx, pid, id, &out); getErr != nil || current.load(ctx, out) != nil || !current.matches(plan) {
			resp.Diagnostics.AddError("Updating transform", "The transform changed concurrently (stale revision). Run terraform plan to review the latest state and terraform apply to retry. "+err.Error())
			return
		}
		plan = current
	case err != nil:
		addTransformError(&resp.Diagnostics, "Updating transform", err)
		return
	default:
		if err := plan.load(ctx, out); err != nil {
			resp.Diagnostics.AddError("Updating transform", "The API accepted the update, but Terraform state was left unchanged ("+err.Error()+")."+transformRecovery)
			return
		}
	}
	resp.Diagnostics.Append(plan.save(ctx, &resp.State, resp.Private.SetKey, out.Transcribe.Revision)...)
}

func (r *transformResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state transformModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.DeleteTransform(ctx, state.ProjectID.ValueString(), state.ID.ValueString()); err != nil && !client.IsNotFound(err) {
		addTransformError(&resp.Diagnostics, "Deleting transform", err)
	}
}

func (r *transformResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

// Arrays from other writers can contain duplicates. Framework set equality
// assumes unique elements, including when reconciling a stale revision.
func transformSet(values []string) types.Set {
	return stringSet(slices.Compact(slices.Sorted(slices.Values(values))))
}

func (m *transformModel) load(ctx context.Context, out client.Transform) error {
	t := out.Transcribe
	if t == nil {
		return errors.New("unsupported transform kind")
	}
	if !singlePathSegment(t.ID) || (!m.ID.IsUnknown() && !m.ID.Equal(types.StringValue(t.ID))) {
		return fmt.Errorf("missing or unexpected transform ID")
	}
	if t.Revision == "" {
		return fmt.Errorf("missing transform revision")
	}
	c := t.Config
	config, diags := types.ObjectValueFrom(ctx, m.Transcribe.AttributeTypes(ctx), transcribeModel{
		Language: optionalString(c.Language), Diarize: types.BoolValue(c.Diarize != nil && *c.Diarize),
		Redact: types.BoolValue(c.Redact != nil && *c.Redact), DetectEntities: types.BoolValue(c.DetectEntities != nil && *c.DetectEntities),
		Keyterms: transformSet(c.Keyterms), DubTargets: transformSet(c.DubTargets),
	})
	if diags.HasError() {
		return fmt.Errorf("invalid transcription settings: %s", diags[0].Detail())
	}
	m.ID = types.StringValue(t.ID)
	m.Kind = types.StringValue(out.Kind)
	m.Prefix = types.StringValue(t.Prefix)
	m.Name = types.StringValue(t.Name)
	m.Description = types.StringValue(t.Description)
	m.Trigger = types.StringValue(t.Trigger)
	m.Enabled = types.BoolValue(t.Enabled)
	m.Transcribe = config
	m.CreatedAt = types.StringValue(t.CreatedAt)
	m.UpdatedAt = types.StringValue(t.UpdatedAt)
	return nil
}

func (m transformModel) save(ctx context.Context, state *tfsdk.State, setKey func(context.Context, string, []byte) diag.Diagnostics, revision string) diag.Diagnostics {
	diags := state.Set(ctx, &m)
	if diags.HasError() {
		return diags
	}
	raw, err := json.Marshal(revision)
	if err != nil {
		diags.AddError("Encoding transform revision", err.Error())
		return diags
	}
	diags.Append(setKey(ctx, "revision", raw)...)
	return diags
}

func addTransformError(diags *diag.Diagnostics, summary string, err error) {
	var hint string
	switch {
	case client.HasCode(err, "already_exists"):
		diags.AddError(summary, "A transform already uses this prefix. Choose another prefix or import the existing transform.")
		return
	case client.HasCode(err, "payment_required"):
		hint = "Setting enabled = false skips billing checks. "
	case client.HasCode(err, "not_implemented"):
		hint = "Use an endpoint with transcription enabled. Nonempty dub_targets also require dubbing support. "
	}
	diags.AddError(summary, hint+err.Error())
}
