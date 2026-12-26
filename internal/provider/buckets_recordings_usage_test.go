package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	frameworkdatasource "github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestBucketEndpointCanonicalization(t *testing.T) {
	tests := []struct {
		name string
		in   string
		out  string
	}{
		{name: "already canonical", in: "https://s3.example.com", out: "https://s3.example.com"},
		{name: "trailing slash", in: "https://s3.example.com/", out: "https://s3.example.com"},
		{name: "default port", in: "https://S3.EXAMPLE.COM:443/", out: "https://s3.example.com"},
		{name: "custom port", in: "https://s3.example.com:9443", out: "https://s3.example.com:9443"},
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

func TestOfflineRecordingsRuleFilterAndContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/p/recordings" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("rule"); got != "rule-1" {
			t.Errorf("rule = %q", got)
		}
		if got := r.URL.Query().Get("limit"); got != "200" {
			t.Errorf("limit = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"id":"rec-1","path":"live","format":"hls","status":"ended","transcriptStatus":"ready","ruleId":"rule-1","bucketId":"bucket-1","objectPrefix":"recordings/","durationMs":123,"storageBytes":456,"startedAt":"2026-01-01T00:00:00Z","endedAt":"2026-01-01T00:01:00Z","expiresAt":null}],"nextCursor":null}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	items, err := client.List[client.Recording](context.Background(), c, "/projects/p/recordings", url.Values{"rule": []string{"rule-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Path != "live" || items[0].StorageBytes != 456 || items[0].DurationMs == nil || *items[0].DurationMs != 123 {
		t.Fatalf("unexpected recordings %#v", items)
	}
}

func TestOfflineUsageLimitAndEligibleFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for key, want := range map[string]string{"limit": "10000", "granularity": "month", "meter": "storage", "tier": "byob"} {
			if got := q.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"granularity":"month","from":"2026-01-01T00:00:00Z","to":"2026-02-01T00:00:00Z","items":[{"start":"2026-01-01T00:00:00Z","project":"p","meter":"storage","tier":"byob","quantity":"123.45","costMicros":99,"eligibleQuantity":"12.3","eligibleCostMicros":7}],"nextCursor":null}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	var usage client.Usage
	err = c.Do(context.Background(), client.Request{Method: http.MethodGet, Path: "/projects/p/usage", Query: url.Values{"limit": []string{"10000"}, "granularity": []string{"month"}, "meter": []string{"storage"}, "tier": []string{"byob"}, "from": []string{"2026-01-01T00:00:00Z"}, "to": []string{"2026-02-01T00:00:00Z"}}, Out: &usage})
	if err != nil {
		t.Fatal(err)
	}
	if len(usage.Items) != 1 || usage.Items[0].EligibleQuantity == nil || usage.Items[0].EligibleCostMicros == nil {
		t.Fatalf("eligible fields missing: %#v", usage.Items)
	}
}

func TestProviderValidatesManagedRecordingRuleWithoutFormat(t *testing.T) {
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
	dynamic, err := tfprotov6.NewDynamicValue(ruleSchema.ValueType(), tftypes.NewValue(ruleSchema.ValueType(), values))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "kixel_recording_rule", Config: &dynamic})
	if err != nil {
		t.Fatal(err)
	}
	for _, diagnostic := range resp.Diagnostics {
		if diagnostic.Severity == tfprotov6.DiagnosticSeverityError {
			t.Fatalf("unexpected validation error: %s: %s", diagnostic.Summary, diagnostic.Detail)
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

func nullDataConfig(t *testing.T, s datasourceschema.Schema) tfsdk.Config {
	t.Helper()
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, attribute := range s.Attributes {
		values[name] = tftypes.NewValue(attribute.GetType().TerraformType(context.Background()), nil)
	}
	return tfsdk.Config{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), values)}
}

func nullDataState(t *testing.T, s datasourceschema.Schema) tfsdk.State {
	t.Helper()
	values := make(map[string]tftypes.Value, len(s.Attributes))
	for name, attribute := range s.Attributes {
		values[name] = tftypes.NewValue(attribute.GetType().TerraformType(context.Background()), nil)
	}
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), values)}
}

