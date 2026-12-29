package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestOverlapPlanDiagnostics(t *testing.T) {
	ctx := t.Context()
	r := &authEndpointResource{}
	s := resourceSchema(t, r)
	state := nullResourceState(t, s)
	prior := authEndpointModel{secretRotation: secretRotation{
		SecretRotationVersion: types.StringValue("one"), SecretRotationOverlapSeconds: types.Int64Value(0),
	}}
	if d := state.Set(ctx, prior); d.HasError() {
		t.Fatal(d)
	}
	for _, tc := range []struct {
		name    string
		version types.String
		overlap types.Int64
		warn    bool
	}{
		{"positive change", types.StringValue("one"), types.Int64Value(60), true},
		{"clear zero", types.StringValue("one"), types.Int64Null(), false},
		{"unchanged zero", types.StringValue("one"), types.Int64Value(0), false},
		{"unknown overlap", types.StringValue("one"), types.Int64Unknown(), false},
		{"unknown version", types.StringUnknown(), types.Int64Value(60), false},
		{"rotation", types.StringValue("two"), types.Int64Value(60), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := nullResourcePlan(t, s)
			next := prior
			next.SecretRotationVersion, next.SecretRotationOverlapSeconds = tc.version, tc.overlap
			if d := plan.Set(ctx, next); d.HasError() {
				t.Fatal(d)
			}
			var resp frameworkresource.ModifyPlanResponse
			r.ModifyPlan(ctx, frameworkresource.ModifyPlanRequest{Plan: plan, State: state}, &resp)
			d := resp.Diagnostics
			if !tc.warn {
				if len(d) != 0 {
					t.Fatalf("unexpected diagnostics: %v", d)
				}
				return
			}
			if len(d) != 1 || d.WarningsCount() != 1 || !strings.Contains(d[0].Detail(), "secret_rotation_version") {
				t.Fatalf("expected a version warning, got %v", d)
			}
			if attr, ok := d[0].(diag.DiagnosticWithPath); !ok || !attr.Path().Equal(path.Root("secret_rotation_overlap_seconds")) {
				t.Fatalf("expected warning on overlap, got %v", d)
			}
		})
	}
}

