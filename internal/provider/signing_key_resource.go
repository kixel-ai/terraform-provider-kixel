package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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

var (
	_ resource.ResourceWithConfigure   = &signingKeyResource{}
	_ resource.ResourceWithImportState = &signingKeyResource{}
	_ resource.ResourceWithModifyPlan  = &signingKeyResource{}
)

type signingKeyResource struct{ client *client.Client }

type signingKeyModel struct {
	ProjectID  types.String `tfsdk:"project_id"`
	ID         types.String `tfsdk:"id"`
	Algorithm  types.String `tfsdk:"algorithm"`
	PublicKey  types.String `tfsdk:"public_key"`
	PublicJWK  types.String `tfsdk:"public_jwk"`
	Label      types.String `tfsdk:"label"`
	KeyType    types.String `tfsdk:"key_type"`
	Enabled    types.Bool   `tfsdk:"enabled"`
	PrivateKey types.String `tfsdk:"private_key"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

func newSigningKeyResource() resource.Resource { return &signingKeyResource{} }
func (r *signingKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_signing_key"
}

func (r *signingKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A key that signs the media tokens publishers and viewers present to the relay.\n\nGenerate a key with `algorithm`, or register your own asymmetric key with `public_key` and sign tokens yourself. Changing `algorithm` or replacing a configured `public_key` replaces the key and invalidates tokens it signed. To rotate without downtime, add a second `kixel_signing_key` resource, switch signers, wait for existing tokens to expire, then remove the old key. The managed Dashboard previews signing key cannot be deleted.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"id": schema.StringAttribute{
				MarkdownDescription: "Key ID, the `kid` in tokens it signs.", Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"algorithm": schema.StringAttribute{
				MarkdownDescription: "Algorithm for a generated key: `ES256`, `ES384`, or `HS256`. Exactly one of `algorithm` and `public_key` is required. Changing this replaces the key.",
				Optional:            true, Computed: true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("public_key"))},
			},
			"public_key": schema.StringAttribute{
				MarkdownDescription: "Public key to register as a JWK JSON object or base64url-encoded JWK (private parameters and symmetric keys are refused). Exactly one of `algorithm` and `public_key` is required. Switching from a generated key replaces it. After import, only a JWK matching the existing asymmetric key can be adopted in place. Once set in state, changing to a different JWK or removing `public_key` replaces the key, while semantically equivalent JSON or base64url formatting avoids replacement.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{jsonEquivalentPlanModifier{}},
				Validators:          []validator.String{publicJWKValidator{}, stringvalidator.ExactlyOneOf(path.MatchRoot("algorithm"))},
			},
			"public_jwk": schema.StringAttribute{
				MarkdownDescription: "The public JWK returned by the API. The server may add a `kid` and canonicalize fields.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"label": schema.StringAttribute{
				MarkdownDescription: "Human-readable label (trimmed, at most 100 characters). Defaults to `\"\"`.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString(""),
				Validators: []validator.String{trimmedStringValidator{name: "label"}},
			},
			"key_type": schema.StringAttribute{MarkdownDescription: "`symmetric` or `asymmetric`.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the relay accepts tokens signed by this key. Defaults to `true`. Disabling a signing key permanently deletes all stream keys created by its media tokens, even if re-enabled later.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"private_key": schema.StringAttribute{
				MarkdownDescription: "The generated private key as a serialized JWK. Null when registering `public_key` or after importing an asymmetric key; symmetric keys remain readable after import.",
				Computed:            true, Sensitive: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{MarkdownDescription: "Creation time, RFC 3339.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
		},
	}
}

func (r *signingKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *signingKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state signingKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.PublicKey.IsNull() && !plan.PublicKey.IsNull() && !state.canAdopt(plan.PublicKey) {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("public_key"))
	}
}

// Only imported asymmetric keys lack both a configured public key and a
// generated private key. Switching away from a generated key always replaces it.
func (state signingKeyModel) canAdopt(publicKey types.String) bool {
	return state.PublicKey.IsNull() && state.PrivateKey.IsNull() && state.KeyType.ValueString() == "asymmetric" &&
		!publicKey.IsUnknown() && !state.PublicJWK.IsNull() && !state.PublicJWK.IsUnknown() &&
		equivalentPublicJWK(publicKey.ValueString(), state.PublicJWK.ValueString())
}

