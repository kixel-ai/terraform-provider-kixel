package provider

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/idna"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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

var (
	_ resource.ResourceWithConfigure   = &syncTargetResource{}
	_ resource.ResourceWithImportState = &syncTargetResource{}
)

type syncTargetResource struct{ client *client.Client }
type syncTargetModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	ID        types.String `tfsdk:"id"`
	URL       types.String `tfsdk:"url"`
	Prefix    types.String `tfsdk:"prefix"`
	Label     types.String `tfsdk:"label"`
	Enabled   types.Bool   `tfsdk:"enabled"`
	Origin    types.String `tfsdk:"origin"`
	CreatedAt types.String `tfsdk:"created_at"`
	UpdatedAt types.String `tfsdk:"updated_at"`
}

func newSyncTargetResource() resource.Resource { return &syncTargetResource{} }
func (r *syncTargetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_sync_target"
}
func (r *syncTargetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Publishes a project's broadcasts to another MoQ relay.", Attributes: map[string]schema.Attribute{
		"project_id": schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{projectIDValidator{}}},
		"id":         schema.StringAttribute{MarkdownDescription: "Sync target ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"url":        schema.StringAttribute{MarkdownDescription: "The HTTPS relay URL, including its credential. Sensitive because the path may carry a credential.", Required: true, Sensitive: true, Validators: []validator.String{httpsURLValidator{sync: true}, stringvalidator.LengthBetween(1, 2000)}},
		"prefix":     schema.StringAttribute{MarkdownDescription: "Broadcast path prefix relative to the project.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{prefixValidator{}, stringvalidator.LengthAtMost(200)}},
		"label":      schema.StringAttribute{MarkdownDescription: "Human-readable label, trimmed and at most 100 characters.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), Validators: []validator.String{trimmedStringValidator{name: "label"}, stringvalidator.UTF8LengthAtMost(100)}},
		"enabled":    schema.BoolAttribute{MarkdownDescription: "Whether broadcasts are published to this target.", Optional: true, Computed: true, Default: booldefault.StaticBool(true)},
		"origin":     schema.StringAttribute{MarkdownDescription: "The URL origin returned by the API.", Computed: true},
		"created_at": schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		"updated_at": schema.StringAttribute{MarkdownDescription: "Last change, RFC 3339.", Computed: true},
	}}
}
func (r *syncTargetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}
func (r *syncTargetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan syncTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{"url": plan.URL.ValueString(), "prefix": plan.Prefix.ValueString(), "label": plan.Label.ValueString(), "enabled": plan.Enabled.ValueBool()}
	var target client.SyncTarget
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(plan.ProjectID.ValueString(), "sync", "targets"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &target}); err != nil {
		resp.Diagnostics.AddError("Creating sync target", err.Error())
		return
	}
	syncTargetState(&plan, &target)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}
func (r *syncTargetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state syncTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var target client.SyncTarget
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "sync", "targets", state.ID.ValueString()), Out: &target})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading sync target", err.Error())
		return
	}
	if state.URL.IsNull() || normalizeOrigin(state.URL.ValueString()) != normalizeOrigin(target.Origin) {
		state.URL = types.StringValue(target.Origin)
	}
	syncTargetState(&state, &target)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
func (r *syncTargetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state syncTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	patch := map[string]any{}
	if !plan.URL.Equal(state.URL) {
		patch["url"] = plan.URL.ValueString()
	}
	if !plan.Prefix.Equal(state.Prefix) {
		patch["prefix"] = plan.Prefix.ValueString()
	}
	if !plan.Label.Equal(state.Label) {
		patch["label"] = plan.Label.ValueString()
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch["enabled"] = plan.Enabled.ValueBool()
	}
	if len(patch) == 0 {
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	var target client.SyncTarget
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: projectPath(plan.ProjectID.ValueString(), "sync", "targets", plan.ID.ValueString()), Body: patch, Out: &target}); err != nil {
		resp.Diagnostics.AddError("Updating sync target", err.Error())
		return
	}
	syncTargetState(&plan, &target)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}
func (r *syncTargetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state syncTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "sync", "targets", state.ID.ValueString())})
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting sync target", err.Error())
	}
}
func (r *syncTargetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
func syncTargetState(m *syncTargetModel, t *client.SyncTarget) {
	m.ID = types.StringValue(t.ID)
	m.Origin = types.StringValue(t.Origin)
	m.Prefix = types.StringValue(t.Prefix)
	m.Label = types.StringValue(t.Label)
	m.Enabled = types.BoolValue(t.Enabled)
	m.CreatedAt = types.StringValue(t.CreatedAt)
	m.UpdatedAt = types.StringValue(t.UpdatedAt)
}
func normalizeOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return strings.TrimRight(strings.ToLower(raw), "/")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}
	port := u.Port()
	if port == "443" {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}
