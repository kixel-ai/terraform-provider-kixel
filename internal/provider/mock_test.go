package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// mockV1 is intentionally small and stateful. It exercises the same provider
// protocol as the real API without requiring credentials or a network service.
type mockV1 struct {
	mu               sync.Mutex
	project          client.Project
	projectPatches   int
	public           client.PublicAccess
	limits           client.SessionLimits
	auth             client.AuthEndpoint
	deleted          bool
	failures         map[string][]mockFailure
	postPatchFailure *mockFailure
}

type mockFailure struct {
	status  int
	code    string
	message string
}

func newMockV1() (*mockV1, *httptest.Server) {
	m := &mockV1{
		project:  client.Project{ID: "demo-project", Name: "Demo", Org: "org-test", Role: "owner", CreatedAt: "2026-01-01T00:00:00Z"},
		public:   client.PublicAccess{Publish: []string{}, Subscribe: []string{}},
		limits:   client.SessionLimits{},
		failures: make(map[string][]mockFailure),
	}
	return m, httptest.NewServer(m)
}

func (m *mockV1) failNext(method string, status int, code, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := method + " /v1/projects/demo-project"
	m.failures[key] = append(m.failures[key], mockFailure{status: status, code: code, message: message})
}

func (m *mockV1) failReadAfterPatch(status int, code, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.postPatchFailure = &mockFailure{status: status, code: code, message: message}
}

