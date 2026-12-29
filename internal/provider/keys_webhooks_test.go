package provider

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestKeysWebhooksWireContracts(t *testing.T) {
	var requests []struct {
		method, path string
		body         map[string]any
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/projects/p1/keys", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		requests = append(requests, struct {
			method, path string
			body         map[string]any
		}{r.Method, r.URL.Path, body})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"k1","algorithm":"ES256","label":"key","publicKey":{"kty":"EC","alg":"ES256","kid":"k1"},"createdAt":"2026-01-01T00:00:00Z","revokedAt":null,"canSign":true,"managed":false,"privateKey":"{\"kty\":\"EC\"}"}`))
	})
	mux.HandleFunc("/v1/projects/p1/webhooks/h1", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		requests = append(requests, struct {
			method, path string
			body         map[string]any
		}{r.Method, r.URL.Path, body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"h1","origin":"https://hooks.example.com:443","events":["recording.ready"],"enabled":true,"previousSecretExpiresAt":null,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z","secret":null}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}

	var key client.Key
	if err := c.Do(t.Context(), client.Request{Method: http.MethodPost, Path: "/projects/p1/keys", Body: map[string]any{"algorithm": "ES256", "label": "key"}, IdempotencyKey: "test-key", Out: &key}); err != nil {
		t.Fatal(err)
	}
	if key.Label != "key" || string(key.PublicKey) != `{"kty":"EC","alg":"ES256","kid":"k1"}` || key.PrivateKey == "" {
		t.Fatalf("decoded key: %+v", key)
	}
	var hook client.Webhook
	if err := c.Do(t.Context(), client.Request{Method: http.MethodPatch, Path: "/projects/p1/webhooks/h1", Body: map[string]any{"url": "https://hooks.example.com/path"}, Out: &hook}); err != nil {
		t.Fatal(err)
	}
	if hook.Origin != "https://hooks.example.com:443" || hook.Secret != nil {
		t.Fatalf("decoded webhook: %+v", hook)
	}
	if len(requests) != 2 || requests[0].body["algorithm"] != "ES256" || requests[1].body["url"] != "https://hooks.example.com/path" {
		t.Fatalf("requests: %+v", requests)
	}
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
	t.Helper()
	type apiState struct {
		key            client.Key
		hook           client.Webhook
		imported       client.Key
		webhookPatches []map[string]any
		missing        bool
	}
	state := apiState{
		key:      client.Key{ID: "k1", Algorithm: "ES256", Label: "one", PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1"}`), CanSign: true, CreatedAt: "2026-01-01T00:00:00Z", PrivateKey: `{"kty":"EC","d":"private"}`},
		hook:     client.Webhook{ID: "h1", Origin: "https://hooks.example.com", Events: []string{"recording.ready"}, Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
		imported: client.Key{ID: "k2", Algorithm: "ES256", Label: "", PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k2","x":"x","y":"y"}`), CanSign: false, CreatedAt: "2026-01-01T00:00:00Z"},
	}
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body map[string]any
		if r.Body != nil && r.ContentLength != 0 {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		writeJSON := func(v any, status int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		}
		switch r.Method + " " + r.URL.Path {
		case http.MethodPost + " /v1/projects/p1/keys":
			if v, ok := body["label"].(string); ok {
				state.key.Label = v
			} else {
				t.Errorf("key create label has type %T", body["label"])
			}
			writeJSON(state.key, http.StatusCreated)
		case http.MethodPost + " /v1/projects/p1/keys/import":
			writeJSON(state.imported, http.StatusCreated)
		case http.MethodGet + " /v1/projects/p1/keys/k1":
			if state.missing {
				w.WriteHeader(http.StatusNotFound)
			} else {
				writeJSON(state.key, http.StatusOK)
			}
		case http.MethodGet + " /v1/projects/p1/keys/k2":
			writeJSON(state.imported, http.StatusOK)
		case http.MethodPatch + " /v1/projects/p1/keys/k1":
			if v, ok := body["label"].(string); ok {
				state.key.Label = v
			}
			if v, ok := body["enabled"].(bool); ok && !v {
				state.key.RevokedAt = pointer("2026-01-02T00:00:00Z")
			}
			writeJSON(state.key, http.StatusOK)
		case http.MethodDelete + " /v1/projects/p1/keys/k1":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete + " /v1/projects/p1/keys/k2":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost + " /v1/projects/p1/webhooks":
			state.hook.Events = []string{"recording.ready"}
			created := state.hook
			created.Secret = pointer("initial")
			writeJSON(created, http.StatusCreated)
		case http.MethodGet + " /v1/projects/p1/webhooks/h1":
			writeJSON(state.hook, http.StatusOK)
		case http.MethodPatch + " /v1/projects/p1/webhooks/h1":
			state.webhookPatches = append(state.webhookPatches, body)
			if v, ok := body["events"].([]any); ok {
				state.hook.Events = make([]string, len(v))
				for i := range v {
					if event, ok := v[i].(string); ok {
						state.hook.Events[i] = event
					} else {
						t.Errorf("webhook event has type %T", v[i])
					}
				}
			}
			writeJSON(state.hook, http.StatusOK)
		case http.MethodDelete + " /v1/projects/p1/webhooks/h1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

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
	mu.Lock()
	defer mu.Unlock()
	for _, patch := range state.webhookPatches {
		if patch["url"] == "https://hooks.example.com/changed" {
			return
		}
	}
	t.Fatalf("webhook PATCH missing changed URL: %#v", state.webhookPatches)
}

func pointer(s string) *string { return &s }

type postImportAPI struct {
	deletes int
	origin  string
	missing bool
	label   string
	patches []map[string]any
	mu      sync.Mutex
}

func newPostImportServer(t *testing.T, kind string) (*httptest.Server, *postImportAPI) {
	t.Helper()
	api := &postImportAPI{origin: "https://hooks.example.com"}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		write := func(value any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(value)
		}
		var body map[string]any
		if r.Body != nil && r.ContentLength != 0 {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		const publicJWK = `{"kty":"EC","alg":"ES256","kid":"k1","crv":"P-256","x":"x","y":"y"}`
		switch kind + " " + r.Method + " " + r.URL.Path {
		case "key GET /v1/projects/p1/keys/k1":
			if api.missing {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			write(client.Key{ID: "k1", Algorithm: "ES256", Label: api.label, PublicKey: json.RawMessage(publicJWK), CanSign: false, CreatedAt: "2026-01-01T00:00:00Z"})
		case "key PATCH /v1/projects/p1/keys/k1":
			api.patches = append(api.patches, body)
			if value, ok := body["label"].(string); ok {
				api.label = value
			}
			write(client.Key{ID: "k1", Algorithm: "ES256", Label: api.label, PublicKey: json.RawMessage(publicJWK), CanSign: false, CreatedAt: "2026-01-01T00:00:00Z"})
		case "key DELETE /v1/projects/p1/keys/k1":
			api.deletes++
			w.WriteHeader(http.StatusNoContent)
		case "webhook GET /v1/projects/p1/webhooks/h1":
			write(client.Webhook{ID: "h1", Origin: api.origin, Events: []string{"recording.ready"}, Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"})
		case "webhook PATCH /v1/projects/p1/webhooks/h1":
			api.patches = append(api.patches, body)
			write(client.Webhook{ID: "h1", Origin: api.origin, Events: []string{"recording.ready"}, Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"})
		case "webhook DELETE /v1/projects/p1/webhooks/h1":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected post-import %s %s %s", kind, r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})), api
}

func bodyString(body map[string]any, key string) string {
	if value, ok := body[key].(string); ok {
		return value
	}
	return ""
}

func TestKeysWebhooksPostImport(t *testing.T) {
	t.Parallel()
	t.Run("signing key", func(t *testing.T) {
		server, api := newPostImportServer(t, "key")
		defer server.Close()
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
				api.mu.Lock()
				defer api.mu.Unlock()
				if api.deletes != 0 {
					t.Fatalf("first apply after import deleted the signing key %d times", api.deletes)
				}
			}},
			{Config: config("after-import", base64.RawURLEncoding.EncodeToString([]byte(jwk))), PlanOnly: true},
			{Config: config("after-import", different), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: replace},
			{Config: config("after-import", reordered), PlanOnly: true, PreConfig: func() { api.mu.Lock(); api.missing = true; api.mu.Unlock() }, ExpectNonEmptyPlan: true},
		}})
		api.mu.Lock()
		defer api.mu.Unlock()
		if len(api.patches) == 0 || bodyString(api.patches[0], "label") != "after-import" {
			t.Fatalf("post-import key patch: %#v", api.patches)
		}
	})

	t.Run("webhook", func(t *testing.T) {
		server, api := newPostImportServer(t, "webhook")
		defer server.Close()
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
			{Config: config("https://hooks.example.com/changed"), PlanOnly: true, PreConfig: func() { api.mu.Lock(); api.origin = "https://other.example.com"; api.mu.Unlock() }, ExpectNonEmptyPlan: true},
		}})
		api.mu.Lock()
		defer api.mu.Unlock()
		found := false
		for _, patch := range api.patches {
			if bodyString(patch, "url") == "https://hooks.example.com/changed" {
				found = true
			}
		}
		if !found {
			t.Fatalf("post-import webhook URL patch: %#v", api.patches)
		}
	})
}

func TestSigningKeyBase64Adoption(t *testing.T) {
	server, api := newPostImportServer(t, "key")
	defer server.Close()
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
			api.mu.Lock()
			defer api.mu.Unlock()
			if api.deletes != 0 || len(api.patches) != 0 {
				t.Errorf("adoption sent %d deletes and %d patches", api.deletes, len(api.patches))
			}
		}},
	}})
}

