package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// trimmedStringValidator rejects values that the API would trim.
type trimmedStringValidator struct{ name string }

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
	if req.ConfigValue.ValueString() != strings.TrimSpace(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, "The value must not have leading or trailing whitespace.")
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
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", "project_id must be non-empty and must not contain '/'.")
	}
}

func publicHostname(host string) bool {
	if host == "" || !strings.Contains(host, ".") {
		return false
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home.arpa") {
		return false
	}
	return true
}

type httpsURLValidator struct{ sync bool }

func (v httpsURLValidator) Description(context.Context) string {
	return "a trimmed HTTPS URL on a public host"
}
func (v httpsURLValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v httpsURLValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	raw := req.ConfigValue.ValueString()
	if raw != strings.TrimSpace(raw) || strings.ContainsAny(raw, "\r\n\t") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid URL", "The URL must not contain leading, trailing, or control whitespace.")
		return
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid URL", "The URL must be an HTTPS URL without userinfo or a fragment.")
		return
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if !publicHostname(host) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid URL", "The URL host must be a public hostname, not an IP literal or private name.")
		return
	}
	if v.sync {
		h := host
		own := []string{"cdn.moq.pro", "cdn.moq.dev", "cdn.moq.wtf", "cdn.kixel.wtf", "cdn.kixel.ai"}
		for _, apex := range own {
			if h == apex || strings.HasSuffix(h, "."+apex) {
				resp.Diagnostics.AddAttributeError(req.Path, "Invalid sync target URL", "A sync target must use another network's relay.")
				return
			}
		}
		if strings.HasSuffix(h, ".cloudflare.mediaoverquic.com") && (u.Path == "" || strings.Trim(u.Path, "/") == "") {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid sync target URL", "A Cloudflare relay URL must include its token path.")
			return
		}
		if strings.HasSuffix(h, ".cloudflare.mediaoverquic.com") {
			draft := strings.TrimSuffix(h, ".cloudflare.mediaoverquic.com")
			if draft != "draft-18" {
				resp.Diagnostics.AddAttributeError(req.Path, "Invalid sync target URL", "The Cloudflare relay must use draft-18.")
				return
			}
		}
	}
}

type prefixValidator struct{}

func (prefixValidator) Description(context.Context) string { return "a canonical path prefix" }
func (prefixValidator) MarkdownDescription(ctx context.Context) string {
	return "A canonical path prefix without leading or trailing slash."
}
func (prefixValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	s := req.ConfigValue.ValueString()
	if strings.Trim(s, "/") != s {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid prefix", "prefix must not start or end with '/'.")
	}
}

type eventsValidator struct{ allowed map[string]struct{} }

func (v eventsValidator) Description(context.Context) string { return "supported webhook events" }
func (v eventsValidator) MarkdownDescription(ctx context.Context) string {
	return "Supported webhook events."
}
func (v eventsValidator) ValidateSet(ctx context.Context, req validator.SetRequest, resp *validator.SetResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	var vals []string
	resp.Diagnostics.Append(req.ConfigValue.ElementsAs(ctx, &vals, false)...)
	if len(vals) == 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid events", "At least one event is required.")
		return
	}
	for _, s := range vals {
		if _, ok := v.allowed[s]; !ok {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid event", fmt.Sprintf("%q is not a supported webhook event.", s))
		}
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
	if v["kty"] == "oct" {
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
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	var a, b any
	if json.Unmarshal([]byte(req.StateValue.ValueString()), &a) == nil && json.Unmarshal([]byte(req.PlanValue.ValueString()), &b) == nil {
		if deepEqualJSON(a, b) {
			resp.PlanValue = req.StateValue
		} else if !req.StateValue.IsNull() {
			resp.RequiresReplace = true
		}
	} else if !req.StateValue.IsNull() {
		resp.RequiresReplace = true
	}
}
func deepEqualJSON(a, b any) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}

var _ validator.String = publicJWKValidator{}
var _ planmodifier.String = jsonEquivalentPlanModifier{}
