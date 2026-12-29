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
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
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

func TestSimplifiedSchemas(t *testing.T) {
	recording := resourceSchema(t, &recordingRuleResource{}).Attributes
	format, ok := recording["format"].(resourceschema.StringAttribute)
	if !ok || format.Optional || format.Required || !format.Computed {
		t.Fatalf("format schema = %#v", format)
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

func TestProviderPlansRecordingRuleCreateWithoutPriorState(t *testing.T) {
	server, err := factories["kixel"]()
	if err != nil {
		t.Fatal(err)
	}
	schemaResp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ruleSchema := schemaResp.ResourceSchemas["kixel_recording_rule"]
	values := map[string]tftypes.Value{}
	for _, attribute := range ruleSchema.Block.Attributes {
		values[attribute.Name] = tftypes.NewValue(attribute.ValueType(), nil)
	}
	values["project_id"] = tftypes.NewValue(tftypes.String, "p")
	values["prefix"] = tftypes.NewValue(tftypes.String, "live")
	values["retention_days"] = tftypes.NewValue(tftypes.Number, 30)
	configValue := tftypes.NewValue(ruleSchema.ValueType(), values)
	dynamic, err := tfprotov6.NewDynamicValue(ruleSchema.ValueType(), configValue)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{TypeName: "kixel_recording_rule", Config: &dynamic, ProposedNewState: &dynamic})
	if err != nil {
		t.Fatal(err)
	}
	for _, diagnostic := range resp.Diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("unexpected plan error: %s: %s", diagnostic.Summary, diagnostic.Detail)
		}
	}
	planned, err := resp.PlannedState.Unmarshal(ruleSchema.ValueType())
	if err != nil {
		t.Fatal(err)
	}
	var plannedMap map[string]tftypes.Value
	if err := planned.As(&plannedMap); err != nil {
		t.Fatal(err)
	}
	format := plannedMap["format"]
	var formatString string
	if format.IsKnown() && !format.IsNull() {
		if err := format.As(&formatString); err != nil {
			t.Fatal(err)
		}
	}
	if !format.IsKnown() || format.IsNull() || formatString != "archive" {
		t.Fatalf("planned format = %v", format)
	}
}

func TestProviderLeavesDerivedValuesUnknownForUnknownBucket(t *testing.T) {
	server, err := factories["kixel"]()
	if err != nil {
		t.Fatal(err)
	}
	schemaResp, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ruleSchema := schemaResp.ResourceSchemas["kixel_recording_rule"]
	values := map[string]tftypes.Value{}
	for _, attribute := range ruleSchema.Block.Attributes {
		values[attribute.Name] = tftypes.NewValue(attribute.ValueType(), nil)
	}
	values["project_id"] = tftypes.NewValue(tftypes.String, "p")
	values["bucket_id"] = tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	configValue := tftypes.NewValue(ruleSchema.ValueType(), values)
	dynamic, err := tfprotov6.NewDynamicValue(ruleSchema.ValueType(), configValue)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{TypeName: "kixel_recording_rule", Config: &dynamic, ProposedNewState: &dynamic})
	if err != nil {
		t.Fatal(err)
	}
	for _, diagnostic := range resp.Diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("unexpected plan error: %s: %s", diagnostic.Summary, diagnostic.Detail)
		}
	}
	planned, err := resp.PlannedState.Unmarshal(ruleSchema.ValueType())
	if err != nil {
		t.Fatal(err)
	}
	var plannedMap map[string]tftypes.Value
	if err := planned.As(&plannedMap); err != nil {
		t.Fatal(err)
	}
	if plannedMap["format"].IsKnown() || plannedMap["retention_days"].IsKnown() {
		t.Fatalf("derived values became known: format=%v retention=%v", plannedMap["format"], plannedMap["retention_days"])
	}
}

