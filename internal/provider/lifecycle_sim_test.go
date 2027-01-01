package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

// Simulate the life of every managed resource against the mock API.
//
// The simulator generates a sequence of configurations from a seed, together
// with the drift and faults that precede each apply. A model of the desired
// configuration predicts every planned action and the resulting API state.
// The test harness additionally requires an empty plan after every apply, and
// the mock validates every exchange against the OpenAPI contract.
//
// Set KIXEL_SIM_SEED to replay a failure or explore other sequences.

const (
	simID    = "sim-project"
	simPath  = "/v1/projects/" + simID
	simOrg   = "org-test"
	simToken = "kixel_sim_token_7f3a"

	// Every secret contains one of these markers, so a leak is unmistakable.
	simURLSecret = "sim-url-credential"
	simIssued    = "sim-issued-secret-"
)

type simKind int

const (
	simProject simKind = iota
	simPublic
	simLimits
	simBilling
	simAuth
	simKey
	simStream
	simRule
	simHook
	simProjectToken
	simOrgToken
	simTransform
	simKinds
)

var simTypes = [simKinds]string{
	"kixel_project", "kixel_public_access", "kixel_session_limits", "kixel_org_billing_settings",
	"kixel_auth_endpoint", "kixel_signing_key", "kixel_stream_key", "kixel_recording_rule", "kixel_webhook",
	"kixel_project_token", "kixel_org_token", "kixel_transform",
}

func (k simKind) addr() string    { return simTypes[k] + ".sim" }
func (k simKind) rotates() bool   { return k == simAuth || k == simHook }
func (k simKind) orgScoped() bool { return k == simBilling || k == simOrgToken }

// simWorld is the desired configuration and what state should know about it.
// Copies are independent because slices are replaced, never modified.
type simWorld struct {
	on, forget, adopt [simKinds]bool

	name               string
	publish, subscribe []string
	token, remote      int64  // 0 is unlimited
	contact            string // empty is null
	auth, hook         simEndpoint
	timeout            int64 // 0 is the default
	events             []string
	hookEnabled        bool

	simSigningKey
	label              string
	material, encoding int
	keyEnabled         bool
	clientKeys         int
	privateKey         string

	streams                 int // number created, which determines the ID
	streamPath, streamLabel string
	expiry                  [simKinds]string // stream keys and API tokens, empty is null
	streamSecret            bool
	apiTokens               [simKinds]simAPIToken

	transformPrefix, language string
	keyterms, dubTargets      []string
	transformEnabled          bool

	rulePrefix, ruleName, ruleDescription string
	retention                             int64 // 0 is the default
	transcribe, ruleEnabled, force        bool
}

type simAPIToken struct {
	issued int
	secret bool
	write  bool
}

// The zero value registers a public JWK. A scoped generated key publishes
// under live and subscribes to the whole project.
type simSigningKey struct {
	algorithm, custody string
	scoped, respelled  bool
}

var (
	simAPIKey    = simSigningKey{algorithm: "ES256", custody: "api", scoped: true}
	simClientKey = simSigningKey{algorithm: "ES256", custody: "client", scoped: true}
)

// Compare independently of the provider's timestamp parser and plan modifier.
func simSameExpiry(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	x, errX := time.Parse(time.RFC3339Nano, a)
	y, errY := time.Parse(time.RFC3339Nano, b)
	return errX == nil && errY == nil && x.Equal(y)
}

func (w simWorld) tokenID(kind simKind) string {
	scope := "project"
	if kind == simOrgToken {
		scope = "org"
	}
	return fmt.Sprintf("%s-%d", scope, w.apiTokens[kind].issued)
}

func (w simWorld) permissions(kind simKind) client.ApiTokenPermissions {
	read, write := "keys", "webhooks"
	if kind == simOrgToken {
		read, write = "projects", "orgs/"+simOrg+"/tokens"
	}
	grants := client.ApiTokenPermissions{Read: []string{read}, Write: []string{}}
	if w.apiTokens[kind].write {
		grants.Write = []string{write}
	}
	return grants
}

type simEndpoint struct {
	url     string
	version int   // 0 is null
	overlap int64 // -1 is null
	secret  bool  // whether state holds the current secret
}

func (w *simWorld) endpoint(kind simKind) *simEndpoint {
	if kind == simAuth {
		return &w.auth
	}
	return &w.hook
}

var (
	simNames    = []string{"One", "Two", "Three"}
	simPrefixes = [][]string{nil, {"live"}, {"live", "demo"}, {"demo", "events/a"}}
	simLimitSet = []int64{0, 10, 1000}
	simTimeouts = []int64{0, 1000, 2500}
	simURLs     = []string{"https://A.example.com:443", "https://a.example.com/hook?key=" + simURLSecret, "https://bücher.example.com/" + simURLSecret}
	simEvents   = [][]string{{"recording.ready"}, {"recording.ready", "recording.failed"}, {"broadcast.started"}}
	simOverlaps = []int64{-1, 60, 604800}
	simContacts = []string{"", "billing@example.com", "ops@example.com"}
	simPaths    = []string{"live/a", "live/b"}
	simExpiries = []string{"", "2030-01-01T00:00:00Z", "2030-01-01T01:00:00.000+01:00", "2031-01-01T00:00:00Z"}
)

func simJWK(material, encoding int) string {
	switch encoding {
	case 0:
		return fmt.Sprintf(`{"kty":"EC","alg":"ES256","crv":"P-256","x":"x%d","y":"y"}`, material)
	case 1:
		return fmt.Sprintf(`{ "y": "y", "x": "x%d", "crv": "P-256", "alg": "ES256", "kty": "EC" }`, material)
	default:
		return " " + base64.RawURLEncoding.EncodeToString([]byte(simJWK(material, 0))) + " "
	}
}

