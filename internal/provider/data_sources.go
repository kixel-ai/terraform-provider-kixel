package provider

import (
	"context"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// kixel_project

type projectDataSource struct {
	client *client.Client
}

type projectDataModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Org       types.String `tfsdk:"org"`
	Role      types.String `tfsdk:"role"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func newProjectDataSource() datasource.DataSource {
	return &projectDataSource{}
}

func (d *projectDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_project"
}

func (d *projectDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads a project the token can reach.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true, Validators: []validator.String{projectIDValidator{}}},
			"name":       schema.StringAttribute{MarkdownDescription: "Display name.", Computed: true},
			"org":        schema.StringAttribute{MarkdownDescription: "The organization that owns the project.", Computed: true},
			"role":       schema.StringAttribute{MarkdownDescription: "The token owner's role on the project.", Computed: true},
			"created_at": schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true},
		},
	}
}

func (d *projectDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *projectDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m projectDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid := m.ID.ValueString()
	var project client.Project
	if err := d.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(pid), Out: &project}); err != nil {
		resp.Diagnostics.AddError("Reading project", err.Error())
		return
	}
	m.Name = types.StringValue(project.Name)
	m.Org = types.StringValue(project.Org)
	m.CreatedAt = types.StringValue(project.CreatedAt)
	m.Role = types.StringValue(project.Role)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
