// Command llmsgen writes llms.txt, a compact reference for agents, from the
// live provider schema. Run it from the repository root via `just docs`.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	providerschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	kixel "github.com/kixel-ai/terraform-provider-kixel/internal/provider"
)

func main() {
	template, err := os.ReadFile("templates/index.md.tmpl")
	if err != nil {
		log.Fatal(err)
	}
	example, err := os.ReadFile("examples/provider/provider.tf")
	if err != nil {
		log.Fatal(err)
	}
	out, err := render(context.Background(), kixel.New("docs")(), string(template), string(example))
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("llms.txt", []byte(out), 0o644); err != nil {
		log.Fatal(err)
	}
}

// attribute is the subset of the framework's attribute interface that the
// provider, resource, and data source schemas share.
type attribute interface {
	GetType() attr.Type
	GetMarkdownDescription() string
	IsRequired() bool
	IsOptional() bool
	IsComputed() bool
	IsSensitive() bool
	IsWriteOnly() bool
}

type row struct {
	name string
	attribute
	replaces bool
}

func render(ctx context.Context, p provider.Provider, template, example string) (string, error) {
	var meta provider.MetadataResponse
	p.Metadata(ctx, provider.MetadataRequest{}, &meta)
	var schema provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &schema)
	if err := failed(schema.Diagnostics); err != nil {
		return "", err
	}

	if err := described(schema.Schema.MarkdownDescription); err != nil {
		return "", fmt.Errorf("provider: %w", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Kixel Terraform and OpenTofu provider\n\n> %s\n\n", schema.Schema.MarkdownDescription)
	b.WriteString("Generated from the provider schema by `just docs`. Do not edit.\n\n")
	fmt.Fprintf(&b, "## Provider\n\n```terraform\n%s\n```\n\n", strings.TrimSpace(example))
	if len(schema.Schema.Blocks) > 0 {
		return "", errors.New("provider: schema blocks are not supported")
	}
	rows, err := attributeRows(schema.Schema.Attributes, "", nil)
	if err != nil {
		return "", fmt.Errorf("provider: %w", err)
	}
	writeTable(&b, rows)

	// The registry index owns this prose. Reuse it instead of a second copy.
	for _, heading := range []string{"Authentication", "Secret Rotation"} {
		text, err := section(template, heading)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\n%s\n", text)
	}

	b.WriteString("\n## Resources\n\n\"Replaces\" marks attributes whose change can destroy and recreate the resource.\n")
	names := map[string]bool{}
	for _, newResource := range p.Resources(ctx) {
		name, err := writeResource(ctx, &b, meta.TypeName, newResource())
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		if names[name] {
			return "", fmt.Errorf("duplicate resource %s", name)
		}
		names[name] = true
	}

	b.WriteString("\n## Data sources\n")
	for _, newDataSource := range p.DataSources(ctx) {
		d := newDataSource()
		var meta2 datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: meta.TypeName}, &meta2)
		var s datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &s)
		if err := failed(s.Diagnostics); err != nil {
			return "", err
		}
		if len(s.Schema.Blocks) > 0 {
			return "", fmt.Errorf("data.%s: schema blocks are not supported", meta2.TypeName)
		}
		if err := described(s.Schema.MarkdownDescription); err != nil {
			return "", fmt.Errorf("data.%s: %w", meta2.TypeName, err)
		}
		rows, err := attributeRows(s.Schema.Attributes, "", nil)
		if err != nil {
			return "", fmt.Errorf("data.%s: %w", meta2.TypeName, err)
		}
		writeHeading(&b, "data."+meta2.TypeName, s.Schema.MarkdownDescription, docLink("data-sources", meta.TypeName, meta2.TypeName))
		b.WriteString("\n")
		writeTable(&b, rows)
	}
	return b.String(), nil
}

// described refuses a schema the registry and agents could not understand.
func described(markdown string) error {
	if strings.TrimSpace(markdown) == "" {
		return errors.New("MarkdownDescription is empty")
	}
	return nil
}

