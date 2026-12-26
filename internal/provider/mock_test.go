package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// mockV1 is intentionally small and stateful. It exercises the same provider
// protocol as the real API without requiring credentials or a network service.
type mockV1 struct {
	mu      sync.Mutex
	project client.Project
	public  client.PublicAccess
	limits  client.SessionLimits
	auth    client.AuthEndpoint
	deleted bool
}

func newMockV1() (*mockV1, *httptest.Server) {
	m := &mockV1{
		project: client.Project{ID: "demo-project", Name: "Demo", Org: "org-test", Role: "owner", CreatedAt: "2026-01-01T00:00:00Z"},
		public:  client.PublicAccess{Publish: []string{}, Subscribe: []string{}},
		limits:  client.SessionLimits{},
	}
	return m, httptest.NewServer(m)
}

func (m *mockV1) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !strings.HasPrefix(r.URL.Path, "/v1/") {
		m.error(w, http.StatusNotFound, "not_found", "unknown path")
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
	_, server := newMockV1()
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
				Config: strings.ReplaceAll(strings.ReplaceAll(config, `publish    = ["live"]`, `publish    = []`), `timeout_ms = 1000`, `timeout_ms = 2000`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kixel_public_access.test", "publish.#", "0"),
					resource.TestCheckTypeSetElemAttr("kixel_public_access.test", "subscribe.*", "demo"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "timeout_ms", "2000"),
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "secret", "auth-secret"),
				),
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
				ImportStateVerifyIgnore:              []string{"token", "remote"},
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
}
