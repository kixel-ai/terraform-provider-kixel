package provider

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func importID(resourceName string) resource.ImportStateIdFunc {
	return scopedImportID(resourceName, "project_id")
}

func scopedImportID(resourceName, scope string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("%s not in state", resourceName)
		}
		return rs.Primary.Attributes[scope] + "/" + rs.Primary.ID, nil
	}
}

func TestAccProjectToken(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("KIXEL_ACC_ORG_TOKENS") != "1" {
		t.Skip("set TF_ACC=1 and KIXEL_ACC_ORG_TOKENS=1 to test project and organization tokens and metadata")
	}
	project := testProjectName()
	config := fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}
resource "kixel_project_token" "test" {
  project_id = kixel_project.test.id
  read       = ["keys"]
  write      = ["webhooks"]
`, project)
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps:                    tokenSteps("kixel_project_token.test", "project_id", config, project),
	})
}

func accTokenOrg(t *testing.T) string {
	t.Helper()
	if os.Getenv(resource.EnvTfAcc) == "" || os.Getenv("KIXEL_ACC_ORG_TOKENS") != "1" {
		t.Skip("set TF_ACC=1 and KIXEL_ACC_ORG_TOKENS=1 to test organization tokens and metadata")
	}
	c := acceptanceClient(t)
	var token client.ApiToken
	if err := c.GetCurrentToken(t.Context(), &token); err != nil {
		t.Fatal(err)
	}
	return token.Org
}

func TestAccOrgToken(t *testing.T) {
	org := accTokenOrg(t)
	config := fmt.Sprintf(`
resource "kixel_org_token" "test" {
  org_id = %q
  read   = ["orgs/%s/tokens"]
`, org, org)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps:                    tokenSteps("kixel_org_token.test", "org_id", config, testProjectName()),
	})
}

func tokenSteps(addr, scope, config, name string) []resource.TestStep {
	// Bound the life of tokens left by an interrupted run to the acceptance
	// suite's 15-minute budget (just acc and the Tests workflow).
	expiry := time.Now().UTC().Add(15 * time.Minute).Format(time.RFC3339)
	configure := func(name string) string {
		return config + fmt.Sprintf(`
  name       = %q
  expires_at = %q
  lifecycle { create_before_destroy = true }
}
`, name, expiry)
	}
	var priorID, priorSecret string
	check := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttrSet(addr, "org"),
		resource.TestCheckResourceAttrSet(addr, "created_at"),
		resource.TestCheckResourceAttr(addr, "expires_at", expiry),
		resource.TestCheckResourceAttrWith(addr, "id", func(id string) error {
			if id == "" || id == priorID {
				return fmt.Errorf("expected a fresh token ID")
			}
			priorID = id
			return nil
		}),
		resource.TestCheckResourceAttrWith(addr, "token", func(secret string) error {
			if !strings.HasPrefix(secret, "kixel_") || secret == priorSecret {
				return fmt.Errorf("expected a fresh bearer secret")
			}
			priorSecret = secret
			return nil
		}),
	)
	return []resource.TestStep{
		{Config: configure(name), Check: check},
		{ResourceName: addr, ImportState: true, ImportStateIdFunc: scopedImportID(addr, scope), ImportStateVerify: true, ImportStateVerifyIgnore: []string{"token"}},
		{Config: configure(name + "-rotated"), Check: check, ConfigPlanChecks: resource.ConfigPlanChecks{
			PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreateBeforeDestroy)},
		}},
	}
}

func TestAccOrgDataSource(t *testing.T) {
	org := accTokenOrg(t)
	const addr = "data.kixel_org.test"
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`data "kixel_org" "test" { id = %q }`, org),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "id", org),
				resource.TestCheckResourceAttrSet(addr, "slug"),
				resource.TestCheckResourceAttrSet(addr, "kind"),
				resource.TestCheckResourceAttrSet(addr, "role"),
				resource.TestCheckResourceAttrSet(addr, "created_at"),
			),
		}},
	})
}

func TestAccProject(t *testing.T) {
	name, renamed := testProjectName(), testProjectName()
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

data "kixel_project" "test" {
  id = kixel_project.test.id
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_project.test", "name", name),
					resource.TestCheckResourceAttrSet("kixel_project.test", "id"),
					resource.TestCheckResourceAttrSet("kixel_project.test", "org"),
					resource.TestCheckResourceAttr("data.kixel_project.test", "name", name),
					resource.TestCheckResourceAttrPair("data.kixel_project.test", "org", "kixel_project.test", "org"),
					resource.TestCheckResourceAttrSet("kixel_project.test", "created_at"),
					resource.TestCheckResourceAttr("data.kixel_project.test", "role", "owner"),
				),
			},
			{
				ResourceName:      "kixel_project.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				Config: fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}
`, renamed),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_project.test", "name", renamed),
				),
			},
		},
	})
}

