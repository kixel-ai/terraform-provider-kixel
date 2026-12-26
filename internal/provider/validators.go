package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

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
	if host == "" || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home.arpa") {
		return false
	}
	return true
}

type httpsURLValidator struct{}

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

var (
	generatedProjectIDPattern                  = regexp.MustCompile(`^p[0-9a-hjkmnp-tv-z]{12}$`)
	_                         validator.String = customProjectIDValidator{}
	_                         validator.String = projectNameValidator{}
	_                         validator.String = publicPrefixValidator{}
	_                         validator.String = authEndpointURLValidator{}
)

type customProjectIDValidator struct{}

func (customProjectIDValidator) Description(context.Context) string {
	return "must be 4 to 32 lowercase letters, digits, and inner hyphens, excluding generated IDs"
}

func (v customProjectIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (customProjectIDValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	id := req.ConfigValue.ValueString()
	if len(id) < 4 || len(id) > 32 || id[0] == '-' || id[len(id)-1] == '-' {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", "Use 4 to 32 lowercase letters, digits, and hyphens with a letter or digit at both ends.")
		return
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", "Use 4 to 32 lowercase letters, digits, and hyphens with a letter or digit at both ends.")
			return
		}
	}
	if generatedProjectIDPattern.MatchString(id) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", "A project ID cannot have the shape of a generated project ID.")
		return
	}
}

type projectNameValidator struct{}

func (projectNameValidator) Description(context.Context) string {
	return "must contain 1 to 100 non-whitespace characters without leading or trailing whitespace"
}

func (v projectNameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (projectNameValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	name := req.ConfigValue.ValueString()
	if strings.TrimSpace(name) != name || strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 100 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project name", "The name must contain 1 to 100 characters and must not be blank or have leading or trailing whitespace.")
	}
}

type publicPrefixValidator struct{}

func (publicPrefixValidator) Description(context.Context) string {
	return "must be a valid public path prefix without leading or trailing slashes or legacy wildcards"
}

func (v publicPrefixValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (publicPrefixValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	prefix := req.ConfigValue.ValueString()
	if len(prefix) > 256 || strings.Contains(prefix, "*") || strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") || strings.Contains(prefix, "//") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid public access prefix", "Use a prefix of at most 256 bytes without a leading or trailing slash, empty path segments, or wildcards.")
		return
	}
	for _, r := range prefix {
		if unicode.IsControl(r) {
			resp.Diagnostics.AddAttributeError(req.Path, "Invalid public access prefix", "A public access prefix cannot contain control characters.")
			return
		}
	}
}

type authEndpointURLValidator struct{}

func (authEndpointURLValidator) Description(context.Context) string {
	return "must be an HTTPS URL on a public host name without credentials, an IP address, or a fragment"
}

func (v authEndpointURLValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (authEndpointURLValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateAuthEndpointURL(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid auth endpoint URL", err.Error())
	}
}

func validateAuthEndpointURL(raw string) error {
	invalid := "use an HTTPS URL up to 2000 characters on a public host name without credentials, an IP address, or a fragment"
	if raw == "" || len(raw) > 2000 || strings.TrimSpace(raw) != raw {
		return fmt.Errorf("%s", invalid)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%s", invalid)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if port != "" {
		parsed, portErr := strconv.ParseUint(port, 10, 16)
		if portErr != nil || parsed == 0 {
			return fmt.Errorf("%s", invalid)
		}
	}
	if !publicHostname(host) {
		return fmt.Errorf("%s", invalid)
	}
	return nil
}
