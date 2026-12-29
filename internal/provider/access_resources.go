package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// kixel_public_access

type publicAccessResource struct{ client *client.Client }

type publicAccessModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	Publish   types.Set    `tfsdk:"publish"`
	Subscribe types.Set    `tfsdk:"subscribe"`
}

var (
	_ resource.ResourceWithConfigure   = &publicAccessResource{}
	_ resource.ResourceWithImportState = &publicAccessResource{}
)

func newPublicAccessResource() resource.Resource { return &publicAccessResource{} }

func (r *publicAccessResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_public_access"
}

func (r *publicAccessResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	prefixes := func(description string) schema.SetAttribute {
		return schema.SetAttribute{
			MarkdownDescription: description,
			ElementType:         types.StringType,
			Optional:            true,
			Computed:            true,
			Default:             setdefault.StaticValue(stringSet(nil)),
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Anonymous publish and subscribe access for a project. Each prefix covers itself and its subtree. This is a per-project singleton; destroying it clears all public access prefixes.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"publish":    prefixes("Prefixes anyone may publish to (at most 20; each up to 256 bytes without leading/trailing `/`, empty segments, `*` wildcards, or control characters). Defaults to `[]`."),
			"subscribe":  prefixes("Prefixes anyone may subscribe to (at most 20; each up to 256 bytes without leading/trailing `/`, empty segments, `*` wildcards, or control characters). Defaults to `[]`."),
		},
	}
}

func (r *publicAccessResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *publicAccessResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan publicAccessModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var access client.PublicAccess
	body := publicAccessBody(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodPut, Path: projectPath(plan.ProjectID.ValueString(), "public-access"),
		Body: body, Safe: true, Out: &access,
	})
	if err != nil {
		resp.Diagnostics.AddError("Setting public access", err.Error())
		return
	}
	publicAccessState(&plan, &access)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *publicAccessResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state publicAccessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var access client.PublicAccess
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "public-access"), Safe: true, Out: &access,
	})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading public access", err.Error())
		return
	}
	publicAccessState(&state, &access)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *publicAccessResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan publicAccessModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var access client.PublicAccess
	body := publicAccessBody(ctx, &plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodPut, Path: projectPath(plan.ProjectID.ValueString(), "public-access"),
		Body: body, Safe: true, Out: &access,
	})
	if err != nil {
		resp.Diagnostics.AddError("Updating public access", err.Error())
		return
	}
	publicAccessState(&plan, &access)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *publicAccessResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state publicAccessModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodPut, Path: projectPath(state.ProjectID.ValueString(), "public-access"),
		Body: client.PublicAccess{Publish: []string{}, Subscribe: []string{}}, Safe: true,
	})
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Clearing public access", err.Error())
	}
}

func (r *publicAccessResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" || strings.Contains(req.ID, "/") {
		resp.Diagnostics.AddError("Invalid import ID", "A public access import ID must be a non-empty project ID without '/'.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), req.ID)...)
}

func publicAccessBody(ctx context.Context, m *publicAccessModel, diags *diag.Diagnostics) client.PublicAccess {
	return client.PublicAccess{
		Publish:   setStrings(ctx, m.Publish, diags),
		Subscribe: setStrings(ctx, m.Subscribe, diags),
	}
}

func publicAccessState(m *publicAccessModel, access *client.PublicAccess) {
	m.Publish = stringSet(access.Publish)
	m.Subscribe = stringSet(access.Subscribe)
}

// kixel_session_limits

type sessionLimitsResource struct{ client *client.Client }

type sessionLimitsModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	Token     types.Int64  `tfsdk:"token"`
	Remote    types.Int64  `tfsdk:"remote"`
}

var (
	_ resource.ResourceWithConfigure   = &sessionLimitsResource{}
	_ resource.ResourceWithImportState = &sessionLimitsResource{}
)

func newSessionLimitsResource() resource.Resource { return &sessionLimitsResource{} }

func (r *sessionLimitsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_session_limits"
}

func (r *sessionLimitsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	limit := func(description string) schema.Int64Attribute {
		return schema.Int64Attribute{MarkdownDescription: description, Optional: true}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Per-project limits on live sessions held by one token or one remote address. Null is unlimited. This is a per-project singleton; destroying it resets both limits to unlimited.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"token":      limit("Maximum live sessions one media token may hold on each relay (1 to 1,000,000), or null for unlimited."),
			"remote":     limit("Maximum live sessions one remote address may hold on each relay (1 to 1,000,000), or null for unlimited."),
		},
	}
}

