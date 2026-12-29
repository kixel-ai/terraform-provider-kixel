package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestBucketEndpointCanonicalization(t *testing.T) {
	const origin = "https://s3.example.com"
	for _, other := range []string{
		"http://s3.example.com", "https://user@s3.example.com",
		origin + "/key", origin + "//", origin + "?query", origin + "#fragment",
	} {
		if sameBucketOrigin(origin, other) {
			t.Errorf("unexpectedly treated %q as %q", other, origin)
		}
	}
	tests := []struct {
		name string
		in   string
		out  string
	}{
		{name: "already canonical", in: "https://s3.example.com", out: "https://s3.example.com"},
		{name: "trailing slash", in: "https://s3.example.com/", out: "https://s3.example.com"},
		{name: "default port", in: "https://S3.EXAMPLE.COM:443/", out: "https://s3.example.com"},
		{name: "padded default port", in: "https://s3.example.com:0443", out: "https://s3.example.com"},
		{name: "custom port", in: "https://s3.example.com:9443", out: "https://s3.example.com:9443"},
		{name: "absolute domain", in: "https://S3.EXAMPLE.COM./", out: "https://s3.example.com."},
		{name: "international domain", in: "https://bücher.example/", out: "https://xn--bcher-kva.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := canonicalBucketEndpoint(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.out {
				t.Fatalf("got %q, want %q", got, tt.out)
			}
		})
	}
}

func TestOfflineBucketPartialRotationState(t *testing.T) {
	calls := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodPatch:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if len(body) != 2 || body["prefix"] != "new/" || body["readable"] != true {
				t.Errorf("patch body = %#v", body)
			}
			_, _ = w.Write([]byte(`{"id":"b","endpoint":"https://s3.example.com","bucket":"recordings","region":"us","prefix":"new/","readable":true,"credentialsUpdatedAt":"old","createdAt":"created","updatedAt":"patched"}`))
		case http.MethodPut:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"invalid","message":"bad credentials"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &bucketResource{}
	r.client = c
	s := resourceSchema(t, r)
	state := nullResourceState(t, s)
	old := bucketResourceModel{ProjectID: types.StringValue("p"), ID: types.StringValue("b"), Endpoint: canonicalOriginValue{types.StringValue("https://s3.example.com")}, Bucket: types.StringValue("recordings"), Region: types.StringValue("us"), Prefix: types.StringValue("old/"), Readable: types.BoolValue(false), AccessKeyID: types.StringValue("old-key"), SecretAccessKey: types.StringValue("old-secret"), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("old"), CredentialsUpdatedAt: types.StringValue("old")}
	if diags := state.Set(context.Background(), &old); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	plan := nullResourcePlan(t, s)
	newModel := old
	newModel.Prefix = types.StringValue("new/")
	newModel.Readable = types.BoolValue(true)
	newModel.AccessKeyID = types.StringValue("new-key")
	newModel.SecretAccessKey = types.StringValue("new-secret")
	if diags := plan.Set(context.Background(), &newModel); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	response := &frameworkresource.UpdateResponse{State: state}
	r.Update(context.Background(), frameworkresource.UpdateRequest{Plan: plan, State: state}, response)
	if !response.Diagnostics.HasError() {
		t.Fatal("expected credential rotation error")
	}
	var got bucketResourceModel
	if diags := response.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("result state: %v", diags)
	}
	if got.Prefix.ValueString() != "new/" || !got.Readable.ValueBool() || got.UpdatedAt.ValueString() != "patched" || !got.AccessKeyID.Equal(old.AccessKeyID) || !got.SecretAccessKey.Equal(old.SecretAccessKey) {
		t.Fatalf("partial state = %#v", got)
	}
	if len(calls) != 2 || calls[0] != "PATCH /v1/projects/p/buckets/b" || calls[1] != "PUT /v1/projects/p/buckets/b/credentials" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestOfflineCredentialOnlyRotationSkipsPatch(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid","message":"bad credentials"}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	r := &bucketResource{}
	r.client = c
	s := resourceSchema(t, r)
	state := nullResourceState(t, s)
	old := bucketResourceModel{ProjectID: types.StringValue("p"), ID: types.StringValue("b"), Endpoint: canonicalOriginValue{types.StringValue("https://s3.example.com")}, Bucket: types.StringValue("recordings"), Region: types.StringValue("us"), Prefix: types.StringValue("old/"), Readable: types.BoolValue(false), AccessKeyID: types.StringValue("old-key"), SecretAccessKey: types.StringValue("old-secret"), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("old"), CredentialsUpdatedAt: types.StringValue("old")}
	if diags := state.Set(context.Background(), &old); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	plan := nullResourcePlan(t, s)
	changed := old
	changed.SecretAccessKey = types.StringValue("new-secret")
	if diags := plan.Set(context.Background(), &changed); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	response := &frameworkresource.UpdateResponse{State: state}
	r.Update(context.Background(), frameworkresource.UpdateRequest{Plan: plan, State: state}, response)
	if !response.Diagnostics.HasError() || len(calls) != 1 || calls[0] != "PUT /v1/projects/p/buckets/b/credentials" {
		t.Fatalf("diagnostics=%v calls=%v", response.Diagnostics, calls)
	}
}

