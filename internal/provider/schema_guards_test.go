package provider

import (
	"context"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Every registered resource and data source must survive null and unknown
// configuration, and no plan modifier may interfere with a destroy.
func TestSchemaGuards(t *testing.T) {
	for _, failure := range schemaGuardFailures(t.Context(), New("test")()) {
		t.Error(failure)
	}
}

// schemaGuardFailures drives the provider through its protocol without
// configuring an API client, and returns every broken invariant.
func schemaGuardFailures(ctx context.Context, p provider.Provider) []string {
	server, err := providerserver.NewProtocol6WithError(p)()
	if err != nil {
		return []string{err.Error()}
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		return []string{err.Error()}
	}
	g := &schemaGuard{ctx: ctx, server: server}
	if message := errorText(schemas.Diagnostics); message != "" {
		g.failf("provider schema: %s", message)
	}
	if len(schemas.ResourceSchemas) == 0 || len(schemas.DataSourceSchemas) == 0 {
		g.failf("the provider must register resources and data sources")
	}
	for _, name := range slices.Sorted(maps.Keys(schemas.DataSourceSchemas)) {
		g.attempt("data."+name, func() {
			g.checkValidation("data."+name, schemas.DataSourceSchemas[name], func(config *tfprotov6.DynamicValue) ([]*tfprotov6.Diagnostic, error) {
				resp, err := server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: name, Config: config})
				if err != nil {
					return nil, err
				}
				return resp.Diagnostics, nil
			})
		})
	}
	for _, name := range slices.Sorted(maps.Keys(schemas.ResourceSchemas)) {
		s := schemas.ResourceSchemas[name]
		g.attempt(name, func() {
			g.checkValidation(name, s, func(config *tfprotov6.DynamicValue) ([]*tfprotov6.Diagnostic, error) {
				resp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: name, Config: config})
				if err != nil {
					return nil, err
				}
				return resp.Diagnostics, nil
			})
			g.checkPlans(name, s)
		})
	}
	for _, build := range p.Resources(ctx) {
		g.checkPlanModifiers(build())
	}
	return g.failures
}

type schemaGuard struct {
	ctx      context.Context
	server   tfprotov6.ProviderServer
	failures []string
}

func (g *schemaGuard) failf(format string, args ...any) {
	g.failures = append(g.failures, fmt.Sprintf(format, args...))
}

// attempt reports a panic as a failure, so one resource cannot hide the rest.
func (g *schemaGuard) attempt(label string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			g.failf("%s: panic: %v", label, r)
		}
	}()
	f()
}

func errorText(diags []*tfprotov6.Diagnostic) string {
	var errs []string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			errs = append(errs, fmt.Sprintf("%s: %s: %s", d.Attribute, d.Summary, d.Detail))
		}
	}
	return strings.Join(errs, "; ")
}

func (g *schemaGuard) checkValidation(name string, s *tfprotov6.Schema, validate func(*tfprotov6.DynamicValue) ([]*tfprotov6.Diagnostic, error)) {
	if len(s.Block.BlockTypes) > 0 {
		g.failf("%s: add guard support for schema blocks", name)
		return
	}
	g.attempt(name+": validate null config", func() {
		config := g.dynamic(s, guardObject(s.Block.Attributes, func([]string, *tfprotov6.SchemaAttribute) any { return nil }))
		// Required attributes may be refused here, but not with a crash.
		if _, err := validate(config); err != nil {
			g.failf("%s: validate null config: %v", name, err)
		}
	})
	for _, u := range unknownConfigs(s) {
		if !u.all {
			continue // The known attributes hold placeholders that validators may refuse.
		}
		label := fmt.Sprintf("%s: validate config with %s unknown", name, u.label)
		g.attempt(label, func() {
			diags, err := validate(g.dynamic(s, u.config))
			if err != nil {
				g.failf("%s: %v", label, err)
			} else if message := errorText(diags); message != "" {
				g.failf("%s: %s", label, message)
			}
		})
	}
}