// render writes the configuration as HCL.
func (w simWorld) render(endpoint string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "provider \"kixel\" {\n  endpoint = %q\n  token = %q\n}\n", endpoint, simToken)
	set := func(name string, value any) { fmt.Fprintf(&b, "  %s = %v\n", name, value) }
	quoted := func(name, value string) { set(name, strconv.Quote(value)) }
	list := func(name string, values []string) {
		if data, _ := json.Marshal(values); values != nil {
			set(name, string(data))
		}
	}
	// Forgetting a resource leaves it in place, so refer to it by its ID.
	reference := func(kind simKind, id string) string {
		if w.on[kind] {
			return kind.addr() + ".id"
		}
		return strconv.Quote(id)
	}
	rotation := func(e simEndpoint) {
		quoted("url", e.url)
		if e.version != 0 {
			quoted("secret_rotation_version", fmt.Sprint("v", e.version))
		}
		if e.overlap >= 0 {
			set("secret_rotation_overlap_seconds", e.overlap)
		}
	}
	for kind := range simKinds {
		if w.forget[kind] {
			fmt.Fprintf(&b, "removed {\n  from = %s\n  lifecycle {\n    destroy = false\n  }\n}\n", kind.addr())
		}
		if !w.on[kind] {
			continue
		}
		if w.adopt[kind] {
			fmt.Fprintf(&b, "import {\n  to = %s\n  id = %q\n}\n", kind.addr(), w.importID(kind))
		}
		fmt.Fprintf(&b, "resource %q \"sim\" {\n", simTypes[kind])
		if kind.orgScoped() {
			quoted("org_id", simOrg)
		} else if kind != simProject {
			set("project_id", reference(simProject, simID))
		}
		if expiry := w.expiry[kind]; expiry != "" {
			quoted("expires_at", expiry)
		}
		switch kind {
		case simProject:
			quoted("id", simID)
			quoted("name", w.name)
		case simPublic:
			list("publish", w.publish)
			list("subscribe", w.subscribe)
		case simLimits:
			if w.token != 0 {
				set("token", w.token)
			}
			if w.remote != 0 {
				set("remote", w.remote)
			}
		case simBilling:
			if w.contact != "" {
				quoted("billing_contact", w.contact)
			}
		case simProjectToken, simOrgToken:
			quoted("name", "automation")
			grants := w.permissions(kind)
			list("read", grants.Read)
			list("write", grants.Write)
			b.WriteString("  lifecycle { create_before_destroy = true }\n")
		case simStream:
			quoted("path", w.streamPath)
			quoted("label", w.streamLabel)
		case simAuth:
			rotation(w.auth)
			if w.timeout != 0 {
				set("timeout_ms", w.timeout)
			}
		case simKey:
			if w.algorithm != "" {
				quoted("algorithm", w.algorithm)
				quoted("custody", w.custody)
				if w.scoped {
					scope := `{ publish = ["live"], subscribe = [""] }`
					if w.respelled {
						scope = `{ publish = ["live/**"], subscribe = ["**"] }`
					}
					set("scope", scope)
				}
			} else {
				quoted("public_key", simJWK(w.material, w.encoding))
			}
			quoted("label", w.label)
			set("enabled", w.keyEnabled)
		case simTransform:
			quoted("prefix", w.transformPrefix)
			set("enabled", w.transformEnabled)
			b.WriteString("  transcribe = {\n")
			if w.language != "" {
				quoted("language", w.language)
			}
			list("keyterms", w.keyterms)
			list("dub_targets", w.dubTargets)
			b.WriteString("  }\n")
		case simRule:
			quoted("prefix", w.rulePrefix)
			quoted("name", w.ruleName)
			quoted("description", w.ruleDescription)
			if w.retention != 0 {
				set("retention_days", w.retention)
			}
			set("transcribe", w.transcribe)
			set("enabled", w.ruleEnabled)
			set("force_destroy", w.force)
		case simHook:
			rotation(w.hook)
			list("events", w.events)
			set("enabled", w.hookEnabled)
		}
		b.WriteString("}\n")
	}
	return b.String()
}

func (w simWorld) keyID() string {
	if w.algorithm != "" {
		return "k1"
	}
	return "k2"
}

func (w simWorld) streamID() string { return fmt.Sprintf("mk_p1_%d", w.streams) }

func (w simWorld) importID(kind simKind) string {
	switch kind {
	case simBilling:
		return simOrg
	case simProjectToken:
		return simID + "/" + w.tokenID(kind)
	case simOrgToken:
		return simOrg + "/" + w.tokenID(kind)
	case simStream:
		return simID + "/" + w.streamID()
	case simKey:
		return simID + "/" + w.keyID()
	case simTransform:
		return simID + "/t"
	case simRule:
		return simID + "/r"
	case simHook:
		return simID + "/h1"
	default:
		return simID
	}
}

// itemPath and createRoute name the API operations faults are injected into.
func (w simWorld) itemPath(kind simKind) string {
	if kind == simOrgToken {
		return "/v1/orgs/" + simOrg + "/tokens/" + w.tokenID(kind)
	}
	if kind == simBilling {
		return "/v1/orgs/" + simOrg + "/billing/settings"
	}
	return simPath + map[simKind]string{
		simProjectToken: "/tokens/" + w.tokenID(kind),
		simPublic:       "/public-access", simLimits: "/limits", simAuth: "/auth/endpoint", simKey: "/keys/" + w.keyID(), simStream: "/stream-keys/" + w.streamID(),
		simTransform: "/transforms/t", simRule: "/recording/rules/r", simHook: "/webhooks/h1",
	}[kind]
}

func (w simWorld) createRoute(kind simKind) string {
	switch kind {
	case simProject:
		return "POST /v1/projects"
	case simPublic:
		return "PUT " + w.itemPath(kind)
	case simAuth:
		return "POST " + w.itemPath(kind)
	case simLimits, simBilling:
		return "PATCH " + w.itemPath(kind)
	case simKey:
		if w.algorithm == "" {
			return "POST " + simPath + "/keys/import"
		}
	}
	path := w.itemPath(kind)
	return "POST " + path[:strings.LastIndex(path, "/")]
}

func (w simWorld) updateRoute(kind simKind) string {
	if kind == simPublic {
		return "PUT " + w.itemPath(kind)
	}
	return "PATCH " + w.itemPath(kind)
}

func (w simWorld) rotateRoute(kind simKind) string {
	return "POST " + w.itemPath(kind) + "/rotate"
}

type simulator struct {
	rng      *rand.Rand
	mock     *mockV1
	endpoint string
	world    simWorld
	version  int // makes each rotation version unique
	steps    []resource.TestStep
	trace    []string
}

