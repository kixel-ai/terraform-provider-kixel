package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestSimplifiedSchemas(t *testing.T) {
	recording := resourceSchema(t, &recordingRuleResource{}).Attributes
	for _, name := range []string{"bucket_id", "format", "retention_days", "refusal"} {
		if _, ok := recording[name]; ok {
			t.Errorf("recording rule still exposes %s", name)
		}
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
	server, err := factories["kixel"]()
	if err != nil {
		t.Fatal(err)
	}
	s := resourceSchema(t, &recordingRuleResource{})
	archive := &recordingArchiveModel{}
	hls := &recordingHLSModel{BucketID: types.StringValue("b")}
	for _, tc := range []struct {
		name    string
		archive *recordingArchiveModel
		hls     *recordingHLSModel
		want    string
	}{
		{"archive", archive, nil, ""},
		{"HLS", nil, hls, ""},
		{"unknown bucket", nil, &recordingHLSModel{BucketID: types.StringUnknown()}, ""},
		{"neither", nil, nil, "No attribute specified"},
		{"both", archive, hls, "2 attributes specified"},
		{"missing bucket", nil, &recordingHLSModel{}, "bucket_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := nullResourcePlan(t, s)
			model := recordingRuleModel{ProjectID: types.StringValue("p"), Archive: tc.archive, HLS: tc.hls}
			if diags := plan.Set(t.Context(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			config, err := tfprotov6.NewDynamicValue(plan.Raw.Type(), plan.Raw)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "kixel_recording_rule", Config: &config})
			if err != nil {
				t.Fatal(err)
			}
			var errors string
			for _, d := range resp.Diagnostics {
				if d.Severity == tfprotov6.DiagnosticSeverityError {
					errors += d.Summary + " " + d.Detail
				}
			}
			if (tc.want == "" && errors != "") || !strings.Contains(errors, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, errors)
			}
		})
	}
}

func TestOfflineRecordingRuleMissingDestination(t *testing.T) {
	var diags diag.Diagnostics
	recordingRuleModel{}.destination(&diags)
	if !diags.HasError() || !strings.Contains(diags[0].Detail(), "archive or hls") {
		t.Fatalf("missing destination diagnostics = %v", diags)
	}
}

func TestOfflineRecordingRuleUnsupportedFormatDiagnostics(t *testing.T) {
	const rules = "/v1/projects/p/recording/rules"
	for _, tc := range []struct {
		name, response, want string
		cleanup              int
		wantCleanup          string
	}{
		{"archive with bucket", `{"id":"r","format":"archive","bucketId":"b"}`, `format "archive" with bucketId "b"`, 204, `Rule "r" was removed`},
		{"hls without bucket", `{"id":"r","format":"hls","bucketId":null}`, `format "hls" with bucketId null`, 404, `Rule "r" was removed`},
		{"unknown format", `{"id":"r","format":"future","bucketId":null}`, `format "future" with bucketId null`, 403, `Cleanup failed for rule "r". Delete it manually before retrying. API error: 403 forbidden: deletion refused`},
		{"missing format and ID", `{"bucketId":null}`, `format "" with bucketId null`, 0, "omitted the rule ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodDelete {
					if tc.cleanup == 0 {
						t.Error("attempted cleanup without a rule ID")
						return
					}
					w.WriteHeader(tc.cleanup)
					if tc.cleanup == http.StatusForbidden {
						_, _ = w.Write([]byte(`{"code":"forbidden","message":"deletion refused"}`))
					}
					return
				}
				_, _ = w.Write([]byte(tc.response))
			}))
			defer server.Close()
			c, err := client.New(server.URL+"/v1", "token", "test")
			if err != nil {
				t.Fatal(err)
			}
			r := &recordingRuleResource{client: c}
			s := resourceSchema(t, r)
			plan := nullResourcePlan(t, s)
			model := recordingRuleModel{ProjectID: types.StringValue("p"), Archive: &recordingArchiveModel{RetentionDays: types.Int64Value(7)}}
			if diags := plan.Set(t.Context(), &model); diags.HasError() {
				t.Fatal(diags)
			}
			check := func(diags diag.Diagnostics, want ...string) {
				t.Helper()
				if !diags.HasError() {
					t.Fatal("expected unsupported destination error")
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
				t.Error("create stored an unsupported destination")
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
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("calls = %v, want %v", calls, want)
			}
		})
	}
}

