package provider

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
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
	"golang.org/x/net/idna"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// Acceptance tests create and destroy real projects. Run them with TF_ACC=1,
// KIXEL_TOKEN set to an Owner-role Organization token for a test account, and
// KIXEL_ENDPOINT set to https://api.kixel.wtf/v1. acceptanceEndpoint refuses
// production.

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"kixel": providerserver.NewProtocol6WithError(New("test")()),
}

// Every project an acceptance test creates is named with this prefix, so the
// sweeper can find what a failed run left behind.
const testPrefix = "tfacc-"

// acceptanceEndpoint returns where live tests and the sweeper may create and
// delete projects. It never falls back to the provider's production default.
func acceptanceEndpoint(env func(string) string) (string, error) {
	endpoint := env("KIXEL_ENDPOINT")
	if endpoint == "" {
		return "", errors.New("KIXEL_ENDPOINT must be set for acceptance tests and the sweeper, for example to https://api.kixel.wtf/v1")
	}
	if err := client.ValidateEndpoint(endpoint); err != nil {
		return "", fmt.Errorf("KIXEL_ENDPOINT: %w", err)
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("KIXEL_ENDPOINT: %w", err)
	}
	host := u.Hostname()
	// Compare the name Go's HTTP client would dial.
	if _, err := netip.ParseAddr(host); err != nil {
		if host, err = idna.Lookup.ToASCII(host); err != nil {
			return "", fmt.Errorf("KIXEL_ENDPOINT has an invalid host: %w", err)
		}
	}
	if strings.EqualFold(strings.TrimRight(host, "."), "api.kixel.ai") && env("KIXEL_ACC_ALLOW_PROD") != "1" {
		return "", errors.New("KIXEL_ENDPOINT targets production, where acceptance tests and the sweeper create and delete real projects. Use https://api.kixel.wtf/v1, or set KIXEL_ACC_ALLOW_PROD=1 to override")
	}
	return endpoint, nil
}

func preCheck(t testing.TB) {
	t.Helper()
	if _, err := acceptanceEndpoint(os.Getenv); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("KIXEL_TOKEN") == "" {
		t.Fatal("KIXEL_TOKEN must be an Owner-role Organization token for a test account")
	}
}

// acceptanceClient calls the live API directly, for tests that need more than
// Terraform can see.
func acceptanceClient(t *testing.T) *client.Client {
	t.Helper()
	preCheck(t)
	c, err := client.New(os.Getenv("KIXEL_ENDPOINT"), os.Getenv("KIXEL_TOKEN"), "terraform-provider-kixel/test")
	if err != nil {
		t.Fatal(err)
	}
	return c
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
		F:    func(string) error { return sweepProjects(os.Getenv) },
	})
}

func sweepProjects(env func(string) string) error {
	endpoint, err := acceptanceEndpoint(env)
	if err != nil {
		return err
	}
	c, err := client.New(endpoint, env("KIXEL_TOKEN"), "terraform-provider-kixel/sweeper")
	if err != nil {
		return err
	}
	ctx := context.Background()
	projects, err := c.ListProjects(ctx, client.ListProjectsQuery{})
	if err != nil {
		return err
	}
	for _, p := range projects {
		if !strings.HasPrefix(p.ID, testPrefix) && !strings.HasPrefix(p.Name, testPrefix) {
			continue
		}
		if err := c.DeleteProject(ctx, p.ID); err != nil && !client.IsNotFound(err) {
			return fmt.Errorf("sweeping %s: %w", p.ID, err)
		}
	}
	return nil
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
