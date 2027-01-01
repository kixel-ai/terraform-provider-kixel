package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestSimplifiedSchemas(t *testing.T) {
	transform := resourceSchema(t, &transformResource{}).Attributes
	transcribe, ok := transform["transcribe"].(resourceschema.SingleNestedAttribute)
	if !ok {
		t.Fatal("missing transcribe object")
	}
	for _, name := range []string{"refusal", "targets", "revision"} {
		if transform[name] != nil || transcribe.Attributes[name] != nil {
			t.Errorf("transform exposes %s", name)
		}
	}
	recording := resourceSchema(t, &recordingRuleResource{}).Attributes
	for _, name := range []string{"bucket_id", "format", "archive", "hls", "refusal"} {
		if _, ok := recording[name]; ok {
			t.Errorf("recording rule still exposes %s", name)
		}
	}
	retention, ok := recording["retention_days"].(resourceschema.Int64Attribute)
	if !ok || !retention.Optional || !retention.Computed || retention.Default == nil {
		t.Fatalf("retention_days schema = %#v", retention)
	}
	if slices.Contains(managedTypes(t), "kixel_bucket") {
		t.Error("kixel_bucket is still registered")
	}

	project := resourceSchema(t, &projectResource{}).Attributes
	if _, ok := project["role"]; ok {
		t.Fatal("managed project schema still exposes caller-dependent role")
	}

	auth, ok := resourceSchema(t, &authEndpointResource{}).Attributes["timeout_ms"].(resourceschema.Int64Attribute)
	if !ok || !auth.Optional || !auth.Computed || auth.Default == nil {
		t.Fatalf("timeout_ms schema = %#v", auth)
	}

	limits := resourceSchema(t, &sessionLimitsResource{}).Attributes
	for _, name := range []string{"token", "remote"} {
		attribute, ok := limits[name].(resourceschema.Int64Attribute)
		if !ok || !attribute.Optional || attribute.Computed {
			t.Fatalf("%s schema = %#v", name, attribute)
		}
	}

	access := resourceSchema(t, &publicAccessResource{}).Attributes
	for _, name := range []string{"publish", "subscribe"} {
		attribute, ok := access[name].(resourceschema.SetAttribute)
		if !ok || !attribute.Optional || !attribute.Computed || attribute.Default == nil {
			t.Fatalf("%s schema = %#v", name, attribute)
		}
	}
}

func TestOfflineRecordingRuleValidation(t *testing.T) {
	const rule = `resource "kixel_recording_rule" "test" {
  project_id = "p"
  %s
}`
	steps := []resource.TestStep{{
		Config: `resource "kixel_bucket" "test" {}`, PlanOnly: true,
		ExpectError: regexp.MustCompile(`(?s)Invalid resource type.*kixel_bucket`),
	}}
	for arg, value := range map[string]string{"archive": "{}", "hls": `{ bucket_id = "b" }`, "bucket_id": `"b"`} {
		steps = append(steps, resource.TestStep{
			Config: fmt.Sprintf(rule, arg+" = "+value), PlanOnly: true,
			ExpectError: regexp.MustCompile(`(?s)Unsupported argument.*"` + arg + `"`),
		})
	}
	for field := range map[string]string{"name": " bad ", "description": " bad "} {
		steps = append(steps, resource.TestStep{
			Config: fmt.Sprintf(rule, fmt.Sprintf("%s = %q", field, " bad ")), PlanOnly: true,
			ExpectError: regexp.MustCompile(`Invalid ` + field),
		})
	}
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps})
}

