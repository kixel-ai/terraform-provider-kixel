package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

type secretRotation struct {
	SecretRotationVersion        types.String `tfsdk:"secret_rotation_version"`
	SecretRotationOverlapSeconds types.Int64  `tfsdk:"secret_rotation_overlap_seconds"`
	Secret                       types.String `tfsdk:"secret"`
	PreviousSecretExpiresAt      types.String `tfsdk:"previous_secret_expires_at"`
}

func addSecretRotation(attrs map[string]schema.Attribute) {
	attrs["secret_rotation_version"] = schema.StringAttribute{
		MarkdownDescription: "On creation this sets the initial version. On an existing endpoint, set or change this value to rotate the signing secret in place. To keep the current secret, omit the version or set it to `null`. Empty strings are invalid.",
		Optional:            true,
		Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
	}
	attrs["secret_rotation_overlap_seconds"] = schema.Int64Attribute{
		MarkdownDescription: "How long to sign with both secrets on the next rotation (0 to 604800 seconds). Requires `secret_rotation_version`. Omit for the API default of 86400 seconds. Set to 0 only when changing the version after a leak. Creation and overlap-only changes to 0 fail planning. Remove the setting after cutover to restore the default for future rotations.",
		Optional:            true,
		Validators: []validator.Int64{
			int64validator.AlsoRequires(path.MatchRoot("secret_rotation_version")),
		},
	}
	attrs["secret"] = schema.StringAttribute{
		MarkdownDescription: "The signing secret returned on creation or in-place rotation. After import it remains null until you set `secret_rotation_version` to rotate it.",
		Computed:            true,
		Sensitive:           true,
		PlanModifiers:       []planmodifier.String{useStateUnlessRotating("secret_rotation_version")},
	}
	attrs["previous_secret_expires_at"] = schema.StringAttribute{
		MarkdownDescription: "When the previous secret stops signing, RFC 3339, or null if there is no overlap.",
		Computed:            true,
		PlanModifiers:       []planmodifier.String{useStateUnlessRotating("secret_rotation_version")},
	}
}

// useStateUnlessURLChanged keeps the API-derived origin stable for edits that
// do not change the endpoint URL.
type useStateUnlessURLChanged struct{}

func (useStateUnlessURLChanged) Description(context.Context) string {
	return "Keep the prior origin unless the URL changes."
}
func (m useStateUnlessURLChanged) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}
func (useStateUnlessURLChanged) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var url, priorURL types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("url"), &url)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("url"), &priorURL)...)
	if !resp.Diagnostics.HasError() && !url.IsUnknown() && !url.IsNull() && url.Equal(priorURL) {
		resp.PlanValue = req.StateValue
	}
}

func modifySecretRotationPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	p := path.Root("secret_rotation_overlap_seconds")
	var overlap, priorOverlap types.Int64
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, p, &overlap)...)
	if resp.Diagnostics.HasError() || overlap.IsUnknown() || overlap.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		if overlap.ValueInt64() == 0 {
			resp.Diagnostics.AddAttributeError(p, "Zero overlap is unsafe on creation", "A new endpoint has no prior secret. Leaving zero overlap configured can cause downtime on the next routine rotation. Omit secret_rotation_overlap_seconds or set a positive interval.")
		}
		return
	}
	var version, priorVersion types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, p, &priorOverlap)...)
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("secret_rotation_version"), &version)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("secret_rotation_version"), &priorVersion)...)
	if resp.Diagnostics.HasError() || overlap.Equal(priorOverlap) || version.IsUnknown() || !version.Equal(priorVersion) {
		return
	}
	if overlap.ValueInt64() == 0 {
		resp.Diagnostics.AddAttributeError(p, "Zero overlap requires a rotation", "Setting secret_rotation_overlap_seconds to zero alone does not rotate the signing secret. Change secret_rotation_version in the same apply.")
	} else {
		resp.Diagnostics.AddAttributeWarning(p, "Overlap changed without rotation", "The signing secret will not rotate until secret_rotation_version changes. The new overlap applies to that rotation.")
	}
}

type useStateUnlessRotating string

func (useStateUnlessRotating) Description(context.Context) string {
	return "Keep the prior value unless the secret or credentials may rotate."
}

func (m useStateUnlessRotating) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (versionAttribute useStateUnlessRotating) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var version, prior types.String
	p := path.Root(string(versionAttribute))
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, p, &version)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, p, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if version.IsUnknown() || rotationRequested(version, prior) {
		resp.PlanValue = types.StringUnknown()
	} else {
		resp.PlanValue = req.StateValue
	}
}

func rotationRequested(version, prior types.String) bool {
	return !version.IsNull() && !version.IsUnknown() && !version.Equal(prior)
}

func (plan *secretRotation) applyRotation(ctx context.Context, c *client.Client, endpoint string, prior secretRotation) error {
	if !rotationRequested(plan.SecretRotationVersion, prior.SecretRotationVersion) {
		plan.Secret = prior.Secret
		plan.PreviousSecretExpiresAt = prior.PreviousSecretExpiresAt
		return nil
	}

	var rotated client.RotatedSecret
	err := c.Do(ctx, client.Request{
		Method: http.MethodPost, Path: endpoint + "/rotate",
		Body:           client.RotateSecretInput{OverlapSeconds: plan.SecretRotationOverlapSeconds.ValueInt64Pointer()},
		IdempotencyKey: client.NewIdempotencyKey(), Out: &rotated,
	})
	if err != nil {
		return err
	}
	if rotated.Secret == "" {
		return errors.New("the rotation response omitted the new signing secret")
	}
	plan.Secret = types.StringValue(rotated.Secret)
	plan.PreviousSecretExpiresAt = optionalString(rotated.PreviousSecretExpiresAt)
	return nil
}
