package provider

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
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
	const jwk = `{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"}`
	input := client.ImportInput{Jwk: " " + base64.RawURLEncoding.EncodeToString([]byte(jwk)) + "\n"}
	var imported client.SigningKey
	if err := c.ImportKey(t.Context(), "p1", input, &imported); err != nil {
		t.Fatal(err)
	}
	if string(imported.PublicKey) != jwk || imported.PrivateKey != nil {
		t.Fatalf("imported key: %+v", imported)
	}
	var hook client.Webhook
	if err := c.UpdateWebhook(t.Context(), "p1", "h1", client.WebhookPatch{URL: client.Set("https://hooks.example.com:443/path")}, &hook); err != nil {
		t.Fatal(err)
	}
	if hook.Origin != "https://hooks.example.com" || hook.Secret != nil {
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
		{"OKP", `{"kty":"OKP","crv":"Ed25519","x":"x","key_ops":["verify"]}`, `{"kty":"OKP","crv":"Ed25519","x":"x","kid":"k1"}`, true},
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
	for _, tc := range []struct{ in, want []string }{{[]string{"live", "live/cam"}, []string{"live"}}, {[]string{"", "live"}, []string{""}}, {[]string{"**", "live/**"}, []string{""}}, {[]string{"live/**", "live/cam"}, []string{"live"}}, {[]string{"live/cam", "live"}, []string{"live"}}, {[]string{"live", "**"}, []string{""}}, {[]string{"live", "live-2", "live/cam", "lively"}, []string{"live", "live-2", "lively"}}, {[]string{"/**", "a/**/**", "b/*/**"}, []string{"/**", "a/**/**", "b/*/**"}}} {
		if got := normalizeSigningScope(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("normalizeSigningScope(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func signingKeyConfig(endpoint, attributes string) string {
	return fmt.Sprintf(`provider "kixel" {
  endpoint = "%s/v1"
  token = "kixel_test"
}
resource "kixel_signing_key" "test" {
  project_id = "p1"
  %s
}`, endpoint, attributes)
}

func TestSigningKeyScopeRespelling(t *testing.T) {
	mock, server := newMockV1(t)
	const addr = "kixel_signing_key.test"
	config := func(scope string) string {
		return signingKeyConfig(server.URL, "algorithm = \"ES256\"\n  custody = \"client\"\n  scope = "+scope)
	}
	plan := func(check plancheck.PlanCheck) resource.ConfigPlanChecks {
		return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{check}}
	}
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: config(`{ publish = ["live", "live/cam"] }`)},
		{Config: config(`{ publish = ["live"] }`), ConfigPlanChecks: plan(plancheck.ExpectEmptyPlan())},
		{Config: config(`{ publish = ["live/**"], subscribe = [] }`), ConfigPlanChecks: plan(plancheck.ExpectEmptyPlan())},
		{
			// A respelled scope must survive an update to another attribute.
			Config:           config("{ publish = [\"live\"] }\n  label = \"renamed\""),
			ConfigPlanChecks: plan(plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)),
		},
		{Config: config(`{ publish = ["live"], subscribe = [""] }`), ConfigPlanChecks: plan(plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace))},
		{Config: config(`null`), ConfigPlanChecks: plan(plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace))},
	}})
	want := []string{
		`{"algorithm":"ES256","custody":"client","label":"","scope":{"publish":["live","live/cam"],"subscribe":[]}}`,
		`{"algorithm":"ES256","custody":"client","label":"","scope":{"publish":["live"],"subscribe":[""]}}`,
		`{"algorithm":"ES256","custody":"client","label":""}`,
	}
	mock.checkBodies("POST /v1/projects/p1/keys", want...)
}