func (g *schemaGuard) checkPlans(name string, s *tfprotov6.Schema) {
	null := tftypes.NewValue(s.ValueType(), nil)
	prior := guardObject(s.Block.Attributes, func(_ []string, a *tfprotov6.SchemaAttribute) any { return sampleOf(a) })
	plan := func(label string, prior, config, proposed tftypes.Value, check func(*tfprotov6.PlanResourceChangeResponse, string)) {
		label = name + ": " + label
		g.attempt(label, func() {
			resp, err := g.server.PlanResourceChange(g.ctx, &tfprotov6.PlanResourceChangeRequest{
				TypeName: name, PriorState: g.dynamic(s, prior), Config: g.dynamic(s, config), ProposedNewState: g.dynamic(s, proposed),
			})
			if err != nil {
				g.failf("%s: %v", label, err)
				return
			}
			check(resp, label)
		})
	}
	noErrors := func(resp *tfprotov6.PlanResourceChangeResponse, label string) {
		if message := errorText(resp.Diagnostics); message != "" {
			g.failf("%s: %s", label, message)
		}
	}
	plan("destroy", prior, null, null, func(resp *tfprotov6.PlanResourceChangeResponse, label string) {
		noErrors(resp, label)
		if len(resp.RequiresReplace) > 0 {
			g.failf("%s: requires replacement for %v", label, resp.RequiresReplace)
		}
	})
	for _, u := range unknownConfigs(s) {
		if u.all {
			plan("create with "+u.label+" unknown", null, u.config, u.config, noErrors)
		}
		plan("update with "+u.label+" unknown", prior, u.config, u.proposed, func(resp *tfprotov6.PlanResourceChangeResponse, label string) {
			// A resource may refuse a dangerous update, but must decode it.
			if message := errorText(resp.Diagnostics); strings.Contains(message, "Value Conversion Error") {
				g.failf("%s: %s", label, message)
			}
		})
	}
}

type unknownConfig struct {
	label            string
	all              bool
	config, proposed tftypes.Value
}

// unknownConfigs makes every configurable attribute unknown at once, both as
// whole objects and as known objects with unknown fields, then one at a time.
func unknownConfigs(s *tfprotov6.Schema) []unknownConfig {
	var targets [][]string
	var walk func(prefix []string, attrs []*tfprotov6.SchemaAttribute)
	walk = func(prefix []string, attrs []*tfprotov6.SchemaAttribute) {
		for _, a := range attrs {
			if !a.Required && !a.Optional {
				continue
			}
			p := append(slices.Clone(prefix), a.Name)
			targets = append(targets, p)
			if a.NestedType != nil {
				walk(p, a.NestedType.Attributes)
			}
		}
	}
	walk(nil, s.Block.Attributes)

	build := func(label string, all bool, unknown func(p []string, a *tfprotov6.SchemaAttribute) bool) unknownConfig {
		value := func(computed bool) tftypes.Value {
			return guardObject(s.Block.Attributes, func(p []string, a *tfprotov6.SchemaAttribute) any {
				switch {
				case !a.Required && !a.Optional:
					// Terraform proposes prior values for read-only attributes.
					if computed {
						return sampleOf(a)
					}
					return nil
				case unknown(p, a):
					return tftypes.UnknownValue
				default:
					return sampleOf(a)
				}
			})
		}
		return unknownConfig{label: label, all: all, config: value(false), proposed: value(true)}
	}
	configs := []unknownConfig{
		build("everything", true, func([]string, *tfprotov6.SchemaAttribute) bool { return true }),
		build("every leaf", true, func(_ []string, a *tfprotov6.SchemaAttribute) bool { return a.NestedType == nil }),
	}
	for _, target := range targets {
		configs = append(configs, build(strings.Join(target, "."), false, func(p []string, _ *tfprotov6.SchemaAttribute) bool {
			return slices.Equal(p, target)
		}))
	}
	return configs
}

// descend asks guardObject to build a nested object field by field.
type descend struct{}

