package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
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
		key     client.Key
		target  client.SyncTarget
		hook    client.Webhook
		patches []map[string]any
	}
	state := apiState{
		key:    client.Key{ID: "k1", Algorithm: "ES256", Label: "one", PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1"}`), CanSign: true, CreatedAt: "2026-01-01T00:00:00Z", PrivateKey: `{"kty":"EC","d":"private"}`},
		target: client.SyncTarget{ID: "t1", Origin: "https://relay.example.com", Prefix: "one", Label: "one", Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
		hook:   client.Webhook{ID: "h1", Origin: "https://hooks.example.com", Events: []string{"recording.ready"}, Enabled: true, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"},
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
		case http.MethodGet + " /v1/projects/p1/keys/k1":
			writeJSON(state.key, http.StatusOK)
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
			{
				ResourceName:            "kixel_webhook.hook",
				ImportState:             true,
				ImportStateIdFunc:       func(_ *terraform.State) (string, error) { return "p1/h1", nil },
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"url", "secret"},
			},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	foundURLPatch := false
	for _, patch := range state.patches {
		if patch["url"] == "https://relay.example.com/changed" || patch["url"] == "https://hooks.example.com/changed" {
			foundURLPatch = true
		}
	}
	if !foundURLPatch {
		t.Fatalf("path-only URL changes did not produce PATCH requests: %#v", state.patches)
	}
}

func pointer(s string) *string { return &s }
