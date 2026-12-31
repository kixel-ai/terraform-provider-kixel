package provider

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"testing"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestKeysWebhooksWireContracts(t *testing.T) {
	mock, server := newMockV1(t)
	mock.hook = existingHook()
	c, err := client.New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}

	var key client.SigningKey
	if err := c.CreateKey(t.Context(), "p1", client.KeyInput{Algorithm: "ES256", Custody: "client", Label: new("key")}, &key); err != nil {
		t.Fatal(err)
	}
	if key.Label != "key" || string(key.PublicKey) != `{"kty":"EC","alg":"ES256","kid":"k1"}` || key.PrivateKey == nil || *key.PrivateKey == "" {
		t.Fatalf("decoded key: %+v", key)
	}
	var hook client.Webhook
	if err := c.UpdateWebhook(t.Context(), "p1", "h1", client.WebhookPatch{URL: client.Set("https://hooks.example.com:443/path")}, &hook); err != nil {
		t.Fatal(err)
	}
	if hook.Origin != "https://hooks.example.com:443" || hook.Secret != nil {
		t.Fatalf("decoded webhook: %+v", hook)
	}
	mock.checkBodies("POST /v1/projects/p1/keys", `{"algorithm":"ES256","custody":"client","label":"key"}`)
	mock.checkBodies("PATCH /v1/projects/p1/webhooks/h1", `{"url":"https://hooks.example.com:443/path"}`)
}

func TestKeysWebhooksValidationAndOrigins(t *testing.T) {
	for _, param := range []string{"d", "k", "p", "q", "dp", "dq", "qi", "oth"} {
		raw := fmt.Sprintf(`{"kty":"EC","%s":"secret"}`, param)
		if _, err := parsePublicJWK(base64.RawURLEncoding.EncodeToString([]byte(raw))); err == nil {
			t.Errorf("private parameter %q accepted", param)
		}
	}
	if _, err := parsePublicJWK(`{"kty":"oct"}`); err == nil {
		t.Fatal("symmetric JWK accepted")
	}
	a, err := parsePublicJWK(`{"alg":"ES256","kty":"EC","x":"x"}`)
	if err != nil {
		t.Fatal(err)
	}
	b, err := parsePublicJWK(`eyJrdHkiOiJFQyIsImFsZyI6IkVTMjU2IiwieCI6IngifQ`)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("JSON and base64 JWK differ: %#v %#v", a, b)
	}
	if !withheld(types.StringValue("HTTPS://Relay.Example.com:443/path"), "https://relay.example.com") {
		t.Fatal("expected equivalent origins")
	}
	known := types.StringValue("https://hooks.example.com/path?token=x")
	if !withheld(known, "https://hooks.example.com:443") {
		t.Fatal("default HTTPS port should be withheld")
	}
	if withheld(known, "https://hooks.example.com/other") {
		t.Fatal("path should be drift")
	}
}

func TestKeysWebhooksProviderCRUD(t *testing.T) {
	mock, server := newMockV1(t)
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "key" {
  project_id = "p1"
  algorithm = "ES256"
  custody = "client"
  label = "one"
}
resource "kixel_signing_key" "imported" {
  project_id = "p1"
  public_key = "{\"kty\":\"EC\",\"alg\":\"ES256\",\"x\":\"x\",\"y\":\"y\"}"
}
resource "kixel_webhook" "hook" {
  project_id = "p1"
  url = "https://hooks.example.com/path"
  events = ["recording.ready"]
}`, server.URL+"/v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_signing_key.key", "public_jwk", `{"kty":"EC","alg":"ES256","kid":"k1"}`),
					resource.TestCheckResourceAttr("kixel_webhook.hook", "origin", "https://hooks.example.com"),
				),
			},
			{
				Config: fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "key" {
  project_id = "p1"
  algorithm = "ES256"
  custody = "client"
  label = "two"
}
resource "kixel_signing_key" "imported" {
  project_id = "p1"
  public_key = "{ \"y\": \"y\", \"x\": \"x\", \"alg\": \"ES256\", \"kty\": \"EC\" }"
}
resource "kixel_webhook" "hook" {
  project_id = "p1"
  url = "https://hooks.example.com/changed"
  events = ["recording.failed"]
}`, server.URL+"/v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_signing_key.key", "label", "two"),
					resource.TestCheckTypeSetElemAttr("kixel_webhook.hook", "events.*", "recording.failed"),
				),
			},
		},
	})
	mock.checkBodies("POST /v1/projects/p1/keys", `{"algorithm":"ES256","custody":"client","label":"one"}`)
	mock.checkBodies("PATCH /v1/projects/p1/webhooks/h1", `{"url":"https://hooks.example.com/changed","events":["recording.failed"]}`)
}

