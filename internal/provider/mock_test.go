package provider

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

const (
	createdAt = "2026-01-01T00:00:00Z"
	patchedAt = "2026-01-02T00:00:00Z"
	rotatedAt = "2026-01-03T00:00:00Z"
	expiresAt = "2026-12-31T12:00:00Z"
)

// Each test owns one project and its resources. Requests may arrive in
// parallel from Terraform.
type mockV1 struct {
	t           *testing.T
	mu          sync.Mutex
	project     client.Project
	public      client.PublicAccessResponse
	limits      client.SessionLimits
	auth        client.AuthEndpoint
	keys        map[string]client.SigningKey
	streamKeys  map[string]client.StreamKey
	hook        client.Webhook
	buckets     map[string]client.Bucket
	rules       map[string]client.RecordingRule
	billing     client.BillingSettings
	org         client.Org
	tokens      map[string]client.ApiToken
	tokenCounts map[string]int
	calls       []mockCall
	faults      map[string][]mockReply
	replay      map[string]mockReply
	issued      string            // prefix that marks issued secrets for leak checks
	secrets     map[string]string // latest signing secret by resource
	credentials map[string]client.BucketCredentials
	rotations   int
	authCreates int
	streams     int
}

type mockCall struct{ route, body, key string }

type mockReply struct {
	status             int
	body               string
	skipBodyValidation bool // only for an intentionally malformed response
	truncate           bool // commit the operation and cut its response short
}

func newMockV1(t *testing.T) (*mockV1, *httptest.Server) {
	t.Helper()
	m := &mockV1{
		t:           t,
		project:     client.Project{ID: "demo-project", Name: "Demo", Org: "org-test", Role: "owner", CreatedAt: createdAt},
		public:      client.PublicAccessResponse{Publish: []string{}, Subscribe: []string{}},
		keys:        make(map[string]client.SigningKey),
		streamKeys:  make(map[string]client.StreamKey),
		buckets:     make(map[string]client.Bucket),
		rules:       make(map[string]client.RecordingRule),
		faults:      make(map[string][]mockReply),
		replay:      make(map[string]mockReply),
		secrets:     make(map[string]string),
		credentials: make(map[string]client.BucketCredentials),
		org:         client.Org{ID: "org-test", Slug: "demo", Name: "Demo", Kind: "team", Role: "owner", CreatedAt: createdAt},
		tokens:      make(map[string]client.ApiToken),
		tokenCounts: make(map[string]int),
	}
	server := httptest.NewServer(m)
	t.Cleanup(server.Close)
	return m, server
}

func (m *mockV1) inject(route string, replies ...mockReply) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.faults[route] = append(m.faults[route], replies...)
}

func (m *mockV1) requests() []mockCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

func (m *mockV1) routes() []string {
	var routes []string
	for _, c := range m.requests() {
		routes = append(routes, c.route)
	}
	return routes
}

// checkEmpty reports anything a complete destroy should have removed or reset.
func (m *mockV1) checkEmpty() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.project.ID != "" || len(m.public.Publish)+len(m.public.Subscribe) != 0 || m.limits != (client.SessionLimits{}) ||
		m.auth != (client.AuthEndpoint{}) || len(m.keys)+len(m.streamKeys)+len(m.buckets)+len(m.rules)+len(m.tokens) != 0 || m.hook.ID != "" || m.billing.BillingContact != nil {
		return fmt.Errorf("left behind: project %+v, access %+v, limits %+v, auth %+v, keys %+v, stream keys %+v, buckets %+v, rules %+v, tokens %+v, webhook %+v, billing %+v",
			m.project, m.public, m.limits, m.auth, m.keys, m.streamKeys, m.buckets, m.rules, m.tokens, m.hook, m.billing)
	}
	return nil
}