func TestSigningKeyScopeRequiresReplace(t *testing.T) {
	s := resourceSchema(t, &signingKeyResource{})
	set := func(values ...attr.Value) types.Set { return types.SetValueMust(types.StringType, values) }
	scope := func(publish, subscribe types.Set) types.Object {
		return types.ObjectValueMust(signingKeyScopeType(), map[string]attr.Value{"publish": publish, "subscribe": subscribe})
	}
	none, all, live := set(), set(types.StringValue("")), set(types.StringValue("live"))
	unknownSet, unknownElement := types.SetUnknown(types.StringType), set(types.StringUnknown())
	for _, tc := range []struct {
		name        string
		state, plan types.Object
		replace     bool
	}{
		{"same", scope(live, none), scope(live, none), false},
		{"equivalent", scope(set(types.StringValue("live"), types.StringValue("live/cam")), none), scope(live, none), false},
		{"wider", scope(live, none), scope(all, none), true},
		{"moved", scope(live, none), scope(none, live), true},
		{"added", signingKeyScopeNull(), scope(live, none), true},
		{"removed", scope(live, none), signingKeyScopeNull(), true},
		{"unknown scope", scope(live, none), types.ObjectUnknown(signingKeyScopeType()), true},
		{"unknown publish", scope(none, live), scope(unknownSet, live), true},
		{"unknown subscribe", scope(live, none), scope(live, unknownSet), true},
		{"unknown publish element", scope(all, none), scope(unknownElement, none), true},
		{"unknown subscribe element", scope(none, all), scope(none, unknownElement), true},
		{"null element", scope(all, none), scope(set(types.StringNull()), none), true},
		{"unknown covered element", scope(all, none), scope(set(types.StringValue(""), types.StringUnknown()), none), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := planmodifier.ObjectRequest{State: nullResourceState(t, s), Plan: nullResourcePlan(t, s), StateValue: tc.state, PlanValue: tc.plan}
			resp := planmodifier.ObjectResponse{PlanValue: tc.plan}
			signingKeyScopeRequiresReplace{}.PlanModifyObject(t.Context(), req, &resp)
			want := tc.state
			if tc.replace {
				want = tc.plan
			}
			if resp.RequiresReplace != tc.replace || !resp.PlanValue.Equal(want) {
				t.Fatalf("replace = %t, plan = %v", resp.RequiresReplace, resp.PlanValue)
			}
		})
	}
}

func TestSigningKeyStateScope(t *testing.T) {
	live := signingKeyScopeValue([]string{"live"}, nil)
	for _, tc := range []struct {
		name, jwk string
		custody   types.String
		want      types.Object
	}{
		{"absent", `{"kty":"EC"}`, types.StringValue("client"), signingKeyScopeNull()},
		{"root only", `{"kty":"EC","scope":{"root":"p1"}}`, types.StringValue("client"), signingKeyScopeNull()},
		{"publish", `{"kty":"EC","scope":{"root":"p1","publish":["live"]}}`, types.StringValue("client"), live},
		{"put", `{"kty":"EC","scope":{"root":"p1","put":["live"]}}`, types.StringValue("client"), live},
		// Imported keys stay adoptable through public_key, which conflicts with scope.
		{"imported", `{"kty":"EC","scope":{"root":"p1","publish":["live"]}}`, types.StringNull(), signingKeyScopeNull()},
	} {
		key := existingKey()
		key.PublicKey = json.RawMessage(tc.jwk)
		m := signingKeyModel{Custody: tc.custody}
		keyState(&m, &key)
		if !m.Scope.Equal(tc.want) {
			t.Errorf("%s: scope = %v, want %v", tc.name, m.Scope, tc.want)
		}
	}
}

func TestEquivalentJWKScope(t *testing.T) {
	const live = `{"root":"p1","publish":["live"]}`
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{`null`, `null`, true},
		{live, live, true},
		{live, `{"root":"p1","publish":["live/cam","live"],"subscribe":[]}`, true},
		{live, `{"root":"p1","publish":["live/**"]}`, true},
		{live, `{"publish":["p1/live"]}`, true},
		{live, `{"root":"p1","put":["live"]}`, true},
		{`{"root":"p1","publish":["**"]}`, `{"root":"p1","publish":[""]}`, true},
		{live, `null`, false},
		{live, `{"publish":["live"]}`, false},
		{live, `{"root":"p2","publish":["live"]}`, false},
		{live, `{"root":"p1","publish":[""]}`, false},
		{live, `{"root":"p1","subscribe":["live"]}`, false},
		{live, `{"root":"p1","publish":["live"],"push":["live"]}`, false},
		{`null`, `{"root":"p1"}`, false},
		{`null`, `{"root":"p1","listen":["live"]}`, false},
		// The API refuses these, so they match nothing else.
		{live, `{"root":"p1","put":["live"],"subscribe":[]}`, false},
		{live, `{"root":"p1","publish":["live"],"future":[]}`, false},
		{live, `{"root":"p1","publish":["live","live/*/cam"]}`, false},
		{live, `{"root":"p1","publish":["live"],"subscribe":null}`, false},
		{live, `{"root":"p1","publish":["live",1]}`, false},
		{live, `{"root":1,"publish":["p1/live"]}`, false},
		{live, `"live"`, false},
	} {
		var a, b any
		if err := json.Unmarshal([]byte(tc.a), &a); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(tc.b), &b); err != nil {
			t.Fatal(err)
		}
		if equivalentJWKScope(a, b) != tc.want || equivalentJWKScope(b, a) != tc.want {
			t.Errorf("equivalence of %s and %s is not %t in both directions", tc.a, tc.b, tc.want)
		}
	}
}

