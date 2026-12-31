package provider

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

type tokenCase struct {
	scope, owner, path, read, write string
}

var tokenCases = []tokenCase{
	{"project", "demo-project", "/v1/projects/demo-project/tokens", "keys", "webhooks"},
	{"org", "org-test", "/v1/orgs/org-test/tokens", "projects", "orgs/org-test/tokens"},
}

func (tc tokenCase) config(endpoint string) string {
	return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_%s_token" "test" {
  %s_id = %q
  read = [%q]
`, endpoint+"/v1", tc.scope, tc.scope, tc.owner, tc.read)
}

func TestTokenLifecycle(t *testing.T) {
	for _, tc := range tokenCases {
		t.Run(tc.scope, func(t *testing.T) {
			mock, server := newMockV1(t)
			addr := "kixel_" + tc.scope + "_token.test"
			prefix := tc.config(server.URL)
			steps := tokenSteps(addr, tc.scope+"_id", prefix, "automation")
			// A lost first reply must replay the original secret, with one live token.
			mock.inject("POST "+tc.path, mockReply{truncate: true})
			steps[0].Check = resource.ComposeAggregateTestCheckFunc(steps[0].Check,
				resource.TestCheckResourceAttr(addr, "org", "org-test"),
				resource.TestCheckResourceAttr(addr, "write.#", "0"),
				resource.TestCheckResourceAttr(addr, "token", "kixel_"+tc.scope+"-1"),
			)
			unitParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories, Steps: steps,
				CheckDestroy: func(*terraform.State) error {
					mock.mu.Lock()
					defer mock.mu.Unlock()
					if len(mock.tokens) != 0 {
						return fmt.Errorf("destroy left %d tokens", len(mock.tokens))
					}
					return nil
				},
			})
			var writes, keys []string
			for _, call := range mock.requests() {
				if !strings.HasPrefix(call.route, "GET ") {
					writes = append(writes, strings.Replace(call.route, " "+tc.path, "", 1))
				}
				if call.route == "POST "+tc.path {
					keys = append(keys, call.key)
				}
			}
			if len(keys) != 3 || keys[0] == "" || keys[0] != keys[1] || keys[2] == "" || keys[2] == keys[1] {
				t.Errorf("unexpected idempotency keys %q", keys)
			}
			want := []string{"POST", "POST", "POST", "DELETE/" + tc.scope + "-1", "DELETE/" + tc.scope + "-2"}
			if !slices.Equal(writes, want) {
				t.Errorf("writes = %v, want %v", writes, want)
			}
		})
	}
}

func TestTokenImportExpiryAndReplacement(t *testing.T) {
	for _, tc := range tokenCases {
		t.Run(tc.scope, func(t *testing.T) {
			mock, server := newMockV1(t)
			addr := "kixel_" + tc.scope + "_token.test"
			const utc = "2030-01-01T00:00:00Z"
			config := tc.config(server.URL) + `  name = "automation"
  expires_at = "2030-01-01T01:00:00.000+01:00"
  lifecycle { create_before_destroy = true }
}`
			token := client.ApiToken{
				ID: "existing", Kind: tc.scope, Org: "org-test", Name: "automation", ExpiresAt: new(utc),
				CreatedAt: createdAt, CreatedBy: new("member"), LastUsedAt: new(patchedAt),
				Permissions: client.ApiTokenPermissions{Read: []string{tc.read}},
			}
			if tc.scope == "project" {
				token.Project = new(tc.owner)
			}
			mock.tokens[token.ID] = token
			action := func(a plancheck.ResourceActionType) resource.ConfigPlanChecks {
				return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, a)}}
			}
			withWrite := strings.Replace(config, "  lifecycle", fmt.Sprintf("  write = [%q]\n  lifecycle", tc.write), 1)
			unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
				{Config: config, ResourceName: addr, ImportState: true, ImportStateId: "bad", ExpectError: regexp.MustCompile(tc.scope + "_id/token_id")},
				{Config: config, ResourceName: addr, ImportState: true, ImportStatePersist: true, ImportStateId: tc.owner + "/existing"},
				{Config: config, ConfigPlanChecks: action(plancheck.ResourceActionNoop), Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "token"),
					resource.TestCheckResourceAttr(addr, "expires_at", utc),
				)},
				{Config: config, PreConfig: func() {
					mock.mu.Lock()
					defer mock.mu.Unlock()
					delete(mock.tokens, token.ID) // Expired tokens return 404.
				}, ConfigPlanChecks: action(plancheck.ResourceActionCreate), Check: resource.TestCheckResourceAttr(addr, "token", "kixel_"+tc.scope+"-1")},
				{Config: withWrite, ConfigPlanChecks: action(plancheck.ResourceActionCreateBeforeDestroy), Check: resource.TestCheckTypeSetElemAttr(addr, "write.*", tc.write)},
				{Config: config, ConfigPlanChecks: action(plancheck.ResourceActionCreateBeforeDestroy), Check: resource.TestCheckResourceAttr(addr, "write.#", "0")},
				{Config: strings.Replace(config, "2030-", "2031-", 1), ConfigPlanChecks: action(plancheck.ResourceActionCreateBeforeDestroy)},
				{Config: config, Destroy: true, PreConfig: func() {
					mock.inject("DELETE "+tc.path+"/"+tc.scope+"-4", failure(404, "not_found", "revoked"))
				}},
			}})
		})
	}
}

func TestTokenCreateFailures(t *testing.T) {
	for _, tc := range tokenCases {
		for _, fault := range []struct {
			name    string
			reply   mockReply
			cleanup int
			want    string
		}{
			{"missing secret", mockReply{status: 201, body: `{"id":"lost"}`, skipBodyValidation: true}, 204, `has\s+been\s+revoked`},
			{"already revoked", mockReply{status: 201, body: `{"id":"lost"}`, skipBodyValidation: true}, 404, `has\s+been\s+revoked`},
			{"cleanup denied", mockReply{status: 201, body: `{"id":"lost"}`, skipBodyValidation: true}, 403, `Cleanup\s+failed.*"lost".*manually.*denied`},
			{"no ID", mockReply{status: 201, body: `{"secret":"hidden"}`, skipBodyValidation: true}, 0, `omitted\s+the\s+token\s+ID.*manually`},
			{"forbidden", failure(403, "forbidden", "denied"), 0, `Owner-role\s+Organization\s+token.*write:orgs/.*?/tokens`},
		} {
			t.Run(tc.scope+"/"+fault.name, func(t *testing.T) {
				mock, server := newMockV1(t)
				mock.inject("POST "+tc.path, fault.reply)
				calls := []string{"POST " + tc.path}
				if fault.cleanup != 0 {
					calls = append(calls, "DELETE "+tc.path+"/lost")
					reply := mockReply{status: fault.cleanup}
					if fault.cleanup != 204 {
						reply = failure(fault.cleanup, "refused", "cleanup denied")
					}
					mock.inject(calls[1], reply)
				}
				unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
					{Config: tc.config(server.URL) + "  name = \"automation\"\n}", ExpectError: regexp.MustCompile("(?s)" + fault.want)},
				}})
				if !slices.Equal(mock.routes(), calls) {
					t.Errorf("calls = %v, want %v", mock.routes(), calls)
				}
			})
		}
	}
}

func TestTokenAndOrgSchema(t *testing.T) {
	for _, tc := range tokenCases {
		attrs := resourceSchema(t, &tokenResource{org: tc.scope == "org"}).Attributes
		want := []string{"created_at", "expires_at", "id", "name", "org", "read", "token", "write", tc.scope + "_id"}
		slices.Sort(want)
		if got := slices.Sorted(maps.Keys(attrs)); !slices.Equal(got, want) || !attrs["token"].IsSensitive() {
			t.Errorf("%s token must expose only %v and mark token sensitive, got %v", tc.scope, want, got)
		}
	}
	var resp datasource.SchemaResponse
	newOrgDataSource().Schema(t.Context(), datasource.SchemaRequest{}, &resp)
	if got := slices.Sorted(maps.Keys(resp.Schema.Attributes)); !slices.Equal(got, []string{"created_at", "id", "kind", "name", "role", "slug"}) {
		t.Errorf("unexpected organization attributes %v", got)
	}
}

func TestOrgDataSource(t *testing.T) {
	mock, server := newMockV1(t)
	mock.org.FounderEmail = new("private@example.com")
	config := fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token    = "kixel_test"
}
data "kixel_org" "test" { id = "org-test" }
`, server.URL+"/v1")
	const addr = "data.kixel_org.test"
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: strings.Replace(config, "org-test", "a/b", 1), ExpectError: regexp.MustCompile("Invalid organization ID")},
		{Config: strings.Replace(config, "org-test", "missing", 1), ExpectError: regexp.MustCompile(`(?s)Reading organization.*404`)},
		{Config: config, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "name", "Demo"),
			resource.TestCheckResourceAttr(addr, "slug", "demo"),
			resource.TestCheckResourceAttr(addr, "role", "owner"),
			resource.TestCheckResourceAttr(addr, "kind", "team"),
			resource.TestCheckResourceAttr(addr, "created_at", createdAt),
		)},
	}})
}