func TestOfflineRecordingRuleForceDestroyBatchesAndDisablesFirst(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/projects/p/recording/rules/r":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["enabled"] != false {
				t.Errorf("disable body = %#v", body)
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/projects/p/recordings":
			if r.URL.Query().Get("rule") != "r" {
				t.Errorf("rule query = %q", r.URL.Query().Get("rule"))
			}
			if len(calls) == 2 {
				_, _ = w.Write([]byte(`{"status":"deleting","pending":2,"more":true}`))
			} else {
				_, _ = w.Write([]byte(`{"status":"deleting","pending":1,"more":false}`))
			}
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/projects/p/recording/rules/r":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &recordingRuleResource{}
	r.client = c
	s := resourceSchema(t, r)
	state := nullResourceState(t, s)
	model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), Prefix: types.StringValue("live"), Archive: &recordingArchiveModel{RetentionDays: types.Int64Value(7)}, Transcribe: types.BoolValue(false), Enabled: types.BoolValue(true), ForceDestroy: types.BoolValue(true), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("updated")}
	if diags := state.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	response := &frameworkresource.DeleteResponse{}
	r.Delete(context.Background(), frameworkresource.DeleteRequest{State: state}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("delete diagnostics: %v", response.Diagnostics)
	}
	if len(calls) != 4 || calls[0] != "PATCH /v1/projects/p/recording/rules/r?" {
		t.Fatalf("calls = %v", calls)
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
		{"no progress", true, drain, 200, `{"pending":0,"more":true}`, []string{"no progress"}},
		{"final delete billing failure", true, rule, 402, billing, []string{"API error: 402 payment_required"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPatch && r.URL.Path == rule && tc.force:
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodDelete && r.URL.RequestURI() == tc.failAt:
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				case r.Method == http.MethodDelete && r.URL.RequestURI() == drain && tc.force:
					_, _ = w.Write([]byte(`{"pending":1,"more":false}`))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			c, err := client.New(server.URL+"/v1", "token", "test")
			if err != nil {
				t.Fatal(err)
			}
			r := &recordingRuleResource{}
			r.client = c
			s := resourceSchema(t, r)
			state := nullResourceState(t, s)
			model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), Prefix: types.StringValue("live"), Archive: &recordingArchiveModel{RetentionDays: types.Int64Value(7)}, Enabled: types.BoolValue(true), ForceDestroy: types.BoolValue(tc.force), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("updated")}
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

// A newly created bucket leaves bucket_id unknown while the recording rule is
// planned. The omitted retention must not be copied from the managed archive
// state into the HLS update.
func TestOfflineRecordingRuleManagedToNewBucket(t *testing.T) {
	const ruleAddr = "kixel_recording_rule.test"
	const bucketAddr = "kixel_bucket.second"
	const base = "/v1/projects/p/"
	var mu sync.Mutex
	bucket := map[string]any{
		"id": "second", "endpoint": "https://s3.example.com", "bucket": "recordings-second", "region": "us",
		"prefix": "", "readable": false, "credentialsUpdatedAt": "created", "createdAt": "created", "updatedAt": "created",
	}
	rule := map[string]any{
		"id": "r", "prefix": "", "format": "archive", "retentionDays": 7.0,
		"transcribe": false, "enabled": true, "createdAt": "created", "updatedAt": "created",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		if r.Method != http.MethodGet && r.Method != http.MethodDelete {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode %s: %v", r.URL, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		switch r.Method + " " + r.URL.Path {
		case "POST " + base + "buckets":
			want := map[string]any{
				"endpoint": "https://s3.example.com", "bucket": "recordings-second", "region": "us", "prefix": "", "readable": false,
				"accessKeyId": "key", "secretAccessKey": "secret",
			}
			if !reflect.DeepEqual(body, want) {
				t.Errorf("unexpected bucket create: %v", body)
			}
		case "GET " + base + "buckets/second":
		case "POST " + base + "recording/rules":
			want := map[string]any{"enabled": true, "format": "archive", "prefix": "", "retentionDays": 7.0, "transcribe": false}
			if !reflect.DeepEqual(body, want) {
				t.Errorf("unexpected rule create: %v", body)
			}
		case "GET " + base + "recording/rules/r":
		case "PATCH " + base + "recording/rules/r":
			want := map[string]any{"bucketId": "second", "format": "hls", "retentionDays": nil}
			if !reflect.DeepEqual(body, want) {
				t.Errorf("unexpected migration patch: %v", body)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		case "DELETE " + base + "buckets/second", "DELETE " + base + "recording/rules/r":
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		for k, v := range body {
			switch r.Method + " " + r.URL.Path {
			case "PATCH " + base + "recording/rules/r":
				rule[k] = v
			}
		}
		if r.Method == http.MethodPatch && r.URL.Path == base+"recording/rules/r" {
			rule["updatedAt"] = "updated"
		}
		if strings.HasPrefix(r.URL.Path, base+"buckets") {
			_ = json.NewEncoder(w).Encode(bucket)
		} else {
			_ = json.NewEncoder(w).Encode(rule)
		}
	}))
	defer server.Close()
	config := func(withBucket bool) string {
		bucketConfig := ""
		if withBucket {
			bucketConfig = `
resource "kixel_bucket" "second" {
  project_id = "p"
  endpoint = "https://s3.example.com"
  bucket = "recordings-second"
  region = "us"
  access_key_id = "key"
  secret_access_key = "secret"
}
`
		}
		ruleConfig := "archive = {}"
		if withBucket {
			ruleConfig = "hls = { bucket_id = kixel_bucket.second.id }"
		}
		return fmt.Sprintf(`
provider "kixel" {
  token = "kixel_test"
  endpoint = %q
}
%s
resource "kixel_recording_rule" "test" {
  project_id = "p"
  %s
}
`, server.URL+"/v1", bucketConfig, ruleConfig)
	}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate),
		plancheck.ExpectUnknownValue(ruleAddr, tfjsonpath.New("hls").AtMapKey("bucket_id")),
		plancheck.ExpectKnownValue(ruleAddr, tfjsonpath.New("hls").AtMapKey("retention_days"), knownvalue.Null()),
	}}
	unitParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{Config: config(false), Check: resource.TestCheckResourceAttr(ruleAddr, "archive.retention_days", "7")},
			{Config: config(true), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr(ruleAddr, "archive.retention_days"),
				resource.TestCheckNoResourceAttr(ruleAddr, "hls.retention_days"),
				resource.TestCheckResourceAttrPair(ruleAddr, "hls.bucket_id", bucketAddr, "id"),
			)},
			{Config: config(true), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
}