func writeResource(ctx context.Context, b *strings.Builder, providerName string, r resource.Resource) (string, error) {
	var meta resource.MetadataResponse
	r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: providerName}, &meta)
	var s resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &s)
	if err := failed(s.Diagnostics); err != nil {
		return meta.TypeName, err
	}
	if len(s.Schema.Blocks) > 0 {
		return meta.TypeName, errors.New("schema blocks are not supported")
	}
	if err := described(s.Schema.MarkdownDescription); err != nil {
		return meta.TypeName, err
	}
	rows, err := attributeRows(s.Schema.Attributes, "", func(a attribute) (bool, error) {
		return replaces(ctx, s.Schema, a)
	})
	if err != nil {
		return meta.TypeName, err
	}
	writeHeading(b, meta.TypeName, s.Schema.MarkdownDescription, docLink("resources", providerName, meta.TypeName))
	if importer, ok := r.(resource.ResourceWithImportState); ok {
		id, err := importID(ctx, s.Schema, importer)
		if err != nil {
			return meta.TypeName, err
		}
		fmt.Fprintf(b, "\nImport: `terraform import %s.<name> %s`\n", meta.TypeName, id)
	} else {
		b.WriteString("\nImport: not supported\n")
	}
	b.WriteString("\n")
	writeTable(b, rows)
	return meta.TypeName, nil
}

func writeHeading(b *strings.Builder, name, description, link string) {
	fmt.Fprintf(b, "\n### %s\n\n%s\n\nDocs: [%s](%s)\n", name, description, link, link)
}

func docLink(kind, providerName, typeName string) string {
	return "docs/" + kind + "/" + strings.TrimPrefix(typeName, providerName+"_") + ".md"
}

func writeTable(b *strings.Builder, rows []row) {
	b.WriteString("| Attribute | Type | Use | Description |\n| --- | --- | --- | --- |\n")
	for _, r := range rows {
		var use []string
		for _, flag := range []struct {
			set  bool
			name string
		}{
			{r.IsRequired(), "required"},
			{r.IsOptional(), "optional"},
			{r.IsComputed(), "computed"},
			{r.IsSensitive(), "sensitive"},
			{r.IsWriteOnly(), "write-only"},
			{r.replaces, "replaces"},
		} {
			if flag.set {
				use = append(use, flag.name)
			}
		}
		description := strings.NewReplacer("|", `\|`, "\n", " ").Replace(r.GetMarkdownDescription())
		fmt.Fprintf(b, "| `%s` | %s | %s | %s |\n", r.name, typeName(r.GetType().TerraformType(context.Background())), strings.Join(use, ", "), description)
	}
}

// attributeRows flattens nested attributes to dotted names, listing required
// attributes first, then optional, then read-only.
func attributeRows[A attribute](attrs map[string]A, prefix string, replaces func(attribute) (bool, error)) ([]row, error) {
	names := make([]string, 0, len(attrs))
	for name := range attrs {
		names = append(names, name)
	}
	rank := func(a attribute) int {
		switch {
		case a.IsRequired():
			return 0
		case a.IsOptional():
			return 1
		default:
			return 2
		}
	}
	slices.SortFunc(names, func(x, y string) int {
		if d := rank(attrs[x]) - rank(attrs[y]); d != 0 {
			return d
		}
		return strings.Compare(x, y)
	})

	var rows []row
	for _, name := range names {
		r := row{name: prefix + name, attribute: attrs[name]}
		if err := described(r.GetMarkdownDescription()); err != nil {
			return nil, fmt.Errorf("%s: %w", r.name, err)
		}
		if replaces != nil {
			var err error
			if r.replaces, err = replaces(r.attribute); err != nil {
				return nil, fmt.Errorf("%s: %w", r.name, err)
			}
		}
		rows = append(rows, r)

		var nested []row
		var err error
		switch a := r.attribute.(type) {
		case resourceschema.SingleNestedAttribute:
			nested, err = attributeRows(a.Attributes, r.name+".", replaces)
		case datasourceschema.SingleNestedAttribute:
			nested, err = attributeRows(a.Attributes, r.name+".", replaces)
		case providerschema.SingleNestedAttribute:
			nested, err = attributeRows(a.Attributes, r.name+".", replaces)
		default:
			// Never omit fields of a nesting mode this generator cannot render.
			if strings.Contains(fmt.Sprintf("%T", a), "Nested") {
				err = fmt.Errorf("%s: unsupported nested attribute %T", r.name, a)
			}
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, nested...)
	}
	return rows, nil
}