func TestSigningKeyScopedAdoption(t *testing.T) {
	api, server := newMockV1(t)
	jwk := func(scope string) string {
		return `{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"` + scope + `}`
	}
	key := existingKey()
	key.PublicKey = json.RawMessage(jwk(`,"kid":"k1","scope":{"root":"p1","publish":["live"]}`))
	api.keys["k1"] = key

	const addr = "kixel_signing_key.test"
	config := func(scope string) string {
		return signingKeyConfig(server.URL, fmt.Sprintf("public_key = %q", jwk(scope)))
	}
	matching := config(`,"scope":{"root":"p1","put":["live","live/cam"]}`)
	action := func(action plancheck.ResourceActionType) []plancheck.PlanCheck {
		return []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, action)}
	}
	replace := resource.ConfigPlanChecks{PostApplyPreRefresh: action(plancheck.ResourceActionReplace)}
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{ResourceName: addr, ImportState: true, ImportStatePersist: true, ImportStateId: "p1/k1", Config: matching},
		{Config: config(""), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: replace},
		{Config: config(`,"scope":{"root":"p1","publish":["other"]}`), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: replace},
		{Config: matching, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: action(plancheck.ResourceActionUpdate)}},
		{Config: matching, PlanOnly: true, PreConfig: func() {
			for _, route := range api.routes() {
				if route != "GET /v1/projects/p1/keys/k1" {
					t.Errorf("unexpected API call during adoption: %s", route)
				}
			}
		}},
		{Config: config(`,"scope":{"root":"p1","publish":["live"]}`), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		{Config: config(""), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: replace},
	}})
}

func TestSigningKeyTrimsImportedJWK(t *testing.T) {
	mock, server := newMockV1(t)
	jwk := base64.RawURLEncoding.EncodeToString([]byte(`{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"}`))
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{
			Config: signingKeyConfig(server.URL, fmt.Sprintf("public_key = %q", jwk+"\n")),
			Check:  resource.TestCheckResourceAttr("kixel_signing_key.test", "public_key", jwk+"\n"),
		},
		{Config: signingKeyConfig(server.URL, fmt.Sprintf("public_key = %q", jwk)), PlanOnly: true},
	}})
	mock.checkBodies("POST /v1/projects/p1/keys/import", fmt.Sprintf(`{"jwk":%q,"label":""}`, jwk))
}

func TestSigningKeyMissingID(t *testing.T) {
	for name, attributes := range map[string]string{
		"api":    "algorithm = \"ES256\"\n  custody = \"api\"\n  enabled = false",
		"client": "algorithm = \"ES256\"\n  custody = \"client\"",
		"import": `public_key = "{\"kty\":\"EC\",\"x\":\"x\"}"`,
	} {
		t.Run(name, func(t *testing.T) {
			mock, server := newMockV1(t)
			route := "POST /v1/projects/p1/keys"
			if name == "import" {
				route += "/import"
			}
			key := existingKey()
			key.ID = ""
			mock.inject(route, jsonReply(201, key))
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: signingKeyConfig(server.URL, attributes), ExpectError: regexp.MustCompile(`(?s)omitted\s+the\s+new\s+key's\s+ID.*manually`)},
			}})
			if !slices.Equal(mock.routes(), []string{route}) {
				t.Errorf("calls after a missing ID: %v", mock.routes())
			}
		})
	}
}

// A failed state write must stop Create before it disables the key.
func TestSigningKeyCreateStopsOnStateError(t *testing.T) {
	mock, server := newMockV1(t)
	c, err := client.New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &signingKeyResource{client: c}
	s := resourceSchema(t, r)
	plan := nullResourcePlan(t, s)
	for name, value := range map[string]any{"project_id": "p1", "algorithm": "ES256", "custody": "api", "label": "", "enabled": false} {
		if d := plan.SetAttribute(t.Context(), path.Root(name), value); d.HasError() {
			t.Fatal(d)
		}
	}
	// A state with another resource's schema refuses the key.
	resp := frameworkresource.CreateResponse{State: nullResourceState(t, resourceSchema(t, newWebhookResource()))}
	r.Create(t.Context(), frameworkresource.CreateRequest{Plan: plan}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Fatal("state write succeeded")
	}
	if !slices.Equal(mock.routes(), []string{"POST /v1/projects/p1/keys"}) {
		t.Errorf("calls after a failed state write: %v", mock.routes())
	}
}