func TestLifecycleSimulation(t *testing.T) {
	seed := uint64(1)
	if raw := os.Getenv("KIXEL_SIM_SEED"); raw != "" {
		var err error
		if seed, err = strconv.ParseUint(raw, 10, 64); err != nil {
			t.Fatalf("KIXEL_SIM_SEED: %v", err)
		}
	}
	if managed := managedTypes(t); len(managed) != len(simTypes) || slices.ContainsFunc(managed, func(name string) bool { return !slices.Contains(simTypes[:], name) }) {
		t.Fatalf("simulating %v, but the provider manages %v", simTypes, managed)
	}

	// Every seed covers each scenario once, spread over parallel sequences.
	// Random changes to all resources surround each of them.
	rng := rand.New(rand.NewPCG(seed, 0))
	var half, rest []simKind
	for i, kind := range rng.Perm(int(simKinds)) {
		if i%2 == 0 {
			half = append(half, simKind(kind))
		} else {
			rest = append(rest, simKind(kind))
		}
	}
	scenarios := []func(*simulator){
		func(s *simulator) { s.failRotation(simAuth) },
		func(s *simulator) { s.failRotation(simHook) },
		func(s *simulator) { s.missSecret(simAuth) },
		func(s *simulator) { s.missSecret(simHook) },
		func(s *simulator) { s.missSecret(simKey) },
		func(s *simulator) { s.missSecret(simStream) },
		func(s *simulator) { s.missSecret(simProjectToken) },
		func(s *simulator) { s.missSecret(simOrgToken) },
		func(s *simulator) { s.readopt(half, simSigningKey{}) },
		func(s *simulator) { s.readopt(rest, simSigningKey{}) },
		func(s *simulator) { s.readopt([]simKind{simKey}, simAPIKey) },
		(*simulator).respell,
		(*simulator).drainRule,
		(*simulator).changeTransform,
		(*simulator).refuseForceDestroy,
		(*simulator).refuseZeroOverlap,
		(*simulator).wipe,
		(*simulator).recreate,
	}
	rng.Shuffle(len(scenarios), func(i, j int) { scenarios[i], scenarios[j] = scenarios[j], scenarios[i] })
	const sequences = 4
	for i := range sequences {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			mock, server := newMockV1(t)
			mock.issued = simIssued
			s := &simulator{rng: rand.New(rand.NewPCG(seed, uint64(i)+1)), mock: mock, endpoint: server.URL + "/v1"}
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("reproduce with KIXEL_SIM_SEED=%d go test ./internal/provider -run '^%s$'\n%s", seed, t.Name(), strings.Join(s.trace, "\n"))
				}
			})
			s.world = simWorld{
				name: simNames[0], events: simEvents[0], hookEnabled: true, keyEnabled: true, ruleEnabled: true, streamPath: simPaths[0],
				simSigningKey: simSigningKey{algorithm: "HS256", custody: "api"},
				auth:          simEndpoint{url: simURLs[0], overlap: -1}, hook: simEndpoint{url: simURLs[1], overlap: -1},
			}
			for kind := range simKinds {
				s.world.on[kind] = true
			}
			s.created(simAuth, simHook, simKey, simStream, simProjectToken, simOrgToken)
			s.converge("create", s.world, nil, nil)
			for n := i; n < len(scenarios); n += sequences {
				s.randomStep()
				scenarios[n](s)
			}
			s.randomStep()

			unitParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
					"kixel": func() (tfprotov6.ProviderServer, error) {
						inner, err := factories["kixel"]()
						return &simServer{inner, t}, err
					},
				},
				Steps:        s.steps,
				CheckDestroy: func(*terraform.State) error { return mock.checkEmpty() },
			})
		})
	}
}

func pick[T any](s *simulator, options []T) T { return options[s.rng.IntN(len(options))] }

func pickOther[T any](s *simulator, options []T, current T) T {
	for {
		if next := pick(s, options); fmt.Sprint(next) != fmt.Sprint(current) {
			return next
		}
	}
}

func (s *simulator) step(name string, step resource.TestStep) {
	// A local-only change (e.g. force_destroy) may leave a write fault
	// unused. Faults belong only to the step that scheduled them.
	before := step.PreConfig
	step.PreConfig = func() {
		s.mock.mu.Lock()
		clear(s.mock.faults)
		s.mock.mu.Unlock()
		if before != nil {
			before()
		}
	}
	s.trace = append(s.trace, fmt.Sprintf("step %d: %s", len(s.steps)+1, name))
	s.steps = append(s.steps, step)
}

// converge applies next and compares the result with the model.
func (s *simulator) converge(name string, next simWorld, actions map[simKind]plancheck.ResourceActionType, before func()) {
	s.world = next
	var checks []plancheck.PlanCheck
	for kind, action := range actions {
		checks = append(checks, plancheck.ExpectResourceAction(kind.addr(), action))
	}
	s.step(name, resource.TestStep{
		Config:           next.render(s.endpoint),
		PreConfig:        before,
		ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: checks},
		Check: func(state *terraform.State) error {
			return errors.Join(s.checkServer(next), s.checkState(next, state))
		},
	})
}

func (s *simulator) created(kinds ...simKind) {
	for _, kind := range kinds {
		if !s.world.on[kind] {
			continue
		}
		switch kind {
		case simAuth, simHook:
			s.world.endpoint(kind).secret = true
		case simStream:
			s.world.streams++
			s.world.streamSecret = true
		case simProjectToken, simOrgToken:
			s.world.apiTokens[kind].issued++
			s.world.apiTokens[kind].secret = true
		case simKey:
			s.world.privateKey = ""
			if s.world.custody == "client" {
				s.world.clientKeys++
				s.world.privateKey = fmt.Sprintf("%sgenerated-%d", simIssued, s.world.clientKeys)
			}
		}
	}
}

// settle drops zero overlap after its rotation, as the documentation requires.
func (s *simulator) settle() map[simKind]plancheck.ResourceActionType {
	actions := map[simKind]plancheck.ResourceActionType{}
	for kind := range simKinds {
		if s.world.on[kind] {
			actions[kind] = plancheck.ResourceActionNoop
		}
	}
	for _, kind := range []simKind{simAuth, simHook} {
		if e := s.world.endpoint(kind); s.world.on[kind] && e.overlap == 0 {
			e.overlap = -1
			actions[kind] = plancheck.ResourceActionUpdate
		}
	}
	return actions
}

// randomStep changes an arbitrary subset of resources at once, through the
// configuration or behind Terraform's back, under retryable faults.
func (s *simulator) randomStep() {
	actions := s.settle()
	var names []string
	var drifts []func()
	faults := map[string]mockReply{}
	for kind := range simKinds {
		w := &s.world
		prior := *w
		op, rotated := "keep", false
		switch n := s.rng.IntN(10); {
		case n < 3:
		case !w.on[kind]:
			op, w.on[kind], actions[kind] = "create", true, plancheck.ResourceActionCreate
			s.created(kind)
		case n < 5:
			op = "drift"
			drifts = append(drifts, s.drift(kind))
			if actions[kind] = plancheck.ResourceActionUpdate; kind == simStream || kind == simProjectToken || kind == simOrgToken {
				actions[kind] = plancheck.ResourceActionReplace
				s.created(kind)
			}
		case n == 5 && kind >= simAuth:
			op = "lose"
			drifts = append(drifts, func() { s.lose(kind) })
			actions[kind] = plancheck.ResourceActionCreate
			s.created(kind)
		case n == 6 && kind != simProject:
			op, w.on[kind], actions[kind] = "destroy", false, plancheck.ResourceActionDestroy
		case n == 7 && kind.rotates():
			op, rotated, actions[kind] = "rotate", true, plancheck.ResourceActionUpdate
			s.rotate(kind)
		default:
			op = "update"
			if action := s.update(kind); action != plancheck.ResourceActionNoop {
				actions[kind] = action
			}
		}
		names = append(names, fmt.Sprintf("%s=%s", simTypes[kind], op))

		var routes []string
		if prior.on[kind] {
			routes = append(routes, "GET "+prior.itemPath(kind))
		}
		switch actions[kind] {
		case plancheck.ResourceActionCreate:
			routes = append(routes, w.createRoute(kind))
		case plancheck.ResourceActionDestroy:
			routes = append(routes, "DELETE "+prior.itemPath(kind))
		case plancheck.ResourceActionReplace:
			routes = append(routes, "DELETE "+prior.itemPath(kind), w.createRoute(kind))
		case plancheck.ResourceActionUpdate:
			routes = append(routes, w.updateRoute(kind))
		}
		if rotated {
			routes = append(routes, w.rotateRoute(kind))
		}
		if len(routes) != 0 && s.rng.IntN(2) == 0 {
			// The client must hide each of these without changing the outcome.
			fault := s.rng.IntN(3)
			route := pick(s, routes)
			faults[route] = []mockReply{{truncate: true}, failure(409, "held", "locked"), failure(503, "unavailable", "retry")}[fault]
			names = append(names, fmt.Sprintf("%s on %s", []string{"EOF", "held", "unavailable"}[fault], route))
		}
	}
	s.converge(strings.Join(names, ", "), s.world, actions, func() {
		s.mock.mu.Lock()
		defer s.mock.mu.Unlock()
		for route, fault := range faults {
			s.mock.faults[route] = []mockReply{fault}
		}
		for _, drift := range drifts {
			drift()
		}
	})
}