func TestRecordingWireValuesDeriveFromBucket(t *testing.T) {
	format, ok := recordingFormatForBucket(types.StringValue("bucket-1"))
	if !ok || format != "hls" {
		t.Fatalf("format = %q, known = %t", format, ok)
	}
	format, ok = recordingFormatForBucket(types.StringNull())
	if !ok || format != "archive" {
		t.Fatalf("managed format = %q, known = %t", format, ok)
	}
	if _, ok := recordingFormatForBucket(types.StringUnknown()); ok {
		t.Fatal("unknown bucket format became known")
	}
	retention, ok := recordingRetentionForBucket(types.Int64Null(), types.StringValue("bucket-1"))
	if !ok || !retention.IsNull() {
		t.Fatalf("HLS retention = %v, known = %t", retention, ok)
	}
	retention, ok = recordingRetentionForBucket(types.Int64Null(), types.StringNull())
	if !ok || retention.ValueInt64() != 7 {
		t.Fatalf("archive retention = %v, known = %t", retention, ok)
	}
}

func nullResourcePlan(t *testing.T, s resourceschema.Schema) tfsdk.Plan {
	t.Helper()
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, attribute := range s.Attributes {
		values[name] = tftypes.NewValue(attribute.GetType().TerraformType(context.Background()), nil)
	}
	return tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), values)}
}

func nullResourceState(t *testing.T, s resourceschema.Schema) tfsdk.State {
	t.Helper()
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, attribute := range s.Attributes {
		values[name] = tftypes.NewValue(attribute.GetType().TerraformType(context.Background()), nil)
	}
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), values)}
}

func resourceSchema(t *testing.T, r frameworkresource.Resource) resourceschema.Schema {
	t.Helper()
	var response frameworkresource.SchemaResponse
	r.Schema(context.Background(), frameworkresource.SchemaRequest{}, &response)
	return response.Schema
}

func TestOfflineBucketFailedRotation(t *testing.T) {
	for _, patch := range []bool{false, true} {
		t.Run(fmt.Sprintf("patch_%t", patch), func(t *testing.T) {
			testBucketFailedRotation(t, patch)
		})
	}
}

