package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/attr/xattr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	_ basetypes.StringTypable                    = rfc3339Type{}
	_ basetypes.StringValuableWithSemanticEquals = rfc3339Value{}
	_ xattr.ValidateableAttribute                = rfc3339Value{}
	_ planmodifier.String                        = rfc3339RequiresReplace{}
)

// rfc3339Type is a timestamp whose spellings of one instant are equal, so the
// API may return "Z" for a configured "+00:00". The framework applies semantic
// equality to API responses only. Pair it with rfc3339RequiresReplace, which
// covers configuration changes.
type rfc3339Type struct{ basetypes.StringType }

func (t rfc3339Type) Equal(o attr.Type) bool {
	_, ok := o.(rfc3339Type)
	return ok
}
func (rfc3339Type) String() string                       { return "rfc3339Type" }
func (rfc3339Type) ValueType(context.Context) attr.Value { return rfc3339Value{} }
func (rfc3339Type) ValueFromString(_ context.Context, v basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return rfc3339Value{v}, nil
}
func (t rfc3339Type) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	s, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return rfc3339Value{s}, nil
}

type rfc3339Value struct{ basetypes.StringValue }

func (rfc3339Value) Type(context.Context) attr.Type { return rfc3339Type{} }
func (v rfc3339Value) Equal(o attr.Value) bool {
	other, ok := o.(rfc3339Value)
	return ok && v.StringValue.Equal(other.StringValue)
}
func (v rfc3339Value) StringSemanticEquals(ctx context.Context, o basetypes.StringValuable) (bool, diag.Diagnostics) {
	other, diags := o.ToStringValue(ctx)
	return sameInstant(v.StringValue, other), diags
}
func (v rfc3339Value) ValidateAttribute(_ context.Context, req xattr.ValidateAttributeRequest, resp *xattr.ValidateAttributeResponse) {
	if v.IsNull() || v.IsUnknown() {
		return
	}
	if _, err := parseRFC3339(v.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid RFC 3339 timestamp", err.Error())
	}
}

// parseRFC3339 refuses precision the API stores as a different instant.
func parseRFC3339(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("the value must be an RFC 3339 timestamp such as 2030-01-01T00:00:00Z: %w", err)
	}
	if !t.Equal(t.Truncate(time.Microsecond)) {
		return time.Time{}, fmt.Errorf("the value %q must not be finer than microseconds, the API's precision", s)
	}
	return t, nil
}

// sameInstant is false for null, unknown and invalid values.
func sameInstant(a, b basetypes.StringValue) bool {
	x, errX := parseRFC3339(a.ValueString())
	y, errY := parseRFC3339(b.ValueString())
	return errX == nil && errY == nil && x.Equal(y)
}

// rfc3339RequiresReplace keeps the state's spelling of an unchanged instant
// and replaces the resource for any other change.
type rfc3339RequiresReplace struct{}

func (rfc3339RequiresReplace) Description(context.Context) string {
	return "replaces the resource when the instant changes, not its spelling"
}
func (m rfc3339RequiresReplace) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}
func (rfc3339RequiresReplace) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	if sameInstant(req.StateValue, req.PlanValue) {
		resp.PlanValue = req.StateValue
		return
	}
	resp.RequiresReplace = true
}
