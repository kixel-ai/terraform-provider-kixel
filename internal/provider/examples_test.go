package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func managedTypes(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, build := range (&kixelProvider{}).Resources(t.Context()) {
		var resp frameworkresource.MetadataResponse
		build().Metadata(t.Context(), frameworkresource.MetadataRequest{ProviderTypeName: "kixel"}, &resp)
		names = append(names, resp.TypeName)
	}
	return names
}

// Apply every published example exactly as written, apart from the provider's
// source and settings, then require an empty second plan and a full destroy.
func TestExamples(t *testing.T) {
	const examples = "../../examples/"
	var snippets []string
	for _, pattern := range []string{"resources/*/*.tf", "data-sources/*/*.tf"} {
		files, err := filepath.Glob(examples + pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: found %v, %v", pattern, files, err)
		}
		snippets = append(snippets, files...)
	}

	for _, tc := range []struct {
		name  string
		files []string
	}{
		{"quickstart", []string{examples + "quickstart/main.tf"}},
		{"snippets", append([]string{examples + "provider/provider.tf"}, snippets...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1(t)
			// The data source example reads a project that already exists.
			mock.project = client.Project{ID: "p123example", Name: "example", Org: "org-test", Role: "owner", CreatedAt: createdAt}

			var source strings.Builder
			for _, file := range tc.files {
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				source.Write(append(data, '\n'))
			}
			main := source.String()
			for old, rewired := range map[string]string{
				// Resolve to the in-process provider instead of the registry.
				`source  = "kixel-ai/kixel"`: `source  = "hashicorp/kixel"`,
				`provider "kixel" {}`:        fmt.Sprintf("provider \"kixel\" {\n  endpoint = %q\n  token = \"kixel_test\"\n}", server.URL+"/v1"),
			} {
				if strings.Count(main, old) != 1 {
					t.Fatalf("want exactly one %s in %v", old, tc.files)
				}
				main = strings.Replace(main, old, rewired, 1)
			}
			dir := t.TempDir()
			for name, data := range map[string]string{
				"main.tf":    main,
				"public.jwk": `{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"}` + "\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			variables := config.Variables{}
			if tc.name == "snippets" {
				for _, name := range []string{"recording_access_key_id", "recording_secret_access_key", "hls_access_key_id", "hls_secret_access_key"} {
					variables[name] = config.StringVariable("test-" + name)
				}
			}
			step := resource.TestStep{ProtoV6ProviderFactories: factories, ConfigDirectory: config.StaticDirectory(dir), ConfigVariables: variables}
			apply, replan := step, step
			apply.Check = func(state *terraform.State) error {
				if tc.name != "snippets" {
					return nil
				}
				// Every managed resource needs an applied example.
				var applied []string
				for _, r := range state.RootModule().Resources {
					applied = append(applied, r.Type)
				}
				for _, kind := range managedTypes(t) {
					if !slices.Contains(applied, kind) {
						return fmt.Errorf("%s has no applied example", kind)
					}
				}
				return nil
			}
			replan.PlanOnly = true
			replan.ConfigPlanChecks = resource.ConfigPlanChecks{
				PostApplyPreRefresh:  []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
			}
			unitParallelTest(t, resource.TestCase{
				Steps:        []resource.TestStep{apply, replan},
				CheckDestroy: func(*terraform.State) error { return mock.checkEmpty() },
			})
		})
	}
}
