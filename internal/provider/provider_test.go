package provider

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// Acceptance tests create and destroy real projects. Run them with TF_ACC=1,
// KIXEL_TOKEN set to an Owner-role Organization token for a test account, and
// KIXEL_ENDPOINT for anything but production, such as https://api.kixel.wtf/v1.
// TestAccBucket also needs the KIXEL_ACC_BUCKET_* variables in accBucketEnv.

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"kixel": providerserver.NewProtocol6WithError(New("test")()),
}

// Every project an acceptance test creates is named with this prefix, so the
// sweeper can find what a failed run left behind.
const testPrefix = "tfacc-"

func preCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("KIXEL_TOKEN") == "" {
		t.Fatal("KIXEL_TOKEN must be an Owner-role Organization token for a test account")
	}
}

func testProjectName() string {
	return testPrefix + acctest.RandStringFromCharSet(10, "abcdefghijklmnopqrstuvwxyz0123456789")
}

func TestMain(m *testing.M) {
	resource.TestMain(providerTests{m})
}

// The plugin test harness calls Run only for tests, bypassing it for sweepers.
type providerTests struct{ *testing.M }

func (tests providerTests) Run() int {
	if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" && os.Getenv("TF_ACC_TERRAFORM_VERSION") == "" {
		if _, err := exec.LookPath("terraform"); err != nil {
			fmt.Fprintln(os.Stderr, "Terraform CLI is required for provider tests. Run via just check, just ci, or nix develop, run just acc with Terraform on PATH, or set TF_ACC_TERRAFORM_PATH.")
			return 1
		}
	}
	return tests.M.Run()
}

func unitParallelTest(t *testing.T, tc resource.TestCase) {
	t.Helper()
	t.Parallel()
	resource.UnitTest(t, tc)
}

func init() {
	resource.AddTestSweepers("kixel_project", &resource.Sweeper{
		Name: "kixel_project",
		F: func(_ string) error {
			endpoint := os.Getenv("KIXEL_ENDPOINT")
			if endpoint == "" {
				endpoint = client.DefaultEndpoint
			}
			c, err := client.New(endpoint, os.Getenv("KIXEL_TOKEN"), "terraform-provider-kixel/sweeper")
			if err != nil {
				return err
			}
			ctx := context.Background()
			projects, err := client.List[client.Project](ctx, c, "/projects", nil)
			if err != nil {
				return err
			}
			for _, p := range projects {
				if !strings.HasPrefix(p.ID, testPrefix) && !strings.HasPrefix(p.Name, testPrefix) {
					continue
				}
				if err := c.Do(ctx, client.Request{Method: http.MethodDelete, Path: projectPath(p.ID)}); err != nil && !client.IsNotFound(err) {
					return fmt.Errorf("sweeping %s: %w", p.ID, err)
				}
			}
			return nil
		},
	})
}

func nullResourcePlan(t *testing.T, s resourceschema.Schema) tfsdk.Plan {
	t.Helper()
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, attribute := range s.Attributes {
		values[name] = tftypes.NewValue(attribute.GetType().TerraformType(context.Background()), nil)
	}
	return tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), values)}
}

func nullResourceState(t *testing.T, s resourceschema.Schema) tfsdk.State {
	t.Helper()
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, attribute := range s.Attributes {
		values[name] = tftypes.NewValue(attribute.GetType().TerraformType(context.Background()), nil)
	}
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), values)}
}

func resourceSchema(t *testing.T, r frameworkresource.Resource) resourceschema.Schema {
	t.Helper()
	var response frameworkresource.SchemaResponse
	r.Schema(context.Background(), frameworkresource.SchemaRequest{}, &response)
	return response.Schema
}
