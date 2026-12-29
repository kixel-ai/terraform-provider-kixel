package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

const streamKeyAddr = "kixel_stream_key.test"

func streamKeyConfig(endpoint, fields string) string {
	return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token    = "kixel_test"
}
resource "kixel_stream_key" "test" {
  project_id = "p1"
  %s
  lifecycle { create_before_destroy = true }
}`, endpoint+"/v1", fields)
}

func planAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(streamKeyAddr, action)}}
}

func TestStreamKeyLifecycle(t *testing.T) {
	mock, server := newMockV1(t)
	config := func(fields string) string { return streamKeyConfig(server.URL, fields) }
	check := func(n int, expires string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(streamKeyAddr, "id", fmt.Sprintf("mk_p1_%d", n)),
			resource.TestCheckResourceAttr(streamKeyAddr, "secret", fmt.Sprintf("mks_p1_%d", n)),
			resource.TestCheckResourceAttr(streamKeyAddr, "passphrase", fmt.Sprintf("passphrase-%d", n)),
			resource.TestCheckResourceAttr(streamKeyAddr, "expires_at", expires),
		)
	}
	const offset, utc = "2030-01-01T01:00:00+01:00", "2030-01-01T00:00:00Z"
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		// The API answers in UTC, and state keeps the configured spelling.
		{Config: config(`path = "live"
expires_at = "` + offset + `"`), Check: check(1, offset)},
		{Config: config(`path = "live"
expires_at = "` + utc + `"`), ConfigPlanChecks: planAction(plancheck.ResourceActionNoop), Check: check(1, offset)},
		{Config: config(`path = "live"
expires_at = "2030-01-01T00:00:01Z"`), ConfigPlanChecks: planAction(plancheck.ResourceActionCreateBeforeDestroy), Check: check(2, "2030-01-01T00:00:01Z")},
		{Config: config(`path = "live"`), ConfigPlanChecks: planAction(plancheck.ResourceActionCreateBeforeDestroy), Check: resource.TestCheckNoResourceAttr(streamKeyAddr, "expires_at")},
		{Config: config(`path = "live"
label = "two"`), ConfigPlanChecks: planAction(plancheck.ResourceActionCreateBeforeDestroy)},
		{Config: config(`path = "demo"
label = "two"`), ConfigPlanChecks: planAction(plancheck.ResourceActionCreateBeforeDestroy), Check: resource.TestCheckResourceAttr(streamKeyAddr, "id", "mk_p1_5")},
	}})

	var writes []string
	for _, call := range mock.requests() {
		if strings.HasSuffix(call.route, "/reveal") {
			t.Errorf("unexpected audited call: %s", call.route)
		}
		if strings.HasPrefix(call.route, "POST ") && call.key == "" {
			t.Error("create sent no Idempotency-Key")
		}
		if !strings.HasPrefix(call.route, "GET ") {
			writes = append(writes, strings.Replace(call.route, " /v1/projects/p1/stream-keys", "", 1))
		}
	}
	want := []string{"POST", "POST", "DELETE/mk_p1_1", "POST", "DELETE/mk_p1_2", "POST", "DELETE/mk_p1_3", "POST", "DELETE/mk_p1_4", "DELETE/mk_p1_5"}
	if !slices.Equal(writes, want) {
		t.Errorf("writes = %v, want %v", writes, want)
	}
	mock.checkBodies("POST /v1/projects/p1/stream-keys",
		`{"path":"live","label":"","expiresAt":"`+offset+`"}`,
		`{"path":"live","label":"","expiresAt":"2030-01-01T00:00:01Z"}`,
		`{"path":"live","label":""}`,
		`{"path":"live","label":"two"}`,
		`{"path":"demo","label":"two"}`)
}

func TestStreamKeyImportAndExpiry(t *testing.T) {
	mock, server := newMockV1(t)
	mock.streamKeys["mk_p1_0"] = client.StreamKey{ID: "mk_p1_0", Path: "live", Label: "encoder", ExpiresAt: new("2030-01-01T00:00:00Z"), CreatedAt: createdAt}
	// An equivalent spelling adopts the imported key.
	config := streamKeyConfig(server.URL, `path = "live"
