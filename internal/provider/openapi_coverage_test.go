package provider

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

const tokensQuest = "/quest/m1/api-token-resources.md"

// plannedRoutes maps operations to the active quest that will implement them.
// Finishing a quest deletes its file, which forces its routes out of this map.
var plannedRoutes = map[string]string{
	"GET /v1/orgs/{oid}":                     tokensQuest, // data.kixel_org
	"POST /v1/orgs/{oid}/tokens":             tokensQuest,
	"GET /v1/orgs/{oid}/tokens/{id}":         tokensQuest,
	"DELETE /v1/orgs/{oid}/tokens/{id}":      tokensQuest,
	"POST /v1/projects/{pid}/tokens":         tokensQuest,
	"GET /v1/projects/{pid}/tokens/{id}":     tokensQuest,
	"DELETE /v1/projects/{pid}/tokens/{id}":  tokensQuest,
	"POST /v1/projects/{pid}/auth/endpoint":  "/quest/m1/auth-endpoint-post-patch.md",
	"PATCH /v1/projects/{pid}/auth/endpoint": "/quest/m1/auth-endpoint-post-patch.md",
}

const (
	orgLifecycle    = "creating an org needs an Account token, while provider tokens are pinned to one org"
	orgMembers      = "members join only by accepting an invitation, so /v1 cannot create a membership declaratively"
	pipelinesSpike  = "moq-dev/moq.pro#8046 quest/m2/pipelines-spike.md must settle the /v1 transforms route shape first"
	listing         = "listing: resources read by ID and never enumerate"
	personalAccount = "a person's own account and credentials, not org or project topology"
	interactiveAuth = "interactive OAuth, device, or session flow"
	invitation      = "interactive email invitation flow"
	payment         = "payment methods stay in the browser"
	runtimeUsage    = "runtime usage or activity, not configuration"
	mediaToken      = "short-lived media token operation at runtime"
	recordingAssets = "browsing or deleting recording assets"
	diagnosticCall  = "on-demand diagnostic or test call"
	retiredStorage  = "retiring before the /v1 freeze (moq-dev/moq.pro#8031)"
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
	"GET /v1/projects":                       listing,
	"GET /v1/projects/{pid}/keys":            listing,
	"GET /v1/projects/{pid}/recording/rules": listing,
	"GET /v1/projects/{pid}/stream-keys":     listing,
	"GET /v1/projects/{pid}/tokens":          listing,
	"GET /v1/projects/{pid}/webhooks":        listing,

	"GET /v1/projects/{pid}/buckets":                  retiredStorage,
	"POST /v1/projects/{pid}/buckets":                 retiredStorage,
	"GET /v1/projects/{pid}/buckets/{id}":             retiredStorage,
	"PATCH /v1/projects/{pid}/buckets/{id}":           retiredStorage,
	"DELETE /v1/projects/{pid}/buckets/{id}":          retiredStorage,
	"PUT /v1/projects/{pid}/buckets/{id}/credentials": retiredStorage,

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

	"GET /v1/orgs/{oid}/billing":              runtimeUsage,
	"GET /v1/orgs/{oid}/log/token":            runtimeUsage,
	"GET /v1/orgs/{oid}/savings":              runtimeUsage,
	"GET /v1/orgs/{oid}/members/changes":      runtimeUsage,
	"GET /v1/orgs/{oid}/usage":                runtimeUsage,
	"GET /v1/pricing":                         runtimeUsage,
	"GET /v1/projects/{pid}/log/token":        runtimeUsage,
	"GET /v1/projects/{pid}/usage":            runtimeUsage,
	"GET /v1/projects/{pid}/savings":          runtimeUsage,
	"PATCH /v1/projects/{pid}/public-access":  "provider uses the atomic PUT public-access contract",
	"GET /v1/projects/{pid}/broadcasts":       runtimeUsage,
	"GET /v1/projects/{pid}/traffic":          runtimeUsage,
	"GET /v1/projects/{pid}/webhooks/summary": runtimeUsage,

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

	"GET /v1/projects/{pid}/auth/check":                                       diagnosticCall,
	"POST /v1/projects/{pid}/auth/endpoint/test":                              diagnosticCall,
	"GET /v1/projects/{pid}/webhooks/deliveries":                              diagnosticCall,
	"GET /v1/projects/{pid}/webhooks/{id}/deliveries":                         diagnosticCall,
	"POST /v1/projects/{pid}/webhooks/{id}/test":                              diagnosticCall,
	"POST /v1/projects/{pid}/webhooks/{id}/deliveries/{deliveryId}/redeliver": diagnosticCall,
	"POST /v1/projects/{pid}/keys/{id}/private":                               "audited secret reveal: custody=api keeps private key material out of Terraform state",

	"POST /v1/projects/{pid}/keys/{id}/rotate":        "rotates only the managed Dashboard previews key; other keys answer 409",
	"POST /v1/projects/{pid}/stream-keys/{id}/reveal": "audited secret reveal: plans and refreshes stay read-only",
}

// Every /v1 operation belongs to exactly one category. Generated client
// routes count as implemented except for the two acceptance helpers.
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
	implemented := maps.Clone(client.OperationRoutes)
	for _, route := range []string{
		"GET /v1/projects",                // acceptance sweeper
		"GET /v1/security/tokens/current", // TestAccOrgBillingSettings
	} {
		if implemented[route] == "" || nonGoalRoutes[route] == "" {
			t.Errorf("%s: acceptance helper must appear in both client.OperationRoutes and nonGoalRoutes", route)
		}
		delete(implemented, route)
	}
	for _, problem := range coverageProblems(spec, implemented, plannedRoutes, deferredRoutes, nonGoalRoutes) {
		t.Error(problem)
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
				problems = append(problems, route+": missing operation ID, quest, or reason")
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
			problems = append(problems, route+": unclassified; add it to tools/wire or classify it in openapi_coverage_test.go")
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
		"GET /gone: missing operation ID, quest, or reason",
		"GET /gone: no longer in api/openapi.json",
		"GET /new: unclassified; add it to tools/wire or classify it in openapi_coverage_test.go",
	}
	if !slices.Equal(got, want) {
		t.Errorf("problems = %q, want %q", got, want)
	}
}
