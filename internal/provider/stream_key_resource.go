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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

var (
	_ resource.ResourceWithConfigure   = &streamKeyResource{}
	_ resource.ResourceWithImportState = &streamKeyResource{}
)

type streamKeyResource struct{ client *client.Client }

type streamKeyModel struct {
	ProjectID  types.String `tfsdk:"project_id"`
	ID         types.String `tfsdk:"id"`
	Path       types.String `tfsdk:"path"`
	Label      types.String `tfsdk:"label"`
	ExpiresAt  rfc3339Value `tfsdk:"expires_at"`
	Secret     types.String `tfsdk:"secret"`
	Passphrase types.String `tfsdk:"passphrase"`
	CreatedAt  types.String `tfsdk:"created_at"`
}

func newStreamKeyResource() resource.Resource { return &streamKeyResource{} }

func (r *streamKeyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_stream_key"
}

func (r *streamKeyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replace := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A static credential that publishes one broadcast path over RTMPS or SRT.\n\nChanging any argument replaces the key. Set `lifecycle { create_before_destroy = true }` to create the new key before deleting the old one, which disconnects encoders still using it. A path holds up to four keys.\n\nThe API returns `secret` and `passphrase` at creation. Refreshes never reveal them again, so both stay `null` after import.",
		Attributes: map[string]schema.Attribute{
			"project_id": projectIDAttribute(),
			"id":         schema.StringAttribute{MarkdownDescription: "Stream key ID (`mk_...`), used as the SRT `streamid`.", Computed: true, PlanModifiers: keep},
			"path": schema.StringAttribute{
				MarkdownDescription: "The exact broadcast path the key publishes, relative to the project (no leading or trailing `/`). It covers no path beneath it. Changing this replaces the key.",
				Required:            true, PlanModifiers: replace,
				// The API trims outer slashes, which would read back as drift.
				Validators: []validator.String{
					trimmedStringValidator{name: "stream key path"},
					stringvalidator.LengthAtLeast(1),
					stringvalidator.RegexMatches(regexp.MustCompile(`(?s)^$|^[^/](?:.*[^/])?$`), "must have no leading or trailing '/'"),
				},
			},
			"label": schema.StringAttribute{
				MarkdownDescription: "Display label (up to 100 characters). Defaults to `\"\"`. Changing this replaces the key.",
				Optional:            true, Computed: true, Default: stringdefault.StaticString(""), PlanModifiers: replace,
				Validators: []validator.String{trimmedStringValidator{name: "label"}},
			},
			"expires_at": schema.StringAttribute{
				MarkdownDescription: "When the key stops publishing, as an RFC 3339 timestamp with at most microsecond precision. Omit for a key that never expires. Changing the instant replaces the key, while an equivalent spelling such as `+00:00` for `Z` does not. The API eventually deletes an expired key, after which Terraform plans a new one.",
				CustomType:          rfc3339Type{},
				Optional:            true,
				PlanModifiers:       []planmodifier.String{rfc3339RequiresReplace{}},
			},
			"secret":     schema.StringAttribute{MarkdownDescription: "RTMPS stream key (`mks_...`). `null` after import.", Computed: true, Sensitive: true, PlanModifiers: keep},
			"passphrase": schema.StringAttribute{MarkdownDescription: "SRT passphrase. `null` after import.", Computed: true, Sensitive: true, PlanModifiers: keep},
			"created_at": schema.StringAttribute{MarkdownDescription: "When the key was created.", Computed: true, PlanModifiers: keep},
		},
	}
}

func (r *streamKeyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFrom(req.ProviderData, &resp.Diagnostics)
}

func (r *streamKeyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan streamKeyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pid := plan.ProjectID.ValueString()
	body := client.StreamKeyInput{Path: plan.Path.ValueString(), Label: plan.Label.ValueString(), ExpiresAt: plan.ExpiresAt.ValueStringPointer()}
	var key client.RevealedStreamKey
	if err := r.client.Do(ctx, client.Request{Method: http.MethodPost, Path: projectPath(pid, "stream-keys"), Body: body, IdempotencyKey: client.NewIdempotencyKey(), Out: &key}); err != nil {
		resp.Diagnostics.AddError("Creating stream key", err.Error())
		return
	}
	if key.Secret == "" || key.Passphrase == "" {
		const missing = "The API response omitted the stream key's secret or passphrase. "
		if key.ID == "" {
			resp.Diagnostics.AddError("Creating stream key", missing+"The response also omitted the stream key ID. Check the project's stream keys and remove the new key manually.")
			return
		}
		err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(pid, "stream-keys", key.ID)})
		if err != nil && !client.IsNotFound(err) {
			resp.Diagnostics.AddError("Creating stream key", missing+fmt.Sprintf("Cleanup failed for stream key %q. Delete it manually before retrying. API error: %s", key.ID, err))
			return
		}
		resp.Diagnostics.AddError("Creating stream key", missing+"The new stream key has been removed. Retry creation.")
		return
	}
	plan.Secret = types.StringValue(key.Secret)
	plan.Passphrase = types.StringValue(key.Passphrase)
	streamKeyState(&plan, &client.StreamKey{ID: key.ID, Path: key.Path, Label: key.Label, ExpiresAt: key.ExpiresAt, CreatedAt: key.CreatedAt})
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Read never calls the audited reveal endpoint, so the secrets stay as created.
func (r *streamKeyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state streamKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var key client.StreamKey
	err := r.client.Do(ctx, client.Request{Method: http.MethodGet, Path: projectPath(state.ProjectID.ValueString(), "stream-keys", state.ID.ValueString()), Out: &key})
	if client.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Reading stream key", err.Error())
		return
	}
	streamKeyState(&state, &key)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is unreachable because every argument requires replacement.
func (r *streamKeyResource) Update(_ context.Context, _ resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.AddError("Stream key replacement required", "Stream keys cannot be updated in place. Report this provider bug.")
}

func (r *streamKeyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state streamKeyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(state.ProjectID.ValueString(), "stream-keys", state.ID.ValueString())})
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Deleting stream key", err.Error())
	}
}

func (r *streamKeyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := importParts(req.ID, "project_id", "stream_key_id")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}

func streamKeyState(m *streamKeyModel, k *client.StreamKey) {
	m.ID = types.StringValue(k.ID)
	m.Path = types.StringValue(k.Path)
	m.Label = types.StringValue(k.Label)
	m.ExpiresAt = rfc3339Value{optionalString(k.ExpiresAt)}
	m.CreatedAt = types.StringValue(k.CreatedAt)
}
