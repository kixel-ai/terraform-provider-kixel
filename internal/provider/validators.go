package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"unicode"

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

// idValidator rejects IDs that would change the shape of a request path.
type idValidator struct{ name string }

var (
	projectIDValidator = idValidator{name: "project ID"}
	orgIDValidator     = idValidator{name: "organization ID"}
)

// singlePathSegment reports whether s survives as exactly one request path
// segment. Servers and proxies resolve "." and ".." to a parent resource.
func singlePathSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.Contains(s, "/")
}

func (v idValidator) Description(context.Context) string {
	return "a non-empty " + v.name + " without '/', other than '.' or '..'"
}
func (v idValidator) MarkdownDescription(context.Context) string {
	return "A non-empty " + v.name + " without `/`, other than `.` or `..`."
}
func (v idValidator) requirement() string {
	return "The " + v.name + " must be non-empty, must not contain '/', and must not be '.' or '..'."
}
func (v idValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !singlePathSegment(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, v.requirement())
	}
}

// canonicalEmailValidator rejects addresses that the API would rewrite by
// lowercasing them or converting the domain to punycode (moq.pro's
// account::normalize, undocumented in the OpenAPI schema). The API decides
// whether the address is valid.
type canonicalEmailValidator struct{}

func (canonicalEmailValidator) Description(context.Context) string {
	return "email address must be lowercase with an ASCII domain"
}
func (v canonicalEmailValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (canonicalEmailValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	if value != strings.ToLower(value) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid email address", "The email address must be lowercase because the API stores it that way. Use lower(...) to convert it.")
	}
	at := strings.LastIndex(value, "@")
	if at < 0 {
		return
	}
	if domain := value[at+1:]; strings.ContainsFunc(domain, func(r rune) bool { return r > unicode.MaxASCII }) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid email address", "The email domain must be in ASCII (punycode) form, such as xn--bcher-kva.example, because the API stores it that way.")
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
	if name, ok := duplicateMember(raw); ok {
		return nil, fmt.Errorf("public_key repeats the parameter %q", name)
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

// duplicateMember returns a name the valid JSON object repeats at its top level.
// Parsers disagree on which value wins, so another could read a different key.
func duplicateMember(object string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(object))
	if _, err := dec.Token(); err != nil {
		return "", false
	}
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		name, ok := token.(string)
		if err != nil || !ok {
			return "", false
		}
		if seen[name] {
			return name, true
		}
		seen[name] = true
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return "", false
		}
	}
	return "", false
}

// equivalentJWK reports whether two JWKs differ at most in how they spell one scope.
func equivalentJWK(a, b map[string]any) bool {
	if !equivalentJWKScope(a["scope"], b["scope"]) {
		return false
	}
	a, b = maps.Clone(a), maps.Clone(b)
	delete(a, "scope")
	delete(b, "scope")
	return reflect.DeepEqual(a, b)
}

// jsonEquivalentPlanModifier preserves state formatting when the JWK's meaning is unchanged.
type jsonEquivalentPlanModifier struct{}

func (jsonEquivalentPlanModifier) Description(context.Context) string {
	return "avoids replacement for equivalent JSON formatting"
}
func (jsonEquivalentPlanModifier) MarkdownDescription(ctx context.Context) string {
	return "Avoids replacement for equivalent JSON formatting."
}
func (jsonEquivalentPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.Plan.Raw.IsNull() || req.StateValue.IsNull() {
		return
	}
	if req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		resp.RequiresReplace = true
		return
	}
	state, stateErr := parsePublicJWK(req.StateValue.ValueString())
	plan, planErr := parsePublicJWK(req.PlanValue.ValueString())
	if stateErr == nil && planErr == nil && equivalentJWK(state, plan) {
		resp.PlanValue = req.StateValue
		return
	}
	resp.RequiresReplace = true
}

// Compare key material and scope after import. The API can add or rewrite other
// metadata, and the caller can omit alg even when the server supplies it.
func equivalentPublicJWK(configured, returned string) bool {
	plan, err := parsePublicJWK(configured)
	if err != nil {
		return false
	}
	server, err := parsePublicJWK(returned)
	if err != nil || plan["kty"] != server["kty"] || !equivalentJWKScope(plan["scope"], server["scope"]) {
		return false
	}
	if alg, specified := plan["alg"]; specified {
		if s, ok := alg.(string); !ok || s == "" || s != server["alg"] {
			return false
		}
	}
	var fields []string
	switch plan["kty"] {
	case "EC":
		fields = []string{"crv", "x", "y"}
	case "OKP":
		fields = []string{"crv", "x"}
	case "RSA":
		fields = []string{"n", "e"}
	default:
		// For new key types, require all configured non-metadata fields.
		matched := false
		for name, value := range plan {
			switch name {
			case "kty", "alg", "kid", "scope", "key_ops", "use", "x5u", "x5c", "x5t", "x5t#S256":
				continue
			}
			if value == nil || !reflect.DeepEqual(value, server[name]) {
				return false
			}
			matched = true
		}
		return matched
	}
	for _, name := range fields {
		if value, ok := plan[name].(string); !ok || value == "" || value != server[name] {
			return false
		}
	}
	return true
}

// equivalentJWKScope reports whether two JWK scopes grant the same paths. A scope
// the API would refuse matches only an identical one.
func equivalentJWKScope(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	x, xok := jwkScopeGrants(a)
	y, yok := jwkScopeGrants(b)
	return xok && yok && reflect.DeepEqual(x, y)
}

// jwkScopeGrants returns the minimal prefixes each role grants, placed beneath the
// scope's root. They are nil for an unscoped key, which may grant anything, and
// empty for a scope that grants nothing. It reports false for a scope it cannot read.
func jwkScopeGrants(raw any) (map[string][]string, bool) {
	if raw == nil {
		return nil, true
	}
	scope, ok := raw.(map[string]any)
	if !ok {
		return nil, false
	}
	root := ""
	legacy, current := false, false
	grants := map[string][]string{}
	for name, value := range scope {
		if name == "root" {
			if root, ok = value.(string); !ok {
				return nil, false
			}
			continue
		}
		role := name
		switch name {
		case "put":
			role, legacy = "publish", true
		case "get":
			role, legacy = "subscribe", true
		case "publish", "subscribe", "push", "listen":
			current = true
		default:
			return nil, false
		}
		values, ok := value.([]any)
		if !ok {
			return nil, false
		}
		for _, value := range values {
			prefix, ok := value.(string)
			if !ok {
				return nil, false
			}
			if role == "publish" || role == "subscribe" {
				prefix = stripSubtree(prefix)
			}
			if strings.Contains(prefix, "*") {
				return nil, false
			}
			grants[role] = append(grants[role], prefix)
		}
	}
	if legacy && current {
		return nil, false
	}
	for role, prefixes := range grants {
		for i, prefix := range prefixes {
			if root != "" && prefix != "" {
				prefixes[i] = root + "/" + prefix
			} else {
				prefixes[i] = root + prefix
			}
		}
		grants[role] = normalizeSigningScope(prefixes)
	}
	return grants, true
}

var _ validator.String = publicJWKValidator{}
var _ planmodifier.String = jsonEquivalentPlanModifier{}