func (r *sessionLimitsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *sessionLimitsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sessionLimitsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	limits, err := r.write(ctx, &plan, nil)
	if err != nil {
		resp.Diagnostics.AddError("Setting session limits", err.Error())
		return
	}
	sessionLimitsState(&plan, limits)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *sessionLimitsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sessionLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var limits client.SessionLimits
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "limits"), Out: &limits})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading session limits", err.Error())
		return
	}
	sessionLimitsState(&state, &limits)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *sessionLimitsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior sessionLimitsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	limits, err := r.write(ctx, &plan, &prior)
	if err != nil {
		resp.Diagnostics.AddError("Updating session limits", err.Error())
		return
	}
	if limits != nil {
		sessionLimitsState(&plan, limits)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *sessionLimitsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state sessionLimitsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: projectPath(state.ProjectID.ValueString(), "limits"), Body: map[string]any{"token": nil, "remote": nil}, Safe: true})
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Resetting session limits", err.Error())
	}
}

func (r *sessionLimitsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" || strings.Contains(req.ID, "/") {
		resp.Diagnostics.AddError("Invalid import ID", "A session limits import ID must be a non-empty project ID without '/'.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), req.ID)...)
}

func (r *sessionLimitsResource) write(ctx context.Context, plan, prior *sessionLimitsModel) (*client.SessionLimits, error) {
	body := map[string]any{}
	add := func(name string, value types.Int64, old types.Int64) {
		if prior == nil {
			if value.IsUnknown() {
				return
			}
			if value.IsNull() {
				body[name] = nil
			} else {
				body[name] = value.ValueInt64()
			}
			return
		}
		if value.Equal(old) || value.IsUnknown() {
			return
		}
		if value.IsNull() {
			body[name] = nil
		} else {
			body[name] = value.ValueInt64()
		}
	}
	if prior == nil {
		add("token", plan.Token, types.Int64Null())
		add("remote", plan.Remote, types.Int64Null())
	} else {
		add("token", plan.Token, prior.Token)
		add("remote", plan.Remote, prior.Remote)
	}
	if len(body) == 0 {
		var limits client.SessionLimits
		if err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(plan.ProjectID.ValueString(), "limits"), Out: &limits}); err != nil {
			return nil, err
		}
		return &limits, nil
	}
	var limits client.SessionLimits
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: projectPath(plan.ProjectID.ValueString(), "limits"), Body: body, Out: &limits}); err != nil {
		return nil, err
	}
	return &limits, nil
}

func sessionLimitsState(m *sessionLimitsModel, limits *client.SessionLimits) {
	if limits.Token == nil {
		m.Token = types.Int64Null()
	} else {
		m.Token = types.Int64Value(*limits.Token)
	}
	if limits.Remote == nil {
		m.Remote = types.Int64Null()
	} else {
		m.Remote = types.Int64Value(*limits.Remote)
	}
}

// kixel_auth_endpoint

const authEndpointDefaultTimeoutMs int64 = 5000

type authEndpointResource struct{ client *client.Client }

type authEndpointModel struct {
	ProjectID types.String `tfsdk:"project_id"`
	URL       types.String `tfsdk:"url"`
	TimeoutMs types.Int64  `tfsdk:"timeout_ms"`
	Origin    types.String `tfsdk:"origin"`
	secretRotation
}

var (
	_ resource.ResourceWithConfigure   = &authEndpointResource{}
	_ resource.ResourceWithImportState = &authEndpointResource{}
	_ resource.ResourceWithModifyPlan  = &authEndpointResource{}
)

func newAuthEndpointResource() resource.Resource { return &authEndpointResource{} }

func (r *authEndpointResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_auth_endpoint"
}

func (r *authEndpointResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "The HTTPS endpoint that authorizes tokenless sessions for a project.\n\nCreation checks for an existing endpoint before writing. Import an existing endpoint with `terraform import kixel_auth_endpoint.<name> <project_id>`. Avoid concurrent writes during creation. Never use `create_before_destroy` on this per-project singleton.\n\nChange `secret_rotation_version` to rotate in place with dual Standard Webhooks signatures. For immediate cutover after a leak, set `secret_rotation_overlap_seconds = 0` in the same apply. Setting zero on creation or without changing the version fails planning.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"url": schema.StringAttribute{
				MarkdownDescription: "HTTPS URL on a public hostname (up to 2000 characters, without userinfo, IP literal, private host, or fragment). Sensitive because its path or query may carry a credential.",
				Required:            true,
				Sensitive:           true,
				Validators:          []validator.String{trimmedURL},
			},
			"timeout_ms": schema.Int64Attribute{
				MarkdownDescription: "How long an edge waits for the endpoint, in milliseconds (100 to 10000). Defaults to `5000`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(authEndpointDefaultTimeoutMs),
			},
			"origin": schema.StringAttribute{MarkdownDescription: "The normalized URL origin returned by the API.", Computed: true, PlanModifiers: []planmodifier.String{useStateUnlessURLChanged{}}},
		},
	}
	addSecretRotation(resp.Schema.Attributes)
}

func (r *authEndpointResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *authEndpointResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	modifySecretRotationPlan(ctx, req, resp)
}

