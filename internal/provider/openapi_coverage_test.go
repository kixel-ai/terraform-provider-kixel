package provider

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Every /v1 operation belongs in exactly one of these maps, so an operation
// that arrives with a spec sync fails TestOpenAPICoverage until it is classified.

// implementedRoutes maps operations the provider calls to the resource or data
// source that calls them. mockV1 rejects calls to operations missing here.
var implementedRoutes = map[string]string{
	"POST /v1/projects":         "kixel_project",
	"GET /v1/projects/{pid}":    "kixel_project, data.kixel_project",
	"PATCH /v1/projects/{pid}":  "kixel_project",
	"DELETE /v1/projects/{pid}": "kixel_project",

	"GET /v1/projects/{pid}/public-access": "kixel_public_access",
	"PUT /v1/projects/{pid}/public-access": "kixel_public_access",
	"GET /v1/projects/{pid}/limits":        "kixel_session_limits",
	"PATCH /v1/projects/{pid}/limits":      "kixel_session_limits",

	"GET /v1/projects/{pid}/auth/endpoint":         "kixel_auth_endpoint",
	"PUT /v1/projects/{pid}/auth/endpoint":         "kixel_auth_endpoint",
	"DELETE /v1/projects/{pid}/auth/endpoint":      "kixel_auth_endpoint",
	"POST /v1/projects/{pid}/auth/endpoint/rotate": "kixel_auth_endpoint",

	"POST /v1/projects/{pid}/keys":              "kixel_signing_key",
	"POST /v1/projects/{pid}/keys/import":       "kixel_signing_key",
	"GET /v1/projects/{pid}/keys/{id}":          "kixel_signing_key",
	"PATCH /v1/projects/{pid}/keys/{id}":        "kixel_signing_key",
	"DELETE /v1/projects/{pid}/keys/{id}":       "kixel_signing_key",
	"POST /v1/projects/{pid}/keys/{id}/private": "kixel_signing_key",

	"POST /v1/projects/{pid}/buckets":                 "kixel_bucket",
	"GET /v1/projects/{pid}/buckets/{id}":             "kixel_bucket",
	"PATCH /v1/projects/{pid}/buckets/{id}":           "kixel_bucket",
	"DELETE /v1/projects/{pid}/buckets/{id}":          "kixel_bucket",
	"PUT /v1/projects/{pid}/buckets/{id}/credentials": "kixel_bucket",

	"POST /v1/projects/{pid}/recording/rules":        "kixel_recording_rule",
	"GET /v1/projects/{pid}/recording/rules/{id}":    "kixel_recording_rule",
	"PATCH /v1/projects/{pid}/recording/rules/{id}":  "kixel_recording_rule",
	"DELETE /v1/projects/{pid}/recording/rules/{id}": "kixel_recording_rule",
	"DELETE /v1/projects/{pid}/recordings":           "kixel_recording_rule", // force_destroy

	"POST /v1/projects/{pid}/webhooks":             "kixel_webhook",
	"GET /v1/projects/{pid}/webhooks/{id}":         "kixel_webhook",
	"PATCH /v1/projects/{pid}/webhooks/{id}":       "kixel_webhook",
	"DELETE /v1/projects/{pid}/webhooks/{id}":      "kixel_webhook",
	"POST /v1/projects/{pid}/webhooks/{id}/rotate": "kixel_webhook",

	"POST /v1/projects/{pid}/stream-keys":        "kixel_stream_key",
	"GET /v1/projects/{pid}/stream-keys/{id}":    "kixel_stream_key",
	"DELETE /v1/projects/{pid}/stream-keys/{id}": "kixel_stream_key",

	"GET /v1/orgs/{oid}/billing/settings":   "kixel_org_billing_settings",
	"PATCH /v1/orgs/{oid}/billing/settings": "kixel_org_billing_settings",
}

const tokensQuest = "/quest/m1/api-token-resources.md"

// plannedRoutes maps operations to the active quest that will implement them.
// Finishing a quest deletes its file, which forces its routes out of this map.
var plannedRoutes = map[string]string{
	"GET /v1/orgs/{oid}":                    tokensQuest, // data.kixel_org
	"POST /v1/orgs/{oid}/tokens":            tokensQuest,
	"GET /v1/orgs/{oid}/tokens/{id}":        tokensQuest,
	"DELETE /v1/orgs/{oid}/tokens/{id}":     tokensQuest,
	"POST /v1/projects/{pid}/tokens":        tokensQuest,
	"GET /v1/projects/{pid}/tokens/{id}":    tokensQuest,
	"DELETE /v1/projects/{pid}/tokens/{id}": tokensQuest,
}