label = "encoder"
expires_at = "2030-01-01T00:00:00+00:00"`)
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: config, ResourceName: streamKeyAddr, ImportState: true, ImportStateId: "mk_p1_0", ExpectError: regexp.MustCompile(`project_id/stream_key_id`)},
		{Config: config, ResourceName: streamKeyAddr, ImportState: true, ImportStatePersist: true, ImportStateId: "p1/mk_p1_0"},
		{Config: config, ConfigPlanChecks: planAction(plancheck.ResourceActionNoop), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(streamKeyAddr, "id", "mk_p1_0"),
			resource.TestCheckNoResourceAttr(streamKeyAddr, "secret"),
			resource.TestCheckNoResourceAttr(streamKeyAddr, "passphrase"),
		)},
		{RefreshState: true, ExpectNonEmptyPlan: true, PreConfig: func() {
			for _, route := range mock.routes() {
				if route != "GET /v1/projects/p1/stream-keys/mk_p1_0" {
					t.Errorf("unexpected call before expiry: %s", route)
				}
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			delete(mock.streamKeys, "mk_p1_0")
		}},
		{Config: config, ConfigPlanChecks: planAction(plancheck.ResourceActionCreate), Check: resource.TestCheckResourceAttr(streamKeyAddr, "secret", "mks_p1_1")},
		{RefreshState: true, PreConfig: func() {
			mock.inject("GET /v1/projects/p1/stream-keys/mk_p1_1", failure(http.StatusForbidden, "forbidden", "read denied"))
		}, ExpectError: regexp.MustCompile(`(?s)Reading stream key.*read denied`)},
		// A key deleted elsewhere during destroy counts as destroyed.
		{Config: config, Destroy: true, PreConfig: func() {
			mock.inject("DELETE /v1/projects/p1/stream-keys/mk_p1_1", failure(http.StatusNotFound, "not_found", "gone"))
		}},
	}})
}

// A create whose response is lost must replay, not leave a second live key.
func TestStreamKeyCreateReplay(t *testing.T) {
	mock, server := newMockV1(t)
	const route = "POST /v1/projects/p1/stream-keys"
	mock.inject(route, mockReply{truncate: true})
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: streamKeyConfig(server.URL, `path = "live"`), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(streamKeyAddr, "id", "mk_p1_1"),
			resource.TestCheckResourceAttr(streamKeyAddr, "secret", "mks_p1_1"),
		)},
	}})
	var keys []string
	for _, call := range mock.requests() {
		if call.route == route {
			keys = append(keys, call.key)
		}
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] || mock.streams != 1 {
		t.Errorf("idempotency keys = %q, created = %d", keys, mock.streams)
	}
}

func TestStreamKeyMissingCreateSecret(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		deleted    int
		want       string
	}{
		{"secret", `"id":"mk_1","passphrase":"hidden"`, 204, `new\s+stream\s+key\s+has\s+been\s+removed`},
		{"passphrase", `"id":"mk_1","secret":"hidden"`, 204, `new\s+stream\s+key\s+has\s+been\s+removed`},
		{"already gone", `"id":"mk_1"`, 404, `new\s+stream\s+key\s+has\s+been\s+removed`},
		{"refused", `"id":"mk_1","secret":"","passphrase":"hidden"`, 403, `Cleanup\s+failed\s+for\s+stream\s+key\s+"mk_1".*cleanup\s+denied`},
		{"no ID", `"secret":"hidden"`, 0, `also\s+omitted\s+the\s+stream\s+key\s+ID.*manually`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1(t)
			const route = "/v1/projects/p1/stream-keys"
			mock.inject("POST "+route, mockReply{status: 201, skipBodyValidation: true, body: `{"path":"live","label":"","createdAt":"` + createdAt + `",` + tc.body + `}`})
			calls := []string{"POST " + route}
			if tc.deleted != 0 {
				calls = append(calls, "DELETE "+route+"/mk_1")
				reply := mockReply{status: tc.deleted}
				if tc.deleted != 204 {
					reply = failure(tc.deleted, "refused", "cleanup denied")
				}
				mock.inject(calls[1], reply)
			}
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: streamKeyConfig(server.URL, `path = "live"`), ExpectError: regexp.MustCompile(`(?s)omitted\s+the\s+stream\s+key's\s+secret\s+or\s+passphrase.*` + tc.want)},
			}})
			if !slices.Equal(mock.routes(), calls) {
				t.Errorf("calls = %v, want %v", mock.routes(), calls)
			}
		})
	}
}