func TestOfflineRecordingRuleUnsupportedFormatDiagnostics(t *testing.T) {
	const rules = "/v1/projects/p/recording/rules"
	for _, tc := range []struct {
		name, response, want string
		cleanup              int
		wantCleanup          string
	}{
		{"retired format", `{"id":"r","format":"hls"}`, `format "hls"`, 204, `Rule "r" was removed`},
		{"already removed", `{"id":"r","format":"future"}`, `format "future"`, 404, `Rule "r" was removed`},
		{"cleanup denied", `{"id":"r","format":"future"}`, `format "future"`, 403, `Cleanup failed for rule "r". Delete it manually before retrying. API error: 403 forbidden: deletion refused`},
		{"missing format and ID", `{}`, `format ""`, 0, "omitted the rule ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1(t)
			reply := mockReply{body: tc.response, skipBodyValidation: tc.cleanup == 0}
			if tc.cleanup != 0 {
				rule := existingRule()
				if err := json.Unmarshal([]byte(tc.response), &rule); err != nil {
					t.Fatal(err)
				}
				reply = jsonReply(200, rule)
			}
			reply.status = 201
			mock.inject("POST "+rules, reply)
			reply.status = 200
			mock.inject("GET "+rules+"/r", reply)
			mock.inject("PATCH "+rules+"/r", reply)
			switch tc.cleanup {
			case 403:
				mock.inject("DELETE "+rules+"/r", failure(403, "forbidden", "deletion refused"))
			case 404:
				mock.inject("DELETE "+rules+"/r", mockReply{status: 404, skipBodyValidation: true})
			}
			c, err := client.New(server.URL+"/v1", "token", "test")
			if err != nil {
				t.Fatal(err)
			}
			r := &recordingRuleResource{client: c}
			s := resourceSchema(t, r)
			plan := nullResourcePlan(t, s)
			model := recordingRuleModel{ProjectID: types.StringValue("p"), RetentionDays: types.Int64Value(7)}
			if diags := plan.Set(t.Context(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			check := func(diags diag.Diagnostics, want ...string) {
				t.Helper()
				if !diags.HasError() {
					t.Fatal("expected unsupported format error")
				}
				for _, part := range append(want, tc.want) {
					if !strings.Contains(diags[0].Detail(), part) {
						t.Errorf("missing %q in %v", part, diags)
					}
				}
			}
			create := &frameworkresource.CreateResponse{State: nullResourceState(t, s)}
			before := create.State.Raw
			r.Create(t.Context(), frameworkresource.CreateRequest{Plan: plan}, create)
			check(create.Diagnostics, tc.wantCleanup)
			if !create.State.Raw.Equal(before) {
				t.Error("create stored an unsupported format")
			}
			state := nullResourceState(t, s)
			model.ID = types.StringValue("r")
			model.Enabled = types.BoolValue(true)
			if diags := state.Set(t.Context(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			read := &frameworkresource.ReadResponse{State: state}
			r.Read(t.Context(), frameworkresource.ReadRequest{State: state}, read)
			check(read.Diagnostics, "outside Terraform", "upgrade", "already in state", "terraform state rm")
			if !read.State.Raw.Equal(state.Raw) {
				t.Error("read overwrote prior state")
			}
			model.Enabled = types.BoolValue(false)
			if diags := plan.Set(t.Context(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			update := &frameworkresource.UpdateResponse{State: state}
			r.Update(t.Context(), frameworkresource.UpdateRequest{Plan: plan, State: state}, update)
			check(update.Diagnostics, "API accepted the update", "state was left unchanged", "outside Terraform")
			if !update.State.Raw.Equal(state.Raw) {
				t.Error("update overwrote prior state")
			}
			want := []string{"POST " + rules}
			if tc.cleanup != 0 {
				want = append(want, "DELETE "+rules+"/r")
			}
			want = append(want, "GET "+rules+"/r", "PATCH "+rules+"/r")
			if calls := mock.routes(); !reflect.DeepEqual(calls, want) {
				t.Fatalf("calls = %v, want %v", calls, want)
			}
		})
	}
}

func existingRule() client.RecordingRule {
	return client.RecordingRule{ID: "r", Prefix: "live", Format: "archive", RetentionDays: new(int64(7)), Enabled: true, CreatedAt: createdAt, UpdatedAt: createdAt}
}

func TestOfflineRecordingRuleForceDestroyBatchesAndDisablesFirst(t *testing.T) {
	mock, server := newMockV1(t)
	mock.rules["r"] = existingRule()
	const drain = "DELETE /v1/projects/p/recordings?rule=r"
	mock.inject(drain, jsonReply(202, client.DeletingRecordings{Status: "deleting", Pending: 2, More: new(true)}))
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &recordingRuleResource{}
	r.client = c
	s := resourceSchema(t, r)
	state := nullResourceState(t, s)
	model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), Prefix: types.StringValue("live"), RetentionDays: types.Int64Value(7), Transcribe: types.BoolValue(false), Enabled: types.BoolValue(true), ForceDestroy: types.BoolValue(true), CreatedAt: types.StringValue(createdAt), UpdatedAt: types.StringValue(createdAt)}
	if diags := state.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	response := &frameworkresource.DeleteResponse{}
	r.Delete(context.Background(), frameworkresource.DeleteRequest{State: state}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("delete diagnostics: %v", response.Diagnostics)
	}
	mock.checkBodies("PATCH /v1/projects/p/recording/rules/r", `{"enabled":false}`)
	if calls := mock.routes(); !reflect.DeepEqual(calls, []string{"PATCH /v1/projects/p/recording/rules/r", drain, drain, "DELETE /v1/projects/p/recording/rules/r"}) {
		t.Fatalf("calls = %v", calls)
	}
}

func TestOfflineRecordingRuleForceDestroyStops(t *testing.T) {
	const drain = "DELETE /v1/projects/p/recordings?rule=r"
	const remove = "DELETE /v1/projects/p/recording/rules/r"
	more := jsonReply(202, client.DeletingRecordings{Status: "deleting", Pending: 100, More: new(true)})
	for _, tc := range []struct {
		name        string
		more        int // replies that report more recordings
		cancelAfter int // drain requests before the operation is canceled
		drains      int
		want        string
	}{
		{"last batch completes", maxDrainBatches - 1, 0, maxDrainBatches, ""},
		{"never completes", maxDrainBatches + 1, 0, maxDrainBatches, "still reported more recordings after 1000 batches"},
		{"canceled", maxDrainBatches, 2, 2, "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mock, _ := newMockV1(t)
			mock.rules["r"] = existingRule()
			mock.inject(drain, slices.Repeat([]mockReply{more}, tc.more)...)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			drains := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mock.ServeHTTP(w, r)
				if r.Method+" "+r.URL.RequestURI() == drain {
					if drains++; drains == tc.cancelAfter {
						cancel()
					}
				}
			}))
			defer server.Close()
			c, err := client.New(server.URL+"/v1", "token", "test")
			if err != nil {
				t.Fatal(err)
			}
			r := &recordingRuleResource{client: c}
			state := nullResourceState(t, resourceSchema(t, r))
			model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), ForceDestroy: types.BoolValue(true)}
			if diags := state.Set(t.Context(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			var resp frameworkresource.DeleteResponse
			r.Delete(ctx, frameworkresource.DeleteRequest{State: state}, &resp)
			if tc.want == "" {
				if resp.Diagnostics.HasError() {
					t.Fatal(resp.Diagnostics)
				}
			} else if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics[0].Detail(), ruleDisabled) || !strings.Contains(resp.Diagnostics[0].Detail(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, resp.Diagnostics)
			}
			want := append([]string{"PATCH /v1/projects/p/recording/rules/r"}, slices.Repeat([]string{drain}, tc.drains)...)
			if tc.want == "" {
				want = append(want, remove)
			}
			if got := mock.routes(); !slices.Equal(got, want) {
				t.Fatalf("made %d requests ending in %q, want %d ending in %q", len(got), got[len(got)-1], len(want), want[len(want)-1])
			}
		})
	}
}