func sampleOf(a *tfprotov6.SchemaAttribute) any {
	if a.NestedType != nil {
		return descend{}
	}
	return sample(a.ValueType())
}

func guardObject(attrs []*tfprotov6.SchemaAttribute, value func([]string, *tfprotov6.SchemaAttribute) any) tftypes.Value {
	var build func(prefix []string, attrs []*tfprotov6.SchemaAttribute) tftypes.Value
	build = func(prefix []string, attrs []*tfprotov6.SchemaAttribute) tftypes.Value {
		types, values := map[string]tftypes.Type{}, map[string]tftypes.Value{}
		for _, a := range attrs {
			p := append(slices.Clone(prefix), a.Name)
			types[a.Name] = a.ValueType()
			switch v := value(p, a).(type) {
			case descend:
				if a.NestedType.Nesting != tfprotov6.SchemaObjectNestingModeSingle {
					panic(fmt.Sprintf("%s: add guard support for nesting mode %s", strings.Join(p, "."), a.NestedType.Nesting))
				}
				values[a.Name] = build(p, a.NestedType.Attributes)
			case tftypes.Value:
				values[a.Name] = v
			default:
				values[a.Name] = tftypes.NewValue(a.ValueType(), v)
			}
		}
		return tftypes.NewValue(tftypes.Object{AttributeTypes: types}, values)
	}
	return build(nil, attrs)
}

// sample returns a minimal non-null value, and panics on a type it does not
// know rather than leaving it null.
func sample(t tftypes.Type) tftypes.Value {
	switch t := t.(type) {
	case tftypes.Set:
		return tftypes.NewValue(t, []tftypes.Value{sample(t.ElementType)})
	case tftypes.List:
		return tftypes.NewValue(t, []tftypes.Value{sample(t.ElementType)})
	case tftypes.Map:
		return tftypes.NewValue(t, map[string]tftypes.Value{"x": sample(t.ElementType)})
	case tftypes.Object:
		values := map[string]tftypes.Value{}
		for name, field := range t.AttributeTypes {
			values[name] = sample(field)
		}
		return tftypes.NewValue(t, values)
	}
	switch {
	case t.Is(tftypes.String):
		return tftypes.NewValue(t, "x")
	case t.Is(tftypes.Number):
		return tftypes.NewValue(t, big.NewFloat(1))
	case t.Is(tftypes.Bool):
		return tftypes.NewValue(t, true)
	}
	panic(fmt.Sprintf("add guard support for %s", t))
}

func (g *schemaGuard) dynamic(s *tfprotov6.Schema, v tftypes.Value) *tfprotov6.DynamicValue {
	d, err := tfprotov6.NewDynamicValue(s.ValueType(), v)
	if err != nil {
		panic(err)
	}
	return &d
}

// The framework skips attribute plan modifiers during a destroy, so call each
// one directly with the null plan a future framework version may pass.
func (g *schemaGuard) checkPlanModifiers(r frameworkresource.Resource) {
	var meta frameworkresource.MetadataResponse
	r.Metadata(g.ctx, frameworkresource.MetadataRequest{ProviderTypeName: "kixel"}, &meta)
	var resp frameworkresource.SchemaResponse
	r.Schema(g.ctx, frameworkresource.SchemaRequest{}, &resp)
	g.attempt(meta.TypeName+": plan modifiers", func() {
		typ := resp.Schema.Type().TerraformType(g.ctx)
		null := tftypes.NewValue(typ, nil)
		g.walkPlanModifiers(meta.TypeName, resp.Schema.Attributes, path.Empty(), destroyPlan{
			config: tfsdk.Config{Schema: resp.Schema, Raw: null},
			plan:   tfsdk.Plan{Schema: resp.Schema, Raw: null},
			state:  tfsdk.State{Schema: resp.Schema, Raw: sample(typ)},
		})
	})
}

type destroyPlan struct {
	config tfsdk.Config
	plan   tfsdk.Plan
	state  tfsdk.State
}

