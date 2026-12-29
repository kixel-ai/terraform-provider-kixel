package provider

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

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

var _ resource.ResourceWithConfigure = &bucketResource{}
var _ resource.ResourceWithImportState = &bucketResource{}

type bucketResource struct{ client *client.Client }

type bucketResourceModel struct {
	ProjectID            types.String `tfsdk:"project_id"`
	ID                   types.String `tfsdk:"id"`
	Endpoint             types.String `tfsdk:"endpoint"`
	Bucket               types.String `tfsdk:"bucket"`
	Region               types.String `tfsdk:"region"`
	Prefix               types.String `tfsdk:"prefix"`
	Readable             types.Bool   `tfsdk:"readable"`
	AccessKeyID          types.String `tfsdk:"access_key_id"`
	SecretAccessKey      types.String `tfsdk:"secret_access_key"`
	CredentialsVersion   types.String `tfsdk:"credentials_version"`
	CredentialsUpdatedAt types.String `tfsdk:"credentials_updated_at"`
	CreatedAt            types.String `tfsdk:"created_at"`
	UpdatedAt            types.String `tfsdk:"updated_at"`
}

func newBucketResource() resource.Resource { return &bucketResource{} }

func (r *bucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_bucket"
}

func (r *bucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A customer-owned S3-compatible bucket for HLS recordings.\n\nChanging `project_id`, `endpoint`, `bucket`, or `region` replaces the bucket. Deletion fails while any active recording rule or pending transcription references the bucket, so move recording rules first or set `lifecycle { create_before_destroy = true }`.\n\nWrite-only credentials require Terraform >= 1.11 or OpenTofu >= 1.11. Use ephemeral inputs to keep credentials out of saved plans and state. To rotate in place, supply the new pair and change `credentials_version`. If a rotation loses its response, apply the new pair again before revoking the old pair.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{MarkdownDescription: "The project's immutable ID. Changing this replaces the bucket.", Required: true, PlanModifiers: replace},
			"id":         schema.StringAttribute{MarkdownDescription: "Bucket ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "Canonical HTTPS S3 origin on a lowercase public ASCII/punycode hostname (up to 2000 characters, without credentials, IP literal, path, trailing slash, query, fragment, or default port `:443`). Changing this replaces the bucket.",
				Required:            true, PlanModifiers: replace,
				Validators: []validator.String{canonicalEndpointValidator{}},
			},
			"bucket": schema.StringAttribute{
				MarkdownDescription: "Bucket name (3 to 63 lowercase letters, digits, dots, and hyphens). Changing this replaces the bucket.", Required: true, PlanModifiers: replace,
				Validators: []validator.String{stringvalidator.LengthBetween(3, 63), stringvalidator.RegexMatches(regexp.MustCompile(`^[a-z0-9.-]+$`), "must contain only lowercase letters, digits, dots, and hyphens")},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "S3 region (up to 64 letters, digits, underscores, and hyphens). Defaults to `\"\"` for the provider default. Changing this replaces the bucket.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace,
				Validators: []validator.String{stringvalidator.LengthAtMost(64), stringvalidator.RegexMatches(regexp.MustCompile(`^[A-Za-z0-9_-]*$`), "must contain only letters, digits, underscores, and hyphens")},
			},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "Object key prefix (up to 256 characters, empty or `/`-separated segments of letters, digits, `.`, `_`, `=`, and `-` ending in `/`). Defaults to `\"\"`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{stringvalidator.LengthAtMost(256), stringvalidator.RegexMatches(regexp.MustCompile(`^(?:[A-Za-z0-9._=-]+(?:/[A-Za-z0-9._=-]+)*/)?$`), "must contain path segments made of letters, digits, dots, underscores, equals signs, and hyphens, ending in `/")},
			},
			"readable": schema.BoolAttribute{MarkdownDescription: "Whether playback may read recordings from this bucket. Defaults to `false`. Cannot be disabled while a recording or transcription still requires read access.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"access_key_id": schema.StringAttribute{
				MarkdownDescription: "S3 access key ID (1 to 256 visible ASCII characters). Set or change `credentials_version` to rotate the key pair.", Required: true, WriteOnly: true, Sensitive: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 256), stringvalidator.RegexMatches(regexp.MustCompile(`^[!-~]+$`), "must contain visible ASCII characters only")},
			},
			"secret_access_key": schema.StringAttribute{
				MarkdownDescription: "S3 secret access key (1 to 256 visible ASCII characters). Set or change `credentials_version` to rotate the key pair.", Required: true, WriteOnly: true, Sensitive: true,
				Validators: []validator.String{stringvalidator.LengthBetween(1, 256), stringvalidator.RegexMatches(regexp.MustCompile(`^[!-~]+$`), "must contain visible ASCII characters only")},
			},
			"credentials_version": schema.StringAttribute{
				MarkdownDescription: "A non-secret version stored in state. Creation records the initial version. Set or change it on an existing bucket to rotate both credentials. Removing it or changing the keys alone does not rotate them. Omit it when importing to keep the existing credentials.",
				Optional:            true,
			},
			"credentials_updated_at": schema.StringAttribute{MarkdownDescription: "When credentials were last saved, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{useStateUnlessRotating("credentials_version")}},
			"created_at":             schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"updated_at":             schema.StringAttribute{MarkdownDescription: "Last update time, RFC 3339.", Computed: true},
		},
	}
}

func (r *bucketResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *bucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config bucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := map[string]any{
		"endpoint": plan.Endpoint.ValueString(), "bucket": plan.Bucket.ValueString(), "region": plan.Region.ValueString(),
		"prefix": plan.Prefix.ValueString(), "readable": plan.Readable.ValueBool(),
		"accessKeyId": config.AccessKeyID.ValueString(), "secretAccessKey": config.SecretAccessKey.ValueString(),
	}
	var out client.Bucket
	err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(plan.ProjectID.ValueString(), "buckets"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &out})
	if err != nil {
		resp.Diagnostics.AddError("Creating bucket", err.Error())
		return
	}
	setBucketState(&plan, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *bucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state bucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out client.Bucket
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "buckets", state.ID.ValueString()), Out: &out})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading bucket", err.Error())
		return
	}
	setBucketState(&state, &out)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *bucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state bucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	path := projectPath(plan.ProjectID.ValueString(), "buckets", plan.ID.ValueString())
	patch := map[string]any{}
	if !plan.Prefix.Equal(state.Prefix) {
		patch["prefix"] = plan.Prefix.ValueString()
	}
	if !plan.Readable.Equal(state.Readable) {
		patch["readable"] = plan.Readable.ValueBool()
	}

	if len(patch) > 0 {
		var out client.Bucket
		err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: path, Body: patch, Safe: true, Out: &out})
		if err != nil {
			addBucketUpdateError(&resp.Diagnostics, "Updating bucket", err, !plan.Readable.ValueBool() && state.Readable.ValueBool())
			return
		}
		setBucketState(&state, &out)
	}

	if rotationRequested(plan.CredentialsVersion, state.CredentialsVersion) {
		// Keep a successful PATCH and the prior version if rotation fails.
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		var config bucketResourceModel
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
		if resp.Diagnostics.HasError() {
			return
		}
		var out client.Bucket
		err := r.client.Do(ctx, client.Request{Method: http.MethodPut, Path: path + "/credentials", Body: map[string]any{
			"accessKeyId": config.AccessKeyID.ValueString(), "secretAccessKey": config.SecretAccessKey.ValueString(),
		}, Safe: true, Out: &out})
		if err != nil {
			resp.Diagnostics.AddError("Rotating bucket credentials", err.Error())
			return
		}
		setBucketState(&state, &out)
	}
	state.CredentialsVersion = plan.CredentialsVersion
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *bucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state bucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "buckets", state.ID.ValueString())})
	if client.IsNotFound(err) {
		return
	}
	if err != nil {
		if client.HasCode(err, "invalid_state") {
			resp.Diagnostics.AddError("Deleting bucket", fmt.Sprintf("The bucket is still referenced by an active recording rule or pending transcription. Move or delete the rule and retry. API error: %s", err))
		} else {
			resp.Diagnostics.AddError("Deleting bucket", err.Error())
		}
	}
}

func (r *bucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

func setBucketState(m *bucketResourceModel, b *client.Bucket) {
	m.ID = types.StringValue(b.ID)
	m.Endpoint = types.StringValue(b.Endpoint)
	m.Bucket = types.StringValue(b.Bucket)
	m.Region = types.StringValue(b.Region)
	m.Prefix = types.StringValue(b.Prefix)
	m.Readable = types.BoolValue(b.Readable)
	m.CredentialsUpdatedAt = types.StringValue(b.CredentialsUpdatedAt)
	m.CreatedAt = types.StringValue(b.CreatedAt)
	m.UpdatedAt = types.StringValue(b.UpdatedAt)
}

func addBucketUpdateError(diags interface{ AddError(string, string) }, summary string, err error, disabling bool) {
	if client.HasCode(err, "invalid_state") && disabling {
		diags.AddError(summary, fmt.Sprintf("Playback cannot be disabled while an HLS recording rule is transcribing from this bucket or a recording still needs it. Disable transcription first. API error: %s", err))
		return
	}
	diags.AddError(summary, err.Error())
}

type canonicalEndpointValidator struct{}

func (canonicalEndpointValidator) Description(context.Context) string {
	return "requires a canonical HTTPS public-host origin"
}
func (canonicalEndpointValidator) MarkdownDescription(ctx context.Context) string {
	return canonicalEndpointValidator{}.Description(ctx)
}
func (canonicalEndpointValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	canonical, err := canonicalBucketEndpoint(value)
	if err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid bucket endpoint", err.Error())
		return
	}
	if value != canonical {
		resp.Diagnostics.AddAttributeError(req.Path, "Bucket endpoint must be canonical", fmt.Sprintf("Use %q. The API stores only the HTTPS origin with a lowercase host and without a trailing slash or default port.", canonical))
	}
}

func canonicalBucketEndpoint(raw string) (string, error) {
	if len(raw) > 2000 {
		return "", fmt.Errorf("must be at most 2000 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", fmt.Errorf("must be an HTTPS URL on a public host, without credentials, path, or query")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, r := range host {
		if r > 127 {
			return "", fmt.Errorf("must use an ASCII hostname, or its punycode form")
		}
	}
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home.arpa") {
		return "", fmt.Errorf("must use a public host name")
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", fmt.Errorf("must use a valid port")
		}
		if number != 443 {
			return fmt.Sprintf("https://%s:%d", host, number), nil
		}
	}
	return "https://" + host, nil
}
