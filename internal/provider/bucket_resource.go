package provider

import (
	"context"
	"fmt"
	"net/http"
	"regexp"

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
var _ resource.ResourceWithModifyPlan = &bucketResource{}

type bucketResource struct{ client *client.Client }

type bucketResourceModel struct {
	ProjectID            types.String         `tfsdk:"project_id"`
	ID                   types.String         `tfsdk:"id"`
	Endpoint             canonicalOriginValue `tfsdk:"endpoint"`
	Bucket               types.String         `tfsdk:"bucket"`
	Region               types.String         `tfsdk:"region"`
	Prefix               types.String         `tfsdk:"prefix"`
	Readable             types.Bool           `tfsdk:"readable"`
	AccessKeyID          types.String         `tfsdk:"access_key_id"`
	SecretAccessKey      types.String         `tfsdk:"secret_access_key"`
	CredentialsVersion   types.String         `tfsdk:"credentials_version"`
	CredentialsUpdatedAt types.String         `tfsdk:"credentials_updated_at"`
	CreatedAt            types.String         `tfsdk:"created_at"`
	UpdatedAt            types.String         `tfsdk:"updated_at"`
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
			"project_id": projectIDAttribute(),
			"id":         schema.StringAttribute{MarkdownDescription: "Bucket ID.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "HTTPS S3 origin on a public ASCII/punycode hostname (up to 2000 characters, without credentials, IP literal, path, query, or fragment). Changing the origin replaces the bucket. Hostname case, a trailing `/`, and the default port `:443` make no difference.",
				Required:            true,
				CustomType:          canonicalOriginType{},
				Validators:          []validator.String{trimmedURL},
				PlanModifiers:       []planmodifier.String{canonicalOriginPlanModifier{}},
			},
			"bucket": schema.StringAttribute{
				MarkdownDescription: "Bucket name (3 to 63 lowercase letters, digits, dots, and hyphens). Changing this replaces the bucket.", Required: true, PlanModifiers: replace,
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "S3 region (up to 64 letters, digits, underscores, and hyphens). Defaults to `\"\"` for the provider default. Changing this replaces the bucket.", Optional: true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace,
			},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "Object key prefix (up to 256 characters, empty or `/`-separated segments of letters, digits, `.`, `_`, `=`, and `-` ending in `/`). Defaults to `\"\"`.", Optional: true, Computed: true, Default: stringdefault.StaticString(""),
				// The API strips outer slashes, then appends one slash to nonempty prefixes.
				Validators: []validator.String{stringvalidator.RegexMatches(regexp.MustCompile(`^$|^[^/](?:.*[^/])?/$`), "must be empty or have no leading slash and exactly one trailing /")},
			},
			"readable": schema.BoolAttribute{MarkdownDescription: "Whether playback may read recordings from this bucket. Defaults to `false`. Cannot be disabled while a recording or transcription still requires read access.", Optional: true, Computed: true, Default: booldefault.StaticBool(false)},
			"access_key_id": schema.StringAttribute{
				MarkdownDescription: "S3 access key ID (1 to 256 visible ASCII characters). Set or change `credentials_version` to rotate the key pair.", Required: true, WriteOnly: true, Sensitive: true,
			},
			"secret_access_key": schema.StringAttribute{
				MarkdownDescription: "S3 secret access key (1 to 256 visible ASCII characters). Set or change `credentials_version` to rotate the key pair.", Required: true, WriteOnly: true, Sensitive: true,
			},
			"credentials_version": schema.StringAttribute{
				MarkdownDescription: "A non-secret version stored in state. Creation records the initial version. Set or change it on an existing bucket to rotate both credentials. Removing it or changing the keys alone does not rotate them. Omit it or set it to `null` when importing to keep the existing credentials. Empty strings are invalid.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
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

func (r *bucketResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state bucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Equivalent endpoint spellings and version removal cause no API writes.
	if plan.ProjectID.Equal(state.ProjectID) && plan.Endpoint.Equal(state.Endpoint) &&
		plan.Bucket.Equal(state.Bucket) && plan.Region.Equal(state.Region) &&
		plan.Prefix.Equal(state.Prefix) && plan.Readable.Equal(state.Readable) &&
		!plan.CredentialsVersion.IsUnknown() && !rotationRequested(plan.CredentialsVersion, state.CredentialsVersion) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("updated_at"), state.UpdatedAt)...)
	}
}

func (r *bucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config bucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.BucketInput{
		Endpoint: plan.Endpoint.ValueString(), Bucket: plan.Bucket.ValueString(), Region: plan.Region.ValueString(),
		Prefix: plan.Prefix.ValueString(), Readable: plan.Readable.ValueBool(),
		AccessKeyID: config.AccessKeyID.ValueString(), SecretAccessKey: config.SecretAccessKey.ValueString(),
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
	patch := client.BucketPatch{}
	if !plan.Prefix.Equal(state.Prefix) {
		patch.Prefix = client.Set(plan.Prefix.ValueString())
	}
	if !plan.Readable.Equal(state.Readable) {
		patch.Readable = client.Set(plan.Readable.ValueBool())
	}

	if patch != (client.BucketPatch{}) {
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
		err := r.client.Do(ctx, client.Request{Method: http.MethodPut, Path: path + "/credentials", Body: client.BucketCredentials{AccessKeyID: config.AccessKeyID.ValueString(), SecretAccessKey: config.SecretAccessKey.ValueString()}, Safe: true, Out: &out})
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
	m.Endpoint = canonicalOriginValue{types.StringValue(b.Endpoint)}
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