func (g *schemaGuard) walkPlanModifiers(resource string, attrs map[string]resourceschema.Attribute, parent path.Path, d destroyPlan) {
	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		p := parent.AtName(name)
		a := attrs[name]
		check := func(i int, modify func() (diag.Diagnostics, bool)) {
			label := fmt.Sprintf("%s: %s plan modifier %d on destroy", resource, p, i)
			g.attempt(label, func() {
				diags, replace := modify()
				if diags.HasError() {
					g.failf("%s: %v", label, diags)
				}
				if replace {
					g.failf("%s: requires replacement", label)
				}
			})
		}
		switch a := a.(type) {
		case resourceschema.StringAttribute:
			for i, m := range a.PlanModifiers {
				check(i, func() (diag.Diagnostics, bool) {
					null, state := basetypes.NewStringNull(), basetypes.NewStringValue("x")
					resp := planmodifier.StringResponse{PlanValue: null}
					m.PlanModifyString(g.ctx, planmodifier.StringRequest{Path: p, PathExpression: p.Expression(), Config: d.config, Plan: d.plan, State: d.state, ConfigValue: null, PlanValue: null, StateValue: state}, &resp)
					return resp.Diagnostics, resp.RequiresReplace
				})
			}
		case resourceschema.BoolAttribute:
			for i, m := range a.PlanModifiers {
				check(i, func() (diag.Diagnostics, bool) {
					null, state := basetypes.NewBoolNull(), basetypes.NewBoolValue(true)
					resp := planmodifier.BoolResponse{PlanValue: null}
					m.PlanModifyBool(g.ctx, planmodifier.BoolRequest{Path: p, PathExpression: p.Expression(), Config: d.config, Plan: d.plan, State: d.state, ConfigValue: null, PlanValue: null, StateValue: state}, &resp)
					return resp.Diagnostics, resp.RequiresReplace
				})
			}
		case resourceschema.Int64Attribute:
			for i, m := range a.PlanModifiers {
				check(i, func() (diag.Diagnostics, bool) {
					null, state := basetypes.NewInt64Null(), basetypes.NewInt64Value(1)
					resp := planmodifier.Int64Response{PlanValue: null}
					m.PlanModifyInt64(g.ctx, planmodifier.Int64Request{Path: p, PathExpression: p.Expression(), Config: d.config, Plan: d.plan, State: d.state, ConfigValue: null, PlanValue: null, StateValue: state}, &resp)
					return resp.Diagnostics, resp.RequiresReplace
				})
			}
		case resourceschema.SetAttribute:
			for i, m := range a.PlanModifiers {
				check(i, func() (diag.Diagnostics, bool) {
					null := basetypes.NewSetNull(a.ElementType)
					state, ok := g.stateValue(a).(basetypes.SetValue)
					if !ok {
						panic("add guard support for custom set types")
					}
					resp := planmodifier.SetResponse{PlanValue: null}
					m.PlanModifySet(g.ctx, planmodifier.SetRequest{Path: p, PathExpression: p.Expression(), Config: d.config, Plan: d.plan, State: d.state, ConfigValue: null, PlanValue: null, StateValue: state}, &resp)
					return resp.Diagnostics, resp.RequiresReplace
				})
			}
		case resourceschema.SingleNestedAttribute:
			for i, m := range a.PlanModifiers {
				check(i, func() (diag.Diagnostics, bool) {
					state, ok := g.stateValue(a).(basetypes.ObjectValue)
					if !ok {
						panic("add guard support for custom object types")
					}
					null := basetypes.NewObjectNull(state.AttributeTypes(g.ctx))
					resp := planmodifier.ObjectResponse{PlanValue: null}
					m.PlanModifyObject(g.ctx, planmodifier.ObjectRequest{Path: p, PathExpression: p.Expression(), Config: d.config, Plan: d.plan, State: d.state, ConfigValue: null, PlanValue: null, StateValue: state}, &resp)
					return resp.Diagnostics, resp.RequiresReplace
				})
			}
			g.walkPlanModifiers(resource, a.Attributes, p, d)
		default:
			g.failf("%s: %s: add guard support for the plan modifiers of %T", resource, p, a)
		}
	}
}