func (m *mockV1) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		m.error(w, http.StatusNotFound, "not_found", "unknown path")
		return
	}
	key := r.Method + " " + r.URL.Path
	if failures := m.failures[key]; len(failures) > 0 {
		failure := failures[0]
		m.failures[key] = failures[1:]
		m.error(w, failure.status, failure.code, failure.message)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/v1/")
	if path == "projects" && r.Method == http.MethodPost {
		var body map[string]any
		if !m.decode(w, r, &body) {
			return
		}
		if id, ok := body["id"].(string); ok && id != "" {
			m.project.ID = id
		}
		if name, ok := body["name"].(string); ok && name != "" {
			m.project.Name = name
		}
		m.deleted = false
		m.json(w, http.StatusCreated, m.project)
		return
	}
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[0] != "projects" || parts[1] != m.project.ID || m.deleted {
		m.error(w, http.StatusNotFound, "not_found", "no such project")
		return
	}
	if len(parts) == 2 {
		switch r.Method {
		case http.MethodGet:
			m.json(w, http.StatusOK, m.project)
		case http.MethodPatch:
			m.projectPatches++
			var body map[string]any
			if !m.decode(w, r, &body) {
				return
			}
			if name, ok := body["name"].(string); ok {
				m.project.Name = name
			}
			if m.postPatchFailure != nil {
				failure := *m.postPatchFailure
				m.postPatchFailure = nil
				key := http.MethodGet + " /v1/projects/demo-project"
				m.failures[key] = append(m.failures[key], failure)
			}
			m.json(w, http.StatusOK, m.project)
		case http.MethodDelete:
			m.deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			m.error(w, http.StatusMethodNotAllowed, "method_not_allowed", "unsupported method")
		}
		return
	}
	switch strings.Join(parts[2:], "/") {
	case "public-access":
		if r.Method == http.MethodGet {
			m.json(w, http.StatusOK, m.public)
			return
		}
		if r.Method == http.MethodPut {
			if !m.decode(w, r, &m.public) {
				return
			}
			m.json(w, http.StatusOK, m.public)
			return
		}
	case "limits":
		if r.Method == http.MethodGet {
			m.json(w, http.StatusOK, m.limits)
			return
		}
		if r.Method == http.MethodPatch {
			var body map[string]any
			if !m.decode(w, r, &body) {
				return
			}
			if value, ok := body["token"]; ok {
				m.limits.Token = jsonInt64(value)
			}
			if value, ok := body["remote"]; ok {
				m.limits.Remote = jsonInt64(value)
			}
			m.json(w, http.StatusOK, m.limits)
			return
		}
	case "auth/endpoint":
		if r.Method == http.MethodGet {
			response := m.auth
			response.Secret = ""
			m.json(w, http.StatusOK, response)
			return
		}
		if r.Method == http.MethodPut {
			var body map[string]any
			if !m.decode(w, r, &body) {
				return
			}
			if url, ok := body["url"].(string); ok {
				u := strings.TrimSuffix(url, "/path")
				m.auth.Origin = &u
			}
			if value, ok := body["timeoutMs"]; ok {
				m.auth.TimeoutMs = jsonInt64(value)
			}
			if m.auth.Secret == "" {
				m.auth.Secret = "auth-secret"
				m.json(w, http.StatusOK, m.auth)
				return
			}
			response := m.auth
			response.Secret = ""
			m.json(w, http.StatusOK, response)
			return
		}
		if r.Method == http.MethodDelete {
			m.auth = client.AuthEndpoint{}
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	m.error(w, http.StatusMethodNotAllowed, "method_not_allowed", "unsupported method")
}

func (m *mockV1) decode(w http.ResponseWriter, r *http.Request, value any) bool {
	if err := json.NewDecoder(r.Body).Decode(value); err != nil {
		m.error(w, http.StatusBadRequest, "invalid", err.Error())
		return false
	}
	return true
}

func (m *mockV1) json(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (m *mockV1) error(w http.ResponseWriter, status int, code, message string) {
	m.json(w, status, map[string]string{"code": code, "message": message})
}

func jsonInt64(value any) *int64 {
	if value == nil {
		return nil
	}
	n, ok := value.(float64)
	if !ok {
		return nil
	}
	v := int64(n)
	return &v
}

func TestMockV1Resources(t *testing.T) {
	mock, server := newMockV1()
	defer server.Close()
	config := fmt.Sprintf(`
provider "kixel" {
  token    = "kixel_test"
  endpoint = %q
}

resource "kixel_project" "test" {
  id   = "demo-project"
  name = "Demo"
}

data "kixel_project" "test" {
  id = kixel_project.test.id
}

resource "kixel_public_access" "test" {
  project_id = kixel_project.test.id
  publish    = ["live"]
  subscribe = ["live", "demo"]
}

resource "kixel_session_limits" "test" {
  project_id = kixel_project.test.id
  token      = 10
  remote     = 100
}

resource "kixel_auth_endpoint" "test" {
  project_id = kixel_project.test.id
  url        = "https://auth.example.com/path"
  timeout_ms = 1000
}
`, server.URL+"/v1")
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories:  factories,
		PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_project.test", "name", "Demo"),
					resource.TestCheckResourceAttr("data.kixel_project.test", "org", "org-test"),
					resource.TestCheckTypeSetElemAttr("kixel_public_access.test", "publish.*", "live"),
					resource.TestCheckResourceAttr("kixel_session_limits.test", "token", "10"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "timeout_ms", "1000"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "secret", "auth-secret"),
				),
			},
			{
				Config: strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(config, "  publish    = [\"live\"]\n", ""), "  token      = 10\n", ""), "  remote     = 100\n", ""), "  timeout_ms = 1000\n", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_public_access.test", "publish.#", "0"),
					resource.TestCheckTypeSetElemAttr("kixel_public_access.test", "subscribe.*", "demo"),
					resource.TestCheckNoResourceAttr("kixel_session_limits.test", "token"),
					resource.TestCheckNoResourceAttr("kixel_session_limits.test", "remote"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "timeout_ms", "5000"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "secret", "auth-secret"),
				),
			},
			{
				PreConfig: func() {
					mock.failReadAfterPatch(http.StatusForbidden, "forbidden", "refresh refused")
				},
				Config:      strings.ReplaceAll(config, `name = "Demo"`, `name = "Renamed"`),
				ExpectError: regexp.MustCompile("Reading project"),
			},
			{
				ResourceName:      "kixel_project.test",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				ResourceName:                         "kixel_public_access.test",
				ImportState:                          true,
				ImportStateId:                        "demo-project",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_id",
			},
			{
				ResourceName:                         "kixel_session_limits.test",
				ImportState:                          true,
				ImportStateId:                        "demo-project",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_id",
			},
			{
				ResourceName:                         "kixel_auth_endpoint.test",
				ImportState:                          true,
				ImportStateId:                        "demo-project",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "project_id",
				ImportStateVerifyIgnore:              []string{"secret", "url"},
			},
		},
	})
}

