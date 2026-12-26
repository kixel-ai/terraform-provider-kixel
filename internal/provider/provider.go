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
		MarkdownDescription: "Manage [MoQ Pro](https://moq.pro) CDN projects, public access, session limits, auth endpoints, signing keys, buckets, recording rules, sync targets, and webhooks through the `/v1` management API.",
		Attributes: map[string]schema.Attribute{
			"token": schema.StringAttribute{
				MarkdownDescription: "Account API token (`moqpro_...`) from [account settings](https://moq.pro/settings/tokens). Managing resources needs a `write` token; creating projects needs one with access to all projects. Defaults to the `KIXEL_TOKEN` environment variable.",
				Optional:            true,
				Sensitive:           true,
			},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "API base URL including `/v1`. Defaults to the `KIXEL_ENDPOINT` environment variable, then `" + client.DefaultEndpoint + "`.",
				Optional:            true,
			},
		},
	}
}

// Resolve defaults only for omitted attributes. Unknown expressions may
// override the environment once Terraform has evaluated them.
func (m *providerModel) defaults() {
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
	config.defaults()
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

	config.defaults()
	token := config.Token.ValueString()
	if token == "" {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Missing API token",
			"Set the provider's token or the KIXEL_TOKEN environment variable to an account API token from https://moq.pro/settings/tokens.")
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
		newRecordingRuleResource,
		newBucketResource,
		newSyncTargetResource,
		newWebhookResource,
	}
}

func (p *kixelProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		newProjectDataSource,
		newUsageDataSource,
		newRecordingsDataSource,
	}
}
