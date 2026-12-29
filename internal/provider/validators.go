package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// trimmedStringValidator rejects values that the API would trim.
type trimmedStringValidator struct {
	name string
	url  bool
}

var trimmedURL = trimmedStringValidator{name: "URL", url: true}

func (v trimmedStringValidator) Description(context.Context) string {
	return v.name + " must already be trimmed"
}
func (v trimmedStringValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v trimmedStringValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if value != strings.TrimSpace(value) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, "The value must not have leading or trailing whitespace.")
	} else if v.url && strings.ContainsAny(value, "\t\r\n") {
		// The API's URL parser silently removes these even inside a URL.
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid URL", "The URL must not contain tabs or newlines.")
	}
}

type projectIDValidator struct{}

func (projectIDValidator) Description(context.Context) string {
	return "a non-empty project ID without slash"
}
func (projectIDValidator) MarkdownDescription(ctx context.Context) string {
	return "A non-empty project ID without slash."
}
func (projectIDValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	s := req.ConfigValue.ValueString()
	if s == "" || strings.Contains(s, "/") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", "The project ID must be non-empty and must not contain '/'.")
	}
}

type publicJWKValidator struct{}

func (publicJWKValidator) Description(context.Context) string {
	return "a public JWK JSON object or base64url encoded JWK"
}
func (publicJWKValidator) MarkdownDescription(ctx context.Context) string {
	return "A public JWK JSON object or base64url encoded JWK without private or symmetric secret parameters."
}
func (publicJWKValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := parsePublicJWK(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid public key", err.Error())
	}
}
func parsePublicJWK(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "{") {
		b, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			return nil, fmt.Errorf("public_key must be JWK JSON or base64url JSON")
		}
		raw = string(b)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, fmt.Errorf("public_key is not valid JSON: %w", err)
	}
	if v == nil {
		return nil, fmt.Errorf("public_key must be a JWK object")
	}
	kty, ok := v["kty"].(string)
	if !ok || kty == "" {
		return nil, fmt.Errorf("public_key must contain a non-empty JWK kty")
	}
	if kty == "oct" {
		return nil, fmt.Errorf("public_key must not be a symmetric oct key")
	}
	for _, key := range []string{"d", "k", "p", "q", "dp", "dq", "qi", "oth"} {
		if _, ok := v[key]; ok {
			return nil, fmt.Errorf("public_key contains private parameter %q", key)
		}
	}
	return v, nil
}

// jsonEquivalentPlanModifier preserves state formatting when JSON semantics are unchanged.
type jsonEquivalentPlanModifier struct{}

func (jsonEquivalentPlanModifier) Description(context.Context) string {
	return "avoids replacement for equivalent JSON formatting"
}
func (jsonEquivalentPlanModifier) MarkdownDescription(ctx context.Context) string {
	return "Avoids replacement for equivalent JSON formatting."
}
func (jsonEquivalentPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() {
		return
	}
	if req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		resp.RequiresReplace = true
		return
	}
	state, stateErr := parsePublicJWK(req.StateValue.ValueString())
	plan, planErr := parsePublicJWK(req.PlanValue.ValueString())
	if stateErr == nil && planErr == nil && deepEqualJSON(state, plan) {
		resp.PlanValue = req.StateValue
		return
	}
	resp.RequiresReplace = true
}
func deepEqualJSON(a, b any) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

var _ validator.String = publicJWKValidator{}
var _ planmodifier.String = jsonEquivalentPlanModifier{}