func (s *simulator) rotate(kind simKind) {
	s.version++
	e := s.world.endpoint(kind)
	e.version, e.overlap, e.secret = s.version, pick(s, append([]int64{0}, simOverlaps...)), true
}

// update changes one argument and returns the action it should plan.
func (s *simulator) update(kind simKind) plancheck.ResourceActionType {
	w := &s.world
	switch kind {
	case simProject:
		w.name = pickOther(s, simNames, w.name)
	case simPublic:
		if s.rng.IntN(2) == 0 {
			w.publish = pickOther(s, simPrefixes, w.publish)
		} else {
			w.subscribe = pickOther(s, simPrefixes, w.subscribe)
		}
	case simLimits:
		if s.rng.IntN(2) == 0 {
			w.token = pickOther(s, simLimitSet, w.token)
		} else {
			w.remote = pickOther(s, simLimitSet, w.remote)
		}
	case simBilling:
		w.contact = pickOther(s, simContacts, w.contact)
	case simProjectToken, simOrgToken, simStream:
		switch {
		case kind != simStream && s.rng.IntN(2) == 0:
			w.apiTokens[kind].write = !w.apiTokens[kind].write
		case kind == simStream && s.rng.IntN(3) == 0:
			w.streamPath = pickOther(s, simPaths, w.streamPath)
		case kind == simStream && s.rng.IntN(2) == 0:
			w.streamLabel = pickOther(s, simNames, w.streamLabel)
		default:
			prior := w.expiry[kind]
			w.expiry[kind] = pickOther(s, simExpiries, prior)
			if simSameExpiry(prior, w.expiry[kind]) {
				return plancheck.ResourceActionNoop
			}
		}
		s.created(kind)
		return plancheck.ResourceActionReplace
	case simAuth, simHook:
		e := w.endpoint(kind)
		switch n := s.rng.IntN(5); {
		case n == 0 && e.version != 0:
			e.version, e.overlap = 0, -1 // keeps the current secret
		case n == 1 && e.version != 0:
			e.overlap = pickOther(s, simOverlaps, e.overlap) // applies to the next rotation
		case n == 2 && kind == simAuth:
			w.timeout = pickOther(s, simTimeouts, w.timeout)
		case n == 2:
			w.events = pickOther(s, simEvents, w.events)
		case n == 3 && kind == simHook:
			w.hookEnabled = !w.hookEnabled
		default:
			e.url = pickOther(s, simURLs, e.url)
		}
	case simKey:
		switch n := s.rng.IntN(5); {
		case n == 0 && w.algorithm == "":
			w.encoding = pickOther(s, []int{0, 1, 2}, w.encoding)
			return plancheck.ResourceActionNoop
		case n == 0:
			algorithms := []string{"ES256", "ES384"}
			if w.custody == "api" {
				algorithms = append(algorithms, "HS256")
			}
			w.algorithm = pickOther(s, algorithms, w.algorithm)
		case n == 1 && w.algorithm == "":
			w.material++
		case n == 1:
			w.simSigningKey = simSigningKey{}
		case n == 2:
			w.keyEnabled = !w.keyEnabled
			return plancheck.ResourceActionUpdate
		case n == 3 && w.algorithm != "":
			w.scoped, w.respelled = !w.scoped, false
		default:
			w.label = pickOther(s, simNames, w.label)
			return plancheck.ResourceActionUpdate
		}
		s.created(simKey)
		return plancheck.ResourceActionReplace
	case simTransform:
		w.transformEnabled = !w.transformEnabled
		w.transformPrefix = pickOther(s, []string{"", "captions", "events/live"}, w.transformPrefix)
		if w.language == "" {
			w.language = pick(s, []string{"en-us", "pt-BR"})
			w.keyterms = []string{"MoQ", "Kixel"}
			w.dubTargets = []string{"fr", "es"}
		} else {
			w.language, w.keyterms, w.dubTargets = "", nil, nil
		}
	case simRule:
		switch s.rng.IntN(7) {
		case 0:
			w.ruleName = pickOther(s, simNames, w.ruleName)
		case 1:
			w.ruleDescription = pickOther(s, simNames, w.ruleDescription)
		case 2:
			w.retention = pickOther(s, []int64{0, 1, 30}, w.retention)
		case 3:
			w.transcribe = !w.transcribe
		case 4:
			w.force = !w.force
		case 5:
			w.rulePrefix = pickOther(s, []string{"", "live", "live/a"}, w.rulePrefix)
			return plancheck.ResourceActionReplace
		default:
			w.ruleEnabled = !w.ruleEnabled
		}
	}
	return plancheck.ResourceActionUpdate
}

