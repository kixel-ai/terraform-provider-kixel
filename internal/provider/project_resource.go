package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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
	CreatedAt types.String `tfsdk:"created_at"`
}

func newProjectResource() resource.Resource { return &projectResource{} }

func (r *projectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (r *projectResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A project namespace for broadcasts with its own keys, buckets, recording rules, and webhooks.\n\nDeleting a project requires the `owner` role (use an Organization token rather than a write-role Account token) and fails if the project is banned.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Immutable project ID used in API paths and relay URLs (4 to 32 lowercase letters, digits, and inner hyphens; cannot match the generated ID format). The API generates one when omitted. Changing this replaces the project.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{projectIDValidator{}},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Display name (1 to 100 characters, non-blank, no leading or trailing whitespace). The API sets `Project` on creation when omitted.",
				Optional:            true,
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Validators:          []validator.String{trimmedStringValidator{name: "project name"}, stringvalidator.LengthAtLeast(1)},
			},
			"org": schema.StringAttribute{
				MarkdownDescription: "The organization that owns the project. API tokens are pinned to one organization, so this is read-only.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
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
	body := client.ProjectInput{}
	if !plan.ID.IsUnknown() {
		body.ID = plan.ID.ValueStringPointer()
	}
	if !plan.Name.IsUnknown() {
		body.Name = plan.Name.ValueStringPointer()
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
	// The create response is the authoritative post-write state. Avoid a
	// follow-up read that could fail after the project was committed and taint a
	// healthy resource.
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
	if plan.Name.IsNull() || plan.Name.IsUnknown() || plan.Name.Equal(prior.Name) {
		resp.Diagnostics.Append(resp.State.Set(ctx, &prior)...)
		return
	}
	var project client.Project
	if err := r.client.Do(ctx, client.Request{
		Method: http.MethodPatch, Path: projectPath(plan.ID.ValueString()),
		Body: client.ProjectPatch{Name: client.Set(plan.Name.ValueString())}, Safe: true, Out: &project,
	}); err != nil {
		resp.Diagnostics.AddError("Updating project", err.Error())
		return
	}
	state := projectState(&project)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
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
		resp.Diagnostics.AddError("Project deletion forbidden", fmt.Sprintf("Deleting a project requires the Owner role and the write:projects grant. An Organization token acts as Owner. API error: %s", err))
		return
	}
	if client.HasCode(err, "invalid_state") {
		resp.Diagnostics.AddError("Project cannot be deleted", fmt.Sprintf("The project is banned and the API refuses DELETE /v1/projects/{pid}. API error: %s", err))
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
		CreatedAt: types.StringValue(project.CreatedAt),
	}
}