func (g *schemaGuard) stateValue(a resourceschema.Attribute) attr.Value {
	v, err := a.GetType().ValueFromTerraform(g.ctx, sample(a.GetType().TerraformType(g.ctx)))
	if err != nil {
		panic(err)
	}
	return v
}

// Each broken schema must trip the guard that exists to catch it.
func TestSchemaGuardsFailClosed(t *testing.T) {
	bad := func(a resourceschema.Attribute) map[string]resourceschema.Attribute {
		return map[string]resourceschema.Attribute{"bad": a}
	}
	nested := func(fields map[string]resourceschema.Attribute, modifiers ...planmodifier.Object) map[string]resourceschema.Attribute {
		return bad(resourceschema.SingleNestedAttribute{Optional: true, Attributes: fields, PlanModifiers: modifiers})
	}
	optional := bad(resourceschema.StringAttribute{Optional: true})
	validated := func(f guardValidator) map[string]resourceschema.Attribute {
		return bad(resourceschema.StringAttribute{Optional: true, Validators: []validator.String{f}})
	}
	replace := guardModifier(func(replace *bool, _ *diag.Diagnostics) { *replace = true })
	type modifyPlan = func(context.Context, frameworkresource.ModifyPlanRequest, *frameworkresource.ModifyPlanResponse)

	for name, tc := range map[string]struct {
		attrs  map[string]resourceschema.Attribute
		modify modifyPlan
		want   string
	}{
		"validator panics on null": {attrs: validated(func(req validator.StringRequest, _ *validator.StringResponse) {
			if req.ConfigValue.IsNull() {
				panic("boom")
			}
		}), want: "validate null config: panic: boom"},
		"validator refuses unknown": {attrs: validated(func(req validator.StringRequest, resp *validator.StringResponse) {
			if req.ConfigValue.ValueString() == "" && !req.ConfigValue.IsNull() {
				resp.Diagnostics.AddError("Empty", "boom")
			}
		}), want: "validate config with everything unknown"},
		"validator panics on unknown": {attrs: validated(func(req validator.StringRequest, _ *validator.StringResponse) {
			if req.ConfigValue.IsUnknown() {
				panic("boom")
			}
		}), want: "validate config with everything unknown: panic: boom"},
		"nested validator refuses unknown": {attrs: nested(validated(func(req validator.StringRequest, resp *validator.StringResponse) {
			if req.ConfigValue.IsUnknown() {
				resp.Diagnostics.AddError("Unknown", "boom")
			}
		})), want: "validate config with every leaf unknown"},
		"ModifyPlan refuses unknown create": {attrs: optional, modify: func(_ context.Context, req frameworkresource.ModifyPlanRequest, resp *frameworkresource.ModifyPlanResponse) {
			if req.State.Raw.IsNull() {
				resp.Diagnostics.AddError("Create", "boom")
			}
		}, want: "create with everything unknown"},
		"ModifyPlan panics on destroy": {attrs: optional, modify: func(_ context.Context, req frameworkresource.ModifyPlanRequest, _ *frameworkresource.ModifyPlanResponse) {
			if req.Plan.Raw.IsNull() {
				panic("boom")
			}
		}, want: "destroy: panic: boom"},
		"ModifyPlan refuses destroy": {attrs: optional, modify: func(_ context.Context, req frameworkresource.ModifyPlanRequest, resp *frameworkresource.ModifyPlanResponse) {
			if req.Plan.Raw.IsNull() {
				resp.Diagnostics.AddError("Destroy", "boom")
			}
		}, want: "destroy: "},
		"ModifyPlan replaces on destroy": {attrs: optional, modify: func(_ context.Context, req frameworkresource.ModifyPlanRequest, resp *frameworkresource.ModifyPlanResponse) {
			if req.Plan.Raw.IsNull() {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root("bad"))
			}
		}, want: "destroy: requires replacement"},
		"ModifyPlan decodes an unknown object into a struct": {attrs: nested(optional), modify: func(ctx context.Context, req frameworkresource.ModifyPlanRequest, resp *frameworkresource.ModifyPlanResponse) {
			if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
				return
			}
			var model struct {
				Bad *struct {
					Bad basetypes.StringValue `tfsdk:"bad"`
				} `tfsdk:"bad"`
			}
			resp.Diagnostics.Append(req.Plan.Get(ctx, &model)...)
		}, want: "update with bad unknown: "},
		"ModifyPlan decodes an unknown nested field into a string": {attrs: nested(optional), modify: func(ctx context.Context, req frameworkresource.ModifyPlanRequest, resp *frameworkresource.ModifyPlanResponse) {
			if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
				return
			}
			var value *string
			resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("bad").AtName("bad"), &value)...)
		}, want: "update with bad.bad unknown: "},
		"string modifier": {attrs: bad(resourceschema.StringAttribute{Optional: true, PlanModifiers: []planmodifier.String{replace}}), want: "bad plan modifier 0 on destroy: requires replacement"},
		"bool modifier":   {attrs: bad(resourceschema.BoolAttribute{Optional: true, PlanModifiers: []planmodifier.Bool{replace}}), want: "bad plan modifier 0 on destroy: requires replacement"},
		"int64 modifier":  {attrs: bad(resourceschema.Int64Attribute{Optional: true, PlanModifiers: []planmodifier.Int64{replace}}), want: "bad plan modifier 0 on destroy: requires replacement"},
		"set modifier":    {attrs: bad(resourceschema.SetAttribute{Optional: true, ElementType: basetypes.StringType{}, PlanModifiers: []planmodifier.Set{replace}}), want: "bad plan modifier 0 on destroy: requires replacement"},
		"object modifier": {attrs: nested(optional, replace), want: "bad plan modifier 0 on destroy: requires replacement"},
		"nested modifier": {attrs: nested(bad(resourceschema.StringAttribute{Optional: true, PlanModifiers: []planmodifier.String{replace}})), want: "bad.bad plan modifier 0 on destroy: requires replacement"},
		"modifier error": {attrs: bad(resourceschema.StringAttribute{Optional: true, PlanModifiers: []planmodifier.String{guardModifier(func(_ *bool, diags *diag.Diagnostics) {
			diags.AddError("Destroy", "boom")
		})}}), want: "bad plan modifier 0 on destroy: [{"},
		"unsupported attribute": {attrs: bad(resourceschema.ListAttribute{Optional: true, ElementType: basetypes.StringType{}}), want: "add guard support for the plan modifiers of schema.ListAttribute"},
		"unsupported nesting":   {attrs: bad(resourceschema.SetNestedAttribute{Optional: true, NestedObject: resourceschema.NestedAttributeObject{Attributes: optional}}), want: "add guard support for nesting mode"},
	} {
		t.Run(name, func(t *testing.T) {
			failures := schemaGuardFailures(t.Context(), guardProvider{New("test")(), guardResource{tc.attrs, tc.modify}, guardDataSource{}})
			requireFailure(t, failures, "kixel_broken: ", tc.want)
			for _, failure := range failures {
				if !strings.HasPrefix(failure, "kixel_broken: ") {
					t.Errorf("unrelated failure: %s", failure)
				}
			}
		})
	}
	t.Run("data source", func(t *testing.T) {
		failures := schemaGuardFailures(t.Context(), guardProvider{New("test")(), guardResource{attrs: optional}, guardDataSource{func(req validator.StringRequest, resp *validator.StringResponse) {
			if req.ConfigValue.IsUnknown() {
				resp.Diagnostics.AddError("Unknown", "boom")
			}
		}}})
		requireFailure(t, failures, "data.kixel_broken: ", "validate config with everything unknown")
	})
	t.Run("sound schema", func(t *testing.T) {
		if failures := schemaGuardFailures(t.Context(), guardProvider{New("test")(), guardResource{attrs: nested(optional)}, guardDataSource{}}); len(failures) > 0 {
			t.Error(failures)
		}
	})
}

