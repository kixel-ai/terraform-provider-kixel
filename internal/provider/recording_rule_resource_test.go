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
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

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

func TestOfflineRecordingRuleValidation(t *testing.T) {
	server, err := factories["kixel"]()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		fields map[string]any
		want   string
	}{
		{"managed", map[string]any{"retention_days": 30}, ""},
		{"HLS arbitrary days", map[string]any{"bucket_id": "b", "retention_days": 2}, ""},
		{"HLS maximum", map[string]any{"bucket_id": "b", "retention_days": 3650}, ""},
		{"HLS above maximum", map[string]any{"bucket_id": "b", "retention_days": 3651}, "3650"},
		{"unknown bucket", map[string]any{"bucket_id": tftypes.UnknownValue, "retention_days": 2}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := schemas.ResourceSchemas["kixel_recording_rule"]
			values := map[string]tftypes.Value{}
			tc.fields["project_id"] = "p"
			for _, a := range s.Block.Attributes {
				values[a.Name] = tftypes.NewValue(a.ValueType(), tc.fields[a.Name])
			}
			config, err := tfprotov6.NewDynamicValue(s.ValueType(), tftypes.NewValue(s.ValueType(), values))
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
	unitParallelTest(t, resource.TestCase{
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