// Compare JSON independently of field order, counting omitted members,
// explicit nulls and repeated requests separately.
func (m *mockV1) checkBodies(route string, want ...string) {
	m.t.Helper()
	var got []string
	for _, c := range m.requests() {
		if c.route == route {
			got = append(got, c.body)
		}
	}
	if len(got) != len(want) {
		m.t.Errorf("%s bodies = %q, want %q", route, got, want)
		return
	}
	for i, body := range got {
		var actual, expected any
		if json.Unmarshal([]byte(body), &actual) != nil || json.Unmarshal([]byte(want[i]), &expected) != nil || !reflect.DeepEqual(actual, expected) {
			m.t.Errorf("%s body %d = %s, want %s", route, i, body, want[i])
		}
	}
}

func (m *mockV1) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	in, err := validateRequest(r)
	if err != nil {
		m.t.Errorf("%s %s request: %v", r.Method, r.URL, err)
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		m.t.Error(err)
		return
	}
	route := r.Method + " " + in.Route.Path
	if client.OperationRoutes[route] == "" || nonGoalRoutes[route] != "" {
		m.t.Errorf("provider call to %s is outside the generated provider routes", route)
	}
	call := mockCall{r.Method + " " + r.URL.RequestURI(), string(data), r.Header.Get("Idempotency-Key")}
	reply := m.respond(in.Route.Operation.OperationID, in.PathParams, call)
	if err := validateResponse(in, reply); err != nil {
		m.t.Errorf("%s response %d: %v", call.route, reply.status, err)
		http.Error(w, "invalid fake response", http.StatusBadRequest)
		return
	}
	if reply.body != "" {
		w.Header().Set("Content-Type", "application/json")
	}
	if reply.truncate {
		w.Header().Set("Content-Length", strconv.Itoa(len(reply.body)))
		reply.body = reply.body[:len(reply.body)/2]
	}
	w.WriteHeader(reply.status)
	if reply.body != "" {
		_, _ = io.WriteString(w, reply.body)
	}
}

func jsonReply(status int, v any) mockReply {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return mockReply{status: status, body: string(data)}
}
func failure(status int, code, message string) mockReply {
	return jsonReply(status, map[string]string{"code": code, "message": message})
}

func (m *mockV1) respond(op string, params map[string]string, call mockCall) mockReply {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, call)
	if prev, ok := m.replay[call.key]; ok {
		return prev
	}
	var fault mockReply
	if queue := m.faults[call.route]; len(queue) > 0 {
		fault, m.faults[call.route] = queue[0], queue[1:]
		if fault.status != 0 {
			return fault
		}
	}
	reply := m.handle(op, params, call.body)
	if call.key != "" && reply.status < 300 {
		m.replay[call.key] = reply
	}
	reply.truncate = fault.truncate
	return reply
}

