package provider

import (
	"context"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = &webhookResource{}
	_ resource.ResourceWithImportState = &webhookResource{}
)

type webhookResource struct{ client *client.Client }
type webhookModel struct {
	ProjectID               types.String `tfsdk:"project_id"`
	ID                      types.String `tfsdk:"id"`
	URL                     types.String `tfsdk:"url"`
	Events                  types.Set    `tfsdk:"events"`
	Enabled                 types.Bool   `tfsdk:"enabled"`
	Origin                  types.String `tfsdk:"origin"`
	PreviousSecretExpiresAt types.String `tfsdk:"previous_secret_expires_at"`
	Secret                  types.String `tfsdk:"secret"`
}

var webhookEvents = []string{"broadcast.started", "broadcast.ended", "recording.started", "recording.ready", "recording.failed", "recording.deleted"}

func newWebhookResource() resource.Resource { return &webhookResource{} }
func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook"
}
func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "An endpoint that receives a project's media and recording events.", Attributes: map[string]schema.Attribute{
		"project_id":                 schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{projectIDValidator{}}},
		"id":                         schema.StringAttribute{MarkdownDescription: "Webhook endpoint ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"url":                        schema.StringAttribute{MarkdownDescription: "An HTTPS URL on a public hostname. Sensitive because it may carry a credential.", Required: true, Sensitive: true, Validators: []validator.String{httpsURLValidator{}, urlLengthValidator{}}},
		"events":                     schema.SetAttribute{MarkdownDescription: "Events to deliver.", ElementType: types.StringType, Required: true, Validators: []validator.Set{eventsValidator{allowed: map[string]struct{}{webhookEvents[0]: {}, webhookEvents[1]: {}, webhookEvents[2]: {}, webhookEvents[3]: {}, webhookEvents[4]: {}, webhookEvents[5]: {}}}}},
		"enabled":                    schema.BoolAttribute{MarkdownDescription: "Whether the endpoint receives deliveries.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
		"origin":                     schema.StringAttribute{MarkdownDescription: "The URL origin returned by the API.", Computed: true},
		"previous_secret_expires_at": schema.StringAttribute{MarkdownDescription: "When a rotated previous secret stops signing.", Computed: true},
		"secret":                     schema.StringAttribute{MarkdownDescription: "The signing secret, returned only at creation.", Computed: true, Sensitive: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
	}}
}

type urlLengthValidator struct{}

func (urlLengthValidator) Description(context.Context) string { return "at most 2000 characters" }
func (urlLengthValidator) MarkdownDescription(ctx context.Context) string {
	return "At most 2000 characters."
}
func (urlLengthValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && len(req.ConfigValue.ValueString()) > 2000 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid URL", "The URL must be at most 2000 characters.")
	}
}
func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}
func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"url": plan.URL.ValueString(), "events": setStrings(ctx, plan.Events, &resp.Diagnostics), "enabled": plan.Enabled.ValueBool()}
	if resp.Diagnostics.HasError() {
		return
	}
	var hook client.Webhook
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(plan.ProjectID.ValueString(), "webhooks"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &hook}); err != nil {
		resp.Diagnostics.AddError("Creating webhook", err.Error())
		return
	}
	if hook.Secret != nil && *hook.Secret != "" {
		plan.Secret = types.StringValue(*hook.Secret)
	} else {
		plan.Secret = types.StringNull()
	}
	webhookState(&plan, &hook)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}
func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var hook client.Webhook
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "webhooks", state.ID.ValueString()), Out: &hook})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading webhook", err.Error())
		return
	}
	webhookState(&state, &hook)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	patch := map[string]any{}
	if !plan.URL.Equal(state.URL) {
		patch["url"] = plan.URL.ValueString()
	}
	if !plan.Events.Equal(state.Events) {
		patch["events"] = setStrings(ctx, plan.Events, &resp.Diagnostics)
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch["enabled"] = plan.Enabled.ValueBool()
	}
	if resp.Diagnostics.HasError() {
		return
	}
	plan.Secret = state.Secret
	if len(patch) > 0 {
		var hook client.Webhook
		if err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: projectPath(plan.ProjectID.ValueString(), "webhooks", plan.ID.ValueString()), Body: patch, Out: &hook}); err != nil {
			resp.Diagnostics.AddError("Updating webhook", err.Error())
			return
		}
		webhookState(&plan, &hook)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}
func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "webhooks", state.ID.ValueString())})
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting webhook", err.Error())
	}
}
func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
func webhookState(m *webhookModel, h *client.Webhook) {
	m.ID = types.StringValue(h.ID)
	m.URL = webhookURL(m.URL, h.Origin)
	m.Origin = types.StringValue(h.Origin)
	m.Events = stringSet(h.Events)
	m.Enabled = types.BoolValue(h.Enabled)
	if h.PreviousSecretExpiresAt == nil {
		m.PreviousSecretExpiresAt = types.StringNull()
	} else {
		m.PreviousSecretExpiresAt = types.StringValue(*h.PreviousSecretExpiresAt)
	}
}
func webhookURL(known types.String, read string) types.String {
	if withheld(known, read) {
		return known
	}
	return types.StringValue(read)
}
func withheld(full types.String, read string) bool {
	if full.IsNull() || full.IsUnknown() {
		return false
	}
	u, err := url.Parse(full.ValueString())
	r, readErr := url.Parse(read)
	return err == nil && readErr == nil && r.Path == "" && r.RawQuery == "" && r.Fragment == "" && normalizeOrigin(u.Scheme+"://"+u.Host) == normalizeOrigin(read)
}
