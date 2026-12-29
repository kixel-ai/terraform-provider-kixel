package provider

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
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

func TestOfflineBucketFailedRotation(t *testing.T) {
	for _, patch := range []bool{false, true} {
		t.Run(fmt.Sprintf("patch_%t", patch), func(t *testing.T) {
			testBucketFailedRotation(t, patch)
		})
	}
}

func testBucketFailedRotation(t *testing.T, patch bool) {
	mock, server := newMockV1(t)
	mock.buckets["b"] = client.Bucket{ID: "b", Endpoint: "https://s3.example.com", Bucket: "recordings", Region: "us", Prefix: "old/", CredentialsUpdatedAt: createdAt, CreatedAt: createdAt, UpdatedAt: createdAt}
	mock.inject("PUT /v1/projects/p/buckets/b/credentials", failure(400, "invalid_request", "bad credentials"))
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
		CredentialsVersion: types.StringValue("v1"), CredentialsUpdatedAt: types.StringValue(createdAt),
		CreatedAt: types.StringValue(createdAt), UpdatedAt: types.StringValue(createdAt),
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
		want.Prefix, want.Readable, want.UpdatedAt = newModel.Prefix, newModel.Readable, types.StringValue(patchedAt)
		mock.checkBodies("PATCH /v1/projects/p/buckets/b", `{"prefix":"new/","readable":true}`)
		wantCalls = append([]string{"PATCH /v1/projects/p/buckets/b"}, wantCalls...)
	}
	calls := mock.routes()
	mock.checkBodies("PUT /v1/projects/p/buckets/b/credentials", `{"accessKeyId":"new-key","secretAccessKey":"new-secret"}`)
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("partial state = %#v, calls = %v", got, calls)
	}
}

// Exercise Terraform's actual plan/apply cycle, including a reference that
// only resolves once the bucket is created and a retention-only reset.
func TestOfflineBucketAndRuleLifecycle(t *testing.T) {
	const bucketAddr = "kixel_bucket.test"
	const ruleAddr = "kixel_recording_rule.test"
	mock, server := newMockV1(t)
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
	const byob = "hls = { bucket_id = kixel_bucket.test.id }"
	noKeys := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckNoResourceAttr(bucketAddr, "access_key_id"),
		resource.TestCheckNoResourceAttr(bucketAddr, "secret_access_key"),
	)
	keepTimestamp := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("credentials_updated_at"), knownvalue.StringExact(createdAt)),
	}}
	hls := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttrPair(ruleAddr, "hls.bucket_id", bucketAddr, "id"),
		resource.TestCheckNoResourceAttr(ruleAddr, "hls.retention_days"),
		resource.TestCheckNoResourceAttr(ruleAddr, "archive.retention_days"),
	)
	importRule := resource.TestStep{ResourceName: ruleAddr, ImportState: true, ImportStateId: "p/r", ImportStateVerify: true}
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate)}}
	steps := []resource.TestStep{
		{Config: config(first, byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("access_key_id"), knownvalue.Null()),
			plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("secret_access_key"), knownvalue.Null()),
		}}, Check: resource.ComposeAggregateTestCheckFunc(hls, noKeys, resource.TestCheckResourceAttr(bucketAddr, "credentials_version", "v1"))},
		{Config: config(unversioned, byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("credentials_updated_at"), knownvalue.StringExact(createdAt)),
			plancheck.ExpectKnownValue(bucketAddr, tfjsonpath.New("updated_at"), knownvalue.StringExact(createdAt)),
		}}, Check: resource.TestCheckNoResourceAttr(bucketAddr, "credentials_version")},
		importRule,
		{ResourceName: bucketAddr, ImportState: true, ImportStateId: "p/b", ImportStateVerify: true},
		{Config: config(unversioned, byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
		{Config: config(patchedConfig, byob), ConfigPlanChecks: keepTimestamp, Check: resource.TestCheckResourceAttr(bucketAddr, "updated_at", patchedAt)},
		// An equivalent endpoint spelling must not hide a rotation or force replacement.
		{Config: strings.Replace(config(second, byob), "s3.example.com", "S3.EXAMPLE.COM:443/", 1), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("updated_at")),
			plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("credentials_updated_at")),
			plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionUpdate), plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionNoop),
		}}, Check: resource.ComposeAggregateTestCheckFunc(noKeys, resource.TestCheckResourceAttr(bucketAddr, "credentials_updated_at", rotatedAt), resource.TestCheckResourceAttr(bucketAddr, "credentials_version", "v2"))},
		{Config: config(second, "archive = { retention_days = 30 }"), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(ruleAddr, "archive.retention_days", "30"),
			resource.TestCheckNoResourceAttr(ruleAddr, "hls.bucket_id"),
		)},
		importRule,
		{Config: config(second, "archive = {}"), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(ruleAddr, "archive.retention_days", "7")},
		{Config: config(second, "hls = { bucket_id = kixel_bucket.test.id, retention_days = 7 }"), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(ruleAddr, "hls.retention_days", "7")},
		{Config: config(second, byob), ConfigPlanChecks: update, Check: hls},
		{
			Config: config(patchedConfig+"\n  credentials_version = terraform_data.version.output", byob) +
				`resource "terraform_data" "version" { input = "v3" }`,
			PlanOnly: true, ExpectNonEmptyPlan: true,
			ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
				plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("credentials_version")),
				plancheck.ExpectUnknownValue(bucketAddr, tfjsonpath.New("updated_at")),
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
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, PreventPostDestroyRefresh: true, Steps: steps})
	mock.checkBodies("POST /v1/projects/p/buckets", `{"endpoint":"https://s3.example.com","bucket":"recordings","region":"us","prefix":"","readable":false,"accessKeyId":"key","secretAccessKey":"first"}`)
	mock.checkBodies("PATCH /v1/projects/p/buckets/b", `{"prefix":"live/"}`)
	mock.checkBodies("PUT /v1/projects/p/buckets/b/credentials", `{"accessKeyId":"key","secretAccessKey":"second"}`)
	mock.checkBodies("POST /v1/projects/p/recording/rules", `{"bucketId":"b","format":"hls","enabled":true,"transcribe":false,"prefix":"live"}`)
	mock.checkBodies("PATCH /v1/projects/p/recording/rules/r",
		`{"bucketId":null,"format":"archive","retentionDays":30}`,
		`{"retentionDays":7}`,
		`{"bucketId":"b","format":"hls","retentionDays":7}`,
		`{"retentionDays":null}`)
}

func TestBucketOriginPlans(t *testing.T) {
	_, server := newMockV1(t)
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
			plancheck.ExpectKnownValue(addr, tfjsonpath.New("updated_at"), knownvalue.StringExact(createdAt)),
			plancheck.ExpectKnownValue(addr, tfjsonpath.New("credentials_updated_at"), knownvalue.StringExact(createdAt)),
		}}},
		{Config: config("https://s3.example.com:9443"), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace),
		}}},
	}})
}