func (r *authEndpointResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan authEndpointModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	endpointPath := projectPath(plan.ProjectID.ValueString(), "auth", "endpoint")
	// Only an explicit null origin confirms absence. An omitted field must
	// not authorize an upsert of a potentially live endpoint.
	existing := client.AuthEndpoint{Origin: new(string)}
	if err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: endpointPath, Safe: true, Out: &existing}); err != nil {
		resp.Diagnostics.AddError("Checking existing auth endpoint", err.Error())
		return
	}
	if existing.Origin != nil {
		if *existing.Origin == "" {
			resp.Diagnostics.AddError("Checking existing auth endpoint", "The API returned no valid origin or explicit null. Refusing to overwrite a potentially live endpoint.")
			return
		}
		resp.Diagnostics.AddError("Auth endpoint already exists", fmt.Sprintf("The project already has an auth endpoint at %q. To manage it, run terraform import kixel_auth_endpoint.<name> %s.", *existing.Origin, plan.ProjectID.ValueString()))
		return
	}
	var endpoint client.AuthEndpoint
	err := r.client.Do(ctx, client.Request{
		Method: http.MethodPut, Path: endpointPath,
		Body: authEndpointBody(&plan), IdempotencyKey: client.NewIdempotencyKey(), Out: &endpoint,
	})
	if err != nil {
		resp.Diagnostics.AddError("Creating auth endpoint", err.Error())
		return
	}
	if endpoint.Secret == "" {
		resp.Diagnostics.AddError("Creating auth endpoint", "The API response omitted the one-time auth endpoint secret. Refusing to record an unusable endpoint in state.")
		return
	}
	authEndpointState(&plan, &endpoint)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *authEndpointResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state authEndpointModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var endpoint client.AuthEndpoint
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "auth", "endpoint"), Safe: true, Out: &endpoint})
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Reading auth endpoint", err.Error())
		return
	}
	if endpoint.Origin == nil {
		resp.State.RemoveResource(ctx)
		return
	}
	authEndpointState(&state, &endpoint)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *authEndpointResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior authEndpointModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	endpointPath := projectPath(plan.ProjectID.ValueString(), "auth", "endpoint")
	plan.Origin = prior.Origin
	if !plan.URL.Equal(prior.URL) || !plan.TimeoutMs.Equal(prior.TimeoutMs) {
		var endpoint client.AuthEndpoint
		err := r.client.Do(ctx, client.Request{
			Method: http.MethodPut, Path: endpointPath,
			Body: authEndpointBody(&plan), IdempotencyKey: client.NewIdempotencyKey(), Out: &endpoint,
		})
		if err != nil {
			resp.Diagnostics.AddError("Updating auth endpoint", err.Error())
			return
		}
		authEndpointState(&plan, &endpoint)
		// A PUT after an out-of-band deletion recreates the singleton.
		// Keep its one-time secret even if the following rotation fails.
		if endpoint.Secret != "" {
			prior.Secret = plan.Secret
			prior.PreviousSecretExpiresAt = plan.PreviousSecretExpiresAt
		}
		partial := plan
		partial.secretRotation = prior.secretRotation
		resp.Diagnostics.Append(resp.State.Set(ctx, &partial)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if endpoint.Secret != "" && !rotationRequested(plan.SecretRotationVersion, prior.SecretRotationVersion) {
			resp.Diagnostics.AddError("Auth endpoint was recreated", "The endpoint disappeared after planning. Terraform saved its new signing secret. Run apply again to update dependent resources and deploy the new secret to your receiver.")
			return
		}
	}
	if err := plan.applyRotation(ctx, r.client, endpointPath, prior.secretRotation); err != nil {
		resp.Diagnostics.AddError("Rotating auth endpoint secret", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *authEndpointResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state authEndpointModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "auth", "endpoint")})
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting auth endpoint", err.Error())
	}
}

func (r *authEndpointResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" || strings.Contains(req.ID, "/") {
		resp.Diagnostics.AddError("Invalid import ID", "An auth endpoint import ID must be a non-empty project ID without '/'.")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), req.ID)...)
}

func authEndpointBody(m *authEndpointModel) map[string]any {
	body := map[string]any{"url": m.URL.ValueString()}
	if m.TimeoutMs.IsNull() {
		body["timeoutMs"] = nil
	} else if !m.TimeoutMs.IsUnknown() {
		body["timeoutMs"] = m.TimeoutMs.ValueInt64()
	}
	return body
}

func authEndpointState(m *authEndpointModel, endpoint *client.AuthEndpoint) {
	if endpoint.Origin != nil {
		m.URL = withheldURL(m.URL, *endpoint.Origin)
		m.Origin = types.StringValue(*endpoint.Origin)
	} else {
		m.Origin = types.StringNull()
	}
	if endpoint.TimeoutMs == nil {
		m.TimeoutMs = types.Int64Value(authEndpointDefaultTimeoutMs)
	} else {
		m.TimeoutMs = types.Int64Value(*endpoint.TimeoutMs)
	}
	m.PreviousSecretExpiresAt = optionalString(endpoint.PreviousSecretExpiresAt)
	if endpoint.Secret != "" {
		m.Secret = types.StringValue(endpoint.Secret)
	}
}