func TestRecordingRuleDrainChecksContext(t *testing.T) {
	mock, server := newMockV1(t)
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var diags diag.Diagnostics
	r := &recordingRuleResource{client: c}
	if r.drain(ctx, "p", "r", &diags) || !diags.HasError() || !strings.Contains(diags[0].Detail(), ruleDisabled+"The operation stopped before every recording was deleted") {
		t.Fatalf("diagnostics = %v", diags)
	}
	if calls := mock.routes(); len(calls) != 0 {
		t.Fatalf("a canceled drain still called %v", calls)
	}
}

func TestOfflineRecordingRuleDeleteRefusalDiagnostics(t *testing.T) {
	const rule = "/v1/projects/p/recording/rules/r"
	const drain = "/v1/projects/p/recordings?rule=r"
	const invalid = `{"code":"invalid_state","message":"the rule holds recordings"}`
	const denied = `{"code":"forbidden","message":"deletion refused"}`
	const billing = `{"code":"payment_required","message":"payment required"}`
	grants := []string{"Project token", "write:recording and write:recordings", "Organization token", "API error: 403 forbidden: deletion refused"}
	for _, tc := range []struct {
		name   string
		force  bool
		failAt string
		status int
		body   string
		want   []string
	}{
		{"recordings remain", false, rule, 409, invalid, []string{"force_destroy"}},
		{"concurrent recording", true, rule, 409, invalid, []string{"concurrent", "API error: 409 invalid_state"}},
		{"missing grant", true, drain, 403, denied, grants},
		{"final delete forbidden", true, rule, 403, denied, grants},
		{"drain billing failure", true, drain, 402, billing, []string{"API error: 402 payment_required"}},
		{"drain invalid state", true, drain, 409, invalid, []string{"concurrent", "API error: 409 invalid_state"}},
		{"no progress", true, drain, 202, `{"status":"deleting","pending":0,"more":true}`, []string{"no progress"}},
		{"final delete billing failure", true, rule, 402, billing, []string{"API error: 402 payment_required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock, server := newMockV1(t)
			mock.rules["r"] = existingRule()
			mock.inject("DELETE "+tc.failAt, mockReply{status: tc.status, body: tc.body})
			c, err := client.New(server.URL+"/v1", "token", "test")
			if err != nil {
				t.Fatal(err)
			}
			r := &recordingRuleResource{}
			r.client = c
			s := resourceSchema(t, r)
			state := nullResourceState(t, s)
			model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), Prefix: types.StringValue("live"), RetentionDays: types.Int64Value(7), Enabled: types.BoolValue(true), ForceDestroy: types.BoolValue(tc.force), CreatedAt: types.StringValue(createdAt), UpdatedAt: types.StringValue(createdAt)}
			if diags := state.Set(context.Background(), &model); diags.HasError() {
				t.Fatalf("state: %v", diags)
			}
			response := &frameworkresource.DeleteResponse{}
			r.Delete(context.Background(), frameworkresource.DeleteRequest{State: state}, response)
			if !response.Diagnostics.HasError() {
				t.Fatal("expected refusal diagnostic")
			}
			detail := response.Diagnostics[0].Detail()
			for _, effect := range []string{"rule was disabled", "Recording deletion may already be in progress"} {
				if strings.Contains(detail, effect) != tc.force {
					t.Errorf("incorrect side effects for force_destroy = %t: %s", tc.force, detail)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(detail, want) {
					t.Errorf("detail = %s, want %q", detail, want)
				}
			}
		})
	}
}

