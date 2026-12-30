package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var _ provider.ProviderWithValidateConfig = &kixelProvider{}

type kixelProvider struct {
	version string
}

type providerModel struct {
	Token    types.String `tfsdk:"token"`
	Endpoint types.String `tfsdk:"endpoint"`
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &kixelProvider{version: version}
	}
}

func (p *kixelProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "kixel"
	resp.Version = p.version
}

func (p *kixelProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manage [Kixel](https://kixel.ai) CDN projects, API tokens, public access, session limits, auth endpoints, signing keys, stream keys, customer buckets, recording rules, webhooks, and organization billing settings through the `/v1` management API.",
		Attributes: map[string]schema.Attribute{
			"token": schema.StringAttribute{
				MarkdownDescription: "API token (`kixel_...`). Defaults to `KIXEL_TOKEN`. For CI, use an Organization token (**Organization → API tokens** in [Kixel](https://kixel.ai/project)). It outlives individual members and has the `owner` role required to delete projects. Use a Project token (**Settings → API tokens** inside a project) for one existing project without creating or deleting projects. [Personal Account tokens](https://kixel.ai/settings/tokens) depend on one member's access and cannot delete projects without the `owner` role.",
				Optional:            true,
				Sensitive:           true,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "API base URL including `/v1`. Use HTTPS. HTTP is allowed only for exact lowercase `localhost` or a loopback IP address. Defaults to the `KIXEL_ENDPOINT` environment variable, then `" + client.DefaultEndpoint + "`.",
				Optional:            true,
			},
		},
	}
}

// Resolve configuration only for omitted attributes. Unknown expressions may
// override the environment once Terraform has evaluated them.
func resolveConfig(m *providerModel) {
	if m.Endpoint.IsNull() {
		endpoint := os.Getenv("KIXEL_ENDPOINT")
		if endpoint == "" {
			endpoint = client.DefaultEndpoint
		}
		m.Endpoint = types.StringValue(endpoint)
	}
	if m.Token.IsNull() {
		if token := os.Getenv("KIXEL_TOKEN"); token != "" {
			m.Token = types.StringValue(token)
		}
	}
}

func (p *kixelProvider) ValidateConfig(ctx context.Context, req provider.ValidateConfigRequest, resp *provider.ValidateConfigResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resolveConfig(&config)
	if !config.Endpoint.IsUnknown() {
		if err := client.ValidateEndpoint(config.Endpoint.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Invalid provider endpoint", err.Error())
		}
	}
	if !config.Token.IsNull() && !config.Token.IsUnknown() {
		if err := client.ValidateToken(config.Token.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("token"), "Invalid provider token", err.Error())
		}
	}
}

func (p *kixelProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Token.IsUnknown() || config.Endpoint.IsUnknown() {
		resp.Diagnostics.AddError("Unknown provider configuration", "The kixel provider's token and endpoint must be known before planning.")
		return
	}

	resolveConfig(&config)
	token := config.Token.ValueString()
	if token == "" {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Missing API token",
			"Set token or KIXEL_TOKEN to a kixel_... token from https://kixel.ai/project. Use Organization → API tokens for CI and project deletion (owner role required), or Settings → API tokens inside one existing project.")
		return
	}

	if err := client.ValidateToken(token); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Invalid provider token", err.Error())
		return
	}

	c, err := client.New(config.Endpoint.ValueString(), token, "terraform-provider-kixel/"+p.version)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Invalid provider endpoint", err.Error())
		return
	}
	resp.DataSourceData = c
	resp.ResourceData = c
}

func (p *kixelProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		newProjectResource,
		newPublicAccessResource,
		newSessionLimitsResource,
		newAuthEndpointResource,
		newSigningKeyResource,
		newStreamKeyResource,
		newRecordingRuleResource,
		newBucketResource,
		newWebhookResource,
		newOrgBillingSettingsResource,
		newProjectTokenResource,
		newOrgTokenResource,
	}
}

func (p *kixelProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newProjectDataSource,
		newOrgDataSource,
	}
}