func (m *mockV1) handle(op string, params map[string]string, body string) mockReply {
	id, pid, oid := params["id"], params["pid"], params["oid"]
	// Decode into existing state for merge patches. An absent field retains
	// its value. Null clears pointer members like bucketId and retentionDays.
	decode := func(v any) {
		if err := json.Unmarshal([]byte(body), v); err != nil {
			m.t.Errorf("%s: %v", op, err)
		}
	}
	missing := failure(404, "not_found", "resource not found")
	switch op {
	case "createProject":
		if m.project.ID == "" {
			m.project = client.Project{ID: "p123generated", Name: "Project", Org: "org-test", Role: "owner", CreatedAt: createdAt}
		}
		decode(&m.project)
		return jsonReply(201, m.project)
	case "updateProject", "getProject":
		if m.project.ID == "" {
			return missing
		}
		if op == "updateProject" {
			decode(&m.project)
		}
		return jsonReply(200, m.project)
	case "deleteProject":
		m.project = client.Project{}
	case "getOrg":
		if m.org.ID == "" || oid != m.org.ID {
			return missing
		}
		return jsonReply(200, m.org)
	case "createProjectToken", "createOrgToken":
		token := client.ApiToken{Org: m.org.ID, CreatedAt: createdAt}
		decode(&token)
		if len(token.Permissions.Read)+len(token.Permissions.Write) == 0 {
			return failure(400, "invalid_request", "empty permissions")
		}
		if token.ExpiresAt != nil {
			at, err := time.Parse(time.RFC3339Nano, *token.ExpiresAt)
			if err != nil {
				m.t.Error(err)
			}
			token.ExpiresAt = new(at.UTC().Format(time.RFC3339Nano))
		}
		if op == "createProjectToken" {
			token.Kind, token.Project = "project", new(pid)
		} else {
			if oid != m.org.ID {
				return missing
			}
			token.Kind = "org"
			// Mirror Permissions::bind_org, including its on-save rewrite.
			for _, paths := range [][]string{token.Permissions.Read, token.Permissions.Write} {
				for i, pattern := range paths {
					parts := strings.Split(pattern, "/")
					if parts[0] == "orgs" {
						if len(parts) < 2 || (parts[1] != "*" && parts[1] != oid) {
							return failure(400, "invalid_request", "permission outside organization")
						}
						parts[1] = oid
						paths[i] = strings.Join(parts, "/")
					}
				}
			}
		}
		m.tokenCounts[token.Kind]++
		token.ID = fmt.Sprintf("%s-%d", token.Kind, m.tokenCounts[token.Kind])
		m.tokens[token.ID] = token
		return jsonReply(201, struct {
			client.ApiToken
			Secret string `json:"secret"`
		}{token, "kixel_" + m.issued + token.ID})
	case "getProjectToken", "getOrgToken", "revokeProjectToken", "revokeOrgToken":
		token, ok := m.tokens[id]
		if !ok || (pid != "" && (token.Project == nil || *token.Project != pid)) || (oid != "" && (token.Project != nil || token.Org != oid)) {
			return missing
		}
		if op == "getProjectToken" || op == "getOrgToken" {
			return jsonReply(200, token)
		}
		delete(m.tokens, id)
	case "getPublicAccess", "setPublicAccess":
		if op == "setPublicAccess" {
			decode(&m.public)
		}
		return jsonReply(200, m.public)
	case "getSessionLimits", "setSessionLimits":
		if op == "setSessionLimits" {
			decode(&m.limits)
		}
		return jsonReply(200, m.limits)
	case "getAuthEndpoint":
		return jsonReply(200, m.auth)
	case "setAuthEndpoint":
		var input struct {
			URL       string
			TimeoutMs *int64
		}
		decode(&input)
		created := m.auth.Origin == nil
		m.auth.Origin = new(mockOrigin(input.URL))
		m.auth.TimeoutMs = input.TimeoutMs
		out := m.auth
		if created {
			m.authCreates++
			out.Secret = new(fmt.Sprintf("%sauth-%d", m.issued, m.authCreates))
			m.secrets["auth_endpoint"] = *out.Secret
		}
		return jsonReply(200, out)
	case "deleteAuthEndpoint":
		m.auth = client.AuthEndpoint{}
	case "createKey":
		input := client.KeyInput{Label: new(string)}
		decode(&input)
		key := client.SigningKey{ID: "k1", Label: *input.Label, Algorithm: input.Algorithm, CanSign: true, CreatedAt: createdAt, PublicKey: json.RawMessage(`{"kty":"EC","alg":"ES256","kid":"k1"}`)}
		m.keys[key.ID] = key
		key.PrivateKey = new(m.issued + "generated")
		return jsonReply(201, key)
	case "importKey":
		input := client.ImportInput{Label: new(string)}
		decode(&input)
		public := []byte(input.PublicKey)
		if decoded, err := base64.RawURLEncoding.DecodeString(input.PublicKey); err == nil {
			public = decoded
		}
		key := client.SigningKey{ID: "k2", Label: *input.Label, Algorithm: "ES256", CreatedAt: createdAt, PublicKey: public}
		m.keys[key.ID] = key
		return jsonReply(201, key)
	case "updateKey", "getKey":
		key, ok := m.keys[id]
		if !ok {
			return missing
		}
		if op == "updateKey" {
			var patch struct {
				Label   *string
				Enabled *bool
			}
			decode(&patch)
			if patch.Label != nil {
				key.Label = *patch.Label
			}
			if patch.Enabled != nil {
				key.RevokedAt = nil
				if !*patch.Enabled {
					key.RevokedAt = new(patchedAt)
				}
			}
			m.keys[id] = key
		}
		return jsonReply(200, key)
	case "revealPrivateKey":
		return jsonReply(200, client.PrivateKey{PrivateKey: m.issued + "generated"})
	case "deleteKey":
		delete(m.keys, id)
	case "createStreamKey":
		input := client.StreamKeyInput{Label: new(string)}
		decode(&input)
		m.streams++
		key := client.StreamKey{ID: fmt.Sprintf("mk_p1_%d", m.streams), Path: input.Path, Label: *input.Label, CreatedAt: createdAt}
		if input.ExpiresAt != nil {
			at, err := time.Parse(time.RFC3339Nano, *input.ExpiresAt)
			if err != nil {
				m.t.Error(err)
			}
			key.ExpiresAt = new(at.UTC().Format(time.RFC3339Nano))
		}
		m.streamKeys[key.ID] = key
		return jsonReply(201, client.RevealedStreamKey{
			ID: key.ID, Path: key.Path, Label: key.Label, ExpiresAt: key.ExpiresAt, CreatedAt: key.CreatedAt,
			Secret: fmt.Sprintf("%smks_p1_%d", m.issued, m.streams), Passphrase: fmt.Sprintf("%spassphrase-%d", m.issued, m.streams),
		})
	case "getStreamKey":
		key, ok := m.streamKeys[id]
		if !ok {
			return missing
		}
		return jsonReply(200, key)
	case "deleteStreamKey":
		if _, ok := m.streamKeys[id]; !ok {
			return missing
		}
		delete(m.streamKeys, id)
	case "createWebhook", "getWebhook", "updateWebhook":
		if op == "createWebhook" {
			m.hook = client.Webhook{ID: "h1", CreatedAt: createdAt, UpdatedAt: createdAt}
		} else if id != m.hook.ID {
			return missing
		}
		if op != "getWebhook" {
			var input struct{ URL string }
			decode(&input)
			if input.URL != "" {
				m.hook.Origin = mockOrigin(input.URL)
			}
			decode(&m.hook)
		}
		if op == "createWebhook" {
			out := m.hook
			out.Secret = new(m.issued + "initial")
			m.secrets["webhook"] = *out.Secret
			return jsonReply(201, out)
		}
		return jsonReply(200, m.hook)
	case "deleteWebhook":
		m.hook = client.Webhook{}
	case "rotateWebhook", "rotateAuthEndpoint":
		var input client.RotateInput
		decode(&input)
		var expiry *string
		if input.OverlapSeconds == nil || *input.OverlapSeconds != 0 {
			expiry = new(expiresAt)
		}
		m.rotations++
		secret := fmt.Sprintf("%srotation-%d", m.issued, m.rotations)
		if op == "rotateWebhook" {
			m.hook.PreviousSecretExpiresAt, m.secrets["webhook"] = expiry, secret
		} else {
			m.auth.PreviousSecretExpiresAt, m.secrets["auth_endpoint"] = expiry, secret
		}
		return jsonReply(200, client.RotatedSecret{Secret: secret, PreviousSecretExpiresAt: expiry})
	case "createBucket":
		bucket := client.Bucket{ID: freeID("b", m.buckets), CreatedAt: createdAt, UpdatedAt: createdAt, CredentialsUpdatedAt: createdAt}
		decode(&bucket)
		bucket.Endpoint = strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(bucket.Endpoint), "/"), ":443")
		m.buckets[bucket.ID] = bucket
		m.saveCredentials(bucket.ID, body)
		return jsonReply(201, bucket)
	case "getBucket", "updateBucket", "setBucketCredentials":
		bucket, ok := m.buckets[id]
		if !ok {
			return missing
		}
		if op == "updateBucket" {
			decode(&bucket)
			bucket.UpdatedAt = patchedAt
		}
		if op == "setBucketCredentials" {
			bucket.CredentialsUpdatedAt, bucket.UpdatedAt = rotatedAt, rotatedAt
			m.saveCredentials(id, body)
		}
		m.buckets[id] = bucket
		return jsonReply(200, bucket)
	case "deleteBucket":
		delete(m.buckets, id)
	case "getOrgBillingSettings", "updateOrgBillingSettings":
		if op == "updateOrgBillingSettings" {
			decode(&m.billing)
		}
		out := m.billing
		if out.BillingRecipient = out.BillingContact; out.BillingRecipient == nil {
			out.BillingRecipient = new("owner@example.com")
		}
		return jsonReply(200, out)
	case "createRecordingRule":
		rule := client.RecordingRule{ID: freeID("r", m.rules), CreatedAt: createdAt, UpdatedAt: createdAt}
		decode(&rule)
		m.rules[rule.ID] = rule
		return jsonReply(201, rule)
	case "getRecordingRule", "updateRecordingRule":
		rule, ok := m.rules[id]
		if !ok {
			return missing
		}
		if op == "updateRecordingRule" {
			decode(&rule)
			rule.UpdatedAt = patchedAt
		}
		m.rules[id] = rule
		return jsonReply(200, rule)
	case "deleteRuleRecordings":
		return jsonReply(202, client.DeletingRecordings{Status: "deleting", Pending: 1})
	case "deleteRecordingRule":
		delete(m.rules, id)
	default:
		m.t.Errorf("unexpected operation %s", op)
		return missing
	}
	return mockReply{status: 204}
}

