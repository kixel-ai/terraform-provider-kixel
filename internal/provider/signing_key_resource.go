package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/objectvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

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
	Custody    types.String `tfsdk:"custody"`
	Scope      types.Object `tfsdk:"scope"`
	CanSign    types.Bool   `tfsdk:"can_sign"`
	PublicKey  types.String `tfsdk:"public_key"`
	PublicJWK  types.String `tfsdk:"public_jwk"`
	Label      types.String `tfsdk:"label"`
	KeyType    types.String `tfsdk:"key_type"`
	Enabled    types.Bool   `tfsdk:"enabled"`
	PrivateKey types.String `tfsdk:"private_key"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

type signingKeyScopeModel struct {
	Publish   types.Set `tfsdk:"publish"`
	Subscribe types.Set `tfsdk:"subscribe"`
}

func newSigningKeyResource() resource.Resource { return &signingKeyResource{} }
func (r *signingKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_signing_key"
}

func (r *signingKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A key that signs the media tokens publishers and viewers present to the relay.\n\nGenerate a key with `algorithm`, `custody`, and optional `scope`, or register your own asymmetric key with `public_key` and sign tokens yourself. Changing `algorithm`, `custody`, or what `scope` grants, or replacing a configured `public_key`, replaces the key and invalidates tokens it signed. To rotate without downtime, add a second `kixel_signing_key` resource, switch signers, wait for existing tokens to expire, then remove the old key. The managed Dashboard previews signing key cannot be deleted.",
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
				Validators:    []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("public_key")), stringvalidator.AlsoRequires(path.MatchRoot("custody"))},
			},
			"custody": schema.StringAttribute{MarkdownDescription: "Private-key custody for generated keys. `api` keeps the private key on Kixel and `client` returns it once for local signing. Changing this replaces the key.", Optional: true, PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}, Validators: []validator.String{stringvalidator.AlsoRequires(path.MatchRoot("algorithm")), stringvalidator.ConflictsWith(path.MatchRoot("public_key"))}},
			"scope": schema.SingleNestedAttribute{MarkdownDescription: "Optional project-relative publish and subscribe prefixes for generated keys. Changing what it grants replaces the key, while an equivalent edit, such as removing `live/cam` beside `live`, does not.", Optional: true, PlanModifiers: []planmodifier.Object{signingKeyScopeRequiresReplace{}}, Validators: []validator.Object{objectvalidator.ConflictsWith(path.MatchRoot("public_key"))}, Attributes: map[string]schema.Attribute{
				"publish":   schema.SetAttribute{MarkdownDescription: "Prefixes the key may publish to. An empty string covers the whole project. An omitted direction grants nothing.", ElementType: types.StringType, Optional: true, Computed: true, Default: setdefault.StaticValue(stringSet(nil))},
				"subscribe": schema.SetAttribute{MarkdownDescription: "Prefixes the key may subscribe to. An empty string covers the whole project. An omitted direction grants nothing.", ElementType: types.StringType, Optional: true, Computed: true, Default: setdefault.StaticValue(stringSet(nil))},
			}},
			"public_key": schema.StringAttribute{
				MarkdownDescription: "Public key to register as a JWK JSON object or base64url-encoded JWK (private parameters and symmetric keys are refused). Exactly one of `algorithm` and `public_key` is required. Switching from a generated key replaces it. After import, only a JWK matching the existing asymmetric key and its `scope` can be adopted in place. Once set in state, changing to a different JWK or removing `public_key` replaces the key, while equivalent JSON, base64url, or `scope` spelling avoids replacement.",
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
			"can_sign": schema.BoolAttribute{MarkdownDescription: "Whether the key can sign tokens.", Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}},
			"key_type": schema.StringAttribute{MarkdownDescription: "`symmetric` or `asymmetric`.", Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the relay accepts tokens signed by this key. Defaults to `true`. Disabling a signing key permanently deletes all stream keys created by its media tokens, even if re-enabled later.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"private_key": schema.StringAttribute{
				MarkdownDescription: "The generated private key as a serialized JWK. Populated once on creation when `custody = \"client\"`. Null for `custody = \"api\"`, `public_key` imports, and after `terraform import`.",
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
	return state.PublicKey.IsNull() && state.Custody.IsNull() && state.PrivateKey.IsNull() && !state.CanSign.ValueBool() && state.KeyType.ValueString() == "asymmetric" &&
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
	var key client.SigningKey
	var err error
	if plan.PublicKey.IsNull() {
		body := client.KeyInput{Algorithm: plan.Algorithm.ValueString(), Custody: plan.Custody.ValueString(), Label: plan.Label.ValueStringPointer()}
		if !plan.Scope.IsNull() && !plan.Scope.IsUnknown() {
			var scope signingKeyScopeModel
			resp.Diagnostics.Append(plan.Scope.As(ctx, &scope, basetypes.ObjectAsOptions{})...)
			if resp.Diagnostics.HasError() {
				return
			}
			body.Scope = &client.KeyScope{Publish: setStrings(ctx, scope.Publish, &resp.Diagnostics), Subscribe: setStrings(ctx, scope.Subscribe, &resp.Diagnostics)}
			if resp.Diagnostics.HasError() {
				return
			}
		}
		err = r.client.CreateKey(ctx, pid, body, &key)
	} else {
		body := client.ImportInput{Jwk: strings.TrimSpace(plan.PublicKey.ValueString()), Label: plan.Label.ValueStringPointer()}
		err = r.client.ImportKey(ctx, pid, body, &key)
	}
	if err != nil {
		resp.Diagnostics.AddError("Creating signing key", err.Error())
		return
	}
	if key.ID == "" {
		resp.Diagnostics.AddError("Creating signing key", "The API omitted the new key's ID, so it cannot be managed or cleaned up. Find and delete the key manually.")
		return
	}
	if plan.PublicKey.IsNull() && plan.Custody.ValueString() == "client" && (key.PrivateKey == nil || *key.PrivateKey == "") {
		detail := fmt.Sprintf("The API returned an empty private key for generated signing key %q.", key.ID)
		if err := r.client.DeleteKey(ctx, pid, key.ID); err != nil && !client.IsNotFound(err) {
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
		if resp.Diagnostics.HasError() {
			return
		}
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
	var key client.SigningKey
	err := r.client.GetKey(ctx, pid, kid, &key)
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading signing key", err.Error())
		return
	}
	keyState(&state, &key)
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
	if plan.PrivateKey.IsNull() && plan.PublicKey.IsNull() && !state.Custody.IsNull() {
		plan.PrivateKey = state.PrivateKey
	}
	if plan.CanSign.IsUnknown() {
		plan.CanSign = state.CanSign
	}
	if plan.Scope.IsUnknown() {
		plan.Scope = state.Scope
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *signingKeyResource) updateKey(ctx context.Context, m *signingKeyModel, patch client.KeyPatch) diag.Diagnostics {
	var diags diag.Diagnostics
	var key client.SigningKey
	err := r.client.UpdateKey(ctx, m.ProjectID.ValueString(), m.ID.ValueString(), patch, &key)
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
	err := r.client.DeleteKey(ctx, state.ProjectID.ValueString(), state.ID.ValueString())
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

func keyState(m *signingKeyModel, key *client.SigningKey) {
	apiCustody := key.CanSign || key.Managed
	if m.Custody.IsNull() && m.PublicKey.IsNull() && apiCustody {
		m.Custody = types.StringValue("api")
	} else if !m.Custody.IsNull() && ((m.Custody.ValueString() == "api" && !apiCustody) || (m.Custody.ValueString() == "client" && apiCustody)) {
		m.Custody = types.StringValue(map[bool]string{true: "api", false: "client"}[apiCustody])
	}
	m.ID = types.StringValue(key.ID)
	m.Algorithm = types.StringValue(key.Algorithm)
	m.Label = types.StringValue(key.Label)
	m.Enabled = types.BoolValue(key.Enabled)
	m.CanSign = types.BoolValue(key.CanSign)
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
	if m.Custody.IsNull() {
		m.Scope = signingKeyScopeNull()
	} else if len(key.PublicKey) > 0 {
		var jwk struct {
			Scope *struct {
				Publish   []string `json:"publish"`
				Put       []string `json:"put"`
				Subscribe []string `json:"subscribe"`
				Get       []string `json:"get"`
			} `json:"scope"`
		}
		decoded := signingKeyScopeNull()
		if json.Unmarshal(key.PublicKey, &jwk) == nil && jwk.Scope != nil {
			publish, subscribe := jwk.Scope.Publish, jwk.Scope.Subscribe
			if len(publish) == 0 {
				publish = jwk.Scope.Put
			}
			if len(subscribe) == 0 {
				subscribe = jwk.Scope.Get
			}
			if len(publish)+len(subscribe) > 0 {
				decoded = signingKeyScopeValue(normalizeSigningScope(publish), normalizeSigningScope(subscribe))
			}
		}
		if !signingKeyScopeEqual(m.Scope, decoded) {
			m.Scope = decoded
		}
	} else {
		m.Scope = signingKeyScopeNull()
	}
}

func signingKeyScopeType() map[string]attr.Type {
	return map[string]attr.Type{"publish": types.SetType{ElemType: types.StringType}, "subscribe": types.SetType{ElemType: types.StringType}}
}
func signingKeyScopeNull() types.Object { return types.ObjectNull(signingKeyScopeType()) }
func signingKeyScopeValue(publish, subscribe []string) types.Object {
	return types.ObjectValueMust(signingKeyScopeType(), map[string]attr.Value{"publish": stringSet(publish), "subscribe": stringSet(subscribe)})
}
func signingKeyScopeEqual(a, b types.Object) bool {
	if a.IsNull() || b.IsNull() || a.IsUnknown() || b.IsUnknown() {
		return a.Equal(b)
	}
	for _, name := range []string{"publish", "subscribe"} {
		as, aok := a.Attributes()[name].(types.Set)
		bs, bok := b.Attributes()[name].(types.Set)
		if !aok || !bok || !slices.Equal(normalizeSigningScope(scopeStrings(as)), normalizeSigningScope(scopeStrings(bs))) {
			return false
		}
	}
	return true
}

// signingKeyScopeRequiresReplace keeps the state's spelling of an unchanged
// grant and replaces the key for any other change.
type signingKeyScopeRequiresReplace struct{}

func (signingKeyScopeRequiresReplace) Description(context.Context) string {
	return "replaces the key when its scope grants something else, not when it is respelled"
}
func (m signingKeyScopeRequiresReplace) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}
func (signingKeyScopeRequiresReplace) PlanModifyObject(_ context.Context, req planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	if signingKeyScopeKnown(req.StateValue) && signingKeyScopeKnown(req.PlanValue) && signingKeyScopeEqual(req.StateValue, req.PlanValue) {
		resp.PlanValue = req.StateValue
		return
	}
	resp.RequiresReplace = true
}

// signingKeyScopeKnown reports whether every prefix is known and not null. Such a
// set or element would otherwise read as no prefixes or as the whole project.
func signingKeyScopeKnown(scope types.Object) bool {
	if scope.IsUnknown() {
		return false
	}
	for _, value := range scope.Attributes() {
		set, ok := value.(types.Set)
		if !ok || set.IsUnknown() || slices.ContainsFunc(set.Elements(), func(v attr.Value) bool { return v.IsUnknown() || v.IsNull() }) {
			return false
		}
	}
	return true
}

func scopeStrings(set types.Set) []string {
	values := set.Elements()
	out := make([]string, 0, len(values))
	for _, value := range values {
		if stringValue, ok := value.(types.String); ok {
			out = append(out, stringValue.ValueString())
		}
	}
	return out
}

// stripSubtree reads a subtree pattern as the prefix it names, as the API does:
// "live/**" is "live" and "**" is the whole project. It returns any other
// wildcard unchanged, because the API refuses it.
func stripSubtree(value string) string {
	if value == "**" {
		return ""
	}
	if head, ok := strings.CutSuffix(value, "/**"); ok && head != "" && !strings.Contains(head, "*") {
		return head
	}
	return value
}

// normalizeSigningScope returns the sorted minimal prefixes granting the same paths.
func normalizeSigningScope(values []string) []string {
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		normalized = append(normalized, stripSubtree(value))
	}
	slices.Sort(normalized)
	var out []string
	for _, value := range normalized {
		covered := false
		for _, prior := range out {
			if prior == "" || value == prior || strings.HasPrefix(value, prior+"/") {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, value)
		}
	}
	return out
}
