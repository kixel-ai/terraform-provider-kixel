package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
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
		{"kixel_auth_endpoint", "/auth/endpoint", "POST /auth/endpoint", "PATCH /auth/endpoint"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			mock, server := newMockV1(t)
			const base = "/v1/projects/p1"
			mock.inject("POST "+base+tc.path+"/rotate", mockReply{truncate: true}, mockReply{}, failure(403, "forbidden", "rotation refused"))
			addr := tc.kind + ".test"
			initial := "initial"
			if tc.kind == "kixel_auth_endpoint" {
				initial = "auth-1"
			}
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
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("previous_secret_expires_at"), knownvalue.StringExact(expiresAt)),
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
				{Config: config("one", "recording.ready", v1), Check: check(initial, "one")},
				{Config: config("one", "recording.ready", v1+"\n  secret_rotation_overlap_seconds = 0"), ExpectError: regexp.MustCompile("Zero overlap requires a rotation")},
				{Config: config("two", "recording.failed", v1), Check: check(initial, "two"),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("origin")),
					}}},
				{
					Config: config("two", "recording.failed", v2),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: append(slices.Clone(rotating),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("origin"), knownvalue.StringExact("https://two.example.com")))},
					Check: resource.ComposeAggregateTestCheckFunc(check("rotation-1", "two"),
						resource.TestCheckResourceAttr(addr, "previous_secret_expires_at", expiresAt)),
				},
				{
					Config:           config("two", "recording.failed", `secret_rotation_version = "v2"`),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: known("rotation-1")},
					Check:            resource.TestCheckNoResourceAttr(addr, "secret_rotation_overlap_seconds"),
				},
				{
					Config:           config("two", "recording.failed", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: known("rotation-1")},
					Check: resource.ComposeAggregateTestCheckFunc(check("rotation-1", "two"),
						resource.TestCheckNoResourceAttr(addr, "secret_rotation_version")),
				},
				{
					Config: config("two", "recording.failed", v3) + source,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: append(slices.Clone(rotating),
						plancheck.ExpectUnknownValue(addr, tfjsonpath.New("secret_rotation_version")))},
					Check: check("rotation-2", "two"),
				},
				{
					Config:      config("three", "recording.ready", v4) + source,
					ExpectError: regexp.MustCompile("rotation refused"),
				},
				// Before any refresh, the edit must be committed but rotation still pending.
				{
					Config: config("three", "recording.ready", v3) + source, PlanOnly: true,
					ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: append(known("rotation-2"),
						plancheck.ExpectEmptyPlan(),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("secret_rotation_version"), knownvalue.StringExact("v3")))},
				},
				{
					Config:           config("three", "recording.ready", v4),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: rotating},
					Check: resource.ComposeAggregateTestCheckFunc(check("rotation-3", "three"),
						resource.TestCheckNoResourceAttr(addr, "previous_secret_expires_at")),
				},
				{
					Config: config("four", "recording.failed", ""),
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("secret"), knownvalue.StringExact("rotation-3")),
						plancheck.ExpectKnownValue(addr, tfjsonpath.New("previous_secret_expires_at"), knownvalue.Null()),
					}},
					Check: resource.ComposeAggregateTestCheckFunc(check("rotation-3", "four"),
						resource.TestCheckNoResourceAttr(addr, "secret_rotation_version")),
				},
			}})
			var writes, keys []string
			for _, c := range mock.requests() {
				method, path, _ := strings.Cut(c.route, " ")
				switch {
				case method == "GET":
				case method == "DELETE":
					writes = append(writes, "delete")
				case strings.HasSuffix(path, "/rotate"):
					writes = append(writes, c.body)
					if c.key == "" {
						t.Error("rotation missing idempotency key")
					}
					keys = append(keys, c.key)
				default:
					writes = append(writes, method+" "+strings.TrimPrefix(path, base))
				}
			}
			const maxOverlap = `{"overlapSeconds":604800}`
			const immediate = `{"overlapSeconds":0}`
			want := []string{tc.create, tc.update, maxOverlap, maxOverlap, "{}", tc.update, immediate, immediate, tc.update, "delete"}
			if !slices.Equal(writes, want) {
				t.Fatalf("writes = %v, want %v", writes, want)
			}
			if len(keys) != 5 || keys[0] != keys[1] || keys[1] == keys[2] || keys[2] == keys[3] || keys[3] == keys[4] {
				t.Errorf("only the mid-body replay should reuse a key, got %v", keys)
			}
		})
	}
}

func TestAuthEndpointCreateConflict(t *testing.T) {
	mock, server := newMockV1(t)
	mock.inject("POST /v1/projects/p1/auth/endpoint", failure(http.StatusConflict, "already_exists", "project already has an auth endpoint"))
	config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_auth_endpoint" "test" {
  project_id = "p1"
  url = "https://new.example.com"
}`, server.URL+"/v1")
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: config, ExpectError: regexp.MustCompile(`(?s)Auth endpoint already exists.*terraform\s+import\s+kixel_auth_endpoint\.<name>\s+p1`)},
	}})
	if got := mock.routes(); !slices.Equal(got, []string{"POST /v1/projects/p1/auth/endpoint"}) {
		t.Fatalf("unexpected requests: %v", got)
	}
}

func TestAuthEndpointPostReplay(t *testing.T) {
	mock, server := newMockV1(t)
	const post = "POST /v1/projects/p1/auth/endpoint"
	mock.inject(post, mockReply{truncate: true}, mockReply{})
	config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_auth_endpoint" "test" {
  project_id = "p1"
  url = "https://auth.example.com"
}`, server.URL+"/v1")
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{{Config: config}}})
	var keys []string
	for _, c := range mock.requests() {
		if c.route == post {
			keys = append(keys, c.key)
		}
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("POST keys = %v, want one replayed non-empty key", keys)
	}
}