func typeName(t tftypes.Type) string {
	switch t := t.(type) {
	case tftypes.Set:
		return "set(" + typeName(t.ElementType) + ")"
	case tftypes.List:
		return "list(" + typeName(t.ElementType) + ")"
	case tftypes.Map:
		return "map(" + typeName(t.ElementType) + ")"
	case tftypes.Object:
		return "object"
	default:
		return strings.ToLower(strings.TrimPrefix(t.String(), "tftypes."))
	}
}

// replaces runs the attribute's own plan modifiers over a changed value, so
// custom modifiers count too.
func replaces(ctx context.Context, s resourceschema.Schema, a attribute) (bool, error) {
	raw := emptyObject(ctx, s)
	state := tfsdk.State{Schema: s, Raw: raw}
	plan := tfsdk.Plan{Schema: s, Raw: raw}
	config := tfsdk.Config{Schema: s, Raw: raw}
	switch a := a.(type) {
	case resourceschema.StringAttribute:
		req := planmodifier.StringRequest{
			State: state, Plan: plan, Config: config,
			StateValue: types.StringValue("https://old.example.com"),
			PlanValue:  types.StringValue("https://new.example.com"),
		}
		req.ConfigValue = req.PlanValue
		for _, m := range a.PlanModifiers {
			resp := planmodifier.StringResponse{PlanValue: req.PlanValue}
			m.PlanModifyString(ctx, req, &resp)
			if err := failed(resp.Diagnostics); err != nil {
				return false, err
			}
			if resp.RequiresReplace {
				return true, nil
			}
			req.PlanValue = resp.PlanValue
		}
	case resourceschema.BoolAttribute:
		req := planmodifier.BoolRequest{
			State: state, Plan: plan, Config: config,
			StateValue: types.BoolValue(false),
			PlanValue:  types.BoolValue(true),
		}
		req.ConfigValue = req.PlanValue
		for _, m := range a.PlanModifiers {
			resp := planmodifier.BoolResponse{PlanValue: req.PlanValue}
			m.PlanModifyBool(ctx, req, &resp)
			if err := failed(resp.Diagnostics); err != nil {
				return false, err
			}
			if resp.RequiresReplace {
				return true, nil
			}
			req.PlanValue = resp.PlanValue
		}
	case resourceschema.Int64Attribute:
		req := planmodifier.Int64Request{
			State: state, Plan: plan, Config: config,
			StateValue: types.Int64Value(1),
			PlanValue:  types.Int64Value(2),
		}
		req.ConfigValue = req.PlanValue
		for _, m := range a.PlanModifiers {
			resp := planmodifier.Int64Response{PlanValue: req.PlanValue}
			m.PlanModifyInt64(ctx, req, &resp)
			if err := failed(resp.Diagnostics); err != nil {
				return false, err
			}
			if resp.RequiresReplace {
				return true, nil
			}
			req.PlanValue = resp.PlanValue
		}
	case resourceschema.SetAttribute:
		if len(a.PlanModifiers) == 0 {
			return false, nil
		}
		if !a.ElementType.Equal(types.StringType) {
			return false, fmt.Errorf("add plan modifier support for sets of %s", a.ElementType)
		}
		req := planmodifier.SetRequest{
			State: state, Plan: plan, Config: config,
			StateValue: types.SetValueMust(types.StringType, []attr.Value{types.StringValue("old")}),
			PlanValue:  types.SetValueMust(types.StringType, []attr.Value{types.StringValue("new")}),
		}
		req.ConfigValue = req.PlanValue
		for _, m := range a.PlanModifiers {
			resp := planmodifier.SetResponse{PlanValue: req.PlanValue}
			m.PlanModifySet(ctx, req, &resp)
			if err := failed(resp.Diagnostics); err != nil {
				return false, err
			}
			if resp.RequiresReplace {
				return true, nil
			}
			req.PlanValue = resp.PlanValue
		}
	case resourceschema.SingleNestedAttribute:
		if len(a.PlanModifiers) == 0 {
			return false, nil
		}
		// Add the object to an existing resource. Give each child its
		// schema's typed null so the probe works for any nested shape.
		fields := make(map[string]attr.Type, len(a.Attributes))
		values := make(map[string]attr.Value, len(a.Attributes))
		for name, child := range a.Attributes {
			typ := child.GetType()
			v, err := typ.ValueFromTerraform(ctx, tftypes.NewValue(typ.TerraformType(ctx), nil))
			if err != nil {
				return false, err
			}
			fields[name], values[name] = typ, v
		}
		value, diags := types.ObjectValue(fields, values)
		if err := failed(diags); err != nil {
			return false, err
		}
		req := planmodifier.ObjectRequest{
			State: state, Plan: plan, Config: config,
			StateValue: types.ObjectNull(fields),
			PlanValue:  value,
		}
		req.ConfigValue = req.PlanValue
		for _, m := range a.PlanModifiers {
			resp := planmodifier.ObjectResponse{PlanValue: req.PlanValue}
			m.PlanModifyObject(ctx, req, &resp)
			if err := failed(resp.Diagnostics); err != nil {
				return false, err
			}
			if resp.RequiresReplace {
				return true, nil
			}
			req.PlanValue = resp.PlanValue
		}
	default:
		return false, fmt.Errorf("add plan modifier support for %T", a)
	}
	return false, nil
}