// Exercise Terraform's actual plan/apply cycle, including a reference that
// only resolves once the bucket is created and a retention-only reset.
func TestOfflineBucketAndRuleLifecycle(t *testing.T) {
	const bucketAddr = "kixel_bucket.test"
	const ruleAddr = "kixel_recording_rule.test"
	const base = "/v1/projects/p/"
	var mu sync.Mutex
	bucket := map[string]any{"id": "b", "createdAt": "created", "updatedAt": "created", "credentialsUpdatedAt": "created"}
	rule := map[string]any{"id": "r", "createdAt": "created", "updatedAt": "created"}
	patches := []map[string]any{
		{"bucketId": nil, "format": "archive", "retentionDays": 30.0},
		{"retentionDays": 7.0},
		{"bucketId": "b", "format": "hls", "retentionDays": 7.0},
		{"retentionDays": nil},
	}
	var rotated bool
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
			if body["accessKeyId"] != "key" || body["secretAccessKey"] != "first" {
				t.Errorf("missing initial credentials")
			}
			for _, key := range []string{"endpoint", "bucket", "region", "prefix", "readable"} {
				bucket[key] = body[key]
			}
		case "GET " + base + "buckets/b":
		case "PUT " + base + "buckets/b/credentials":
			if rotated || !reflect.DeepEqual(body, map[string]any{"accessKeyId": "key", "secretAccessKey": "second"}) {
				t.Errorf("unexpected rotation")
			}
			rotated = true
			bucket["credentialsUpdatedAt"], bucket["updatedAt"] = "rotated", "rotated"
		case "POST " + base + "recording/rules":
			if !reflect.DeepEqual(body, map[string]any{"bucketId": "b", "format": "hls", "enabled": true, "transcribe": false, "prefix": "live"}) {
				t.Errorf("initial HLS rule: %v", body)
			}
			for k, v := range body {
				rule[k] = v
			}
		case "GET " + base + "recording/rules/r":
		case "PATCH " + base + "recording/rules/r":
			if len(patches) == 0 || !reflect.DeepEqual(body, patches[0]) {
				t.Errorf("unexpected rule patch: %v, remaining patches: %v", body, patches)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			patches = patches[1:]
			for k, v := range body {
				rule[k] = v
			}
			if len(patches) == 2 {
				rule["refusal"] = map[string]any{"reason": "payment_required", "by": "source", "since": "refused"}
			}
			rule["updatedAt"] = fmt.Sprintf("revision-%d", len(patches))
		case "DELETE " + base + "buckets/b", "DELETE " + base + "recording/rules/r":
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasPrefix(r.URL.Path, base+"buckets") {
			_ = json.NewEncoder(w).Encode(bucket)
		} else {
			_ = json.NewEncoder(w).Encode(rule)
		}
	}))
	defer server.Close()
	config := func(secret, ruleConfig string) string {
		return fmt.Sprintf(`
provider "kixel" {
  token = "kixel_test"
  endpoint = %q
}
resource "kixel_bucket" "test" {
  project_id = "p"
  endpoint = "https://s3.example.com"
  bucket = "recordings"
  region = "us"
  access_key_id = "key"
  secret_access_key = %q
}
resource "kixel_recording_rule" "test" {
  project_id = "p"
  prefix = "live"
  %s
}
`, server.URL+"/v1", secret, ruleConfig)
	}
	const byob = "hls = { bucket_id = kixel_bucket.test.id }"
	hls := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttrPair(ruleAddr, "hls.bucket_id", bucketAddr, "id"),
		resource.TestCheckNoResourceAttr(ruleAddr, "hls.retention_days"),
		resource.TestCheckNoResourceAttr(ruleAddr, "archive.retention_days"),
	)
	importRule := resource.TestStep{ResourceName: ruleAddr, ImportState: true, ImportStateId: "p/r", ImportStateVerify: true}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate)}}
	steps := []resource.TestStep{
		{Config: config("first", byob), Check: hls},
		importRule,
		{ResourceName: bucketAddr, ImportState: true, ImportStateId: "p/b", ImportStateVerify: true, ImportStateVerifyIgnore: []string{"access_key_id", "secret_access_key"}},
		{Config: config("second", byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionUpdate), plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionNoop),
		}}, Check: resource.TestCheckResourceAttr(bucketAddr, "credentials_updated_at", "rotated")},
		{Config: config("second", "archive = { retention_days = 30 }"), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(ruleAddr, "archive.retention_days", "30"),
			resource.TestCheckNoResourceAttr(ruleAddr, "hls.bucket_id"),
		)},
		importRule,
		{Config: config("second", "archive = {}"), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(ruleAddr, "archive.retention_days", "7")},
		{Config: config("second", "hls = { bucket_id = kixel_bucket.test.id, retention_days = 7 }"), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(ruleAddr, "hls.retention_days", "7")},
		{Config: config("second", byob), ConfigPlanChecks: update, Check: hls},
	}
	for _, edit := range [][2]string{{"s3.example.com", "s3.example.org"}, {`bucket = "recordings"`, `bucket = "other"`}, {`region = "us"`, `region = "eu"`}} {
		steps = append(steps, resource.TestStep{
			Config: strings.Replace(config("second", byob), edit[0], edit[1], 1), PlanOnly: true, ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionReplace)}},
		})
	}
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true, Steps: steps})
}