func TestSecretRotation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind, path, create, update string
	}{
		{"kixel_webhook", "/webhooks/h1", "POST /webhooks", "PATCH /webhooks/h1"},
		{"kixel_auth_endpoint", "/auth/endpoint", "PUT /auth/endpoint", "PUT /auth/endpoint"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			const expiry = "2026-12-31T12:00:00Z"
			var mu sync.Mutex
			var writes, keys []string
			endpoint := map[string]any{"origin": nil, "secret": nil, "previousSecretExpiresAt": nil}
			if tc.kind == "kixel_webhook" {
				endpoint["id"] = "h1"
				endpoint["enabled"] = true
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				p := strings.TrimPrefix(r.URL.RequestURI(), "/v1/projects/p1")
				op := r.Method + " " + p
				switch {
				case op == "GET "+tc.path:
					_ = json.NewEncoder(w).Encode(endpoint)
				case op == "DELETE "+tc.path:
					writes = append(writes, "delete")
					w.WriteHeader(http.StatusNoContent)
				case op == tc.create && len(writes) == 0, op == tc.update:
					var input struct {
						URL       string   `json:"url"`
						Events    []string `json:"events"`
						Enabled   bool     `json:"enabled"`
						TimeoutMs *int64   `json:"timeoutMs"`
					}
					dec := json.NewDecoder(r.Body)
					dec.DisallowUnknownFields()
					if err := dec.Decode(&input); err != nil {
						t.Error(err)
					}
					if input.URL != "" {
						endpoint["origin"] = strings.TrimSuffix(input.URL, "/receive")
					}
					if input.Events != nil {
						endpoint["events"] = input.Events
					}
					if len(writes) == 0 {
						endpoint["secret"] = "initial"
					}
					writes = append(writes, op)
					_ = json.NewEncoder(w).Encode(endpoint)
					endpoint["secret"] = nil
				case op == "POST "+tc.path+"/rotate":
					data, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					writes = append(writes, string(data))
					key := r.Header.Get("Idempotency-Key")
					if key == "" || r.Header.Get("Content-Type") != "application/json" {
						t.Error("rotation requires JSON and an idempotency key")
					}
					keys = append(keys, key)
					switch len(keys) {
					case 1:
						// Commit the rotation but drop the connection partway through its response.
						endpoint["previousSecretExpiresAt"] = expiry
						w.Header().Set("Content-Length", "100")
						_, _ = io.WriteString(w, `{"secret":"second"`)
					case 2, 3:
						secret := "second"
						if len(keys) == 3 {
							secret = "third"
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"secret": secret, "previousSecretExpiresAt": expiry})
					case 4:
						w.WriteHeader(http.StatusForbidden)
						_, _ = io.WriteString(w, `{"code":"forbidden","message":"rotation refused"}`)
					case 5:
						endpoint["previousSecretExpiresAt"] = nil
						_, _ = io.WriteString(w, `{"secret":"fourth","previousSecretExpiresAt":null}`)
					default:
						t.Error("unexpected rotation")
						w.WriteHeader(http.StatusBadRequest)
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()

			addr := tc.kind + ".test"
			config := func(host, event, rotation string) string {
				events := ""
				if tc.kind == "kixel_webhook" {
					events = fmt.Sprintf("events = [%q]", event)
				}
				return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token    = "kixel_test"
}
resource %q "test" {
  project_id = "p1"
  url        = "https://%s.example.com/receive"
  %s
  %s
}
`, server.URL+"/v1", tc.kind, host, events, rotation)
			}
			const v1 = `secret_rotation_version = "v1"`
			const v2 = `secret_rotation_version = "v2"
  secret_rotation_overlap_seconds = 604800`
			const v3 = `secret_rotation_version = terraform_data.version.output`
			const source = `resource "terraform_data" "version" { input = "v3" }`
			const v4 = `secret_rotation_version = "v4"
  secret_rotation_overlap_seconds = 0`
			rotating := []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				plancheck.ExpectUnknownValue(addr, tfjsonpath.New("secret")),
				plancheck.ExpectUnknownValue(addr, tfjsonpath.New("previous_secret_expires_at")),
			}
			known := func(secret string) []plancheck.PlanCheck {
				return []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("secret"), knownvalue.StringExact(secret)),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("previous_secret_expires_at"), knownvalue.StringExact(expiry)),
				}
			}
			check := func(secret, host string) resource.TestCheckFunc {
				return resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "secret", secret),
					resource.TestCheckResourceAttr(addr, "origin", "https://"+host+".example.com"),
				)
			}
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{
					Config:      config("one", "recording.ready", "secret_rotation_overlap_seconds = 0"),
					ExpectError: regexp.MustCompile(`"secret_rotation_version" must be specified`),
				},
				{Config: config("one", "recording.ready", v4), ExpectError: regexp.MustCompile("Zero overlap is unsafe on creation")},
				{Config: config("one", "recording.ready", v1), Check: check("initial", "one")},
				{Config: config("one", "recording.ready", v1+"\n  secret_rotation_overlap_seconds = 0"), ExpectError: regexp.MustCompile("Zero overlap requires a rotation")},
				{Config: config("two", "recording.failed", v1), Check: check("initial", "two"),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("origin")),
					}}},
				{
					Config: config("two", "recording.failed", v2),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: append(slices.Clone(rotating),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("origin"), knownvalue.StringExact("https://two.example.com")))},
					Check: resource.ComposeAggregateTestCheckFunc(check("second", "two"),
						resource.TestCheckResourceAttr(addr, "previous_secret_expires_at", expiry)),
				},
				{
					Config:           config("two", "recording.failed", `secret_rotation_version = "v2"`),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: known("second")},
					Check:            resource.TestCheckNoResourceAttr(addr, "secret_rotation_overlap_seconds"),
				},
				{
					Config:           config("two", "recording.failed", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: known("second")},
					Check: resource.ComposeAggregateTestCheckFunc(check("second", "two"),
						resource.TestCheckNoResourceAttr(addr, "secret_rotation_version")),
				},
				{
					Config: config("two", "recording.failed", v3) + source,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: append(slices.Clone(rotating),
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("secret_rotation_version")))},
					Check: check("third", "two"),
				},
				{
					Config:      config("three", "recording.ready", v4) + source,
					ExpectError: regexp.MustCompile("rotation refused"),
				},
				// Before any refresh, the edit must be committed but rotation still pending.
				{
					Config: config("three", "recording.ready", v3) + source, PlanOnly: true,
					ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: append(known("third"),
						plancheck.ExpectEmptyPlan(),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("secret_rotation_version"), knownvalue.StringExact("v3")))},
				},
				{
					Config:           config("three", "recording.ready", v4),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: rotating},
					Check: resource.ComposeAggregateTestCheckFunc(check("fourth", "three"),
						resource.TestCheckNoResourceAttr(addr, "previous_secret_expires_at")),
				},
				{
					Config: config("four", "recording.failed", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("secret"), knownvalue.StringExact("fourth")),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("previous_secret_expires_at"), knownvalue.Null()),
					}},
					Check: resource.ComposeAggregateTestCheckFunc(check("fourth", "four"),
						resource.TestCheckNoResourceAttr(addr, "secret_rotation_version")),
				},
			}})
			mu.Lock()
			defer mu.Unlock()
			const maxOverlap = `{"overlapSeconds":604800}`
			const immediate = `{"overlapSeconds":0}`
			want := []string{tc.create, tc.update, maxOverlap, maxOverlap, "{}", tc.update, immediate, immediate, tc.update, "delete"}
			if !slices.Equal(writes, want) {
				t.Fatalf("writes = %v, want %v", writes, want)
			}
			if keys[0] != keys[1] || keys[1] == keys[2] || keys[2] == keys[3] {
				t.Errorf("only the mid-body replay should reuse a key, got %v", keys)
			}
		})
	}
}

func TestAuthEndpointCreatePreflight(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"existing", http.StatusOK, `{"origin":"https://live.example.com"}`, `https://live.example.com.*terraform\s+import\s+kixel_auth_endpoint\.<name>\s+p1`},
		{"missing origin", http.StatusOK, `{}`, "Refusing to overwrite"},
		{"read failed", http.StatusForbidden, `{"code":"forbidden","message":"read denied"}`, "read denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/p1/auth/endpoint" {
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_auth_endpoint" "test" {
  project_id = "p1"
  url = "https://new.example.com"
}`, server.URL+"/v1")
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: config, ExpectError: regexp.MustCompile("(?s)" + tc.want)},
			}})
		})
	}
}

func TestWebhookMissingCreateSecret(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"omitted", `{"id":"h1"}`, http.StatusNoContent, `new webhook has\s+been removed`},
		{"empty", `{"id":"h1","secret":""}`, http.StatusForbidden, `Cleanup failed for\s+webhook "h1".*delete denied`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var requests []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				requests = append(requests, r.Method+" "+r.URL.Path)
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				w.WriteHeader(tc.status)
				if tc.status == http.StatusForbidden {
					_, _ = io.WriteString(w, `{"code":"forbidden","message":"delete denied"}`)
				}
			}))
			defer server.Close()
			config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_webhook" "test" {
  project_id = "p1"
  url = "https://hooks.example.com"
  events = ["recording.ready"]
}`, server.URL+"/v1")
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: config, ExpectError: regexp.MustCompile("(?s)omitted the one-time webhook secret.*" + tc.want)},
			}})
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(requests, []string{"POST /v1/projects/p1/webhooks", "DELETE /v1/projects/p1/webhooks/h1"}) {
				t.Fatalf("unexpected requests: %v", requests)
			}
		})
	}
}

