package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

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
