package provider

import (
	"context"
	"errors"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/path"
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
		MarkdownDescription: "On creation this sets the initial version. On an existing endpoint, set or change this value to rotate the signing secret in place. Removing it does not rotate the secret.",
		Optional:            true,
	}
	attrs["secret_rotation_overlap_seconds"] = schema.Int64Attribute{
		MarkdownDescription: "How long to sign with both secrets on the next rotation (0 to 604800 seconds). Requires `secret_rotation_version`. Omit for the API default of 86400 seconds, or set to 0 for immediate cutover after a leak. Changing only the overlap does not rotate the secret.",
		Optional:            true,
		Validators: []validator.Int64{
			int64validator.Between(0, 604_800),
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