func requireFailure(t *testing.T, failures []string, parts ...string) {
	t.Helper()
	for _, failure := range failures {
		if !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(failure, part) }) {
			return
		}
	}
	t.Errorf("no failure contains %q: %q", parts, failures)
}

// guardProvider registers only the given resource and data source.
type guardProvider struct {
	provider.Provider
	resource   frameworkresource.Resource
	dataSource datasource.DataSource
}

func (p guardProvider) Resources(context.Context) []func() frameworkresource.Resource {
	return []func() frameworkresource.Resource{func() frameworkresource.Resource { return p.resource }}
}
func (p guardProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return p.dataSource }}
}

type guardResource struct {
	attrs  map[string]resourceschema.Attribute
	modify func(context.Context, frameworkresource.ModifyPlanRequest, *frameworkresource.ModifyPlanResponse)
}

func (guardResource) Metadata(_ context.Context, req frameworkresource.MetadataRequest, resp *frameworkresource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_broken"
}
func (r guardResource) Schema(_ context.Context, _ frameworkresource.SchemaRequest, resp *frameworkresource.SchemaResponse) {
	resp.Schema.Attributes = r.attrs
}
func (r guardResource) ModifyPlan(ctx context.Context, req frameworkresource.ModifyPlanRequest, resp *frameworkresource.ModifyPlanResponse) {
	if r.modify != nil {
		r.modify(ctx, req, resp)
	}
}
func (guardResource) Create(context.Context, frameworkresource.CreateRequest, *frameworkresource.CreateResponse) {
}
func (guardResource) Read(context.Context, frameworkresource.ReadRequest, *frameworkresource.ReadResponse) {
}
func (guardResource) Update(context.Context, frameworkresource.UpdateRequest, *frameworkresource.UpdateResponse) {
}
func (guardResource) Delete(context.Context, frameworkresource.DeleteRequest, *frameworkresource.DeleteResponse) {
}