// importID imports IDs of one or more parts until one is accepted, then names
// each part after the attribute it lands in.
func importID(ctx context.Context, s resourceschema.Schema, r resource.ResourceWithImportState) (string, error) {
	var parts []string
	for _, part := range []string{"part-1", "part-2", "part-3"} {
		parts = append(parts, part)
		resp := resource.ImportStateResponse{State: tfsdk.State{Schema: s, Raw: emptyObject(ctx, s)}}
		r.ImportState(ctx, resource.ImportStateRequest{ID: strings.Join(parts, "/")}, &resp)
		if resp.Diagnostics.HasError() {
			continue
		}
		names := make([]string, len(parts))
		for name, a := range s.Attributes {
			if !a.GetType().Equal(types.StringType) {
				continue
			}
			var value types.String
			if err := failed(resp.State.GetAttribute(ctx, path.Root(name), &value)); err != nil {
				return "", err
			}
			if i := slices.Index(parts, value.ValueString()); i >= 0 {
				names[i] = "<" + name + ">"
			}
		}
		if slices.Contains(names, "") {
			return "", fmt.Errorf("import ID %q did not set an attribute per part", strings.Join(parts, "/"))
		}
		return strings.Join(names, "/"), nil
	}
	return "", errors.New("could not determine the import ID format")
}

func emptyObject(ctx context.Context, s resourceschema.Schema) tftypes.Value {
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, a := range s.Attributes {
		values[name] = tftypes.NewValue(a.GetType().TerraformType(ctx), nil)
	}
	return tftypes.NewValue(s.Type().TerraformType(ctx), values)
}

func section(template, heading string) (string, error) {
	_, rest, ok := strings.Cut(template, "\n## "+heading+"\n")
	if !ok {
		return "", fmt.Errorf("templates/index.md.tmpl has no %q section", heading)
	}
	body, _, _ := strings.Cut(rest, "\n## ")
	body, _, _ = strings.Cut(body, "\n{{ .SchemaMarkdown")
	if strings.Contains(body, "{{") {
		return "", fmt.Errorf("the %q section contains a template action", heading)
	}
	return "## " + heading + "\n\n" + strings.TrimSpace(body), nil
}

func failed(diags diag.Diagnostics) error {
	var errs []error
	for _, d := range diags.Errors() {
		errs = append(errs, fmt.Errorf("%s: %s", d.Summary(), d.Detail()))
	}
	return errors.Join(errs...)
}
