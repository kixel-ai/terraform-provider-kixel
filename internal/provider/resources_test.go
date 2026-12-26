package provider

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func importID(resourceName string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("%s not in state", resourceName)
		}
		return rs.Primary.Attributes["project_id"] + "/" + rs.Primary.ID, nil
	}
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
  name             = %q
  spend_cap_micros = 25000000
  public = {
    subscribe = ["demo/**"]
  }
}

data "kixel_project" "test" {
  id = kixel_project.test.id
}
`, name),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_project.test", "name", name),
					resource.TestCheckResourceAttr("kixel_project.test", "spend_cap_micros", "25000000"),
					resource.TestCheckTypeSetElemAttr("kixel_project.test", "public.subscribe.*", "demo/**"),
					resource.TestCheckResourceAttr("kixel_project.test", "public.publish.#", "0"),
					resource.TestCheckResourceAttr("kixel_project.test", "domain_access", "false"),
					resource.TestCheckResourceAttrSet("kixel_project.test", "created_at"),
					resource.TestCheckResourceAttrPair("data.kixel_project.test", "name", "kixel_project.test", "name"),
					resource.TestCheckResourceAttr("data.kixel_project.test", "spend_cap_micros", "25000000"),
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
					resource.TestCheckNoResourceAttr("kixel_project.test", "spend_cap_micros"),
					resource.TestCheckNoResourceAttr("kixel_project.test", "public"),
				),
			},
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
	project, jwk := testProjectName(), publicJWK(t)
	config := func(enabled bool) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_signing_key" "hmac" {
  project_id = kixel_project.test.id
  algorithm  = "HS256"
  label      = "acceptance"
  publish    = ["live/**"]
  subscribe  = ["**"]
  enabled    = %t
}

resource "kixel_signing_key" "pair" {
  project_id = kixel_project.test.id
  algorithm  = "ES256"
}

resource "kixel_signing_key" "imported" {
  project_id = kixel_project.test.id
  public_key = %q
}
`, project, enabled, jwk)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config(true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_signing_key.hmac", "key_type", "symmetric"),
					resource.TestCheckResourceAttr("kixel_signing_key.hmac", "enabled", "true"),
					resource.TestCheckTypeSetElemAttr("kixel_signing_key.hmac", "publish.*", "live/**"),
					resource.TestCheckResourceAttrSet("kixel_signing_key.hmac", "private_key"),
					resource.TestCheckResourceAttr("kixel_signing_key.pair", "key_type", "asymmetric"),
					resource.TestCheckResourceAttrSet("kixel_signing_key.pair", "private_key"),
					resource.TestCheckNoResourceAttr("kixel_signing_key.pair", "publish"),
					resource.TestCheckResourceAttr("kixel_signing_key.imported", "algorithm", "ES256"),
					resource.TestCheckNoResourceAttr("kixel_signing_key.imported", "private_key"),
				),
			},
			{
				// A symmetric key's secret reads back on import.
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
				ImportStateVerifyIgnore: []string{"private_key"},
			},
			{
				ResourceName:            "kixel_signing_key.imported",
				ImportState:             true,
				ImportStateIdFunc:       importID("kixel_signing_key.imported"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"public_key"},
			},
			{
				Config: config(false),
				Check:  resource.TestCheckResourceAttr("kixel_signing_key.hmac", "enabled", "false"),
			},
		},
	})
}

func TestAccRecordingRule(t *testing.T) {
	project := testProjectName()
	config := func(vod bool, retention int) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_recording_rule" "test" {
  project_id     = kixel_project.test.id
  label          = "acceptance"
  patterns       = ["live/**/*.hang", "hello.hang"]
  vod_enabled    = %t
  retention_days = %d
}

data "kixel_recordings" "test" {
  project_id = kixel_recording_rule.test.project_id
}