func TestAuthEndpointPatchReplay(t *testing.T) {
	mock, server := newMockV1(t)
	const patch = "PATCH /v1/projects/p1/auth/endpoint"
	config := func(timeout string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_auth_endpoint" "test" {
  project_id = "p1"
  url = "https://auth.example.com"
  timeout_ms = %s
}`, server.URL+"/v1", timeout)
	}
	mock.inject(patch, mockReply{truncate: true}, mockReply{})
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: config("5000")},
		{Config: config("1000")},
	}})
	var writes []string
	for _, route := range mock.routes() {
		if route == "POST /v1/projects/p1/auth/endpoint" || route == patch {
			writes = append(writes, route)
		}
	}
	if !slices.Equal(writes, []string{"POST /v1/projects/p1/auth/endpoint", patch, patch}) {
		t.Fatalf("writes = %v", writes)
	}
	mock.checkBodies(patch, `{"timeoutMs":1000}`, `{"timeoutMs":1000}`)
	for _, c := range mock.requests() {
		if c.route == patch && c.key != "" {
			t.Fatalf("PATCH unexpectedly carried idempotency key %q", c.key)
		}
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
			mock, server := newMockV1(t)
			hook := existingHook()
			if err := json.Unmarshal([]byte(tc.body), &hook); err != nil {
				t.Fatal(err)
			}
			mock.inject("POST /v1/projects/p1/webhooks", jsonReply(201, hook))
			if tc.status == 403 {
				mock.inject("DELETE /v1/projects/p1/webhooks/h1", failure(403, "forbidden", "delete denied"))
			}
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
			requests := mock.routes()
			if !slices.Equal(requests, []string{"POST /v1/projects/p1/webhooks", "DELETE /v1/projects/p1/webhooks/h1"}) {
				t.Fatalf("unexpected requests: %v", requests)
			}
		})
	}
}

func TestAuthEndpointMissingCreateSecret(t *testing.T) {
	const post, del = "POST /v1/projects/p1/auth/endpoint", "DELETE /v1/projects/p1/auth/endpoint"
	for _, tc := range []struct {
		name   string
		secret *string
		status int
		want   string
	}{
		{"omitted", nil, http.StatusNoContent, `new auth\s+endpoint\s+has\s+been\s+removed`},
		{"empty", new(""), http.StatusNoContent, `new auth\s+endpoint\s+has\s+been\s+removed`},
		{"already removed", nil, http.StatusNotFound, `new auth\s+endpoint\s+has\s+been\s+removed`},
		{"refused", nil, http.StatusForbidden, `Cleanup\s+failed.*"p1".*Delete\s+it\s+manually.*delete\s+denied`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1(t)
			// The API commits the endpoint even though its response lacks the secret.
			mock.auth = client.AuthEndpoint{Origin: new("https://auth.example.com"), TimeoutMs: new(int64(5000))}
			reply := mock.auth
			reply.Secret = tc.secret
			mock.inject(post, jsonReply(201, reply))
			switch tc.status {
			case http.StatusNotFound:
				mock.inject(del, failure(404, "not_found", "already gone"))
			case http.StatusForbidden:
				mock.inject(del, failure(403, "forbidden", "delete denied"))
			}
			config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_auth_endpoint" "test" {
  project_id = "p1"
  url = "https://auth.example.com"
}`, server.URL+"/v1")
			steps := []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile(`(?s)omitted\s+the\s+one-time\s+auth\s+endpoint\s+secret.*` + tc.want)}}
			want := []string{post, del}
			if tc.status == http.StatusNoContent {
				// The next apply must not hit the singleton conflict.
				steps = append(steps, resource.TestStep{Config: config, Check: resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "secret", "auth-1")})
				want = append(want, post)
			}
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps})
			if got := mock.routes(); len(got) < len(want) || !slices.Equal(got[:len(want)], want) || (tc.status != http.StatusNoContent && len(got) != len(want)) {
				t.Fatalf("requests = %v, want %v", got, want)
			}
		})
	}
}

func TestAuthEndpointMissingDuringUpdate(t *testing.T) {
	mock, server := newMockV1(t)
	const patch = "PATCH /v1/projects/p1/auth/endpoint"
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
		{Config: config(""), Check: resource.TestCheckResourceAttr(addr, "secret", "auth-1")},
		{Config: config("timeout_ms = 1000"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{removeEndpoint{mock}}}, ExpectError: regexp.MustCompile("auth endpoint no longer exists.*Re-run terraform apply")},
	}})
	mock.checkBodies(patch, `{"timeoutMs":1000}`)
}

type removeEndpoint struct{ mock *mockV1 }

func (p removeEndpoint) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	p.mock.mu.Lock()
	defer p.mock.mu.Unlock()
	p.mock.auth = client.AuthEndpoint{}
}
