package provider

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

var (
	generatedProjectIDPattern                  = regexp.MustCompile(`^p[0-9a-hjkmnp-tv-z]{12}$`)
	_                         validator.String = projectIDValidator{}
	_                         validator.String = projectNameValidator{}
	_                         validator.String = dataProjectIDValidator{}
	_                         validator.String = publicPrefixValidator{}
	_                         validator.String = authEndpointURLValidator{}
)

type projectIDValidator struct{}

func (projectIDValidator) Description(context.Context) string {
	return "must be 4 to 32 lowercase letters, digits, and inner hyphens, excluding generated IDs and reserved slugs"
}

func (v projectIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (projectIDValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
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
	if _, ok := reservedProjectIDs[id]; ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", fmt.Sprintf("The project ID %q is reserved.", id))
	}
}

type dataProjectIDValidator struct{}

func (dataProjectIDValidator) Description(context.Context) string {
	return "must be a non-empty project ID without a slash"
}

func (v dataProjectIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (dataProjectIDValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	id := req.ConfigValue.ValueString()
	if id == "" || strings.Contains(id, "/") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid project ID", "The project ID must be non-empty and must not contain '/'.")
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
	if len(utf16.Encode([]rune(prefix))) > 256 || strings.Contains(prefix, "*") || strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") || strings.Contains(prefix, "//") {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid public access prefix", "Use a prefix of at most 256 UTF-16 code units without a leading or trailing slash, empty path segments, or wildcards.")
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
	if host == "" || net.ParseIP(host) != nil || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home.arpa") {
		return fmt.Errorf("%s", invalid)
	}
	return nil
}

var reservedProjectIDs = func() map[string]struct{} {
	const names = `audit broadcasts dash state stats tail embed watch smoke voice-demo kixel kixel-ai kixel-us kixelai kixelated moq moq-dev moq-pro moq-pub moq-watch moqdev moqpro official operator ops owner platform root staff superuser sysadmin system api app assets cdn cli console dashboard dev edge internal localhost mcp production relay sdk staging static vod well-known www about account accounts admin administrator auth blog careers changelog contact docs documentation download downloads help home invite invites login logout new news oauth org organization organizations orgs press pricing project projects register settings signin signup sso status token tokens user users webhook webhooks abuse billing compliance copyright dmca invoice invoices legal payment payments privacy sales security support terms trust verify email hostmaster info mail no-reply noreply postmaster webmaster null undefined`
	result := make(map[string]struct{})
	for _, name := range strings.Fields(names) {
		result[name] = struct{}{}
	}
	return result
}()