// drift returns an out-of-band change that no configuration asks for. The
// caller holds the mock's lock when running it.
func (s *simulator) drift(kind simKind) func() {
	m, w, first := s.mock, s.world, s.rng.IntN(2) == 0
	return func() {
		switch kind {
		case simProject:
			m.project.Name = "Drift"
		case simPublic:
			if first {
				m.public.Publish = []string{"drift"}
			} else {
				m.public.Subscribe = []string{"drift"}
			}
		case simLimits:
			if first {
				m.limits.Token = new(int64(77))
			} else {
				m.limits.Remote = new(int64(77))
			}
		case simBilling:
			m.billing.BillingContact = new("drift@example.com")
		case simProjectToken, simOrgToken:
			token := m.tokens[w.tokenID(kind)]
			token.Name = "drift"
			m.tokens[token.ID] = token
		case simStream:
			key := m.streamKeys[w.streamID()]
			if first {
				key.Label = "drift"
			} else {
				key.ExpiresAt = new("2029-01-01T00:00:00Z")
			}
			m.streamKeys[key.ID] = key
		case simAuth:
			if first {
				m.auth.TimeoutMs = new(int64(7777))
			} else {
				m.auth.Origin = new("https://drift.example.com")
			}
		case simHook:
			if first {
				m.hook.Enabled = !w.hookEnabled
			} else {
				m.hook.Origin = "https://drift.example.com"
			}
		case simKey:
			key := m.keys[w.keyID()]
			if first {
				key.Label = "drift"
			} else {
				key.Enabled = !w.keyEnabled
			}
			m.keys[key.ID] = key
		case simTransform:
			transform := m.transforms[simID+"/t"]
			transform.Prefix = "drift"
			transform.Refusal = &client.TransformRefusal{Reason: "capacity", Since: createdAt}
			m.revision++
			transform.Revision = strconv.Itoa(m.revision)
			m.transforms[simID+"/t"] = transform
		case simRule:
			rule := m.rules["r"]
			if first {
				rule.Enabled = !w.ruleEnabled
				rule.Name = "Drift"
			} else if s.rng.IntN(2) == 0 {
				rule.Transcribe = !w.transcribe
			} else if s.rng.IntN(2) == 0 {
				rule.Description = "Drift"
			} else {
				rule.RetentionDays = new(int64(90))
			}
			m.rules["r"] = rule
		}
	}
}

// lose deletes a resource out of band. The caller holds the mock's lock.
func (s *simulator) lose(kind simKind) {
	switch kind {
	case simProject:
		s.mock.project = client.Project{}
	case simPublic:
		s.mock.public = client.PublicAccessResponse{Publish: []string{}, Subscribe: []string{}}
	case simLimits:
		s.mock.limits = client.SessionLimits{}
	case simAuth:
		s.mock.auth = client.AuthEndpoint{}
	case simKey:
		clear(s.mock.keys)
	case simStream:
		clear(s.mock.streamKeys)
	case simProjectToken, simOrgToken:
		for id, token := range s.mock.tokens {
			if (token.Project != nil) == (kind == simProjectToken) {
				delete(s.mock.tokens, id)
			}
		}
	case simTransform:
		clear(s.mock.transforms)
	case simRule:
		clear(s.mock.rules)
	case simHook:
		s.mock.hook = client.Webhook{}
	}
}

// ensure brings the given resources in or out of the configuration.
func (s *simulator) ensure(name string, on bool, kinds ...simKind) {
	actions := s.settle()
	for _, kind := range kinds {
		switch {
		case s.world.on[kind] == on:
		case on:
			s.world.on[kind], actions[kind] = true, plancheck.ResourceActionCreate
			s.created(kind)
		default:
			s.world.on[kind], actions[kind] = false, plancheck.ResourceActionDestroy
		}
	}
	s.converge(name, s.world, actions, nil)
}

// refuse plans or applies next and requires the given error.
func (s *simulator) refuse(name string, next simWorld, want string, before func(), checks ...plancheck.PlanCheck) {
	s.step(name, resource.TestStep{
		Config: next.render(s.endpoint), PreConfig: before,
		ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: checks},
		ExpectError:      regexp.MustCompile("(?s)" + strings.ReplaceAll(want, " ", `\s+`)),
	})
}

// unchanged requires the last step to have left state matching w exactly.
func (s *simulator) unchanged(name string, w simWorld, before func() error) {
	empty := []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}
	s.step(name, resource.TestStep{
		Config: w.render(s.endpoint), PlanOnly: true,
		PreConfig: func() {
			if err := errors.Join(before(), s.checkServer(w)); err != nil {
				s.mock.t.Fatal(err)
			}
		},
		ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: empty, PostApplyPostRefresh: empty},
	})
}

// failRotation changes metadata and rotates in one apply whose rotation fails.
// The metadata must stick, and the rotation must stay pending.
func (s *simulator) failRotation(kind simKind) {
	s.ensure("prepare failed rotation", true, kind)
	e := s.world.endpoint(kind)
	e.url = pickOther(s, simURLs, e.url)
	partial := s.world
	s.rotate(kind)

	// The API echoes the token, which must not reach the diagnostic.
	status := pick(s, []int{400, 403, 501})
	reply, want := failure(status, "refused", "rotation refused for "+simToken), `rotation refused for \[REDACTED\]`
	if s.rng.IntN(4) == 0 {
		reply, want = jsonReply(200, client.RotatedSecret{}), "omitted the new signing secret"
	}
	route := s.world.rotateRoute(kind)
	update := plancheck.ExpectResourceAction(kind.addr(), plancheck.ResourceActionUpdate)
	s.refuse(fmt.Sprintf("fail %s rotation with %d", simTypes[kind], reply.status), s.world, want, func() {
		s.mock.inject(route, reply)
	}, update)
	s.unchanged("keep metadata and prior version", partial, func() error { return nil })
	actions := map[simKind]plancheck.ResourceActionType{kind: plancheck.ResourceActionUpdate}
	s.converge("retry rotation", s.world, actions, nil)
}

// missSecret commits a creation but loses its one-time secret. Check cleanup
// before the retry can overwrite a leaked singleton or reuse its ID.
func (s *simulator) missSecret(kind simKind) {
	s.ensure("prepare lost secret", false, kind)
	before := s.world
	field := "secret"
	want := map[simKind]string{
		simAuth:         "omitted the one-time auth endpoint secret",
		simHook:         "omitted the one-time webhook secret",
		simStream:       "omitted the stream key's secret or passphrase",
		simProjectToken: "omitted the one-time token secret",
		simOrgToken:     "omitted the one-time token secret",
		simKey:          "returned an empty private key",
	}
	if kind == simKey {
		s.world.simSigningKey, s.world.keyEnabled = simClientKey, false
		field = "privateKey"
	}
	s.world.on[kind] = true
	s.created(kind) // IDs are consumed even when the secret is lost.
	lost := s.world
	var calls int
	create := plancheck.ExpectResourceAction(kind.addr(), plancheck.ResourceActionCreate)
	s.refuse("lose the secret of a new "+simTypes[kind], lost, want[kind], func() {
		calls = len(s.mock.requests())
		s.mock.inject(lost.createRoute(kind), mockReply{emptySecret: field})
	}, create)
	s.created(kind)
	s.converge("retry creation", s.world, map[simKind]plancheck.ResourceActionType{kind: plancheck.ResourceActionCreate}, func() {
		if err := s.checkServer(before); err != nil {
			s.mock.t.Fatal(err)
		}
		if !slices.Contains(s.mock.routes()[calls:], "DELETE "+lost.itemPath(kind)) {
			s.mock.t.Fatalf("missing cleanup of %s", lost.itemPath(kind))
		}
	})
}

func (s *simulator) useKey(key simSigningKey) {
	s.ensure("prepare key", true, simKey)
	if s.world.simSigningKey != key {
		s.world.simSigningKey = key
		s.created(simKey)
		s.converge("switch key", s.world, map[simKind]plancheck.ResourceActionType{simKey: plancheck.ResourceActionReplace}, nil)
	}
}

