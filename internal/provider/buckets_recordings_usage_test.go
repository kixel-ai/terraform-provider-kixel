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

	frameworkdatasource "github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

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
		{name: "padded default port", in: "https://s3.example.com:0443", out: "https://s3.example.com"},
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

func TestOfflineRecordingAndUsageValidation(t *testing.T) {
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
		{"managed preset", map[string]any{"retention_days": 2}, "Invalid archive retention"},
		{"HLS arbitrary days", map[string]any{"bucket_id": "b", "retention_days": 2}, ""},
		{"HLS maximum", map[string]any{"bucket_id": "b", "retention_days": 3650}, ""},
		{"HLS above maximum", map[string]any{"bucket_id": "b", "retention_days": 3651}, "3650"},
		{"unknown bucket", map[string]any{"bucket_id": tftypes.UnknownValue, "retention_days": 2}, ""},
		{"usage timestamp", map[string]any{"from": "2026-01-01"}, "Invalid RFC 3339 timestamp"},
		{"usage equal bounds", map[string]any{"from": "2026-01-01T00:00:00Z", "to": "2025-12-31T19:00:00-05:00"}, "Invalid usage time range"},
		{"usage reversed bounds", map[string]any{"from": "2026-02-01T00:00:00Z", "to": "2026-01-01T00:00:00Z"}, "Invalid usage time range"},
		{"usage filters", map[string]any{"meter": "future_meter", "tier": "future_tier", "from": tftypes.UnknownValue}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isUsage := strings.HasPrefix(tc.name, "usage ")
			s := schemas.ResourceSchemas["kixel_recording_rule"]
			if isUsage {
				s = schemas.DataSourceSchemas["kixel_usage"]
			}
			values := map[string]tftypes.Value{}
			tc.fields["project_id"] = "p"
			for _, a := range s.Block.Attributes {
				values[a.Name] = tftypes.NewValue(a.ValueType(), tc.fields[a.Name])
			}
			config, err := tfprotov6.NewDynamicValue(s.ValueType(), tftypes.NewValue(s.ValueType(), values))
			if err != nil {
				t.Fatal(err)
			}
			var diagnostics []*tfprotov6.Diagnostic
			if isUsage {
				resp, err := server.ValidateDataResourceConfig(t.Context(), &tfprotov6.ValidateDataResourceConfigRequest{TypeName: "kixel_usage", Config: &config})
				if err != nil {
					t.Fatal(err)
				}
				diagnostics = resp.Diagnostics
			} else {
				resp, err := server.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{TypeName: "kixel_recording_rule", Config: &config})
				if err != nil {
					t.Fatal(err)
				}
				diagnostics = resp.Diagnostics
			}
			var errors string
			for _, d := range diagnostics {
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
	old := bucketResourceModel{ProjectID: types.StringValue("p"), ID: types.StringValue("b"), Endpoint: types.StringValue("https://s3.example.com"), Bucket: types.StringValue("recordings"), Region: types.StringValue("us"), Prefix: types.StringValue("old/"), Readable: types.BoolValue(false), AccessKeyID: types.StringValue("old-key"), SecretAccessKey: types.StringValue("old-secret"), CreatedAt: types.StringValue("created"), UpdatedAt: types.StringValue("old"), CredentialsUpdatedAt: types.StringValue("old")}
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
		if r.URL.Path != "/v1/projects/p/recordings" || r.URL.Query().Get("rule") != "r" || r.URL.Query().Has("rule_id") || r.URL.Query().Get("limit") != "200" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"id":"rec-1","path":"live","format":"hls","status":"ended","transcriptStatus":"ready","ruleId":"r","bucketId":"bucket-1","objectPrefix":"recordings/","durationMs":123,"storageBytes":456,"startedAt":"2026-01-01T00:00:00Z","endedAt":"2026-01-01T00:01:00Z","expiresAt":null}],"nextCursor":null}`))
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
	var got recordingsDataModel
	if diags := response.State.Get(t.Context(), &got); diags.HasError() {
		t.Fatal(diags)
	}
	if len(got.Recordings) != 1 || got.Recordings[0].DurationMs.ValueInt64() != 123 || got.Recordings[0].StorageBytes.ValueInt64() != 456 || got.Recordings[0].TranscriptStatus.ValueString() != "ready" || !got.Recordings[0].ExpiresAt.IsNull() {
		t.Fatalf("recordings = %#v", got.Recordings)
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
		if q.Get("cursor") == "next" {
			_, _ = w.Write([]byte(`{"items":[{"start":"2026-01-02T00:00:00Z","project":"p","meter":"storage","tier":"byob","quantity":"10","costMicros":1}],"nextCursor":null}`))
			return
		}
		_, _ = w.Write([]byte(`{"granularity":"month","from":"2026-01-01T00:00:00Z","to":"2026-02-01T00:00:00Z","items":[{"start":"2026-01-01T00:00:00Z","project":"p","meter":"storage","tier":"byob","quantity":"123.45","costMicros":99,"eligibleQuantity":"12.3","eligibleCostMicros":7}],"nextCursor":"next"}`))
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
	if len(got.Items) != 2 || got.Items[0].EligibleQuantity.ValueString() != "12.3" || got.Items[0].EligibleCostMicros.ValueInt64() != 7 || !got.Items[1].EligibleQuantity.IsNull() || !got.Items[1].EligibleCostMicros.IsNull() {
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
	const byob = "bucket_id = kixel_bucket.test.id"
	hls := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(ruleAddr, "format", "hls"),
		resource.TestCheckResourceAttrPair(ruleAddr, "bucket_id", bucketAddr, "id"),
		resource.TestCheckNoResourceAttr(ruleAddr, "retention_days"),
	)
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionUpdate)}}
	steps := []resource.TestStep{
		{Config: config("first", byob), Check: hls},
		{ResourceName: bucketAddr, ImportState: true, ImportStateId: "p/b", ImportStateVerify: true, ImportStateVerifyIgnore: []string{"access_key_id", "secret_access_key"}},
		{Config: config("second", byob), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(bucketAddr, plancheck.ResourceActionUpdate), plancheck.ExpectResourceAction(ruleAddr, plancheck.ResourceActionNoop),
		}}, Check: resource.TestCheckResourceAttr(bucketAddr, "credentials_updated_at", "rotated")},
		{Config: config("second", "retention_days = 30"), ConfigPlanChecks: update, Check: resource.TestCheckResourceAttr(ruleAddr, "format", "archive")},
		{Config: config("second", ""), ConfigPlanChecks: update, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(ruleAddr, "retention_days", "7"),
			resource.TestCheckResourceAttr(ruleAddr, "refusal.reason", "payment_required"),
		)},
		{Config: config("second", byob), ConfigPlanChecks: update, Check: hls},
	}
	for _, edit := range [][2]string{{"s3.example.com", "s3.example.org"}, {`bucket = "recordings"`, `bucket = "other"`}, {`region = "us"`, `region = "eu"`}} {
		steps = append(steps, resource.TestStep{
			Config: strings.Replace(config("second", byob), edit[0], edit[1], 1), PlanOnly: true, ExpectNonEmptyPlan: true,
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
