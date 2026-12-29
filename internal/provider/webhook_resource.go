package provider

import (
	"context"
	"fmt"
	"net/http"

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
	_ resource.ResourceWithModifyPlan  = &webhookResource{}
)

type webhookResource struct{ client *client.Client }
type webhookModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	ID        types.String `tfsdk:"id"`
	URL       types.String `tfsdk:"url"`
	Events    types.Set    `tfsdk:"events"`
	Enabled   types.Bool   `tfsdk:"enabled"`
	Origin    types.String `tfsdk:"origin"`
	secretRotation
}

func newWebhookResource() resource.Resource { return &webhookResource{} }
func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webhook"
}
func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "An HTTPS endpoint that receives a project's media and recording events.", Attributes: map[string]schema.Attribute{
		"project_id": projectIDAttribute(),
		"id":         schema.StringAttribute{MarkdownDescription: "Webhook endpoint ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"url":        schema.StringAttribute{MarkdownDescription: "HTTPS URL on a public hostname (up to 2000 characters, without userinfo, IP literal, private host, or fragment). Sensitive because it may carry a credential.", Required: true, Sensitive: true, Validators: []validator.String{trimmedURL}},
		"events":     schema.SetAttribute{MarkdownDescription: "Events to deliver, one or more of `broadcast.started`, `broadcast.ended`, `recording.started`, `recording.ready`, `recording.failed`, or `recording.deleted`.", ElementType: types.StringType, Required: true},
		"enabled":    schema.BoolAttribute{MarkdownDescription: "Whether the endpoint receives deliveries. Defaults to `true`. Repeated failures disable it, and the next apply re-enables it while this remains `true`.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
		"origin":     schema.StringAttribute{MarkdownDescription: "The URL origin returned by the API.", Computed: true, PlanModifiers: []planmodifier.String{useStateUnlessURLChanged{}}},
	}}
	addSecretRotation(resp.Schema.Attributes)
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *webhookResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	modifySecretRotationPlan(ctx, req, resp)
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan webhookModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.WebhookInput{URL: plan.URL.ValueString(), Events: setStrings(ctx, plan.Events, &resp.Diagnostics), Enabled: plan.Enabled.ValueBool()}
	if resp.Diagnostics.HasError() {
		return
	}
	var hook client.Webhook
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(plan.ProjectID.ValueString(), "webhooks"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &hook}); err != nil {
		resp.Diagnostics.AddError("Creating webhook", err.Error())
		return
	}
	if hook.Secret == nil || *hook.Secret == "" {
		const missing = "The API response omitted the one-time webhook secret. "
		if hook.ID == "" {
			resp.Diagnostics.AddError("Creating webhook", missing+"The response also omitted the webhook ID. Check the project's webhooks and remove the new endpoint manually.")
			return
		}
		err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(plan.ProjectID.ValueString(), "webhooks", hook.ID)})
		if err != nil && !client.IsNotFound(err) {
			resp.Diagnostics.AddError("Creating webhook", missing+fmt.Sprintf("Cleanup failed for webhook %q. Delete it manually before retrying. API error: %s", hook.ID, err))
			return
		}
		resp.Diagnostics.AddError("Creating webhook", missing+"The new webhook has been removed. Retry creation.")
		return
	}
	plan.Secret = types.StringValue(*hook.Secret)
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
	patch := client.WebhookPatch{}
	if !plan.URL.Equal(state.URL) {
		patch.URL = client.Set(plan.URL.ValueString())
	}
	if !plan.Events.Equal(state.Events) {
		patch.Events = client.Set(setStrings(ctx, plan.Events, &resp.Diagnostics))
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch.Enabled = client.Set(plan.Enabled.ValueBool())
	}
	if resp.Diagnostics.HasError() {
		return
	}
	endpoint := projectPath(plan.ProjectID.ValueString(), "webhooks", plan.ID.ValueString())
	plan.Origin = state.Origin
	if patch != (client.WebhookPatch{}) {
		var hook client.Webhook
		if err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: endpoint, Body: patch, Safe: true, Out: &hook}); err != nil {
			resp.Diagnostics.AddError("Updating webhook", err.Error())
			return
		}
		webhookState(&plan, &hook)
		// A failed rotation must leave the successful patch and old version in state.
		partial := plan
		partial.secretRotation = state.secretRotation
		resp.Diagnostics.Append(resp.State.Set(ctx, &partial)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if err := plan.applyRotation(ctx, r.client, endpoint, state.secretRotation); err != nil {
		resp.Diagnostics.AddError("Rotating webhook secret", err.Error())
		return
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
	m.URL = withheldURL(m.URL, h.Origin)
	m.Origin = types.StringValue(h.Origin)
	m.Events = stringSet(h.Events)
	m.Enabled = types.BoolValue(h.Enabled)
	m.PreviousSecretExpiresAt = optionalString(h.PreviousSecretExpiresAt)
}
