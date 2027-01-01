package provider

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/net/idna"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// clientFrom unwraps the provider's configured client. ProviderData is nil
// while Terraform validates configuration before the provider is configured.
func clientFrom(data any, diags *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil
	}
	c, ok := data.(*client.Client)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.Client, got %T.", data))
		return nil
	}
	return c
}

func stringSet(values []string) types.Set {
	elems := make([]attr.Value, len(values))
	for i, v := range values {
		elems[i] = types.StringValue(v)
	}
	return types.SetValueMust(types.StringType, elems)
}

// setStrings returns nil for a null set, so the field is omitted.
func setStrings(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	if set.IsNull() || set.IsUnknown() {
		return nil
	}
	out := []string{}
	diags.Append(set.ElementsAs(ctx, &out, false)...)
	return out
}

func optionalString(s *string) types.String {
	if s == nil {
		return types.StringNull()
	}
	return types.StringValue(*s)
}

// importParts splits an import ID of the form "project_id/id".
func importParts(id string, names ...string) ([]string, error) {
	parts := strings.Split(id, "/")
	if len(parts) != len(names) {
		return nil, fmt.Errorf("expected an import ID of the form %s, got %q", strings.Join(names, "/"), id)
	}
	for i, p := range parts {
		if !singlePathSegment(p) {
			return nil, fmt.Errorf("the %s part of import ID %q must be non-empty and must not be '.' or '..'", names[i], id)
		}
	}
	return parts, nil
}

// importSingleID imports a resource identified by one project or organization ID.
func importSingleID(ctx context.Context, attribute string, v idValidator, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !singlePathSegment(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("The import ID %q is not a valid %s. %s", req.ID, v.name, v.requirement()))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(attribute), req.ID)...)
}

func projectIDAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		MarkdownDescription: "The project's immutable ID. Changing this replaces the resource.",
		Required:            true,
		Validators:          []validator.String{projectIDValidator},
		PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
}

func normalizeOrigin(u *url.URL) (string, error) {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		// Hostname unescapes the zone separator.
		host = "[" + strings.ReplaceAll(host, "%", "%25") + "]"
	} else if ascii, err := idna.Lookup.ToASCII(host); err == nil && ascii != "" {
		host = ascii
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", err
		}
		if number != 443 || u.Scheme != "https" {
			host += ":" + strconv.FormatUint(number, 10)
		}
	}
	return u.Scheme + "://" + host, nil
}

// withheldURL preserves a configured URL when the API intentionally returns
// only its origin and the origin still matches.
func withheldURL(known types.String, origin string) types.String {
	if known.IsNull() || known.IsUnknown() {
		return types.StringValue(origin)
	}
	if withheld(known, origin) {
		return known
	}
	return types.StringValue(origin)
}

func withheld(full types.String, read string) bool {
	if full.IsNull() || full.IsUnknown() {
		return false
	}
	u, err := url.Parse(full.ValueString())
	r, readErr := url.Parse(read)
	if err != nil || readErr != nil || r.Path != "" || r.RawQuery != "" || r.Fragment != "" {
		return false
	}
	knownOrigin, err := normalizeOrigin(u)
	readOrigin, readErr := normalizeOrigin(r)
	return err == nil && readErr == nil && knownOrigin == readOrigin
}