func (r *signingKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan signingKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid := plan.ProjectID.ValueString()
	var body any
	path := projectPath(pid, "keys")
	if !plan.PublicKey.IsNull() {
		path += "/import"
		body = client.ImportInput{PublicKey: plan.PublicKey.ValueString(), Label: plan.Label.ValueString()}
	} else {
		body = client.KeyInput{Algorithm: plan.Algorithm.ValueString(), Label: plan.Label.ValueString()}
	}
	var key client.Key
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: path, Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &key}); err != nil {
		resp.Diagnostics.AddError("Creating signing key", err.Error())
		return
	}
	if plan.PublicKey.IsNull() && (key.PrivateKey == nil || *key.PrivateKey == "") {
		detail := fmt.Sprintf("The API returned an empty private key for generated signing key %q.", key.ID)
		if key.ID == "" {
			detail += " The API also omitted the key ID, so cleanup was impossible."
		} else if err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(pid, "keys", key.ID)}); err != nil && !client.IsNotFound(err) {
			detail += fmt.Sprintf(" Cleanup failed. Delete the key manually. API error: %v", err)
		} else {
			detail += " The key was deleted."
		}
		resp.Diagnostics.AddError("Creating signing key", detail)
		return
	}
	plan.PrivateKey = types.StringNull()
	if key.PrivateKey != nil && *key.PrivateKey != "" {
		plan.PrivateKey = types.StringValue(*key.PrivateKey)
	}
	disable := !plan.Enabled.ValueBool()
	keyState(&plan, &key)
	if disable {
		// Keys are always created enabled. Record this one before disabling it.
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		resp.Diagnostics.Append(r.updateKey(ctx, &plan, client.KeyPatch{Enabled: client.Set(false)})...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *signingKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state signingKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid, kid := state.ProjectID.ValueString(), state.ID.ValueString()
	var key client.Key
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(pid, "keys", kid), Out: &key})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading signing key", err.Error())
		return
	}
	keyState(&state, &key)
	if state.PrivateKey.IsNull() && state.KeyType.ValueString() == "symmetric" {
		secret, err := r.secret(ctx, pid, kid)
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		if err != nil {
			resp.Diagnostics.AddError("Reading signing key secret", err.Error())
			return
		}
		state.PrivateKey = types.StringValue(secret)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *signingKeyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state signingKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.PublicKey.Equal(state.PublicKey) && !state.canAdopt(plan.PublicKey) {
		resp.Diagnostics.AddAttributeError(path.Root("public_key"), "Signing key replacement required", "The public key cannot be changed in place. Re-plan to replace the signing key.")
		return
	}
	patch := client.KeyPatch{}
	if !plan.Label.Equal(state.Label) {
		patch.Label = client.Set(plan.Label.ValueString())
	}
	if !plan.Enabled.Equal(state.Enabled) {
		patch.Enabled = client.Set(plan.Enabled.ValueBool())
	}
	if patch != (client.KeyPatch{}) {
		resp.Diagnostics.Append(r.updateKey(ctx, &plan, patch)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	if plan.PrivateKey.IsNull() {
		plan.PrivateKey = state.PrivateKey
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *signingKeyResource) updateKey(ctx context.Context, m *signingKeyModel, patch client.KeyPatch) diag.Diagnostics {
	var diags diag.Diagnostics
	var key client.Key
	err := r.client.Do(ctx, client.Request{Method: http.MethodPatch, Path: projectPath(m.ProjectID.ValueString(), "keys", m.ID.ValueString()), Body: patch, Safe: true, Out: &key})
	if err != nil {
		diags.AddError("Updating signing key", err.Error())
		return diags
	}
	keyState(m, &key)
	return diags
}

func (r *signingKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state signingKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "keys", state.ID.ValueString())})
	if err == nil || client.IsNotFound(err) {
		return
	}
	if client.HasCode(err, "invalid_state") {
		resp.Diagnostics.AddError("Deleting managed signing key", fmt.Sprintf("The Dashboard previews signing key cannot be deleted. Disable it or rotate it instead. API error: %s", err))
		return
	}
	resp.Diagnostics.AddError("Deleting signing key", err.Error())
}

func (r *signingKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("private_key"), types.StringNull())...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("public_key"), types.StringNull())...)
}

func (r *signingKeyResource) secret(ctx context.Context, pid, kid string) (string, error) {
	var private client.PrivateKey
	err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(pid, "keys", kid, "private"), Safe: true, Out: &private})
	return private.PrivateKey, err
}

func keyState(m *signingKeyModel, key *client.Key) {
	m.ID = types.StringValue(key.ID)
	m.Algorithm = types.StringValue(key.Algorithm)
	m.Label = types.StringValue(key.Label)
	m.Enabled = types.BoolValue(key.RevokedAt == nil)
	m.CreatedAt = types.StringValue(key.CreatedAt)
	if key.Algorithm == "HS256" {
		m.KeyType = types.StringValue("symmetric")
	} else {
		m.KeyType = types.StringValue("asymmetric")
	}
	if len(key.PublicKey) > 0 && string(key.PublicKey) != "null" {
		m.PublicJWK = types.StringValue(string(key.PublicKey))
		var jwk struct {
			KTY string `json:"kty"`
		}
		if json.Unmarshal(key.PublicKey, &jwk) == nil && jwk.KTY == "oct" {
			m.KeyType = types.StringValue("symmetric")
		}
	} else {
		m.PublicJWK = types.StringNull()
	}
	if m.PublicKey.IsUnknown() {
		m.PublicKey = types.StringNull()
	}
}