type guardDataSource struct{ validate guardValidator }

func (guardDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_broken"
}
func (d guardDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	a := datasourceschema.StringAttribute{Optional: true}
	if d.validate != nil {
		a.Validators = []validator.String{d.validate}
	}
	resp.Schema.Attributes = map[string]datasourceschema.Attribute{"id": a}
}
func (guardDataSource) Read(context.Context, datasource.ReadRequest, *datasource.ReadResponse) {}

type guardValidator func(validator.StringRequest, *validator.StringResponse)

func (guardValidator) Description(context.Context) string         { return "" }
func (guardValidator) MarkdownDescription(context.Context) string { return "" }
func (f guardValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	f(req, resp)
}

// guardModifier ignores the null plan, as an unguarded modifier would.
type guardModifier func(replace *bool, diags *diag.Diagnostics)

func (guardModifier) Description(context.Context) string         { return "" }
func (guardModifier) MarkdownDescription(context.Context) string { return "" }
func (f guardModifier) PlanModifyString(_ context.Context, _ planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	f(&resp.RequiresReplace, &resp.Diagnostics)
}
func (f guardModifier) PlanModifyBool(_ context.Context, _ planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	f(&resp.RequiresReplace, &resp.Diagnostics)
}
func (f guardModifier) PlanModifyInt64(_ context.Context, _ planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	f(&resp.RequiresReplace, &resp.Diagnostics)
}
func (f guardModifier) PlanModifySet(_ context.Context, _ planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	f(&resp.RequiresReplace, &resp.Diagnostics)
}
func (f guardModifier) PlanModifyObject(_ context.Context, _ planmodifier.ObjectRequest, resp *planmodifier.ObjectResponse) {
	f(&resp.RequiresReplace, &resp.Diagnostics)
}