func testBucketFailedRotation(t *testing.T, patch bool) {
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
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !reflect.DeepEqual(body, map[string]any{"accessKeyId": "new-key", "secretAccessKey": "new-secret"}) {
				t.Errorf("credential body = %#v, err = %v", body, err)
			}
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
	old := bucketResourceModel{
		ProjectID: types.StringValue("p"), ID: types.StringValue("b"),
		Endpoint: canonicalOriginValue{types.StringValue("https://s3.example.com")}, Bucket: types.StringValue("recordings"),
		Region: types.StringValue("us"), Prefix: types.StringValue("old/"), Readable: types.BoolValue(false),
		CredentialsVersion: types.StringValue("v1"), CredentialsUpdatedAt: types.StringValue("old"),
		CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("old"),
	}
	if diags := state.Set(context.Background(), &old); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	plan := nullResourcePlan(t, s)
	newModel := old
	if patch {
		newModel.Prefix = types.StringValue("new/")
		newModel.Readable = types.BoolValue(true)
	}
	newModel.CredentialsVersion = types.StringValue("v2")
	newModel.CredentialsUpdatedAt = types.StringUnknown()
	newModel.UpdatedAt = types.StringUnknown()
	if diags := plan.Set(context.Background(), &newModel); diags.HasError() {
		t.Fatalf("plan: %v", diags)
	}
	config := nullResourcePlan(t, s)
	newModel.AccessKeyID = types.StringValue("new-key")
	newModel.SecretAccessKey = types.StringValue("new-secret")
	if diags := config.Set(t.Context(), &newModel); diags.HasError() {
		t.Fatalf("config: %v", diags)
	}
	response := &frameworkresource.UpdateResponse{State: state}
	r.Update(t.Context(), frameworkresource.UpdateRequest{Plan: plan, State: state, Config: tfsdk.Config{Raw: config.Raw, Schema: s}}, response)
	if !response.Diagnostics.HasError() {
		t.Fatal("expected credential rotation error")
	}
	var got bucketResourceModel
	if diags := response.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("result state: %v", diags)
	}
	want := old
	wantCalls := []string{"PUT /v1/projects/p/buckets/b/credentials"}
	if patch {
		want.Prefix, want.Readable, want.UpdatedAt = newModel.Prefix, newModel.Readable, types.StringValue("patched")
		wantCalls = append([]string{"PATCH /v1/projects/p/buckets/b"}, wantCalls...)
	}
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("partial state = %#v, calls = %v", got, calls)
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
	model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), Prefix: types.StringValue("live"), Format: types.StringValue("archive"), RetentionDays: types.Int64Value(7), Transcribe: types.BoolValue(false), Enabled: types.BoolValue(true), ForceDestroy: types.BoolValue(true), Refusal: types.ObjectNull(refusalTypes), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("updated")}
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
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force_%t", force), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPatch && force {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.Method == http.MethodDelete && r.URL.Path == "/v1/projects/p/recordings" && force {
					_, _ = w.Write([]byte(`{"pending":1,"more":false}`))
					return
				}
				if r.Method != http.MethodDelete || r.URL.Path != "/v1/projects/p/recording/rules/r" {
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"invalid_state","message":"the rule holds recordings"}`))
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
			model := recordingRuleModel{ProjectID: types.StringValue("p"), ID: types.StringValue("r"), Prefix: types.StringValue("live"), Format: types.StringValue("archive"), RetentionDays: types.Int64Value(7), Enabled: types.BoolValue(true), ForceDestroy: types.BoolValue(force), Refusal: types.ObjectNull(refusalTypes), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("updated")}
			if diags := state.Set(context.Background(), &model); diags.HasError() {
				t.Fatalf("state: %v", diags)
			}
			response := &frameworkresource.DeleteResponse{}
			r.Delete(context.Background(), frameworkresource.DeleteRequest{State: state}, response)
			if !response.Diagnostics.HasError() {
				t.Fatal("expected refusal diagnostic")
			}
			if force && !strings.Contains(response.Diagnostics[0].Detail(), "concurrent") {
				t.Fatalf("detail = %s", response.Diagnostics[0].Detail())
			}
			if !force && !strings.Contains(response.Diagnostics[0].Detail(), "force_destroy") {
				t.Fatalf("detail = %s", response.Diagnostics[0].Detail())
			}
		})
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
		{"bucketId": "b", "format": "hls", "retentionDays": nil},
	}
	var patched, rotated bool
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
		case "PATCH " + base + "buckets/b":
			if patched || !reflect.DeepEqual(body, map[string]any{"prefix": "live/"}) {
				t.Errorf("unexpected bucket patch: %v", body)
			}
			patched = true
			bucket["prefix"], bucket["updatedAt"] = "live/", "patched"
		case "PUT " + base + "buckets/b/credentials":
			if !patched || rotated || !reflect.DeepEqual(body, map[string]any{"accessKeyId": "key", "secretAccessKey": "second"}) {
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
			if len(patches) == 1 {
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
	config := func(bucketConfig, ruleConfig string) string {
		return fmt.Sprintf(`
