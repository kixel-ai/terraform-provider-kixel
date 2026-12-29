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
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// Acceptance tests create and destroy real projects. Run them with TF_ACC=1,
// KIXEL_TOKEN set to an Owner-role Organization token for a test account, and
// KIXEL_ENDPOINT for anything but production, such as https://api.moq.wtf/v1.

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
	if !terraformSweepRequested() && os.Getenv("TF_ACC_TERRAFORM_PATH") == "" && os.Getenv("TF_ACC_TERRAFORM_VERSION") == "" {
		if _, err := exec.LookPath("terraform"); err != nil {
			fmt.Fprintln(os.Stderr, "Terraform CLI is required for provider tests. Run via just check, just ci, or nix develop, or set TF_ACC_TERRAFORM_PATH.")
			os.Exit(1)
		}
	}
	resource.TestMain(m)
}

func terraformSweepRequested() bool {
	for _, arg := range os.Args[1:] {
		if arg == "-sweep" || strings.HasPrefix(arg, "-sweep=") {
			return true
		}
	}
	return false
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