func existingKey() client.SigningKey {
	return client.SigningKey{ID: "k1", Algorithm: "ES256", CanSign: false, Enabled: true, PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1","crv":"P-256","x":"x","y":"y"}`), CreatedAt: createdAt}
}

func existingHook() client.Webhook {
	return client.Webhook{ID: "h1", Origin: "https://hooks.example.com", Events: []string{"recording.ready"}, Enabled: true, CreatedAt: createdAt, UpdatedAt: createdAt}
}

func TestKeysWebhooksPostImport(t *testing.T) {
	t.Parallel()
	t.Run("signing key", func(t *testing.T) {
		api, server := newMockV1(t)
		api.keys["k1"] = existingKey()

		config := func(label, jwk string) string {
			return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "test" {
  project_id = "p1"
  public_key = %q
  label = %q
}`, server.URL+"/v1", jwk, label)
		}
		const jwk = `{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"}`
		const reordered = `{ "y": "y", "x": "x", "crv": "P-256", "alg": "ES256", "kty": "EC" }`
		const different = `{"kty":"EC","alg":"ES256","crv":"P-256","x":"other","y":"y"}`
		replace := resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction("kixel_signing_key.test", plancheck.ResourceActionReplace),
		}}
		importKey := resource.TestStep{ResourceName: "kixel_signing_key.test", ImportState: true, ImportStatePersist: true, ImportStateId: "p1/k1", Config: config("", jwk)}
		unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
			importKey,
			{Config: config("", different), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: replace},
			{Config: config("after-import", jwk), Check: resource.TestCheckResourceAttr("kixel_signing_key.test", "public_key", jwk)},
			{Config: config("after-import", reordered), PlanOnly: true, PreConfig: func() {
				if slices.Contains(api.routes(), "DELETE /v1/projects/p1/keys/k1") {
					t.Fatal("first apply after import deleted the signing key")
				}
			}},
			{Config: config("after-import", base64.RawURLEncoding.EncodeToString([]byte(jwk))), PlanOnly: true},
			{Config: config("after-import", different), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: replace},
			{Config: config("after-import", reordered), PlanOnly: true, PreConfig: func() { api.mu.Lock(); delete(api.keys, "k1"); api.mu.Unlock() }, ExpectNonEmptyPlan: true},
		}})
		api.checkBodies("PATCH /v1/projects/p1/keys/k1", `{"label":"after-import"}`)
	})

	t.Run("webhook", func(t *testing.T) {
		api, server := newMockV1(t)
		api.hook = existingHook()

		config := func(url string) string {
			return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_webhook" "test" {
  project_id = "p1"
  url = %q
  events = ["recording.ready"]
}`, server.URL+"/v1", url)
		}
		unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
			{ResourceName: "kixel_webhook.test", ImportState: true, ImportStatePersist: true, ImportStateId: "p1/h1", Config: config("https://hooks.example.com/path")},
			{Config: config("https://hooks.example.com/changed")},
			{Config: config("https://hooks.example.com/changed"), PlanOnly: true, PreConfig: func() { api.mu.Lock(); api.hook.Origin = "https://other.example.com"; api.mu.Unlock() }, ExpectNonEmptyPlan: true},
		}})
		api.checkBodies("PATCH /v1/projects/p1/webhooks/h1", `{"url":"https://hooks.example.com/changed"}`)
	})
}

func TestSigningKeyBase64Adoption(t *testing.T) {
	api, server := newMockV1(t)
	api.keys["k1"] = existingKey()

	jwk := base64.RawURLEncoding.EncodeToString([]byte(`{"x":"x","y":"y","crv":"P-256","kty":"EC","use":"sig","kid":"caller"}`))
	config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "test" {
  project_id = "p1"
  public_key = %q
}`, server.URL+"/v1", jwk)
	const addr = "kixel_signing_key.test"
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{ResourceName: addr, ImportState: true, ImportStatePersist: true, ImportStateId: "p1/k1", Config: config},
		{Config: config, Check: resource.TestCheckResourceAttr(addr, "public_key", jwk)},
		{Config: config, PlanOnly: true, PreConfig: func() {
			for _, route := range api.routes() {
				if route != "GET /v1/projects/p1/keys/k1" {
					t.Errorf("unexpected API call during adoption: %s", route)
				}
			}
		}},
	}})
}

func TestSigningKeyGeneratedToPublic(t *testing.T) {
	const jwk = `{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"}`
	mock, server := newMockV1(t)
	key := existingKey()
	key.PublicKey = json.RawMessage(jwk)
	mock.keys[key.ID] = key
	key.PrivateKey = new("generated")
	mock.inject("POST /v1/projects/p1/keys", jsonReply(201, key))
	config := func(mode string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "test" {
  project_id = "p1"
  %s
}`, server.URL+"/v1", mode)
	}
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true, Steps: []resource.TestStep{
		{Config: config(`algorithm = "ES256"
  custody = "client"`)},
		{Config: config(fmt.Sprintf("public_key = %q", jwk)), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{
			PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction("kixel_signing_key.test", plancheck.ResourceActionReplace)},
		}},
	}})
}

func TestSigningKeyMissingPrivateKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"deleted", http.StatusNoContent, `(?s)empty private key.*"k1".*key\s+was deleted`},
		{"refused", http.StatusForbidden, `(?s)empty private key.*"k1".*Cleanup\s+failed.*refused`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1(t)
			mock.inject("POST /v1/projects/p1/keys", jsonReply(201, existingKey()))
			if tc.status == http.StatusForbidden {
				mock.inject("DELETE /v1/projects/p1/keys/k1", failure(403, "forbidden", "refused"))
			}
			config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "test" {
  project_id = "p1"
  algorithm = "ES256"
  custody = "client"
}`, server.URL+"/v1")
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: config, ExpectError: regexp.MustCompile(tc.want)},
			}})
			if !slices.Equal(mock.routes(), []string{"POST /v1/projects/p1/keys", "DELETE /v1/projects/p1/keys/k1"}) {
				t.Errorf("cleanup calls: %v", mock.routes())
			}
		})
	}
}

