package main

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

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
		"signing_key":          {"<project_id>/<id>", []string{"algorithm", "project_id", "public_key"}},
		"stream_key":           {"<project_id>/<id>", []string{"expires_at", "label", "path", "project_id"}},
		"recording_rule":       {"<project_id>/<id>", []string{"prefix", "project_id"}},
		"bucket":               {"<project_id>/<id>", []string{"bucket", "endpoint", "project_id", "region"}},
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
		"| `secret_access_key` | string | required, sensitive, write-only |",
		"| `hls.bucket_id` | string | required |",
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