func TestMockV1RefreshFailures(t *testing.T) {
	mock, server := newMockV1()
	defer server.Close()
	config := fmt.Sprintf(`
provider "kixel" {
  token    = "kixel_test"
  endpoint = %q
}

resource "kixel_project" "test" {
  id   = "demo-project"
  name = "Demo"
}
`, server.URL+"/v1")
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr("kixel_project.test", "id", "demo-project")},
			{
				ResourceName: "kixel_project.test",
				PreConfig: func() {
					mock.failNext(http.MethodGet, http.StatusNotFound, "not_found", "gone")
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: resource.TestCheckResourceAttr("kixel_project.test", "id", "demo-project")},
			{
				ResourceName: "kixel_project.test",
				PreConfig: func() {
					mock.failNext(http.MethodGet, http.StatusServiceUnavailable, "unavailable", "retry")
				},
				RefreshState: true,
			},
		},
	})
}

func TestMockV1DeleteDiagnostics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  int
		code    string
		message string
		want    string
	}{
		{"missing grant", http.StatusForbidden, "forbidden", "grant missing", "requires the Owner role.*write:projects.*Organization token"},
		{"banned project", http.StatusConflict, "invalid_state", "banned", "project is banned"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1()
			defer server.Close()
			config := fmt.Sprintf(`
provider "kixel" {
  token    = "kixel_test"
  endpoint = %q
}

resource "kixel_project" "test" {
  id   = "demo-project"
  name = "Demo"
}
`, server.URL+"/v1")
			unitParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{
					{Config: config, Check: resource.TestCheckResourceAttr("kixel_project.test", "id", "demo-project")},
					{
						Config:  config,
						Destroy: true,
						PreConfig: func() {
							mock.failNext(http.MethodDelete, tc.status, tc.code, tc.message)
						},
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)%s.*API\s+error:\s+%d\s+%s:\s+%s`, tc.want, tc.status, tc.code, strings.ReplaceAll(tc.message, " ", `\s+`))),
					},
				},
			})
		})
	}
}

func TestSigningKeyDeleteDiagnostics(t *testing.T) {
	mock, server := newMockV1()
	defer server.Close()
	mock.failures["DELETE /v1/projects/demo-project/keys/k"] = []mockFailure{
		{status: http.StatusConflict, code: "invalid_state", message: "managed by Kixel"},
	}
	c, err := client.New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &signingKeyResource{client: c}
	state := nullResourceState(t, resourceSchema(t, r))
	model := signingKeyModel{ProjectID: types.StringValue("demo-project"), ID: types.StringValue("k")}
	if diags := state.Set(t.Context(), &model); diags.HasError() {
		t.Fatal(diags)
	}
	var resp frameworkresource.DeleteResponse
	r.Delete(t.Context(), frameworkresource.DeleteRequest{State: state}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), "API error: 409 invalid_state: managed by Kixel") {
		t.Fatalf("delete diagnostics: %v", resp.Diagnostics)
	}
}

// Validate through the provider protocol without configuring an API client.
func TestContractValidators(t *testing.T) {
	server, err := factories["kixel"]()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	validate := func(t *testing.T, kind string, fields map[string]any, want string) {
		t.Helper()
		s := schemas.ResourceSchemas["kixel_"+kind]
		values := map[string]tftypes.Value{}
		for _, a := range s.Block.Attributes {
			values[a.Name] = tftypes.NewValue(a.ValueType(), fields[a.Name])
		}
		config, err := tfprotov6.NewDynamicValue(s.ValueType(), tftypes.NewValue(s.ValueType(), values))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{
			TypeName: "kixel_" + kind, Config: &config,
			ClientCapabilities: &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		var errors string
		for _, d := range resp.Diagnostics {
			if d.Severity == tfprotov6.DiagnosticSeverityError {
				errors += d.Summary + " " + d.Detail
			}
		}
		if (want == "" && errors != "") || !strings.Contains(errors, want) {
			t.Fatalf("%s: want %q, got %q", kind, want, errors)
		}
	}

	// Future server enums and expanded limits must work without a provider release.
	for kind, fields := range map[string]map[string]any{
		"project":        {},
		"public_access":  {},
		"session_limits": {"token": 1_000_001},
		"auth_endpoint":  {"url": "https://auth.example.com", "timeout_ms": 10_001, "secret_rotation_version": "v1", "secret_rotation_overlap_seconds": 604_801},
		"signing_key":    {"algorithm": "FUTURE"},
		"webhook":        {"url": "https://hooks.example.com", "events": []tftypes.Value{tftypes.NewValue(tftypes.String, "future.event")}},
		"bucket":         {"endpoint": "https://s3.example.com", "bucket": "recordings", "access_key_id": "key", "secret_access_key": "secret"},
		"recording_rule": {"hls": map[string]tftypes.Value{
			"bucket_id":      tftypes.NewValue(tftypes.String, "b"),
			"retention_days": tftypes.NewValue(tftypes.Number, 3651),
		}},
	} {
		t.Run(kind, func(t *testing.T) {
			id := "project_id"
			if kind == "project" {
				id = "id"
			}
			fields[id] = "p"
			validate(t, kind, fields, "")
			if version := map[string]string{"bucket": "credentials_version", "auth_endpoint": "secret_rotation_version", "webhook": "secret_rotation_version"}[kind]; version != "" {
				fields[version] = ""
				validate(t, kind, fields, "string length must be at least 1")
				fields[version] = " v1 "
				validate(t, kind, fields, "")
			}
			for _, attr := range []string{"url", "endpoint"} {
				if raw, ok := fields[attr].(string); ok {
					for _, invalid := range []string{raw + "\n", strings.Replace(raw, ".", ".\t", 1)} {
						fields[attr] = invalid
						validate(t, kind, fields, "Invalid URL")
					}
					fields[attr] = raw
				}
			}
			if kind == "bucket" {
				for _, prefix := range []string{"live", "/live/", "live//", "/"} {
					fields["prefix"] = prefix
					validate(t, kind, fields, "exactly one trailing /")
				}
				fields["prefix"] = "live/"
				validate(t, kind, fields, "")
			}
			if kind == "recording_rule" {
				for _, prefix := range []string{"live/", "/live", "/"} {
					fields["prefix"] = prefix
					validate(t, kind, fields, "no leading or trailing '/'")
				}
				for _, prefix := range []string{"", "a", "live/demo", strings.Repeat("p", 201)} {
					fields["prefix"] = prefix
					validate(t, kind, fields, "")
				}
			}
			for _, invalid := range []string{"", "a/b"} {
				fields[id] = invalid
				validate(t, kind, fields, "Invalid project ID")
			}
		})
	}
	validate(t, "project", map[string]any{"name": ""}, "length must be at least 1")
	for _, name := range []string{"   ", " project", "project "} {
		validate(t, "project", map[string]any{"name": name}, "Invalid project name")
	}
	validate(t, "signing_key", map[string]any{"project_id": "p", "algorithm": "ES256", "label": "key "}, "Invalid label")
	validate(t, "signing_key", map[string]any{"project_id": "p", "public_key": `{"kty":"EC","d":"secret"}`}, "Invalid public key")
}

func TestProjectOmittedName(t *testing.T) {
	for _, imported := range []bool{false, true} {
		t.Run(fmt.Sprintf("import_%t", imported), func(t *testing.T) {
			mock, server := newMockV1()
			defer server.Close()
			const addr = "kixel_project.test"
			config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_project" "test" {}`, server.URL+"/v1")
			empty := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}
			start := resource.TestStep{Config: config, Check: resource.TestCheckResourceAttr(addr, "name", "Demo")}
			if imported {
				start = resource.TestStep{Config: config, ResourceName: addr, ImportState: true, ImportStatePersist: true, ImportStateId: "demo-project"}
			}
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				start,
				{Config: config, ConfigPlanChecks: empty},
				{Config: strings.Replace(config, `"test" {}`, `"test" { name = "Demo" }`, 1), ConfigPlanChecks: empty},
				{Config: config, ConfigPlanChecks: empty, PreConfig: func() {
					mock.mu.Lock()
					defer mock.mu.Unlock()
					mock.project.Name = "Dashboard rename"
				}, Check: resource.TestCheckResourceAttr(addr, "name", "Dashboard rename")},
			}})
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if mock.projectPatches != 0 {
				t.Errorf("unexpected project PATCH count = %d", mock.projectPatches)
			}
		})
	}
}