func TestOfflineRecordingRuleLifecycle(t *testing.T) {
	const addr = "kixel_recording_rule.test"
	mock, server := newMockV1(t)
	config := func(args string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_recording_rule" "test" {
  project_id = "p"
  prefix = "live"
  %s
}`, server.URL+"/v1", args)
	}
	const explicit = "retention_days = 30"
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		plancheck.ExpectUnknownValue(addr, tfjsonpath.New("updated_at")),
	}}
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config(""), Check: resource.TestCheckResourceAttr(addr, "retention_days", "7")},
			{Config: config(explicit), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(addr, "retention_days", "30")},
			{ResourceName: addr, ImportState: true, ImportStateId: "p/r", ImportStateVerify: true},
			{Config: config(explicit), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
			{Config: config(""), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(addr, "retention_days", "7")},
			{Config: config("force_destroy = true"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				plancheck.ExpectKnownValue(addr, tfjsonpath.New("updated_at"), knownvalue.StringExact(patchedAt)),
			}}, Check: resource.TestCheckResourceAttr(addr, "updated_at", patchedAt)},
		},
	})
	mock.checkBodies("POST /v1/projects/p/recording/rules", `{"description":"","enabled":true,"format":"archive","name":"","prefix":"live","retentionDays":7,"transcribe":false}`)
	mock.checkBodies("PATCH /v1/projects/p/recording/rules/r", `{"retentionDays":30}`, `{"retentionDays":7}`, `{"enabled":false}`)
	if !slices.Contains(mock.routes(), "DELETE /v1/projects/p/recording/rules/r") || len(mock.rules) != 0 {
		t.Fatal("recording rule was not destroyed")
	}
}

func TestOfflineRecordingRuleNameDescription(t *testing.T) {
	const addr = "kixel_recording_rule.test"
	mock, server := newMockV1(t)
	config := func(name, description string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_recording_rule" "test" {
  project_id = "p"
  prefix = "live"
  name = %q
  description = %q
}`, server.URL+"/v1", name, description)
	}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		plancheck.ExpectUnknownValue(addr, tfjsonpath.New("updated_at")),
	}}
	steps := []resource.TestStep{
		{Config: config("Rule one", "First description"), Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "name", "Rule one"),
			resource.TestCheckResourceAttr(addr, "description", "First description"),
		)},
		{Config: config("Rule two", "Second description"), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "name", "Rule two"),
			resource.TestCheckResourceAttr(addr, "description", "Second description"),
		)},
		{Config: config("", ""), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "name", ""),
			resource.TestCheckResourceAttr(addr, "description", ""),
		)},
	}
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps:                    steps,
	})
	mock.checkBodies("POST /v1/projects/p/recording/rules", `{"description":"First description","enabled":true,"format":"archive","name":"Rule one","prefix":"live","retentionDays":7,"transcribe":false}`)
	mock.checkBodies("PATCH /v1/projects/p/recording/rules/r", `{"description":"Second description","name":"Rule two"}`, `{"description":"","name":""}`)
}