func TestAccProjectAccess(t *testing.T) {
	project := testProjectName()
	var initialSecret string
	config := func(prefix, token string, timeout int, version string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  id   = %[1]q
  name = %[1]q
}

resource "kixel_public_access" "test" {
  project_id = kixel_project.test.id
  subscribe  = [%[2]q]
}

resource "kixel_session_limits" "test" {
  project_id = kixel_project.test.id
  token      = %[3]s
  remote     = 100
}

resource "kixel_auth_endpoint" "test" {
  project_id                      = kixel_project.test.id
  url                             = "https://auth.example.com/path"
  timeout_ms                      = %[4]d
  secret_rotation_version         = %[5]q
  secret_rotation_overlap_seconds = 3600
}
`, project, prefix, token, timeout, version)
	}
	importSingleton := func(address string, withheld ...string) resource.TestStep {
		return resource.TestStep{
			ResourceName:                         address,
			ImportState:                          true,
			ImportStateId:                        project,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "project_id",
			ImportStateVerifyIgnore:              withheld,
		}
	}

	importEndpoint := importSingleton("kixel_auth_endpoint.test", "url", "secret", "secret_rotation_version", "secret_rotation_overlap_seconds")

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config("live", "10", 1000, "v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemAttr("kixel_public_access.test", "subscribe.*", "live"),
					resource.TestCheckResourceAttr("kixel_session_limits.test", "token", "10"),
					resource.TestCheckResourceAttr("kixel_session_limits.test", "remote", "100"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "origin", "https://auth.example.com"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "timeout_ms", "1000"),
					checkSecret("kixel_auth_endpoint.test", &initialSecret),
				),
			},
			importSingleton("kixel_public_access.test"),
			importSingleton("kixel_session_limits.test"),
			importEndpoint,
			{
				Config: config("demo", "null", 2000, "v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemAttr("kixel_public_access.test", "subscribe.*", "demo"),
					resource.TestCheckNoResourceAttr("kixel_session_limits.test", "token"),
					resource.TestCheckResourceAttr("kixel_session_limits.test", "remote", "100"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "timeout_ms", "2000"),
					checkUnchanged("kixel_auth_endpoint.test", &initialSecret),
				),
			},
			{
				Config: config("demo", "null", 2000, "v2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kixel_auth_endpoint.test", plancheck.ResourceActionUpdate),
				}},
				Check: checkRotated("kixel_auth_endpoint.test", &initialSecret),
			},
			// Import must reproduce the expiry from the rotation response verbatim.
			importEndpoint,
		},
	})
}

func publicJWK(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdh, err := key.PublicKey.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	point := ecdh.Bytes() // 0x04 || X || Y
	jwk, err := json.Marshal(map[string]string{
		"kty": "EC", "crv": "P-256", "alg": "ES256",
		"x": base64.RawURLEncoding.EncodeToString(point[1:33]),
		"y": base64.RawURLEncoding.EncodeToString(point[33:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(jwk)
}

func TestAccSigningKey(t *testing.T) {
	// The moq CLI writes base64url key files that end in a newline.
	project, jwk := testProjectName(), base64.RawURLEncoding.EncodeToString([]byte(publicJWK(t)))+"\n"
	config := func(enabled bool, publish string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_signing_key" "hmac" {
  project_id = kixel_project.test.id
  algorithm  = "HS256"
  custody   = "api"
  label      = "acceptance"
  enabled    = %t
}

resource "kixel_signing_key" "pair" {
  project_id = kixel_project.test.id
  algorithm  = "ES256"
  custody   = "client"
  scope     = { publish = %s }
}

resource "kixel_signing_key" "imported" {
  project_id = kixel_project.test.id
  public_key = %q
}
`, project, enabled, publish, jwk)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config(true, `["live", "live/cam"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_signing_key.hmac", "key_type", "symmetric"),
					resource.TestCheckResourceAttr("kixel_signing_key.hmac", "enabled", "true"),
					resource.TestCheckNoResourceAttr("kixel_signing_key.hmac", "private_key"),
					resource.TestCheckResourceAttr("kixel_signing_key.pair", "key_type", "asymmetric"),
					resource.TestCheckResourceAttrSet("kixel_signing_key.pair", "private_key"),
					resource.TestCheckResourceAttr("kixel_signing_key.imported", "algorithm", "ES256"),
					resource.TestCheckNoResourceAttr("kixel_signing_key.imported", "private_key"),
				),
			},
			{
				// Imported keys keep private material withheld on refresh.
				ResourceName:      "kixel_signing_key.hmac",
				ImportState:       true,
				ImportStateIdFunc: importID("kixel_signing_key.hmac"),
				ImportStateVerify: true,
			},
			{
				// An asymmetric private key is returned only at creation.
				ResourceName:            "kixel_signing_key.pair",
				ImportState:             true,
				ImportStateIdFunc:       importID("kixel_signing_key.pair"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"private_key", "custody", "scope"},
			},
			{
				ResourceName:            "kixel_signing_key.imported",
				ImportState:             true,
				ImportStateIdFunc:       importID("kixel_signing_key.imported"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"public_key"},
			},
			{
				// An equivalent scope must not replace the key.
				Config:           config(true, `["live"]`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: config(false, `["live"]`),
				Check:  resource.TestCheckResourceAttr("kixel_signing_key.hmac", "enabled", "false"),
			},
		},
	})
}

func TestAccStreamKey(t *testing.T) {
	const addr = "kixel_stream_key.test"
	project := testProjectName()
	expires := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	utc := expires.UTC().Format(time.RFC3339)
	offset := expires.In(time.FixedZone("", 3600)).Format(time.RFC3339)
	config := func(path, label, expires string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_stream_key" "test" {
  project_id = kixel_project.test.id
  path       = %q
  label      = %q
  expires_at = %q

  lifecycle {
    create_before_destroy = true
  }
}
`, project, path, label, expires)
	}
	previous := map[string]string{}
	check := func(path, label, expires string) resource.TestCheckFunc {
		checks := []resource.TestCheckFunc{
			resource.TestCheckResourceAttr(addr, "path", path),
			resource.TestCheckResourceAttr(addr, "label", label),
			resource.TestCheckResourceAttr(addr, "expires_at", expires),
			resource.TestCheckResourceAttrSet(addr, "created_at"),
		}
		for attr, prefix := range map[string]string{"id": "mk_", "secret": "mks_", "passphrase": ""} {
			checks = append(checks, resource.TestCheckResourceAttrWith(addr, attr, func(v string) error {
				if v == "" || !strings.HasPrefix(v, prefix) || v == previous[attr] {
					return fmt.Errorf("%s is empty, unchanged, or lacks the %q prefix", attr, prefix)
				}
				previous[attr] = v
				return nil
			}))
		}
		return resource.ComposeAggregateTestCheckFunc(checks...)
	}
	replace := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreateBeforeDestroy),
	}}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("live/one", "one", utc), Check: check("live/one", "one", utc)},
			{
				ResourceName:            addr,
				ImportState:             true,
				ImportStateIdFunc:       importID(addr),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret", "passphrase"},
			},
			// Another spelling of the same instant changes nothing.
			{Config: config("live/one", "one", offset), PlanOnly: true},
			// A configured offset survives the API's UTC answer.
			{Config: config("live/one", "two", offset), ConfigPlanChecks: replace, Check: check("live/one", "two", offset)},
			{Config: config("live/two", "two", offset), ConfigPlanChecks: replace, Check: check("live/two", "two", offset)},
		},
	})
}

