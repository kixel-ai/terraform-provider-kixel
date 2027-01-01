package main

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	providerschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"

	kixel "github.com/kixel-ai/terraform-provider-kixel/internal/provider"
)

func TestRender(t *testing.T) {
	template, err := os.ReadFile("../../templates/index.md.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	out, err := render(t.Context(), kixel.New("docs")(), string(template), "EXAMPLE")
	if err != nil {
		t.Fatal(err)
	}

	// Lifecycle facts agents rely on, stated independently of the schemas.
	for name, want := range map[string]struct {
		importID string
		replaces []string
	}{
		"project":              {"<id>", []string{"id"}},
		"project_token":        {"<project_id>/<id>", []string{"expires_at", "name", "project_id", "read", "write"}},
		"org_token":            {"<org_id>/<id>", []string{"expires_at", "name", "org_id", "read", "write"}},
		"public_access":        {"<project_id>", []string{"project_id"}},
		"session_limits":       {"<project_id>", []string{"project_id"}},
		"auth_endpoint":        {"<project_id>", []string{"project_id"}},
		"signing_key":          {"<project_id>/<id>", []string{"algorithm", "custody", "project_id", "public_key", "scope"}},
		"stream_key":           {"<project_id>/<id>", []string{"expires_at", "label", "path", "project_id"}},
		"recording_rule":       {"<project_id>/<id>", []string{"prefix", "project_id"}},
		"transform":            {"<project_id>/<id>", []string{"project_id"}},
		"webhook":              {"<project_id>/<id>", []string{"project_id"}},
		"org_billing_settings": {"<org_id>", []string{"org_id"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, rest, ok := strings.Cut(out, "\n### kixel_"+name+"\n")
			if !ok {
				t.Fatal("missing resource section")
			}
			text, _, _ := strings.Cut(rest, "\n### ")
			if !strings.Contains(text, "terraform import kixel_"+name+".<name> "+want.importID+"`\n") {
				t.Errorf("import ID is not %s", want.importID)
			}
			var got []string
			for _, m := range regexp.MustCompile("(?m)^\\| `([^`]+)` \\| [^|]+ \\| [^|]*replaces \\|").FindAllStringSubmatch(text, -1) {
				got = append(got, m[1])
			}
			slices.Sort(got)
			if !slices.Equal(got, want.replaces) {
				t.Errorf("replaces = %v, want %v", got, want.replaces)
			}
			link := "docs/resources/" + name + ".md"
			if _, err := os.Stat("../../" + link); err != nil || !strings.Contains(text, link) {
				t.Errorf("broken doc link %s: %v", link, err)
			}
		})
	}
	for _, line := range []string{
		"| `retention_days` | number | optional, computed |",
		"| `events` | set(string) | required |",
		"### data.kixel_project",
		"### data.kixel_org",
		"| `token` | string | computed, sensitive |",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("missing %q", line)
		}
	}
}

func TestReplaces(t *testing.T) {
	nested := map[string]resourceschema.Attribute{"name": resourceschema.StringAttribute{Optional: true}}
	for _, tc := range []struct {
		name string
		attr resourceschema.Attribute
		want bool
	}{
		{"bool replacement", resourceschema.BoolAttribute{Optional: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()}}, true},
		{"bool state", resourceschema.BoolAttribute{Computed: true, PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}}, false},
		{"int64 replacement", resourceschema.Int64Attribute{Optional: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}}, true},
		{"int64 state", resourceschema.Int64Attribute{Computed: true, PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}}, false},
		{"object replacement", resourceschema.SingleNestedAttribute{Optional: true, Attributes: nested, PlanModifiers: []planmodifier.Object{objectplanmodifier.RequiresReplace()}}, true},
		{"object state", resourceschema.SingleNestedAttribute{Computed: true, Attributes: nested, PlanModifiers: []planmodifier.Object{objectplanmodifier.UseStateForUnknown()}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := resourceschema.Schema{Attributes: map[string]resourceschema.Attribute{"test": tc.attr}}
			got, err := replaces(t.Context(), s, tc.attr)
			if err != nil || got != tc.want {
				t.Fatalf("replaces = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestSection(t *testing.T) {
	const template = "# T\n\n## A\n\nbody\n\n### Sub\n\n## B\n\n{{ tffile \"x\" }}\n"
	if got, err := section(template, "A"); err != nil || got != "## A\n\nbody\n\n### Sub" {
		t.Errorf("section = %q, %v", got, err)
	}
	for _, heading := range []string{"B", "Missing"} {
		if _, err := section(template, heading); err == nil {
			t.Errorf("section %s: expected an error", heading)
		}
	}
}

// Blank one description at a time in an otherwise valid provider.
func TestRenderRequiresDescriptions(t *testing.T) {
	const template = "\n## Authentication\n\na\n\n## Secret Rotation\n\nb\n"
	for want, blank := range map[string]string{
		"":                                 "nothing",
		"provider: MarkdownDescription":    "provider",
		"provider: token: Markdown":        "provider.token",
		"kixel_fake: MarkdownDescription":  "resource",
		"kixel_fake: id: Markdown":         "resource.id",
		"kixel_fake: scope: Markdown":      "resource.scope",
		"kixel_fake: scope.path: Markdown": "resource.scope.path",
		"data.kixel_fake: Markdown":        "data",
		"data.kixel_fake: id: Markdown":    "data.id",
	} {
		t.Run(blank, func(t *testing.T) {
			_, err := render(t.Context(), fakeProvider{Provider: kixel.New("docs")(), describe: func(name string) string {
				if name == blank {
					return " \n"
				}
				return name
			}}, template, "EXAMPLE")
			if want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("error = %v, want prefix %q", err, want)
			}
		})
	}
}

type fakeProvider struct {
	provider.Provider
	describe func(string) string
}

func (p fakeProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = providerschema.Schema{MarkdownDescription: p.describe("provider"), Attributes: map[string]providerschema.Attribute{
		"token": providerschema.StringAttribute{MarkdownDescription: p.describe("provider.token"), Optional: true},
	}}
}
func (p fakeProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{func() resource.Resource { return fakeResource{describe: p.describe} }}
}
func (p fakeProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{func() datasource.DataSource { return fakeDataSource{describe: p.describe} }}
}

type fakeResource struct {
	resource.Resource
	describe func(string) string
}

func (fakeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fake"
}
func (r fakeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = resourceschema.Schema{MarkdownDescription: r.describe("resource"), Attributes: map[string]resourceschema.Attribute{
		"id": resourceschema.StringAttribute{MarkdownDescription: r.describe("resource.id"), Computed: true},
		"scope": resourceschema.SingleNestedAttribute{MarkdownDescription: r.describe("resource.scope"), Optional: true, Attributes: map[string]resourceschema.Attribute{
			"path": resourceschema.StringAttribute{MarkdownDescription: r.describe("resource.scope.path"), Optional: true},
		}},
	}}
}

type fakeDataSource struct {
	datasource.DataSource
	describe func(string) string
}

func (fakeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_fake"
}
func (d fakeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = datasourceschema.Schema{MarkdownDescription: d.describe("data"), Attributes: map[string]datasourceschema.Attribute{
		"id": datasourceschema.StringAttribute{MarkdownDescription: d.describe("data.id"), Required: true},
	}}
}