data "kixel_usage" "test" {
  project_id = kixel_project.test.id
  period     = "month"
}
`, project, vod, retention)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config(true, 7),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckTypeSetElemAttr("kixel_recording_rule.test", "patterns.*", "live/**/*.hang"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "retention_days", "7"),
					resource.TestCheckNoResourceAttr("kixel_recording_rule.test", "bucket"),
					resource.TestCheckNoResourceAttr("kixel_recording_rule.test", "bucket_id"),
					resource.TestCheckResourceAttr("data.kixel_recordings.test", "recordings.#", "0"),
					resource.TestCheckResourceAttrSet("data.kixel_usage.test", "items.#"),
				),
			},
			{
				ResourceName:      "kixel_recording_rule.test",
				ImportState:       true,
				ImportStateIdFunc: importID("kixel_recording_rule.test"),
				ImportStateVerify: true,
			},
			{
				Config: config(false, 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "vod_enabled", "false"),
					resource.TestCheckResourceAttr("kixel_recording_rule.test", "retention_days", "1"),
				),
			},
		},
	})
}

func TestAccSyncTarget(t *testing.T) {
	project := testProjectName()
	config := func(label, prefix string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_sync_target" "test" {
  project_id       = kixel_project.test.id
  kind             = "custom"
  label            = %q
  publish_prefixes = [%q]
  publish_url      = "https://relay.example.com/acceptance?jwt=secret"
}
`, project, label, prefix)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config("first", "live"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_sync_target.test", "publish_configured", "true"),
					resource.TestCheckResourceAttr("kixel_sync_target.test", "publish_origin", "https://relay.example.com"),
					resource.TestCheckTypeSetElemAttr("kixel_sync_target.test", "publish_prefixes.*", "live"),
				),
			},
			{
				ResourceName:            "kixel_sync_target.test",
				ImportState:             true,
				ImportStateIdFunc:       importID("kixel_sync_target.test"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"publish_url"},
			},
			{
				Config: config("second", "events"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_sync_target.test", "label", "second"),
					resource.TestCheckTypeSetElemAttr("kixel_sync_target.test", "publish_prefixes.*", "events"),
				),
			},
		},
	})
}

func TestAccWebhook(t *testing.T) {
	project := testProjectName()
	config := func(prefix string, enabled bool, events string) string {
		return fmt.Sprintf(`
resource "kixel_project" "test" {
  name = %q
}

resource "kixel_webhook" "test" {
  project_id = kixel_project.test.id
  url        = "https://hooks.example.com/acceptance?token=secret"
  events     = [%s]
  prefix     = %q
  enabled    = %t
}
`, project, events, prefix, enabled)
	}
	resource.ParallelTest(t, resource.TestCase{
		PreCheck:                 func() { preCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				// Created disabled: the create enables it, and the provider pauses it.
				Config: config("live", false, `"broadcast.started", "recording.ready"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_webhook.test", "format", "json"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "prefix", "live"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "enabled", "false"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "events.#", "2"),
					resource.TestCheckResourceAttrWith("kixel_webhook.test", "secret", func(v string) error {
						if !strings.HasPrefix(v, "whsec_") {
							return fmt.Errorf("secret %q lacks the whsec_ prefix", v)
						}
						return nil
					}),
				),
			},
			{
				// The single-item GET reads everything back but the secret.
				ResourceName:            "kixel_webhook.test",
				ImportState:             true,
				ImportStateIdFunc:       importID("kixel_webhook.test"),
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"secret"},
			},
			{
				Config: config("", true, `"recording.failed"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_webhook.test", "prefix", ""),
					resource.TestCheckResourceAttr("kixel_webhook.test", "enabled", "true"),
					resource.TestCheckTypeSetElemAttr("kixel_webhook.test", "events.*", "recording.failed"),
					resource.TestCheckResourceAttr("kixel_webhook.test", "events.#", "1"),
					resource.TestCheckResourceAttrSet("kixel_webhook.test", "secret"),
				),
			},
		},
	})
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
		if got := webhookURL(tc.known, tc.read).ValueString(); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