func TestAccRecordingRule(t *testing.T) {
	project := testProjectName()
	config := func(enabled bool, retention int, name, description string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_recording_rule" "test" {
  project_id     = kixel_project.test.id
  prefix         = "live"
  name           = %q
  description    = %q
  enabled        = %t
  retention_days = %d
  force_destroy  = true
}
`, project, name, description, enabled, retention)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config(true, 7, "Live recordings", "Initial recording rule"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "retention_days", "7"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "force_destroy", "true"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "name", "Live recordings"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "description", "Initial recording rule"),
				),
			},
			{
				ResourceName:            "kixel_recording_rule.test",
				ImportState:             true,
				ImportStateIdFunc:       importID("kixel_recording_rule.test"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"force_destroy"},
			},
			{
				Config: config(false, 1, "Updated recordings", "Updated recording rule"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "enabled", "false"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "retention_days", "1"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "name", "Updated recordings"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "description", "Updated recording rule"),
				),
			},
		},
	})
}

func TestAccWebhook(t *testing.T) {
	project := testProjectName()
	var initialSecret string
	config := func(enabled bool, events, version string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_webhook" "test" {
  project_id                      = kixel_project.test.id
  url                             = "https://hooks.example.com/acceptance?token=secret"
  events                          = [%s]
  enabled                         = %t
  secret_rotation_version         = %q
  secret_rotation_overlap_seconds = 3600
}
`, project, events, enabled, version)
	}
	verifyImport := resource.TestStep{
		ResourceName:            "kixel_webhook.test",
		ImportState:             true,
		ImportStateIdFunc:       importID("kixel_webhook.test"),
		ImportStateVerify:       true,
		ImportStateVerifyIgnore: []string{"url", "secret", "secret_rotation_version", "secret_rotation_overlap_seconds"},
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				// Created disabled directly through the API.
				Config: config(false, `"broadcast.started", "recording.ready"`, "v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_webhook.test", "origin", "https://hooks.example.com"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "enabled", "false"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "events.#", "2"),
					checkSecret("kixel_webhook.test", &initialSecret),
				),
			},
			verifyImport,
			{
				Config: config(true, `"recording.failed"`, "v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_webhook.test", "enabled", "true"),
					resource.TestCheckTypeSetElemAttr("kixel_webhook.test", "events.*", "recording.failed"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "events.#", "1"),
					checkUnchanged("kixel_webhook.test", &initialSecret),
				),
			},
			{
				Config: config(true, `"recording.failed"`, "v2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("kixel_webhook.test", plancheck.ResourceActionUpdate),
				}},
				Check: checkRotated("kixel_webhook.test", &initialSecret),
			},
			// Import must reproduce the expiry from the rotation response verbatim.
			verifyImport,
		},
	})
}