// respell writes the same values differently, which must not touch the API.
func (s *simulator) respell() {
	s.useKey(simClientKey)
	expiring := []simKind{simStream, simProjectToken, simOrgToken}
	s.ensure("prepare spellings", true, expiring...)
	actions := s.settle()
	for _, kind := range expiring {
		if !simSameExpiry(s.world.expiry[kind], simExpiries[1]) {
			s.world.expiry[kind] = simExpiries[1]
			s.created(kind)
			actions[kind] = plancheck.ResourceActionReplace
		}
	}
	s.converge("set expiries", s.world, actions, nil)
	s.world.respelled = true
	for _, kind := range expiring {
		s.world.expiry[kind] = pickOther(s, simExpiries[1:3], s.world.expiry[kind])
	}
	s.checkRespelling("scope and expiry")

	// Removing the grant really does replace the key and its private material.
	s.useKey(simSigningKey{algorithm: "ES256", custody: "client"})
	s.useKey(simSigningKey{})
	s.world.encoding = pickOther(s, []int{0, 1, 2}, s.world.encoding)
	s.checkRespelling("public key")
}

func (s *simulator) checkRespelling(name string) {
	var calls int
	s.unchanged("respell "+name, s.world, func() error { calls = len(s.mock.requests()); return nil })
	s.unchanged("respelled without writing", s.world, func() error { return s.checkReadOnly(calls) })
}

// drainRule requires the disable, both delete batches, and only then removal.
func (s *simulator) drainRule() {
	s.ensure("prepare drain", true, simRule)
	s.world.force, s.world.ruleEnabled = true, true
	s.converge("enable force destroy", s.world, nil, nil)
	const drain = "DELETE " + simPath + "/recordings?rule=r"
	rule := s.world.itemPath(simRule)
	var calls int
	s.world.on[simRule] = false
	s.converge("drain recordings", s.world, map[simKind]plancheck.ResourceActionType{simRule: plancheck.ResourceActionDestroy}, func() {
		calls = len(s.mock.requests())
		s.mock.inject(drain,
			jsonReply(202, client.DeletingRecordings{Status: "deleting", Pending: 2, More: new(true)}),
			jsonReply(202, client.DeletingRecordings{Status: "deleting", Pending: 1, More: new(false)}))
	})
	s.unchanged("drained before removal", s.world, func() error {
		var writes []string
		for _, call := range s.mock.requests()[calls:] {
			if call.route == "PATCH "+rule {
				var patch struct{ Enabled *bool }
				if json.Unmarshal([]byte(call.body), &patch) != nil || patch.Enabled == nil || *patch.Enabled {
					return fmt.Errorf("expected to disable rule before drain, got %s", call.body)
				}
			}
			if !strings.HasPrefix(call.route, "GET ") {
				writes = append(writes, call.route)
			}
		}
		if want := []string{"PATCH " + rule, drain, drain, "DELETE " + rule}; !slices.Equal(writes, want) {
			return fmt.Errorf("drain writes = %v, want %v", writes, want)
		}
		return nil
	})
}

// readopt forgets resources, then imports them with their configuration.
func (s *simulator) readopt(kinds []simKind, key simSigningKey) {
	if slices.Contains(kinds, simKey) {
		s.useKey(key)
	}
	s.ensure("prepare adoption", true, kinds...)
	kept := s.world
	forgotten, adopted := kept, kept
	for _, kind := range kinds {
		forgotten.on[kind], forgotten.forget[kind], adopted.adopt[kind] = false, true, true
		switch kind {
		case simAuth, simHook:
			// Importing cannot recover a secret, but a version rotates it.
			e := adopted.endpoint(kind)
			e.secret = e.version != 0
		case simKey:
			adopted.privateKey = ""
		case simStream:
			adopted.streamSecret = false
		case simProjectToken, simOrgToken:
			adopted.apiTokens[kind].secret = false
		}
	}
	var calls int
	s.step(fmt.Sprintf("forget %v", kinds), resource.TestStep{
		Config:    forgotten.render(s.endpoint),
		PreConfig: func() { calls = len(s.mock.requests()) },
		Check: func(state *terraform.State) error {
			return errors.Join(s.checkServer(kept), s.checkState(forgotten, state), s.checkReadOnly(calls))
		},
	})
	s.converge(fmt.Sprintf("adopt %v", kinds), adopted, nil, nil)
	step := &s.steps[len(s.steps)-1]
	step.ConfigPlanChecks.PreApply = []plancheck.PlanCheck{adoptsInPlace{}}
	s.world.adopt = [simKinds]bool{}
}

type adoptsInPlace struct{}

func (adoptsInPlace) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	for _, change := range req.Plan.ResourceChanges {
		if a := change.Change.Actions; !a.NoOp() && !a.Update() {
			resp.Error = errors.Join(resp.Error, fmt.Errorf("adopting %s plans %v", change.Address, a))
		}
	}
}

// refuseForceDestroy checks that planning never widens a pending deletion.
func (s *simulator) refuseForceDestroy() {
	s.ensure("prepare replacement", true, simRule)
	next := s.world
	next.force = !next.force
	next.rulePrefix = pickOther(s, []string{"", "live", "live/a"}, next.rulePrefix)
	s.refusePlan("change force_destroy during replacement", next, "Cannot change force_destroy during replacement")
}

// refuseZeroOverlap checks that zero overlap always comes with a rotation.
func (s *simulator) refuseZeroOverlap() {
	kinds := []simKind{simAuth, simHook}
	s.ensure("prepare versions", true, kinds...)
	for _, kind := range kinds {
		s.rotate(kind)
		s.world.endpoint(kind).overlap = 60
	}
	s.converge("rotate both", s.world, nil, nil)
	for _, kind := range kinds {
		next := s.world
		next.endpoint(kind).overlap = 0
		s.refusePlan("zero overlap without rotation on "+simTypes[kind], next, "Zero overlap requires a rotation")
	}
	s.ensure("prepare creation", false, kinds...)
	for _, kind := range kinds {
		next := s.world
		next.on[kind], next.endpoint(kind).overlap = true, 0
		s.refusePlan("zero overlap on creation of "+simTypes[kind], next, "Zero overlap is unsafe on creation")
	}
}

func (s *simulator) refusePlan(name string, next simWorld, want string) {
	var calls int
	s.refuse(name, next, want, func() { calls = len(s.mock.requests()) })
	s.unchanged("refused without writing", s.world, func() error { return s.checkReadOnly(calls) })
}

