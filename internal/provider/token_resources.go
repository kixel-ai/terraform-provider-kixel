package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = &tokenResource{}
	_ resource.ResourceWithImportState = &tokenResource{}
)

type tokenResource struct {
	client *client.Client
	org    bool
}

type tokenModel struct {
	ID        types.String `tfsdk:"id"`
	Name      types.String `tfsdk:"name"`
	Read      types.Set    `tfsdk:"read"`
	Write     types.Set    `tfsdk:"write"`
	ExpiresAt rfc3339Value `tfsdk:"expires_at"`
	Org       types.String `tfsdk:"org"`
	Token     types.String `tfsdk:"token"`
	CreatedAt types.String `tfsdk:"created_at"`
}

// Only the scope attribute differs. Give the framework the exact tagged struct
// for each schema while sharing the token lifecycle and state mapping.
func (r *tokenResource) model() (model any, scope *types.String, token *tokenModel) {
	if r.org {
		var m struct {
			OrgID types.String `tfsdk:"org_id"`
			tokenModel
		}
		return &m, &m.OrgID, &m.tokenModel
	}
	var m struct {
		ProjectID types.String `tfsdk:"project_id"`
		tokenModel
	}
	return &m, &m.ProjectID, &m.tokenModel
}

func newProjectTokenResource() resource.Resource { return &tokenResource{} }
func newOrgTokenResource() resource.Resource     { return &tokenResource{org: true} }

func (r *tokenResource) scope() string {
	if r.org {
		return "org"
	}
	return "project"
}

func (r *tokenResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.scope() + "_token"
}

func (r *tokenResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	scope := projectIDAttribute()
	description := "An API token for one project. To create it, use an Organization token with both `write:projects` and `write:orgs/<org_id>/tokens`."
	patterns := "Use project-relative paths such as `keys` or `webhooks`."
	var validators []validator.Set
	if r.org {
		scope = schema.StringAttribute{
			MarkdownDescription: "The organization's immutable ID. Changing this replaces the token.",
			Required:            true, Validators: []validator.String{orgIDValidator}, PlanModifiers: replace,
		}
		description = "An organization-owned API token for automation. Use an Organization token with `write:orgs/<org_id>/tokens` and all the grants you delegate."
		patterns = "Use paths relative to `/v1`, such as `projects` or `orgs/<org_id>/tokens`. Spell out the organization ID because the API rewrites `orgs/*`."
		validators = []validator.Set{setvalidator.ValueStringsAre(orgPermissionValidator{})}
	}
	permission := func(access string) schema.SetAttribute {
		return schema.SetAttribute{
			MarkdownDescription: "Subtrees the token may " + access + ". " + patterns + " Defaults to `[]`.",
			ElementType:         types.StringType, Optional: true, Computed: true,
			Default: setdefault.StaticValue(stringSet(nil)), Validators: validators,
			PlanModifiers: []planmodifier.Set{setplanmodifier.RequiresReplace()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: description + " Supply at least one reachable grant in `read` or `write`. The API checks the grants when you apply.\n\nEvery argument change replaces the token. Set `lifecycle { create_before_destroy = true }` to issue the replacement before revoking the old token. Switch callers before revocation. Protect Terraform state because it contains the bearer secret.",
		Attributes: map[string]schema.Attribute{
			r.scope() + "_id": scope,
			"name": schema.StringAttribute{
				MarkdownDescription: "A non-empty name with no leading or trailing whitespace.",
				Required:            true, PlanModifiers: replace,
				Validators: []validator.String{trimmedStringValidator{name: "token name"}, stringvalidator.LengthAtLeast(1)},
			},
			"read":  permission("read"),
			"write": permission("read and write"),
			"expires_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 expiration time with at most microsecond precision. Omit for no expiry. A token must expire no later than its parent. Equivalent spellings of the same instant do not replace the token.",
				CustomType:          rfc3339Type{}, Optional: true, PlanModifiers: []planmodifier.String{rfc3339RequiresReplace{}},
			},
			"id":         schema.StringAttribute{MarkdownDescription: "Token ID used for import and revocation.", Computed: true, PlanModifiers: keep},
			"org":        schema.StringAttribute{MarkdownDescription: "ID of the organization that owns the token.", Computed: true, PlanModifiers: keep},
			"token":      schema.StringAttribute{MarkdownDescription: "Bearer secret (`kixel_...`), returned only on creation. Remains `null` after import until replacement.", Computed: true, Sensitive: true, PlanModifiers: keep},
			"created_at": schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: keep},
		},
	}
}

type orgPermissionValidator struct{}