// checkSecret records a freshly issued Standard Webhooks signing secret.
func checkSecret(address string, secret *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(address, "secret", func(v string) error {
		if !strings.HasPrefix(v, "whsec_") {
			return fmt.Errorf("signing secret lacks the whsec_ prefix")
		}
		*secret = v
		return nil
	})
}

// checkUnchanged compares without printing either secret, as
// TestCheckResourceAttrPtr would.
func checkUnchanged(address string, initial *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(address, "secret", func(v string) error {
		if v != *initial {
			return fmt.Errorf("signing secret changed without rotation")
		}
		return nil
	})
}

// checkRotated expects a secret other than initial and a one-hour overlap.
func checkRotated(address string, initial *string) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttrWith(address, "secret", func(v string) error {
			if !strings.HasPrefix(v, "whsec_") || v == *initial {
				return fmt.Errorf("signing secret did not change during rotation")
			}
			return nil
		}),
		resource.TestCheckResourceAttrWith(address, "previous_secret_expires_at", func(v string) error {
			expires, err := time.Parse(time.RFC3339Nano, v)
			if err != nil {
				return fmt.Errorf("previous secret expiry is not RFC 3339: %w", err)
			}
			remaining := time.Until(expires)
			// Allow the full 15-minute acceptance test budget (just acc and Tests)
			// for elapsed time and clock skew, well clear of the API's 24-hour default.
			const tolerance = 15 * time.Minute
			if remaining < time.Hour-tolerance || remaining > time.Hour+tolerance {
				return fmt.Errorf("previous secret expiry is %s from now, want about one hour", remaining)
			}
			return nil
		}),
	)
}