func TestBucketOriginPlans(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case http.MethodPost, http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"b","endpoint":"https://s3.example.com","bucket":"recordings","region":"","prefix":"","readable":false,"createdAt":"created","updatedAt":"updated","credentialsUpdatedAt":"rotated"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	config := func(endpoint string) string {
		return fmt.Sprintf(`provider "kixel" {
  token = "kixel_test"
  endpoint = %q
}
resource "kixel_bucket" "test" {
  project_id = "p"
  endpoint = %q
  bucket = "recordings"
  access_key_id = "key"
  secret_access_key = "secret"
}`, server.URL+"/v1", endpoint)
	}
	const addr = "kixel_bucket.test"
	const original = "https://S3.EXAMPLE.COM:443/"
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
		{Config: config(original), Check: resource.TestCheckResourceAttr(addr, "endpoint", original)},
		{Config: config("https://s3.example.com"), PlanOnly: true, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
			plancheck.ExpectEmptyPlan(),
			plancheck.ExpectKnownValue(addr, tfjsonpath.New("updated_at"), knownvalue.StringExact("updated")),
			plancheck.ExpectKnownValue(addr, tfjsonpath.New("credentials_updated_at"), knownvalue.StringExact("rotated")),
		}}},
		{Config: config("https://s3.example.com:9443"), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
		}}},
	}})
}