func (orgPermissionValidator) Description(context.Context) string {
	return "organization permission paths must name the organization explicitly"
}
func (v orgPermissionValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (orgPermissionValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	pattern := req.ConfigValue.ValueString()
	if pattern == "orgs/*" || strings.HasPrefix(pattern, "orgs/*/") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid organization permission", "The API replaces orgs/* with the organization ID, which would cause repeated replacement. Use orgs/${org_id}/... with the explicit organization ID.")
	}
}

func (r *tokenResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *tokenResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	model, scope, plan := r.model()
	resp.Diagnostics.Append(req.Plan.Get(ctx, model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	grants := client.ProjectTokenInputPermissions{
		Read:  setStrings(ctx, plan.Read, &resp.Diagnostics),
		Write: setStrings(ctx, plan.Write, &resp.Diagnostics),
	}
	if resp.Diagnostics.HasError() {
		return
	}
	var token client.CreatedApiToken
	var err error
	if r.org {
		body := client.OrgTokenInput{Name: plan.Name.ValueString(), ExpiresAt: plan.ExpiresAt.ValueStringPointer(), Permissions: client.OrgTokenInputPermissions(grants)}
		err = r.client.CreateOrgToken(ctx, scope.ValueString(), body, &token)
	} else {
		body := client.ProjectTokenInput{Name: plan.Name.ValueString(), ExpiresAt: plan.ExpiresAt.ValueStringPointer(), Permissions: grants}
		err = r.client.CreateProjectToken(ctx, scope.ValueString(), body, &token)
	}
	if err != nil {
		detail := err.Error()
		if client.HasCode(err, "forbidden") {
			grant := "write:projects and write:orgs/<org_id>/tokens"
			if r.org {
				grant = "write:orgs/" + scope.ValueString() + "/tokens and the grants being delegated"
			}
			detail += "\nUse an Owner-role Organization token with " + grant + ". The new token cannot outlive its parent."
		}
		resp.Diagnostics.AddError("Creating "+r.scope()+" token", detail)
		return
	}
	if token.ID == "" {
		resp.Diagnostics.AddError("Creating API token", "The API omitted the token ID. Check the "+r.scope()+" tokens and revoke the new token manually before retrying.")
		return
	}
	if token.Secret == "" {
		const missing = "The API omitted the one-time token secret. "
		if err := r.revoke(ctx, scope.ValueString(), token.ID); err != nil {
			resp.Diagnostics.AddError("Creating API token", missing+fmt.Sprintf("Cleanup failed for token %q. Revoke it manually before retrying. API error: %s", token.ID, err))
			return
		}
		resp.Diagnostics.AddError("Creating API token", missing+"The new token has been revoked. Retry creation.")
		return
	}
	plan.Token = types.StringValue(token.Secret)
	plan.refresh(client.ApiToken{
		ID: token.ID, Name: token.Name, Org: token.Org, CreatedAt: token.CreatedAt,
		ExpiresAt: token.ExpiresAt, Permissions: client.ApiTokenPermissions(token.Permissions),
	})
	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

// GET never returns the secret. Keep it as issued, or null after import.
func (m *tokenModel) refresh(token client.ApiToken) {
	m.ID = types.StringValue(token.ID)
	m.Name = types.StringValue(token.Name)
	m.Org = types.StringValue(token.Org)
	m.Read = stringSet(token.Permissions.Read)
	m.Write = stringSet(token.Permissions.Write)
	m.ExpiresAt = rfc3339Value{optionalString(token.ExpiresAt)}
	m.CreatedAt = types.StringValue(token.CreatedAt)
}

func (r *tokenResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	model, scope, state := r.model()
	resp.Diagnostics.Append(req.State.Get(ctx, model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	get := r.client.GetProjectToken
	if r.org {
		get = r.client.GetOrgToken
	}
	var token client.ApiToken
	err := get(ctx, scope.ValueString(), state.ID.ValueString(), &token)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading "+r.scope()+" token", err.Error())
		return
	}
	state.refresh(token)
	resp.Diagnostics.Append(resp.State.Set(ctx, model)...)
}

func (r *tokenResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("API token replacement required", "API tokens cannot be updated in place. Report this provider bug.")
}

func (r *tokenResource) revoke(ctx context.Context, scope, id string) error {
	revoke := r.client.RevokeProjectToken
	if r.org {
		revoke = r.client.RevokeOrgToken
	}
	err := revoke(ctx, scope, id)
	if client.IsNotFound(err) {
		return nil
	}
	return err
}

func (r *tokenResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	model, scope, state := r.model()
	resp.Diagnostics.Append(req.State.Get(ctx, model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.revoke(ctx, scope.ValueString(), state.ID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Revoking "+r.scope()+" token", err.Error())
	}
}

func (r *tokenResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	scope := r.scope() + "_id"
	parts, err := importParts(req.ID, scope, "token_id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(scope), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