// Exercise both directions of the nested patch on every seed. Refresh must
// pick up the external revision and ignore the worker refusal before retry.
func (s *simulator) changeTransform() {
	s.ensure("prepare captions", true, simTransform)
	for range 2 {
		actions := s.settle()
		actions[simTransform] = s.update(simTransform)
		drift := s.drift(simTransform)
		route := s.world.updateRoute(simTransform)
		s.converge("edit captions after drift and lose the PATCH response", s.world, actions, func() {
			s.mock.mu.Lock()
			defer s.mock.mu.Unlock()
			drift()
			s.mock.faults[route] = []mockReply{{truncate: true}}
		})
	}
}

// wipe deletes the project and everything in it out of band.
func (s *simulator) wipe() {
	actions := s.settle()
	for kind := range actions {
		if !kind.orgScoped() {
			actions[kind] = plancheck.ResourceActionCreate
		}
	}
	// These singletons read as empty and are updated only if configured.
	w := s.world
	if delete(actions, simPublic); w.on[simPublic] && len(w.publish)+len(w.subscribe) != 0 {
		actions[simPublic] = plancheck.ResourceActionUpdate
	}
	if delete(actions, simLimits); w.on[simLimits] && w.token+w.remote != 0 {
		actions[simLimits] = plancheck.ResourceActionUpdate
	}
	s.created(simAuth, simHook, simKey, simStream, simProjectToken)
	s.converge("lose the whole project", s.world, actions, func() {
		s.mock.mu.Lock()
		defer s.mock.mu.Unlock()
		for kind := range simKinds {
			if !kind.orgScoped() {
				s.lose(kind)
			}
		}
	})
}

func (s *simulator) recreate() {
	s.ensure("prepare destroy", true)
	s.step("destroy", resource.TestStep{Config: s.world.render(s.endpoint), Destroy: true})
	s.created(simAuth, simHook, simKey, simStream, simProjectToken, simOrgToken)
	actions := map[simKind]plancheck.ResourceActionType{}
	for kind := range simKinds {
		if s.world.on[kind] {
			actions[kind] = plancheck.ResourceActionCreate
		}
	}
	s.converge("recreate", s.world, actions, func() {
		if err := s.mock.checkEmpty(); err != nil {
			s.mock.t.Fatal(err)
		}
	})
}

func (s *simulator) checkReadOnly(since int) error {
	for _, call := range s.mock.requests()[since:] {
		if !strings.HasPrefix(call.route, "GET ") {
			return fmt.Errorf("unexpected write %s", call.route)
		}
	}
	return nil
}

// checkServer compares everything the API holds with the model.
func (s *simulator) checkServer(w simWorld) error {
	m := s.mock
	m.mu.Lock()
	defer m.mu.Unlock()
	var errs []error
	expect := func(name string, got, want any) {
		// JSON follows pointers and treats equal values alike.
		g, errG := json.Marshal(got)
		x, errX := json.Marshal(want)
		if err := errors.Join(errG, errX); err != nil || !bytes.Equal(g, x) {
			errs = append(errs, err, fmt.Errorf("API %s = %s, want %s", name, g, x))
		}
	}
	checkExpiry := func(kind simKind, got *string) {
		want := w.expiry[kind]
		if got == nil && want != "" || got != nil && (want == "" || !simSameExpiry(*got, want)) {
			errs = append(errs, fmt.Errorf("API %s expiry does not match %q", kind.addr(), want))
		}
	}
	sorted := func(on bool, values []string) []string {
		out := []string{}
		if on {
			out = append(out, values...)
		}
		slices.Sort(out)
		return out
	}
	optional := func(set bool, value int64) *int64 {
		if !set {
			return nil
		}
		return &value
	}
	count := func(on bool) int {
		if on {
			return 1
		}
		return 0
	}

	expect("project", []string{m.project.ID, m.project.Name}, []string{simID, w.name})
	expect("publish", sorted(true, m.public.Publish), sorted(w.on[simPublic], w.publish))
	expect("subscribe", sorted(true, m.public.Subscribe), sorted(w.on[simPublic], w.subscribe))
	expect("limits", m.limits, client.SessionLimits{Token: optional(w.on[simLimits] && w.token != 0, w.token), Remote: optional(w.on[simLimits] && w.remote != 0, w.remote)})

	contact := (*string)(nil)
	if w.on[simBilling] && w.contact != "" {
		contact = &w.contact
	}
	expect("billing contact", m.billing.BillingContact, contact)
	expect("number of API tokens", len(m.tokens), count(w.on[simProjectToken])+count(w.on[simOrgToken]))
	for _, kind := range []simKind{simProjectToken, simOrgToken} {
		if w.on[kind] {
			token := m.tokens[w.tokenID(kind)]
			var project *string
			if kind == simProjectToken {
				project = new(simID)
			}
			expect(kind.addr(), []any{token.Name, token.Org, token.Project, token.Permissions}, []any{"automation", simOrg, project, w.permissions(kind)})
			checkExpiry(kind, token.ExpiresAt)
		}
	}

	expect("number of stream keys", len(m.streamKeys), count(w.on[simStream]))
	if key := m.streamKeys[w.streamID()]; w.on[simStream] {
		expect("stream key", []any{key.Path, key.Label}, []any{w.streamPath, w.streamLabel})
		checkExpiry(simStream, key.ExpiresAt)
	}

	if auth := m.auth; w.on[simAuth] {
		timeout := w.timeout
		if timeout == 0 {
			timeout = authEndpointDefaultTimeoutMs
		}
		expect("auth endpoint", []any{auth.Origin, auth.TimeoutMs}, []any{mockOrigin(w.auth.url), timeout})
	} else {
		expect("auth endpoint", auth, client.AuthEndpoint{})
	}

	expect("number of keys", len(m.keys), count(w.on[simKey]))
	if key := m.keys[w.keyID()]; w.on[simKey] {
		expect("key", []any{key.Label, key.Enabled}, []any{w.label, w.keyEnabled})
		if w.algorithm != "" {
			expect("key algorithm", key.Algorithm, w.algorithm)
			expect("key custody", key.CanSign, w.custody == "api")
			var jwk struct{ Scope map[string]any }
			if err := json.Unmarshal(key.PublicKey, &jwk); err != nil {
				errs = append(errs, err)
			}
			var scope map[string]any
			if w.scoped {
				scope = map[string]any{"root": simID, "put": []string{"live/**"}, "get": []string{"**"}}
			}
			expect("key scope", jwk.Scope, scope)
		} else {
			var got, want map[string]any
			if err := errors.Join(json.Unmarshal(key.PublicKey, &got), json.Unmarshal([]byte(simJWK(w.material, 0)), &want)); err != nil {
				errs = append(errs, err)
			}
			expect("public key", got, want)
		}
	}

	expect("number of transforms", len(m.transforms), count(w.on[simTransform]))
	if tr := m.transforms[simID+"/t"]; w.on[simTransform] {
		var language *string
		if w.language != "" {
			language = &w.language
		}
		expect("transform", []any{tr.Prefix, tr.Enabled, tr.Config.Language, sorted(true, tr.Config.Keyterms), sorted(true, tr.Config.DubTargets)},
			[]any{w.transformPrefix, w.transformEnabled, language, sorted(true, w.keyterms), sorted(true, w.dubTargets)})
	}

	expect("number of rules", len(m.rules), count(w.on[simRule]))
	if rule := m.rules["r"]; w.on[simRule] {
		retention := new(int64(7))
		if w.retention != 0 {
			retention = &w.retention
		}
		expect("rule", []any{rule.Prefix, rule.Name, rule.Description, rule.Format, rule.RetentionDays, rule.Transcribe, rule.Enabled},
			[]any{w.rulePrefix, w.ruleName, w.ruleDescription, "archive", retention, w.transcribe, w.ruleEnabled})
	}

	if hook := m.hook; w.on[simHook] {
		expect("webhook", []any{hook.Origin, sorted(true, hook.Events), hook.Enabled}, []any{mockOrigin(w.hook.url), sorted(true, w.events), w.hookEnabled})
	} else {
		expect("webhook", hook.ID, "")
	}
	return errors.Join(errs...)
}