func TestSigningKeyAdoptionGuards(t *testing.T) {
	const ec = `{"kty":"EC","crv":"P-256","x":"x","y":"y","alg":"ES256"}`
	for _, tc := range []struct {
		name, configured, returned string
		match                      bool
	}{
		{"alg", `{"kty":"EC","crv":"P-256","x":"x","y":"y","alg":"ES384"}`, ec, false},
		{"curve", `{"kty":"EC","crv":"P-384","x":"x","y":"y"}`, ec, false},
		{"incomplete", `{"kty":"EC"}`, `{"kty":"EC"}`, false},
		{"OKP", `{"kty":"OKP","crv":"Ed25519","x":"x","key_ops":["verify"]}`, `{"kty":"OKP","crv":"Ed25519","x":"x","scope":"other"}`, true},
		{"RSA", `{"kty":"RSA","n":"n","e":"AQAB"}`, `{"kty":"RSA","n":"n","e":"AQAB","kid":"kid"}`, true},
		{"exponent", `{"kty":"RSA","n":"n","e":"Aw"}`, `{"kty":"RSA","n":"n","e":"AQAB"}`, false},
		{"future", `{"kty":"future","key":"a"}`, `{"kty":"future","key":"a","kid":"id"}`, true},
		{"future mismatch", `{"kty":"future","key":"a"}`, `{"kty":"future","key":"b"}`, false},
	} {
		if equivalentPublicJWK(tc.configured, tc.returned) != tc.match {
			t.Errorf("%s: want match = %t", tc.name, tc.match)
		}
	}
	r := &signingKeyResource{}
	s := resourceSchema(t, r)
	for _, tc := range []struct {
		name                     string
		prior, returned, planned types.String
		keyType                  string
	}{
		{"missing", types.StringNull(), types.StringNull(), types.StringValue(ec), "asymmetric"},
		{"unknown", types.StringNull(), types.StringValue(ec), types.StringUnknown(), "asymmetric"},
		{"symmetric", types.StringNull(), types.StringValue(ec), types.StringValue(ec), "symmetric"},
		{"configured", types.StringValue(ec), types.StringValue(ec), types.StringValue(`{"kty":"EC","crv":"P-256","x":"other","y":"y"}`), "asymmetric"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, plan := nullResourceState(t, s), nullResourcePlan(t, s)
			m := signingKeyModel{PublicKey: tc.prior, PublicJWK: tc.returned, KeyType: types.StringValue(tc.keyType), Scope: types.ObjectNull(map[string]attr.Type{"publish": types.SetType{ElemType: types.StringType}, "subscribe": types.SetType{ElemType: types.StringType}})}
			if d := state.Set(t.Context(), &m); d.HasError() {
				t.Fatal(d)
			}
			m.PublicKey = tc.planned
			if d := plan.Set(t.Context(), &m); d.HasError() {
				t.Fatal(d)
			}
			if tc.prior.IsNull() {
				resp := frameworkresource.ModifyPlanResponse{Plan: plan}
				r.ModifyPlan(t.Context(), frameworkresource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
				if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 1 || resp.RequiresReplace[0].String() != "public_key" {
					t.Fatalf("replacement = %v, diagnostics = %v", resp.RequiresReplace, resp.Diagnostics)
				}
			}
			var update frameworkresource.UpdateResponse
			r.Update(t.Context(), frameworkresource.UpdateRequest{State: state, Plan: plan}, &update)
			if !update.Diagnostics.HasError() || update.Diagnostics[0].Summary() != "Signing key replacement required" {
				t.Fatalf("update diagnostics = %v", update.Diagnostics)
			}
		})
	}
}

func TestNormalizeSigningScope(t *testing.T) {
	for _, tc := range []struct{ in, want []string }{{[]string{"live", "live/cam"}, []string{"live"}}, {[]string{"", "live"}, []string{""}}, {[]string{"**", "live/**"}, []string{""}}, {[]string{"live/**", "live/cam"}, []string{"live"}}, {[]string{"live/cam", "live"}, []string{"live"}}, {[]string{"live", "**"}, []string{""}}} {
		if got := normalizeSigningScope(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("normalizeSigningScope(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
