package provider

import (
	"context"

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
			"id":         schema.StringAttribute{MarkdownDescription: "The project's immutable ID.", Required: true, Validators: []validator.String{projectIDValidator}},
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
	var project client.Project
	if err := d.client.GetProject(ctx, m.ID.ValueString(), &project); err != nil {
		resp.Diagnostics.AddError("Reading project", err.Error())
		return
	}
	m.Name = types.StringValue(project.Name)
	m.Org = types.StringValue(project.Org)
	m.CreatedAt = types.StringValue(project.CreatedAt)
	m.Role = types.StringValue(project.Role)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}

// kixel_org

type orgDataSource struct{ client *client.Client }

type orgDataModel struct {
	ID        types.String `tfsdk:"id"`
	Slug      types.String `tfsdk:"slug"`
	Name      types.String `tfsdk:"name"`
	Kind      types.String `tfsdk:"kind"`
	Role      types.String `tfsdk:"role"`
	CreatedAt types.String `tfsdk:"created_at"`
}

func newOrgDataSource() datasource.DataSource { return &orgDataSource{} }

func (d *orgDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_org"
}

func (d *orgDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads organization metadata the provider token can reach.",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{MarkdownDescription: "The organization's immutable ID.", Required: true, Validators: []validator.String{orgIDValidator}},
			"slug":       schema.StringAttribute{MarkdownDescription: "The organization's URL slug.", Computed: true},
			"name":       schema.StringAttribute{MarkdownDescription: "The organization's display name.", Computed: true},
			"kind":       schema.StringAttribute{MarkdownDescription: "The organization kind, such as `personal` or `team`.", Computed: true},
			"role":       schema.StringAttribute{MarkdownDescription: "The provider token's role in the organization.", Computed: true},
			"created_at": schema.StringAttribute{MarkdownDescription: "When the organization was created, RFC 3339.", Computed: true},
		},
	}
}

func (d *orgDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	d.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (d *orgDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var m orgDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var org client.Org
	if err := d.client.GetOrg(ctx, m.ID.ValueString(), &org); err != nil {
		resp.Diagnostics.AddError("Reading organization", err.Error())
		return
	}
	m.Slug = types.StringValue(org.Slug)
	m.Name = types.StringValue(org.Name)
	m.Kind = types.StringValue(org.Kind)
	m.Role = types.StringValue(org.Role)
	m.CreatedAt = types.StringValue(org.CreatedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
}