func TestOfflineRecordingRuleReplacement(t *testing.T) {
	const addr = "kixel_recording_rule.test"
	_, server := newMockV1(t)
	config := func(project, prefix, force string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_recording_rule" "test" {
  project_id = %q
  prefix = %q
  retention_days = 7
  force_destroy = %s
}`, server.URL+"/v1", project, prefix, force)
	}
	toggle := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		plancheck.ExpectKnownValue(addr, tfjsonpath.New("updated_at"), knownvalue.StringExact(createdAt)),
	}}
	refused := regexp.MustCompile(`Cannot change force_destroy during replacement`)
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true, Steps: []resource.TestStep{
		{Config: config("p", "live", "false")},
		{Config: config("p", "new", "true"), PlanOnly: true, ExpectError: refused},
		{Config: config("other", "live", "true"), PlanOnly: true, ExpectError: refused},
		{Config: config("p", "new", `timestamp() != ""`), PlanOnly: true, ExpectError: refused},
		{Config: strings.Replace(config("p", "live", "true"), "retention_days = 7", `retention_days = timestamp() != "" ? 30 : 7`, 1),
			PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
				plancheck.ExpectUnknownValue(addr, tfjsonpath.New("retention_days")),
				plancheck.ExpectUnknownValue(addr, tfjsonpath.New("updated_at")),
			}}},
		{Config: config("p", "live", "true"), ConfigPlanChecks: toggle},
		{Config: config("p", "new", "false"), PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)force_destroy = true.*recordings.*would be deleted.*Apply force_destroy alone\s+first`)},
		{Config: config("p", "live", "false"), ConfigPlanChecks: toggle},
		{Config: config("p", "new", "false"), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
		}}},
	}})
}