func TestOfflineRecordingRuleReplacement(t *testing.T) {
	const addr = "kixel_recording_rule.test"
	mux := http.NewServeMux()
	rule := func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"r","prefix":"live","format":"archive","retentionDays":7,"transcribe":false,"enabled":true,"createdAt":"created","updatedAt":"original"}`))
	}
	mux.HandleFunc("POST /v1/projects/p/recording/rules", rule)
	mux.HandleFunc("GET /v1/projects/p/recording/rules/r", rule)
	mux.HandleFunc("DELETE /v1/projects/p/recording/rules/r", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	config := func(project, prefix, force string) string {
		return fmt.Sprintf(`provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_recording_rule" "test" {
  project_id = %q
  prefix = %q
  archive = {}
  force_destroy = %s
}`, server.URL+"/v1", project, prefix, force)
	}
	toggle := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
		plancheck.ExpectKnownValue(addr, tfjsonpath.New("updated_at"), knownvalue.StringExact("original")),
	}}
	refused := regexp.MustCompile(`Cannot change force_destroy during replacement`)
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true, Steps: []resource.TestStep{
		{Config: config("p", "live", "false")},
		{Config: config("p", "new", "true"), PlanOnly: true, ExpectError: refused},
		{Config: config("other", "live", "true"), PlanOnly: true, ExpectError: refused},
		{Config: config("p", "new", `timestamp() != ""`), PlanOnly: true, ExpectError: refused},
		{Config: strings.Replace(config("p", "live", "true"), "archive = {}", `archive = timestamp() != "" ? {} : null`, 1),
			PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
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