// checkState compares what users read from state with the model and the API.
func (s *simulator) checkState(w simWorld, state *terraform.State) error {
	s.mock.mu.Lock()
	defer s.mock.mu.Unlock()
	var errs []error
	managed := state.RootModule().Resources
	attributes := func(kind simKind) map[string]string {
		if r, ok := managed[kind.addr()]; ok && r.Primary != nil {
			return r.Primary.Attributes
		}
		return nil
	}
	// An empty want means null, which state omits.
	expect := func(kind simKind, name, want string) {
		if got, ok := attributes(kind)[name]; got != want || ok != (want != "") {
			errs = append(errs, fmt.Errorf("state %s.%s = %q, want %q", kind.addr(), name, got, want))
		}
	}
	version := func(v int) string {
		if v == 0 {
			return ""
		}
		return fmt.Sprint("v", v)
	}
	for kind := range simKinds {
		if (attributes(kind) != nil) != w.on[kind] {
			errs = append(errs, fmt.Errorf("%s in state = %t, want %t", kind.addr(), !w.on[kind], w.on[kind]))
		}
		if !w.on[kind] {
			continue
		}
		if kind == simStream || kind == simProjectToken || kind == simOrgToken {
			got, ok := attributes(kind)["expires_at"]
			if ok != (w.expiry[kind] != "") || !simSameExpiry(got, w.expiry[kind]) {
				errs = append(errs, fmt.Errorf("state %s.expires_at = %q, want %q", kind.addr(), got, w.expiry[kind]))
			}
		}
		switch kind {
		case simTransform:
			expect(kind, "id", "t")
			expect(kind, "kind", "transcribe")
			expect(kind, "enabled", strconv.FormatBool(w.transformEnabled))
			expect(kind, "transcribe.language", w.language)
			expect(kind, "transcribe.keyterms.#", strconv.Itoa(len(w.keyterms)))
			expect(kind, "transcribe.dub_targets.#", strconv.Itoa(len(w.dubTargets)))
		case simAuth, simHook:
			e, secret, expires := w.endpoint(kind), "", s.mock.auth.PreviousSecretExpiresAt
			if e.secret {
				secret = s.mock.secrets[strings.TrimPrefix(simTypes[kind], "kixel_")]
			}
			if kind == simHook {
				expires = s.mock.hook.PreviousSecretExpiresAt
			}
			expect(kind, "secret", secret)
			expect(kind, "url", e.url)
			expect(kind, "secret_rotation_version", version(e.version))
			if expires == nil {
				expires = new("")
			}
			expect(kind, "previous_secret_expires_at", *expires)
		case simKey:
			keyType := "asymmetric"
			if w.algorithm == "HS256" {
				keyType = "symmetric"
			}
			expect(kind, "key_type", keyType)
			expect(kind, "custody", w.custody)
			expect(kind, "private_key", w.privateKey)
		case simStream:
			secret, passphrase := "", ""
			if w.streamSecret {
				secret, passphrase = fmt.Sprintf("%smks_p1_%d", simIssued, w.streams), fmt.Sprintf("%spassphrase-%d", simIssued, w.streams)
			}
			expect(kind, "secret", secret)
			expect(kind, "passphrase", passphrase)
		case simProjectToken, simOrgToken:
			secret := ""
			if w.apiTokens[kind].secret {
				secret = "kixel_" + simIssued + w.tokenID(kind)
			}
			expect(kind, "id", w.tokenID(kind))
			expect(kind, "token", secret)
		}
	}
	return errors.Join(errs...)
}

// simServer inspects provider diagnostics for leaked secrets.
type simServer struct {
	tfprotov6.ProviderServer
	t *testing.T
}

func (s *simServer) check(diags []*tfprotov6.Diagnostic) {
	for _, d := range diags {
		for _, secret := range []string{simToken, simURLSecret, simIssued} {
			if strings.Contains(d.Summary+d.Detail, secret) {
				s.t.Errorf("diagnostic leaks %s: %s: %s", secret, d.Summary, d.Detail)
			}
		}
	}
}

func (s *simServer) ConfigureProvider(ctx context.Context, req *tfprotov6.ConfigureProviderRequest) (*tfprotov6.ConfigureProviderResponse, error) {
	resp, err := s.ProviderServer.ConfigureProvider(ctx, req)
	if resp != nil {
		s.check(resp.Diagnostics)
	}
	return resp, err
}

func (s *simServer) ValidateResourceConfig(ctx context.Context, req *tfprotov6.ValidateResourceConfigRequest) (*tfprotov6.ValidateResourceConfigResponse, error) {
	resp, err := s.ProviderServer.ValidateResourceConfig(ctx, req)
	if resp != nil {
		s.check(resp.Diagnostics)
	}
	return resp, err
}

func (s *simServer) PlanResourceChange(ctx context.Context, req *tfprotov6.PlanResourceChangeRequest) (*tfprotov6.PlanResourceChangeResponse, error) {
	resp, err := s.ProviderServer.PlanResourceChange(ctx, req)
	if resp != nil {
		s.check(resp.Diagnostics)
	}
	return resp, err
}

func (s *simServer) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	resp, err := s.ProviderServer.ApplyResourceChange(ctx, req)
	if resp != nil {
		s.check(resp.Diagnostics)
	}
	return resp, err
}

func (s *simServer) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	resp, err := s.ProviderServer.ReadResource(ctx, req)
	if resp != nil {
		s.check(resp.Diagnostics)
	}
	return resp, err
}

func (s *simServer) ImportResourceState(ctx context.Context, req *tfprotov6.ImportResourceStateRequest) (*tfprotov6.ImportResourceStateResponse, error) {
	resp, err := s.ProviderServer.ImportResourceState(ctx, req)
	if resp != nil {
		s.check(resp.Diagnostics)
	}
	return resp, err
}
