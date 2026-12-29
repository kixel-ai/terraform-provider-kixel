package provider

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

const (
	orgBillingAddr  = "kixel_org_billing_settings.test"
	orgBillingRoute = "/v1/orgs/org-test/billing/settings"
)

func orgBillingConfig(org, contact string) string {
	return fmt.Sprintf(`
resource "kixel_org_billing_settings" "test" {
  org_id          = %q
  billing_contact = %s
}
`, org, contact)
}

func offlineOrgBillingConfig(endpoint, contact string) string {
	return fmt.Sprintf(`
provider "kixel" {
  token    = "kixel_test"
  endpoint = %q
}
`, endpoint+"/v1") + orgBillingConfig("org-test", contact)
}

func orgBillingImport(org string) resource.TestStep {
	return resource.TestStep{
		ResourceName: orgBillingAddr, ImportState: true, ImportStateId: org,
		ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "org_id",
	}
}

// billingRecipient changes with org ownership and must stay out of state.
func TestOrgBillingSettingsSchema(t *testing.T) {
	got := slices.Sorted(maps.Keys(resourceSchema(t, &orgBillingSettingsResource{}).Attributes))
	if want := []string{"billing_contact", "org_id"}; !slices.Equal(got, want) {
		t.Fatalf("attributes = %q, want %q", got, want)
	}
}

func TestOfflineOrgBillingSettingsLifecycle(t *testing.T) {
	mock, server := newMockV1(t)
	setContact := func(contact *string) func() {
		return func() {
			mock.mu.Lock()
			defer mock.mu.Unlock()
			mock.billing.BillingContact = contact
		}
	}
	// Creation must clear a contact left by the dashboard, not adopt it.
	setContact(new("dashboard@example.com"))()

	null := offlineOrgBillingConfig(server.URL, "null")
	first := offlineOrgBillingConfig(server.URL, `"first@example.com"`)
	second := offlineOrgBillingConfig(server.URL, `"second@example.com"`)
	noContact := resource.TestCheckNoResourceAttr(orgBillingAddr, "billing_contact")
	contact := func(want string) resource.TestCheckFunc {
		return resource.TestCheckResourceAttr(orgBillingAddr, "billing_contact", want)
	}
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: null, Check: noContact},
			orgBillingImport("org-test"),
			{Config: first, Check: contact("first@example.com")},
			orgBillingImport("org-test"),
			// A committed PATCH whose response is lost is retried.
			{Config: second, Check: contact("second@example.com"), PreConfig: func() {
				mock.inject("PATCH "+orgBillingRoute, mockReply{truncate: true})
			}},
			// Out-of-band changes are corrected.
			{Config: second, Check: contact("second@example.com"), PreConfig: setContact(new("drift@example.com"))},
			{Config: null, Check: noContact},
			{Config: null, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
			{Config: first, Check: contact("first@example.com")},
			{ResourceName: orgBillingAddr, ImportState: true, ImportStateId: "org-test/extra", ExpectError: regexp.MustCompile("Invalid import ID")},
		},
		CheckDestroy: func(*terraform.State) error {
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if c := mock.billing.BillingContact; c != nil {
				return fmt.Errorf("destroy left billing contact %q", *c)
			}
			return nil
		},
	})
	mock.checkBodies("PATCH "+orgBillingRoute,
		`{"billingContact":null}`,
		`{"billingContact":"first@example.com"}`,
		`{"billingContact":"second@example.com"}`,
		`{"billingContact":"second@example.com"}`,
		`{"billingContact":"second@example.com"}`,
		`{"billingContact":null}`,
		`{"billingContact":"first@example.com"}`,
		`{"billingContact":null}`,
	)
}

func TestOfflineOrgBillingSettingsNotFound(t *testing.T) {
	mock, server := newMockV1(t)
	gone := failure(http.StatusNotFound, "not_found", "gone")
	config := offlineOrgBillingConfig(server.URL, `"ops@example.com"`)
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config},
			{RefreshState: true, ExpectNonEmptyPlan: true, PreConfig: func() { mock.inject("GET "+orgBillingRoute, gone) }},
			{Config: config},
			// The org disappears between the refresh and the reset.
			{Config: config, Destroy: true, PreConfig: func() { mock.inject("PATCH "+orgBillingRoute, gone) }},
		},
	})
}