func dataSourceSchema(t *testing.T, d frameworkdatasource.DataSource) datasourceschema.Schema {
	t.Helper()
	var response frameworkdatasource.SchemaResponse
	d.Schema(context.Background(), frameworkdatasource.SchemaRequest{}, &response)
	return response.Schema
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
			if len(body) != 1 || body["prefix"] != "new/" {
				t.Errorf("patch body = %#v", body)
			}
			_, _ = w.Write([]byte(`{"id":"b","endpoint":"https://s3.example.com","bucket":"recordings","region":"us","prefix":"new/","readable":false,"credentialsUpdatedAt":"old","createdAt":"created","updatedAt":"patched"}`))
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
	old := bucketResourceModel{ProjectID: types.StringValue("p"), ID: types.StringValue("b"), Endpoint: types.StringValue("https://s3.example.com"), Bucket: types.StringValue("recordings"), Region: types.StringValue("us"), Prefix: types.StringValue("old/"), Readable: types.BoolValue(false), AccessKeyID: types.StringValue("old-key"), SecretAccessKey: types.StringValue("old-secret"), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("old"), CredentialsUpdatedAt: types.StringValue("old")}
	if diags := state.Set(context.Background(), &old); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	plan := nullResourcePlan(t, s)
	newModel := old
	newModel.Prefix = types.StringValue("new/")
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
	if got.Prefix.ValueString() != "new/" || got.SecretAccessKey.ValueString() != "old-secret" {
		t.Fatalf("partial state = %#v", got)
	}
	if len(calls) != 2 || calls[0] != "PATCH /v1/projects/p/buckets/b" || calls[1] != "PUT /v1/projects/p/buckets/b/credentials" {
		t.Fatalf("calls = %v", calls)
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

func TestOfflineRecordingsDataSourceSendsRuleQuery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("rule") != "r" || r.URL.Query().Get("rule_id") != "" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"nextCursor":null}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	d := &recordingsDataSource{}
	d.client = c
	s := dataSourceSchema(t, d)
	config := nullDataConfig(t, s)
	model := recordingsDataModel{ProjectID: types.StringValue("p"), RuleID: types.StringValue("r")}
	plan := tfsdk.Plan{Schema: s, Raw: config.Raw}
	if diags := plan.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("config: %v", diags)
	}
	config.Raw = plan.Raw
	response := &frameworkdatasource.ReadResponse{State: nullDataState(t, s)}
	d.Read(context.Background(), frameworkdatasource.ReadRequest{Config: config}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("read diagnostics: %v", response.Diagnostics)
	}
}

func TestOfflineUsageDataSourceReadSendsFiltersAndLimit(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		for key, want := range map[string]string{"limit": "10000", "granularity": "month", "meter": "storage", "tier": "byob", "from": "2026-01-01T00:00:00Z", "to": "2026-02-01T00:00:00Z"} {
			if q.Get(key) != want {
				t.Errorf("%s = %q, want %q", key, q.Get(key), want)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"granularity":"month","from":"2026-01-01T00:00:00Z","to":"2026-02-01T00:00:00Z","items":[{"start":"2026-01-01T00:00:00Z","project":"p","meter":"storage","tier":"byob","quantity":"123.45","costMicros":99,"eligibleQuantity":"12.3","eligibleCostMicros":7}],"nextCursor":null}`))
	}))
	defer server.Close()
	c, err := client.New(server.URL+"/v1", "token", "test")
	if err != nil {
		t.Fatal(err)
	}
	d := &usageDataSource{}
	d.client = c
	s := dataSourceSchema(t, d)
	config := nullDataConfig(t, s)
	model := usageDataModel{ProjectID: types.StringValue("p"), Granularity: types.StringValue("month"), From: types.StringValue("2026-01-01T00:00:00Z"), To: types.StringValue("2026-02-01T00:00:00Z"), Meter: types.StringValue("storage"), Tier: types.StringValue("byob")}
	plan := tfsdk.Plan{Schema: s, Raw: config.Raw}
	if diags := plan.Set(context.Background(), &model); diags.HasError() {
		t.Fatalf("config: %v", diags)
	}
	config.Raw = plan.Raw
	response := &frameworkdatasource.ReadResponse{State: nullDataState(t, s)}
	d.Read(context.Background(), frameworkdatasource.ReadRequest{Config: config}, response)
	if response.Diagnostics.HasError() {
		t.Fatalf("read diagnostics: %v", response.Diagnostics)
	}
	var got usageDataModel
	if diags := response.State.Get(context.Background(), &got); diags.HasError() {
		t.Fatalf("state: %v", diags)
	}
	if len(got.Items) != 1 || got.Items[0].EligibleQuantity.ValueString() != "12.3" {
		t.Fatalf("items = %#v", got.Items)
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
	old := bucketResourceModel{ProjectID: types.StringValue("p"), ID: types.StringValue("b"), Endpoint: types.StringValue("https://s3.example.com"), Bucket: types.StringValue("recordings"), Region: types.StringValue("us"), Prefix: types.StringValue("old/"), Readable: types.BoolValue(false), AccessKeyID: types.StringValue("old-key"), SecretAccessKey: types.StringValue("old-secret"), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("old"), CredentialsUpdatedAt: types.StringValue("old")}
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

func TestOfflineRecordingRuleDeleteRefusalDiagnostics(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force_%t", force), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPatch {
					w.WriteHeader(http.StatusNoContent)
					return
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