func TestSigningKeyGeneratedToPublic(t *testing.T) {
	const jwk = `{"kty":"EC","alg":"ES256","crv":"P-256","x":"x","y":"y"}`
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/projects/p1/keys", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(client.Key{ID: "k1", Algorithm: "ES256", PublicKey: json.RawMessage(jwk), PrivateKey: "generated"})
	})
	mux.HandleFunc("GET /v1/projects/p1/keys/k1", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(client.Key{ID: "k1", Algorithm: "ES256", PublicKey: json.RawMessage(jwk)})
	})
	mux.HandleFunc("DELETE /v1/projects/p1/keys/k1", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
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
		{Config: config(`algorithm = "ES256"`)},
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
			var deletes atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("POST /v1/projects/p1/keys", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(client.Key{ID: "k1", Algorithm: "ES256"})
			})
			mux.HandleFunc("DELETE /v1/projects/p1/keys/k1", func(w http.ResponseWriter, r *http.Request) {
				deletes.Add(1)
				w.WriteHeader(tc.status)
				if tc.status == http.StatusForbidden {
					_, _ = w.Write([]byte(`{"code":"forbidden","message":"refused"}`))
				}
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_signing_key" "test" {
  project_id = "p1"
  algorithm = "ES256"
}`, server.URL+"/v1")
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: config, ExpectError: regexp.MustCompile(tc.want)},
			}})
			if deletes.Load() != 1 {
				t.Errorf("cleanup deletes = %d", deletes.Load())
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
			m := signingKeyModel{PublicKey: tc.prior, PublicJWK: tc.returned, KeyType: types.StringValue(tc.keyType)}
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
