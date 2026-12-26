package provider

import (
	"context"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = &projectResource{}
	_ resource.ResourceWithImportState = &projectResource{}
)

type projectResource struct {
	client *client.Client
}

type projectModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Org       types.String `tfsdk:"org"`
	Role      types.String `tfsdk:"role"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func newProjectResource() resource.Resource { return &projectResource{} }

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A MoQ Pro project, a namespace for broadcasts with its own keys, recordings, usage, and bill.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Immutable project ID, used in API paths and relay URLs. The API generates one when omitted.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{projectIDValidator{}},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name. The API uses `Project` when omitted.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:          []validator.String{projectNameValidator{}},
			},
			"org": schema.StringAttribute{
				MarkdownDescription: "The organization that owns the project. API tokens are pinned to one organization, so this is read-only.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"role": schema.StringAttribute{
				MarkdownDescription: "The configured token owner's role on the project.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "Creation time, RFC 3339.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *projectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *projectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{}
	if !plan.ID.IsNull() && !plan.ID.IsUnknown() {
		body["id"] = plan.ID.ValueString()
	}
	if !plan.Name.IsNull() && !plan.Name.IsUnknown() {
		body["name"] = plan.Name.ValueString()
	}
	var project client.Project
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodPost, Path: "/projects", Body: body,
		IdempotencyKey: client.NewIdempotencyKey(), Out: &project,
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating project", err.Error())
		return
	}
	state := projectState(&project)
	// Keep the successful create in state before the best-effort refresh. This
	// prevents a transient post-write read failure from losing the project ID.
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	readDiags := r.read(ctx, &state)
	if readDiags.HasError() {
		resp.Diagnostics.Append(readDiags...)
		return
	}
	// A just-created project cannot safely be replaced by an empty ID if a
	// replica answered 404 during the refresh. Retain the create response.
	if state.ID.IsNull() || state.ID.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if diags := r.read(ctx, &state); diags.HasError() {
		resp.Diagnostics.Append(diags...)
		return
	}
	if state.ID.IsNull() {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *projectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior projectModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.Org.IsUnknown() {
		plan.Org = prior.Org
	}
	if plan.Role.IsUnknown() {
		plan.Role = prior.Role
	}
	if plan.CreatedAt.IsUnknown() {
		plan.CreatedAt = prior.CreatedAt
	}
	r.update(ctx, &plan, &prior, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Store the known successful write before refreshing. A read error should
	// leave the updated name and the old, valid ID in state.
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	readDiags := r.read(ctx, &plan)
	if readDiags.HasError() {
		resp.Diagnostics.Append(readDiags...)
		return
	}
	if plan.ID.IsNull() || plan.ID.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ID.ValueString())})
	if err == nil || client.IsNotFound(err) {
		return
	}
	if client.HasCode(err, "forbidden") {
		resp.Diagnostics.AddError("Deleting project requires the Owner role", "DELETE /v1/projects/{pid} requires an Owner role. Use an Organization token from Organization → API tokens, which acts as Owner, instead of a write-role Account token.")
		return
	}
	if client.HasCode(err, "invalid_state") {
		resp.Diagnostics.AddError("Project cannot be deleted", "The project is banned and the API refuses DELETE /v1/projects/{pid}.")
		return
	}
	resp.Diagnostics.AddError("Deleting project", err.Error())
}

func (r *projectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" || strings.Contains(req.ID, "/") {
		resp.Diagnostics.AddError("Invalid import ID", "A project import ID must be a non-empty project ID without '/'.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
}

func (r *projectResource) update(ctx context.Context, plan, prior *projectModel, diags *diag.Diagnostics) {
	if plan.Name.Equal(prior.Name) || plan.Name.IsUnknown() {
		return
	}
	// The API's merge-patch schema requires a string. Terraform validation keeps
	// null names out, so never send {"name":null}.
	if plan.Name.IsNull() {
		return
	}
	if err := r.client.Do(ctx, client.Request{
		Method: http.MethodPatch, Path: projectPath(plan.ID.ValueString()),
		Body: map[string]any{"name": plan.Name.ValueString()}, Out: nil,
	}); err != nil {
		diags.AddError("Updating project", err.Error())
	}
}

func (r *projectResource) read(ctx context.Context, m *projectModel) diag.Diagnostics {
	var diags diag.Diagnostics
	pid := m.ID.ValueString()
	var project client.Project
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(pid), Out: &project})
	if client.IsNotFound(err) {
		m.ID = types.StringNull()
		return diags
	}
	if err != nil {
		diags.AddError("Reading project", err.Error())
		return diags
	}
	*m = projectState(&project)
	return diags
}

func projectState(project *client.Project) projectModel {
	return projectModel{
		ID:        types.StringValue(project.ID),
		Name:      types.StringValue(project.Name),
		Org:       types.StringValue(project.Org),
		Role:      types.StringValue(project.Role),
		CreatedAt: types.StringValue(project.CreatedAt),
	}
}
