package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestKeysSyncWebhooksWireContracts(t *testing.T) {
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
	mux.HandleFunc("/v1/projects/p1/sync/targets/t1", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		requests = append(requests, struct {
			method, path string
			body         map[string]any
		}{r.Method, r.URL.Path, body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"t1","label":"target","origin":"https://relay.example.com:443","prefix":"live","enabled":true,"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}`))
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
	var target client.SyncTarget
	if err := c.Do(t.Context(), client.Request{Method: http.MethodPatch, Path: "/projects/p1/sync/targets/t1", Body: map[string]any{"url": "https://relay.example.com/token", "enabled": false}, Out: &target}); err != nil {
		t.Fatal(err)
	}
	if target.Origin != "https://relay.example.com:443" || target.Prefix != "live" {
		t.Fatalf("decoded target: %+v", target)
	}
	var hook client.Webhook
	if err := c.Do(t.Context(), client.Request{Method: http.MethodPatch, Path: "/projects/p1/webhooks/h1", Body: map[string]any{"url": "https://hooks.example.com/path"}, Out: &hook}); err != nil {
		t.Fatal(err)
	}
	if hook.Origin != "https://hooks.example.com:443" || hook.Secret != nil {
		t.Fatalf("decoded webhook: %+v", hook)
	}
	if len(requests) != 3 || requests[0].body["algorithm"] != "ES256" || requests[1].body["url"] != "https://relay.example.com/token" || requests[2].body["url"] != "https://hooks.example.com/path" {
		t.Fatalf("requests: %+v", requests)
	}
}

func TestKeysSyncWebhooksValidationAndOrigins(t *testing.T) {
	if _, err := parsePublicJWK(`{"kty":"EC","d":"secret"}`); err == nil {
		t.Fatal("private JWK accepted")
	}
	if _, err := parsePublicJWK(`{"kty":"oct","k":"secret"}`); err == nil {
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
	if got := normalizeOrigin("HTTPS://Relay.Example.com:443"); got != "https://relay.example.com" {
		t.Fatalf("origin: %q", got)
	}
	known := types.StringValue("https://hooks.example.com/path?token=x")
	if !withheld(known, "https://hooks.example.com:443") {
		t.Fatal("default HTTPS port should be withheld")
	}
	if withheld(known, "https://hooks.example.com/other") {
		t.Fatal("path should be drift")
	}
}

func TestKeysSyncWebhooksHTTPFailures(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"not_found","message":"gone"}`))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"invalid_state","message":"managed"}`))
		case 3:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"unavailable","message":"try again"}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	err = c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: "/projects/p1/keys/k1"})
	if !client.IsNotFound(err) {
		t.Fatalf("404 error = %v", err)
	}
	err = c.Do(t.Context(), client.Request{Method: http.MethodDelete, Path: "/projects/p1/keys/k1"})
	if !client.HasCode(err, "invalid_state") {
		t.Fatalf("409 error = %v", err)
	}
	var out map[string]bool
	if err := c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: "/projects/p1/keys/k1", Safe: true, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if !out["ok"] {
		t.Fatalf("retry response: %#v", out)
	}
}