const (
	orgLifecycle    = "creating an org needs an Account token, while provider tokens are pinned to one org"
	orgMembers      = "members join only by accepting an invitation, so /v1 cannot create a membership declaratively"
	pipelinesSpike  = "moq-dev/moq.pro quest/m2/pipelines-spike.md must settle the /v1 pipeline route shape first"
	listing         = "listing: resources read by ID and never enumerate"
	personalAccount = "a person's own account and credentials, not org or project topology"
	interactiveAuth = "interactive OAuth, device, or session flow"
	invitation      = "interactive email invitation flow"
	payment         = "payment methods stay in the browser"
	runtimeUsage    = "runtime usage or activity, not configuration"
	mediaToken      = "short-lived media token operation at runtime"
	recordingAssets = "browsing or deleting recording assets"
	diagnosticCall  = "on-demand diagnostic or test call"
)

// deferredRoutes maps static surfaces the provider should own to what /v1 has
// to settle first.
var deferredRoutes = map[string]string{
	"POST /v1/orgs":         orgLifecycle,
	"PATCH /v1/orgs/{oid}":  orgLifecycle,
	"DELETE /v1/orgs/{oid}": orgLifecycle,

	"GET /v1/orgs/{oid}/members/{accountId}":    orgMembers,
	"PATCH /v1/orgs/{oid}/members/{accountId}":  orgMembers,
	"DELETE /v1/orgs/{oid}/members/{accountId}": orgMembers,

	"GET /v1/projects/{pid}/transcribe/rules":         pipelinesSpike,
	"POST /v1/projects/{pid}/transcribe/rules":        pipelinesSpike,
	"GET /v1/projects/{pid}/transcribe/rules/{id}":    pipelinesSpike,
	"PATCH /v1/projects/{pid}/transcribe/rules/{id}":  pipelinesSpike,
	"DELETE /v1/projects/{pid}/transcribe/rules/{id}": pipelinesSpike,
}

// nonGoalRoutes maps operations Terraform should never own to the reason.
var nonGoalRoutes = map[string]string{
	"GET /v1/orgs":                           listing,
	"GET /v1/orgs/{oid}/members":             listing,
	"GET /v1/orgs/{oid}/tokens":              listing,
	"GET /v1/projects":                       listing, // the acceptance sweeper calls it
	"GET /v1/projects/{pid}/buckets":         listing,
	"GET /v1/projects/{pid}/keys":            listing,
	"GET /v1/projects/{pid}/recording/rules": listing,
	"GET /v1/projects/{pid}/stream-keys":     listing,
	"GET /v1/projects/{pid}/tokens":          listing,
	"GET /v1/projects/{pid}/webhooks":        listing,

	"GET /v1/account":                    personalAccount,
	"PATCH /v1/account":                  personalAccount,
	"DELETE /v1/account":                 personalAccount,
	"GET /v1/account/deletion-preview":   personalAccount,
	"GET /v1/account/export":             personalAccount,
	"GET /v1/identity":                   personalAccount,
	"DELETE /v1/security":                personalAccount,
	"GET /v1/security/tokens":            personalAccount,
	"POST /v1/security/tokens":           personalAccount,
	"GET /v1/security/tokens/current":    personalAccount,
	"DELETE /v1/security/tokens/current": personalAccount,
	"GET /v1/security/tokens/{id}":       personalAccount,
	"DELETE /v1/security/tokens/{id}":    personalAccount,

	"GET /v1/account/authorize":            interactiveAuth,
	"POST /v1/account/authorize":           interactiveAuth,
	"POST /v1/account/authorize/refuse":    interactiveAuth,
	"GET /v1/account/device":               interactiveAuth,
	"POST /v1/account/device/approve":      interactiveAuth,
	"POST /v1/account/device/deny":         interactiveAuth,
	"DELETE /v1/security/sessions/current": interactiveAuth,

	"POST /v1/invites/accept":            invitation,
	"GET /v1/orgs/{oid}/invites":         invitation,
	"POST /v1/orgs/{oid}/invites":        invitation,
	"GET /v1/orgs/{oid}/invites/{id}":    invitation,
	"DELETE /v1/orgs/{oid}/invites/{id}": invitation,

	"POST /v1/orgs/{oid}/billing/portal":      payment,
	"DELETE /v1/orgs/{oid}/payment-method":    payment,
	"POST /v1/orgs/{oid}/payment-method/link": payment,

	"GET /v1/orgs/{oid}/billing":           runtimeUsage,
	"GET /v1/orgs/{oid}/billing/log/token": runtimeUsage,
	"GET /v1/orgs/{oid}/members/changes":   runtimeUsage,
	"GET /v1/orgs/{oid}/usage":             runtimeUsage,
	"GET /v1/pricing":                      runtimeUsage,
	"GET /v1/projects/{pid}/log/token":     runtimeUsage,
	"GET /v1/projects/{pid}/usage":         runtimeUsage,

	"POST /v1/projects/{pid}/keys/{id}/token":      mediaToken,
	"GET /v1/projects/{pid}/preview/token":         mediaToken,
	"GET /v1/projects/{pid}/media-tokens/revoked":  mediaToken,
	"POST /v1/projects/{pid}/media-tokens/revoked": mediaToken,

	"GET /v1/projects/{pid}/recordings":                     recordingAssets,
	"GET /v1/projects/{pid}/recordings/search":              recordingAssets,
	"GET /v1/projects/{pid}/recordings/summary":             recordingAssets,
	"GET /v1/projects/{pid}/recordings/{id}":                recordingAssets,
	"DELETE /v1/projects/{pid}/recordings/{id}":             recordingAssets,
	"GET /v1/projects/{pid}/recordings/{id}/play":           recordingAssets,
	"GET /v1/projects/{pid}/recordings/{id}/transcript":     recordingAssets,
	"GET /v1/projects/{pid}/recordings/{id}/transcript.vtt": recordingAssets,

	"GET /v1/projects/{pid}/auth/check":               diagnosticCall,
	"POST /v1/projects/{pid}/auth/endpoint/test":      diagnosticCall,
	"GET /v1/projects/{pid}/webhooks/{id}/deliveries": diagnosticCall,
	"POST /v1/projects/{pid}/webhooks/{id}/test":      diagnosticCall,

	"POST /v1/projects/{pid}/keys/{id}/rotate":        "rotates only the managed Dashboard previews key; other keys answer 409",
	"POST /v1/projects/{pid}/stream-keys/{id}/reveal": "audited secret reveal: plans and refreshes stay read-only",
}