provider "kixel" {
  token = "kixel_test"
  endpoint = %q
}
variable "access_key_id" {
  type = string
  ephemeral = true
  default = "key"
}
resource "kixel_bucket" "test" {
  project_id = "p"
  endpoint = "https://s3.example.com"
  bucket = "recordings"
  region = "us"
  access_key_id = var.access_key_id
  %s
}
resource "kixel_recording_rule" "test" {
  project_id = "p"
  prefix = "live"
  %s
}
`, server.URL+"/v1", bucketConfig, ruleConfig)
	}
	const first = `secret_access_key = "first"
  credentials_version = "v1"`
	const unversioned = `secret_access_key = "second"`
	const patchedConfig = unversioned + `
  prefix = "live/"`
	const second = patchedConfig + `
  credentials_version = "v2"`
	const byob = "bucket_id = kixel_bucket.test.id"
	noKeys := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckNoResourceAttr(bucketAddr, "access_key_id"),
		resource.TestCheckNoResourceAttr(bucketAddr, "secret_access_key"),
	)
	keepTimestamp := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("credentials_updated_at"), knownvalue.StringExact("created")),
	}}
	hls := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(ruleAddr, "format", "hls"),
		resource.TestCheckResourceAttrPair(ruleAddr, "bucket_id", bucketAddr, "id"),
		resource.TestCheckNoResourceAttr(ruleAddr, "retention_days"),
	)
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate)}}
	steps := []resource.TestStep{
		{Config: config(first, byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("access_key_id"), knownvalue.Null()),
			plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("secret_access_key"), knownvalue.Null()),
		}}, Check: resource.ComposeAggregateTestCheckFunc(hls, noKeys, resource.TestCheckResourceAttr(bucketAddr, "credentials_version", "v1"))},
		{Config: config(unversioned, byob), ConfigPlanChecks: keepTimestamp, Check: resource.TestCheckNoResourceAttr(bucketAddr, "credentials_version")},
		{ResourceName: bucketAddr, ImportState: true, ImportStateId: "p/b", ImportStateVerify: true},
		{Config: config(unversioned, byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		{Config: config(patchedConfig, byob), ConfigPlanChecks: keepTimestamp, Check: resource.TestCheckResourceAttr(bucketAddr, "updated_at", "patched")},
		// An equivalent endpoint spelling must not hide a rotation or force replacement.
		{Config: strings.Replace(config(second, byob), "s3.example.com", "S3.EXAMPLE.COM:443/", 1), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("updated_at")),
			plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("credentials_updated_at")),
			plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionUpdate), plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionNoop),
		}}, Check: resource.ComposeAggregateTestCheckFunc(noKeys, resource.TestCheckResourceAttr(bucketAddr, "credentials_updated_at", "rotated"), resource.TestCheckResourceAttr(bucketAddr, "credentials_version", "v2"))},
		{Config: config(second, "retention_days = 30"), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(ruleAddr, "format", "archive")},
		{Config: config(second, ""), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(ruleAddr, "retention_days", "7"),
			resource.TestCheckResourceAttr(ruleAddr, "refusal.reason", "payment_required"),
		)},
		{Config: config(second, byob), ConfigPlanChecks: update, Check: hls},
		{
			Config: config(patchedConfig+"\n  credentials_version = terraform_data.version.output", byob) +
				`resource "terraform_data" "version" { input = "v3" }`,
			PlanOnly: true, ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
				plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("credentials_version")),
				plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("credentials_updated_at")),
			}},
		},
	}
	for _, edit := range [][2]string{{"s3.example.com", "s3.example.org"}, {`bucket = "recordings"`, `bucket = "other"`}, {`region = "us"`, `region = "eu"`}} {
		steps = append(steps, resource.TestStep{
			Config: strings.Replace(config(second, byob), edit[0], edit[1], 1), PlanOnly: true, ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionReplace)}},
		})
	}
	resource.Test(t, resource.TestCase{IsUnitTest: true, ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true, Steps: steps})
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
		ruleConfig := ""
		if withBucket {
			ruleConfig = "bucket_id = kixel_bucket.second.id"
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
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate)}}
	resource.Test(t, resource.TestCase{
		IsUnitTest: true, ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true,
		Steps: []resource.TestStep{
			{Config: config(false), Check: resource.TestCheckResourceAttr(ruleAddr, "retention_days", "7")},
			{Config: config(true), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ruleAddr, "format", "hls"),
				resource.TestCheckNoResourceAttr(ruleAddr, "retention_days"),
				resource.TestCheckResourceAttrPair(ruleAddr, "bucket_id", bucketAddr, "id"),
			)},
			{Config: config(true), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		},
	})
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
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: []resource.TestStep{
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