func TestKeysSyncWebhooksProviderCRUD(t *testing.T) {
	t.Helper()
	type apiState struct {
		key      client.Key
		target   client.SyncTarget
		hook     client.Webhook
		imported client.Key
		patches  []map[string]any
		drift    bool
		missing  bool
	}
	state := apiState{
		key:      client.Key{ID: "k1", Algorithm: "ES256", Label: "one", PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1"}`), CanSign: true, CreatedAt: "2026-01-01T00:00:00Z", PrivateKey: `{"kty":"EC","d":"private"}`},
		target:   client.SyncTarget{ID: "t1", Origin: "https://relay.example.com", Prefix: "one", Label: "one", Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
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
			state.patches = append(state.patches, body)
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
		case http.MethodPost + " /v1/projects/p1/sync/targets":
			if v, ok := body["label"].(string); ok {
				state.target.Label = v
			} else {
				t.Errorf("target create label has type %T", body["label"])
			}
			if v, ok := body["prefix"].(string); ok {
				state.target.Prefix = v
			} else {
				t.Errorf("target create prefix has type %T", body["prefix"])
			}
			writeJSON(state.target, http.StatusCreated)
		case http.MethodGet + " /v1/projects/p1/sync/targets/t1":
			writeJSON(state.target, http.StatusOK)
		case http.MethodPatch + " /v1/projects/p1/sync/targets/t1":
			state.patches = append(state.patches, body)
			if v, ok := body["label"].(string); ok {
				state.target.Label = v
			}
			if v, ok := body["prefix"].(string); ok {
				state.target.Prefix = v
			}
			writeJSON(state.target, http.StatusOK)
		case http.MethodDelete + " /v1/projects/p1/sync/targets/t1":
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost + " /v1/projects/p1/webhooks":
			state.hook.Events = []string{"recording.ready"}
			writeJSON(state.hook, http.StatusCreated)
		case http.MethodGet + " /v1/projects/p1/webhooks/h1":
			writeJSON(state.hook, http.StatusOK)
		case http.MethodPatch + " /v1/projects/p1/webhooks/h1":
			state.patches = append(state.patches, body)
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

	resource.UnitTest(t, resource.TestCase{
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
resource "kixel_sync_target" "target" {
  project_id = "p1"
  url = "https://relay.example.com/token"
  label = "one"
  prefix = "one"
}
resource "kixel_webhook" "hook" {
  project_id = "p1"
  url = "https://hooks.example.com/path"
  events = ["recording.ready"]
}`, server.URL+"/v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_signing_key.key", "public_jwk", `{"kty":"EC","alg":"ES256","kid":"k1"}`),
					resource.TestCheckResourceAttr("kixel_sync_target.target", "origin", "https://relay.example.com"),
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
resource "kixel_sync_target" "target" {
  project_id = "p1"
  url = "https://relay.example.com/changed"
  label = "two"
  prefix = "two"
}
resource "kixel_webhook" "hook" {
  project_id = "p1"
  url = "https://hooks.example.com/changed"
  events = ["recording.failed"]
}`, server.URL+"/v1"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_signing_key.key", "label", "two"),
					resource.TestCheckResourceAttr("kixel_sync_target.target", "prefix", "two"),
					resource.TestCheckTypeSetElemAttr("kixel_webhook.hook", "events.*", "recording.failed"),
				),
			},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	foundTargetURLPatch, foundWebhookURLPatch := false, false
	for _, patch := range state.patches {
		if patch["url"] == "https://relay.example.com/changed" {
			foundTargetURLPatch = true
		}
		if patch["url"] == "https://hooks.example.com/changed" {
			foundWebhookURLPatch = true
		}
	}
	if !foundTargetURLPatch || !foundWebhookURLPatch {
		t.Fatalf("path-only URL changes did not produce separate PATCH requests: %#v", state.patches)
	}
}

func TestKeysSyncWebhooksInvalidConfiguration(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: `provider "kixel" {
  token = "kixel_test"
  endpoint = "https://example.com/v1"
}
resource "kixel_webhook" "bad" {
  project_id = "p1"
  url = "https://203.0.113.7/hook"
  events = ["billing.created"]
}`, ExpectError: regexp.MustCompile("Invalid")},
	}})
}

func pointer(s string) *string { return &s }

type postImportAPI struct {
	kind    string
	origin  string
	missing bool
	label   string
	patches []map[string]any
	mu      sync.Mutex
}

