package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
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
