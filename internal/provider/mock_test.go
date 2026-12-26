package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// mockV1 is intentionally small and stateful. It exercises the same provider
// protocol as the real API without requiring credentials or a network service.
type mockV1 struct {
	mu               sync.Mutex
	project          client.Project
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
	resource.Test(t, resource.TestCase{
		IsUnitTest:                true,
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
				Config: strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(config, `publish    = ["live"]`, `publish    = []`), "  token      = 10\n", ""), "  remote     = 100\n", ""), "  timeout_ms = 1000\n", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_public_access.test", "publish.#", "0"),
					resource.TestCheckTypeSetElemAttr("kixel_public_access.test", "subscribe.*", "demo"),
					resource.TestCheckNoResourceAttr("kixel_session_limits.test", "token"),
					resource.TestCheckNoResourceAttr("kixel_session_limits.test", "remote"),
					resource.TestCheckNoResourceAttr("kixel_auth_endpoint.test", "timeout_ms"),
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

func TestContractValidators(t *testing.T) {
	for _, raw := range []string{"http://auth.example.com", "https://127.0.0.1", " https://auth.example.com", "https://auth.example.com#fragment", "https://auth.localhost"} {
		if err := validateAuthEndpointURL(raw); err == nil {
			t.Errorf("validateAuthEndpointURL(%q) accepted an invalid URL", raw)
		}
	}
	for _, raw := range []string{"https://auth.example.com/path", "https://auth.example.com:8443/path?token=x"} {
		if err := validateAuthEndpointURL(raw); err != nil {
			t.Errorf("validateAuthEndpointURL(%q) rejected a valid URL: %v", raw, err)
		}
	}
	for _, tc := range []struct {
		name  string
		check validator.String
		value string
	}{
		{"generated project ID", projectIDValidator{}, "p123456789abc"},
		{"blank project name", projectNameValidator{}, "   "},
		{"wildcard prefix", publicPrefixValidator{}, "live/**"},
		{"leading slash prefix", publicPrefixValidator{}, "/live"},
	} {
		var response validator.StringResponse
		tc.check.ValidateString(context.Background(), validator.StringRequest{ConfigValue: types.StringValue(tc.value)}, &response)
		if !response.Diagnostics.HasError() {
			t.Errorf("%s accepted %q", tc.name, tc.value)
		}
	}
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
	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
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
	for _, tc := range []struct {
		name    string
		status  int
		code    string
		message string
		want    string
	}{
		{"forbidden owner role", http.StatusForbidden, "forbidden", "owner required", "requires the Owner role"},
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
			resource.Test(t, resource.TestCase{
				IsUnitTest:               true,
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{
					{Config: config, Check: resource.TestCheckResourceAttr("kixel_project.test", "id", "demo-project")},
					{
						Config:  config,
						Destroy: true,
						PreConfig: func() {
							mock.failNext(http.MethodDelete, tc.status, tc.code, tc.message)
						},
						ExpectError: regexp.MustCompile(tc.want),
					},
				},
			})
		})
	}
}

func TestMockV1FailureResponses(t *testing.T) {
	mock, server := newMockV1()
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	mock.failNext(http.MethodGet, http.StatusNotFound, "not_found", "gone")
	var project client.Project
	if err := c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: "/projects/demo-project", Out: &project}); !client.IsNotFound(err) {
		t.Fatalf("GET 404 error = %v", err)
	}
	mock.failNext(http.MethodDelete, http.StatusConflict, "invalid_state", "banned")
	if err := c.Do(t.Context(), client.Request{Method: http.MethodDelete, Path: "/projects/demo-project"}); !client.HasCode(err, "invalid_state") {
		t.Fatalf("DELETE 409 error = %v", err)
	}
	mock.failNext(http.MethodGet, http.StatusServiceUnavailable, "unavailable", "retry")
	if err := c.Do(t.Context(), client.Request{Method: http.MethodGet, Path: "/projects/demo-project", Out: &project}); err != nil {
		t.Fatalf("GET 503 retry error = %v", err)
	}
}