func newPostImportServer(t *testing.T, kind string) (*httptest.Server, *postImportAPI) {
	t.Helper()
	api := &postImportAPI{kind: kind}
	api.origin = map[string]string{"key": "", "target": "https://relay.example.com", "webhook": "https://hooks.example.com"}[kind]
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		defer api.mu.Unlock()
		write := func(value any, status int) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(value)
		}
		var body map[string]any
		if r.Body != nil && r.ContentLength != 0 {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch kind + " " + r.Method + " " + r.URL.Path {
		case "key GET /v1/projects/p1/keys/k1":
			if api.missing {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			write(client.Key{ID: "k1", Algorithm: "ES256", Label: api.label, PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1"}`), CanSign: false, CreatedAt: "2026-01-01T00:00:00Z"}, http.StatusOK)
		case "key PATCH /v1/projects/p1/keys/k1":
			api.patches = append(api.patches, body)
			if value, ok := body["label"].(string); ok {
				api.label = value
			}
			write(client.Key{ID: "k1", Algorithm: "ES256", Label: api.label, PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1"}`), CanSign: false, CreatedAt: "2026-01-01T00:00:00Z"}, http.StatusOK)
		case "key DELETE /v1/projects/p1/keys/k1":
			w.WriteHeader(http.StatusNoContent)
		case "target GET /v1/projects/p1/sync/targets/t1":
			write(client.SyncTarget{ID: "t1", Label: "", Origin: api.origin, Prefix: "", Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, http.StatusOK)
		case "target PATCH /v1/projects/p1/sync/targets/t1":
			api.patches = append(api.patches, body)
			write(client.SyncTarget{ID: "t1", Label: bodyString(body, "label"), Origin: api.origin, Prefix: bodyString(body, "prefix"), Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, http.StatusOK)
		case "target DELETE /v1/projects/p1/sync/targets/t1":
			w.WriteHeader(http.StatusNoContent)
		case "webhook GET /v1/projects/p1/webhooks/h1":
			write(client.Webhook{ID: "h1", Origin: api.origin, Events: []string{"recording.ready"}, Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, http.StatusOK)
		case "webhook PATCH /v1/projects/p1/webhooks/h1":
			api.patches = append(api.patches, body)
			write(client.Webhook{ID: "h1", Origin: api.origin, Events: []string{"recording.ready"}, Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, http.StatusOK)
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

func TestKeysSyncWebhooksPostImport(t *testing.T) {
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
		resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
			{ResourceName: "kixel_signing_key.test", ImportState: true, ImportStatePersist: true, ImportStateId: "p1/k1", Config: config("", `{"kty":"EC","alg":"ES256","x":"x"}`)},
			{Config: config("after-import", `{ "x": "x", "alg": "ES256", "kty": "EC" }`)},
			{Config: config("after-import", `{ "x": "x", "alg": "ES256", "kty": "EC" }`), PlanOnly: true, PreConfig: func() { api.mu.Lock(); api.missing = true; api.mu.Unlock() }, ExpectNonEmptyPlan: true},
		}})
		api.mu.Lock()
		defer api.mu.Unlock()
		if len(api.patches) == 0 || bodyString(api.patches[0], "label") != "after-import" {
			t.Fatalf("post-import key patch: %#v", api.patches)
		}
	})

	t.Run("sync target", func(t *testing.T) {
		server, api := newPostImportServer(t, "target")
		defer server.Close()
		config := func(url string) string {
			return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_sync_target" "test" {
  project_id = "p1"
  url = %q
}`, server.URL+"/v1", url)
		}
		resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
			{ResourceName: "kixel_sync_target.test", ImportState: true, ImportStatePersist: true, ImportStateId: "p1/t1", Config: config("https://relay.example.com/token")},
			{Config: config("https://relay.example.com/changed")},
			{Config: config("https://relay.example.com/changed"), PlanOnly: true, PreConfig: func() { api.mu.Lock(); api.origin = "https://other.example.com"; api.mu.Unlock() }, ExpectNonEmptyPlan: true},
		}})
		api.mu.Lock()
		defer api.mu.Unlock()
		found := false
		for _, patch := range api.patches {
			if bodyString(patch, "url") == "https://relay.example.com/changed" {
				found = true
			}
		}
		if !found {
			t.Fatalf("post-import target URL patch: %#v", api.patches)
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
		resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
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
