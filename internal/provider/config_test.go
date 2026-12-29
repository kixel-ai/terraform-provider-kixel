package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestResolveEndpoint(t *testing.T) {
	const staging = "https://api.kixel.wtf/v1"
	for _, tc := range []struct {
		name, env string
		endpoint  types.String
		want      string
	}{
		{"production", "", types.StringNull(), "https://api.kixel.ai/v1"},
		{"staging", staging, types.StringNull(), staging},
		{"explicit", staging, types.StringValue("http://localhost/v1"), "http://localhost/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KIXEL_ENDPOINT", tc.env)
			config := providerModel{Endpoint: tc.endpoint}
			resolveConfig(&config)
			if got := config.Endpoint.ValueString(); got != tc.want {
				t.Fatalf("endpoint = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateProviderConfig(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		endpoint, token       any
		envEndpoint, envToken string
		want                  string
	}{
		{name: "offline without credentials"},
		{name: "plaintext API", endpoint: "http://api.kixel.ai/v1", want: "endpoint"},
		{name: "plaintext environment", envEndpoint: "http://example.test/v1", want: "endpoint"},
		{name: "uppercase localhost", endpoint: "http://LOCALHOST:8080/v1", want: "endpoint"},
		{name: "absolute localhost", endpoint: "http://localhost.:8080/v1", want: "endpoint"},
		{name: "localhost", endpoint: "http://localhost:8080/v1"},
		{name: "loopback IPv4", endpoint: "http://127.0.0.1/v1"},
		{name: "loopback IPv6", envEndpoint: "http://[::1]/v1"},
		{name: "endpoint", endpoint: "https://user:secret@example.test/v1", want: "endpoint"},
		{name: "token", token: "secret\n", want: "token"},
		{name: "empty token", token: "", want: "token"},
		{name: "environment endpoint", envEndpoint: "https://example.test/v1?secret", want: "endpoint"},
		{name: "environment token", envToken: "secret\t", want: "token"},
		{name: "override", endpoint: "https://example.test/v1/", token: "kixel_test", envEndpoint: "bad", envToken: "bad token"},
		{name: "unknown overrides", endpoint: tftypes.UnknownValue, token: tftypes.UnknownValue, envEndpoint: "bad", envToken: "bad token"},
		{name: "known token with unknown endpoint", endpoint: tftypes.UnknownValue, token: "secret\n", want: "token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("KIXEL_ENDPOINT", tc.envEndpoint)
			t.Setenv("KIXEL_TOKEN", tc.envToken)
			server, err := factories["kixel"]()
			if err != nil {
				t.Fatal(err)
			}
			typ := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"token": tftypes.String, "endpoint": tftypes.String}}
			config, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, map[string]tftypes.Value{
				"token":    tftypes.NewValue(tftypes.String, tc.token),
				"endpoint": tftypes.NewValue(tftypes.String, tc.endpoint),
			}))
			if err != nil {
				t.Fatal(err)
			}
			resp, err := server.ValidateProviderConfig(t.Context(), &tfprotov6.ValidateProviderConfigRequest{Config: &config})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" && len(resp.Diagnostics) == 0 {
				return
			}
			if tc.want == "" || len(resp.Diagnostics) != 1 {
				t.Fatalf("want error on %q, got %v", tc.want, resp.Diagnostics)
			}
			d := resp.Diagnostics[0]
			if d.Severity != tfprotov6.DiagnosticSeverityError || !tftypes.NewAttributePath().WithAttributeName(tc.want).Equal(d.Attribute) || strings.Contains(d.Summary+d.Detail, "secret") {
				t.Fatalf("unexpected diagnostic: %+v", d)
			}
		})
	}
}
