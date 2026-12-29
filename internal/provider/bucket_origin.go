package provider

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Compare only bare HTTPS origins. Never discard a path, query, fragment,
// or credentials to make a different configuration look equivalent.
func canonicalBucketEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(raw, "?#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return "", fmt.Errorf("expected an HTTPS origin")
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			return "", err
		}
		if number != 443 {
			host += ":" + strconv.FormatUint(number, 10)
		}
	}
	return "https://" + host, nil
}

func sameBucketOrigin(a, b string) bool {
	left, errA := canonicalBucketEndpoint(a)
	right, errB := canonicalBucketEndpoint(b)
	return errA == nil && errB == nil && left == right
}

// Planning does not invoke StringSemanticEquals. Keep the old spelling for
// equivalent origins so Terraform can leave the bucket in place.
type canonicalOriginPlanModifier struct{}

func (canonicalOriginPlanModifier) Description(context.Context) string {
	return "Changing the HTTPS origin replaces the bucket."
}

func (m canonicalOriginPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (canonicalOriginPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	if sameBucketOrigin(req.PlanValue.ValueString(), req.StateValue.ValueString()) {
		resp.PlanValue = req.StateValue
		return
	}
	resp.RequiresReplace = true
}

// During apply and refresh, keep the planned or prior spelling when the
// server returns the canonical origin.
type canonicalOriginType struct{ basetypes.StringType }
type canonicalOriginValue struct{ basetypes.StringValue }

var _ basetypes.StringValuableWithSemanticEquals = canonicalOriginValue{}

func (canonicalOriginType) String() string { return "canonicalOriginType" }

func (canonicalOriginType) Equal(other attr.Type) bool {
	_, ok := other.(canonicalOriginType)
	return ok
}

func (canonicalOriginType) ValueType(context.Context) attr.Value { return canonicalOriginValue{} }

func (canonicalOriginType) ValueFromString(_ context.Context, v basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return canonicalOriginValue{v}, nil
}

func (t canonicalOriginType) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	value, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	s, ok := value.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected endpoint value type %T", value)
	}
	return canonicalOriginValue{s}, nil
}

func (canonicalOriginValue) Type(context.Context) attr.Type { return canonicalOriginType{} }

func (v canonicalOriginValue) Equal(other attr.Value) bool {
	o, ok := other.(canonicalOriginValue)
	return ok && v.StringValue.Equal(o.StringValue)
}

func (v canonicalOriginValue) StringSemanticEquals(ctx context.Context, other basetypes.StringValuable) (bool, diag.Diagnostics) {
	o, diags := other.ToStringValue(ctx)
	return sameBucketOrigin(v.ValueString(), o.ValueString()), diags
}