func TestOfflineOrgBillingSettingsForbidden(t *testing.T) {
	mock, server := newMockV1(t)
	inject := func(method string) func() {
		return func() {
			mock.inject(method+" "+orgBillingRoute, failure(http.StatusForbidden, "forbidden", "owner required"))
		}
	}
	denied := func(operation string) *regexp.Regexp {
		message := operation + " organization billing settings requires the Owner role and the write:orgs/org-test/billing grant. Use an Organization token"
		return regexp.MustCompile(`(?s)billing access forbidden.*` + strings.ReplaceAll(regexp.QuoteMeta(message), " ", `\s+`) + `.*403\s+forbidden:\s+owner\s+required`)
	}
	config := offlineOrgBillingConfig(server.URL, `"ops@example.com"`)
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config, PreConfig: inject("PATCH"), ExpectError: denied("Setting")},
			{Config: config},
			{RefreshState: true, PreConfig: inject("GET"), ExpectError: denied("Reading")},
			{Config: offlineOrgBillingConfig(server.URL, "null"), PreConfig: inject("PATCH"), ExpectError: denied("Updating")},
			{Config: config, Destroy: true, PreConfig: inject("PATCH"), ExpectError: denied("Resetting")},
		},
	})
}

// Opt-in because it changes the shared staging org's Stripe contact and needs
// the write:orgs/<org_id>/billing grant.
func TestAccOrgBillingSettings(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("KIXEL_ACC_ORG_BILLING") != "1" {
		t.Skip("set TF_ACC=1 and KIXEL_ACC_ORG_BILLING=1 to change the token's organization billing contact")
	}
	preCheck(t)
	endpoint := os.Getenv("KIXEL_ENDPOINT")
	if endpoint == "" {
		endpoint = client.DefaultEndpoint
	}
	c, err := client.New(endpoint, os.Getenv("KIXEL_TOKEN"), "terraform-provider-kixel/test")
	if err != nil {
		t.Fatal(err)
	}
	var token struct{ Org string }
	if err := c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: "/security/tokens/current", Out: &token}); err != nil {
		t.Fatal(err)
	}
	settings := "/orgs/" + client.Escape(token.Org) + "/billing/settings"
	var prior client.BillingSettings
	if err := c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: settings, Out: &prior}); err != nil {
		t.Fatal(err)
	}
	// Cleanup does not run after an interrupt or a test timeout.
	t.Logf("prior billing contact of organization %s, to restore by hand if this run is interrupted: %q", token.Org, optionalString(prior.BillingContact).ValueString())
	t.Cleanup(func() {
		// t.Context is already canceled during cleanup.
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		body := client.BillingSettingsPatch{BillingContact: client.SetPtr(prior.BillingContact)}
		if err := c.Do(ctx, client.Request{Method: http.MethodPatch, Path: settings, Body: body, Safe: true}); err != nil {
			t.Errorf("restoring the prior billing contact of organization %s: %v", token.Org, err)
		}
	})

	first, second := testProjectName()+"@example.com", testProjectName()+"@example.com"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: orgBillingConfig(token.Org, fmt.Sprintf("%q", first)), Check: resource.TestCheckResourceAttr(orgBillingAddr, "billing_contact", first)},
			orgBillingImport(token.Org),
			{Config: orgBillingConfig(token.Org, fmt.Sprintf("%q", second)), Check: resource.TestCheckResourceAttr(orgBillingAddr, "billing_contact", second)},
			{Config: orgBillingConfig(token.Org, "null"), Check: resource.TestCheckNoResourceAttr(orgBillingAddr, "billing_contact")},
			{Config: orgBillingConfig(token.Org, fmt.Sprintf("%q", first)), Check: resource.TestCheckResourceAttr(orgBillingAddr, "billing_contact", first)},
		},
		CheckDestroy: func(*terraform.State) error {
			var after client.BillingSettings
			if err := c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: settings, Out: &after}); err != nil {
				return err
			}
			if after.BillingContact != nil {
				return fmt.Errorf("destroy left billing contact %q", *after.BillingContact)
			}
			return nil
		},
	})
}