// The singleton can disappear after a plan. A PUT then returns a new one-time
// secret even though Terraform planned to keep the old one.
func TestAuthEndpointRecreatedDuringUpdateRetry(t *testing.T) {
	var mu sync.Mutex
	var timeout *int64
	var updateKeys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var secret *string
		switch r.Method {
		case http.MethodPut:
			var input struct {
				TimeoutMs *int64 `json:"timeoutMs"`
			}
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			timeout = input.TimeoutMs
			secret = pointer("initial")
			if timeout != nil && *timeout != 5000 {
				key := r.Header.Get("Idempotency-Key")
				updateKeys = append(updateKeys, key)
				if len(updateKeys) == 1 {
					// The upsert recreated the endpoint but its response was truncated.
					w.Header().Set("Content-Length", "100")
					_, _ = io.WriteString(w, `{"secret":"recre`)
					return
				}
				if key == "" || key != updateKeys[0] {
					t.Error("retry must replay the original keyed PUT to recover the secret")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				secret = pointer("recreated")
			}
		case http.MethodGet:
			if timeout == nil {
				_, _ = io.WriteString(w, `{"origin":null}`)
				return
			}
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"origin": "https://auth.example.com", "timeoutMs": timeout, "secret": secret})
	}))
	defer server.Close()
	config := func(settings string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_auth_endpoint" "test" {
  project_id = "p1"
  url = "https://auth.example.com"
  %s
}`, server.URL+"/v1", settings)
	}
	const addr = "kixel_auth_endpoint.test"
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: config(""), Check: resource.TestCheckResourceAttr(addr, "secret", "initial")},
		{Config: config("timeout_ms = 1000"), ExpectError: regexp.MustCompile("Auth endpoint was recreated")},
		{Config: config("timeout_ms = 1000"), Check: resource.TestCheckResourceAttr(addr, "secret", "recreated")},
	}})
	mu.Lock()
	defer mu.Unlock()
	if len(updateKeys) != 2 {
		t.Fatalf("expected one update and one replay, got %d requests", len(updateKeys))
	}
}