func TestWebhookURL(t *testing.T) {
	known := types.StringValue("https://hooks.example.com/kixel?token=secret")
	for _, tc := range []struct {
		name  string
		known types.String
		read  string
		want  string
	}{
		{"full read", known, "https://hooks.example.com/kixel?token=secret", "https://hooks.example.com/kixel?token=secret"},
		{"withheld to its origin", known, "https://hooks.example.com", "https://hooks.example.com/kixel?token=secret"},
		{"another origin is drift", known, "https://other.example.com", "https://other.example.com"},
		{"another path is drift", known, "https://hooks.example.com/other", "https://hooks.example.com/other"},
		{"imported", types.StringNull(), "https://hooks.example.com", "https://hooks.example.com"},
	} {
		if got := withheldURL(tc.known, tc.read).ValueString(); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAccTransform(t *testing.T) {
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps:                    transformSteps(testProjectName()),
	})
}

// Keep transcription disabled throughout so a staging org needs no payment
// method. Dubbing requires a separate deployment feature.
func transformSteps(project string) []resource.TestStep {
	const addr = "kixel_transform.test"
	config := func(prefix, settings string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_transform" "test" {
  project_id  = kixel_project.test.id
  enabled     = false
  prefix      = %q
  name        = "Captions for %s"
  description = "Transcribe %s"
  transcribe  = %s
}
`, project, prefix, prefix, prefix, settings)
	}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}}
	return []resource.TestStep{
		{Config: config("live", "{}"), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "enabled", "false"), resource.TestCheckResourceAttr(addr, "kind", "transcribe"),
			resource.TestCheckResourceAttr(addr, "trigger", "on_subscribe"), resource.TestCheckResourceAttr(addr, "transcribe.diarize", "false"),
		)},
		{ResourceName: addr, ImportState: true, ImportStateIdFunc: importID(addr), ImportStateVerify: true},
		{Config: config("talks", `{ language = "en-us", diarize = true, keyterms = ["Kixel", "MoQ"] }`), ConfigPlanChecks: update,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(addr, "prefix", "talks"), resource.TestCheckResourceAttr(addr, "name", "Captions for talks"),
				resource.TestCheckResourceAttr(addr, "description", "Transcribe talks"), resource.TestCheckResourceAttr(addr, "transcribe.language", "en-us"),
				resource.TestCheckResourceAttr(addr, "transcribe.diarize", "true"), resource.TestCheckTypeSetElemAttr(addr, "transcribe.keyterms.*", "MoQ"),
				resource.TestCheckTypeSetElemAttr(addr, "transcribe.keyterms.*", "Kixel"),
			)},
		{Config: config("talks", `{ language = null, diarize = true }`), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckNoResourceAttr(addr, "transcribe.language"), resource.TestCheckResourceAttr(addr, "transcribe.keyterms.#", "0"),
			resource.TestCheckResourceAttr(addr, "transcribe.diarize", "true"),
		)},
	}
}