func (m *mockV1) saveCredentials(id, body string) {
	var credentials client.BucketCredentials
	if err := json.Unmarshal([]byte(body), &credentials); err != nil {
		m.t.Error(err)
	}
	m.credentials[id] = credentials
}

// The first resource of a kind gets the bare prefix, so tests can name its routes.
func freeID[T any](prefix string, used map[string]T) string {
	id := prefix
	for i := 2; ; i++ {
		if _, ok := used[id]; !ok {
			return id
		}
		id = fmt.Sprintf("%s%d", prefix, i)
	}
}

func mockOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u.Scheme + "://" + u.Host
}

func TestMockV1Resources(t *testing.T) {
	_, server := newMockV1(t)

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
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "secret", "auth-1"),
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
					resource.TestCheckResourceAttr("kixel_auth_endpoint.test", "secret", "auth-1"),
				),
			},
			{
				Config: strings.ReplaceAll(config, `name = "Demo"`, `name = "Renamed"`),
				Check:  resource.TestCheckResourceAttr("kixel_project.test", "name", "Renamed"),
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
	mock, server := newMockV1(t)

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
					mock.inject("GET /v1/projects/demo-project", failure(http.StatusNotFound, "not_found", "gone"))
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: resource.TestCheckResourceAttr("kixel_project.test", "id", "demo-project")},
			{
				ResourceName: "kixel_project.test",
				PreConfig: func() {
					mock.inject("GET /v1/projects/demo-project", failure(http.StatusServiceUnavailable, "unavailable", "retry"))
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
			mock, server := newMockV1(t)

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
							mock.inject("DELETE /v1/projects/demo-project", failure(tc.status, tc.code, tc.message))
						},
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)%s.*API\s+error:\s+%d\s+%s:\s+%s`, tc.want, tc.status, tc.code, strings.ReplaceAll(tc.message, " ", `\s+`))),
					},
				},
			})
		})
	}
}

func TestSigningKeyDeleteDiagnostics(t *testing.T) {
	mock, server := newMockV1(t)

	mock.inject("DELETE /v1/projects/demo-project/keys/k", failure(409, "invalid_state", "managed by Kixel"))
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
		"project":              {},
		"project_token":        {"name": strings.Repeat("x", 101)},
		"org_token":            {"name": strings.Repeat("x", 101)},
		"public_access":        {},
		"session_limits":       {"token": 1_000_001},
		"auth_endpoint":        {"url": "https://auth.example.com", "timeout_ms": 10_001, "secret_rotation_version": "v1", "secret_rotation_overlap_seconds": 604_801},
		"signing_key":          {"algorithm": "FUTURE"},
		"stream_key":           {"path": "live/demo", "label": strings.Repeat("l", 101), "expires_at": "2000-01-01T00:00:00.123456+01:00"},
		"webhook":              {"url": "https://hooks.example.com", "events": []tftypes.Value{tftypes.NewValue(tftypes.String, "future.event")}},
		"bucket":               {"endpoint": "https://s3.example.com", "bucket": "recordings", "access_key_id": "key", "secret_access_key": "secret"},
		"org_billing_settings": {"billing_contact": "not-an-email"},
		"recording_rule": {"hls": map[string]tftypes.Value{
			"bucket_id":      tftypes.NewValue(tftypes.String, "b"),
			"retention_days": tftypes.NewValue(tftypes.Number, 3651),
		}},
	} {
		t.Run(kind, func(t *testing.T) {
			id, name := "project_id", "project ID"
			switch kind {
			case "project":
				id = "id"
			case "org_billing_settings", "org_token":
				id, name = "org_id", "organization ID"
			}
			fields[id] = "p"
			validate(t, kind, fields, "")
			if kind == "org_token" || kind == "project_token" {
				fields["name"] = ""
				validate(t, kind, fields, "length must be at least 1")
				fields["name"] = " automation "
				validate(t, kind, fields, "Invalid token name")
				fields["name"] = "automation"
				for _, attr := range []string{"read", "write"} {
					for _, pattern := range []string{"future/path", "projects/*/keys", "orgs/p/tokens", "orgs/*", "orgs/*/tokens"} {
						fields[attr] = []tftypes.Value{tftypes.NewValue(tftypes.String, pattern)}
						want := ""
						if kind == "org_token" && strings.HasPrefix(pattern, "orgs/*") {
							want = "orgs/${org_id}/..."
						}
						validate(t, kind, fields, want)
					}
					delete(fields, attr)
				}
			}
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
			if kind == "stream_key" {
				for _, tc := range []struct{ attr, value, want string }{
					{"path", "", "length must be at least 1"},
					{"path", " live", "Invalid stream key path"},
					{"path", "/live", "leading or trailing '/'"},
					{"path", "live/", "leading or trailing '/'"},
					{"path", "/", "leading or trailing '/'"},
					{"path", "a", ""},
					{"label", "encoder ", "Invalid label"},
					{"expires_at", "2030-01-01", "Invalid RFC 3339 timestamp"},
					{"expires_at", "2030-01-01T00:00:00.0000001Z", "finer than microseconds"},
				} {
					valid := fields[tc.attr]
					fields[tc.attr] = tc.value
					validate(t, kind, fields, tc.want)
					fields[tc.attr] = valid
				}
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
				validate(t, kind, fields, "Invalid "+name)
			}
		})
	}
	validate(t, "project", map[string]any{"name": ""}, "length must be at least 1")
	for _, name := range []string{"   ", " project", "project "} {
		validate(t, "project", map[string]any{"name": name}, "Invalid project name")
	}
	for contact, want := range map[string]string{
		"": "length must be at least 1", " ops@example.com": "Invalid billing contact",
		"Ops@example.com": "must be lowercase", "ops@EXAMPLE.com": "must be lowercase",
		"ops@bücher.example": "ASCII (punycode)", "ops@xn--bcher-kva.example": "",
	} {
		validate(t, "org_billing_settings", map[string]any{"org_id": "o", "billing_contact": contact}, want)
	}
	validate(t, "signing_key", map[string]any{"project_id": "p", "algorithm": "ES256", "label": "key "}, "Invalid label")
	validate(t, "signing_key", map[string]any{"project_id": "p", "public_key": `{"kty":"EC","d":"secret"}`}, "Invalid public key")
}

func TestProjectOmittedName(t *testing.T) {
	for _, imported := range []bool{false, true} {
		t.Run(fmt.Sprintf("import_%t", imported), func(t *testing.T) {
			mock, server := newMockV1(t)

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
			mock.checkBodies("PATCH /v1/projects/demo-project")
		})
	}
}