func TestOpenAPICoverage(t *testing.T) {
	// The maps classify the committed production snapshot, not the staging spec.
	if os.Getenv("KIXEL_SKIP_OPENAPI_COVERAGE") == "1" {
		t.Skip("KIXEL_SKIP_OPENAPI_COVERAGE=1")
	}
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec []string
	for path, item := range doc.Paths.Map() {
		for method := range item.Operations() {
			spec = append(spec, method+" "+path)
		}
	}
	for _, problem := range coverageProblems(spec, implementedRoutes, plannedRoutes, deferredRoutes, nonGoalRoutes) {
		t.Error(problem)
	}

	used := map[string]bool{}
	for _, names := range implementedRoutes {
		for name := range strings.SplitSeq(names, ", ") {
			used[name] = true
		}
	}
	p := New("test")()
	registered := map[string]bool{}
	for _, newResource := range p.Resources(t.Context()) {
		var meta resource.MetadataResponse
		newResource().Metadata(t.Context(), resource.MetadataRequest{ProviderTypeName: "kixel"}, &meta)
		registered[meta.TypeName] = true
	}
	for _, newDataSource := range p.DataSources(t.Context()) {
		var meta datasource.MetadataResponse
		newDataSource().Metadata(t.Context(), datasource.MetadataRequest{ProviderTypeName: "kixel"}, &meta)
		registered["data."+meta.TypeName] = true
	}
	for name := range used {
		if !registered[name] {
			t.Errorf("implementedRoutes names %s, which the provider does not register", name)
		}
	}
	for name := range registered {
		if !used[name] {
			t.Errorf("implementedRoutes has no route for %s", name)
		}
	}

	for route, quest := range plannedRoutes {
		if _, err := os.Stat("../.." + quest); err != nil || !regexp.MustCompile(`^/quest/.+\.md$`).MatchString(quest) {
			t.Errorf("%s: %s is not an active quest; reclassify the route", route, quest)
		}
	}
}

// coverageProblems reports operations that are not in exactly one map, map
// entries absent from the spec, and entries without a reason.
func coverageProblems(spec []string, maps ...map[string]string) []string {
	var problems []string
	seen := map[string]int{}
	for _, m := range maps {
		for route, reason := range m {
			seen[route]++
			if strings.TrimSpace(reason) == "" {
				problems = append(problems, route+": missing resource, quest, or reason")
			}
		}
	}
	for route, count := range seen {
		if count > 1 {
			problems = append(problems, route+": classified more than once")
		}
		if !slices.Contains(spec, route) {
			problems = append(problems, route+": no longer in api/openapi.json")
		}
	}
	for _, route := range spec {
		if seen[route] == 0 {
			problems = append(problems, route+": unclassified; add it to one map in openapi_coverage_test.go")
		}
	}
	slices.Sort(problems)
	return problems
}

func TestCoverageProblems(t *testing.T) {
	got := coverageProblems([]string{"GET /a", "GET /b", "GET /new"},
		map[string]string{"GET /a": "r", "GET /b": "r"},
		map[string]string{"GET /b": "r", "GET /gone": " "})
	want := []string{
		"GET /b: classified more than once",
		"GET /gone: missing resource, quest, or reason",
		"GET /gone: no longer in api/openapi.json",
		"GET /new: unclassified; add it to one map in openapi_coverage_test.go",
	}
	if !slices.Equal(got, want) {
		t.Errorf("problems = %q, want %q", got, want)
	}
}
