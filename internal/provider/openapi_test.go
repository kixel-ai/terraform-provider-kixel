package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
)

// kin-openapi enables JSON Schema 2020-12 for OpenAPI 3.1. Ignore only the
// production server URL and authentication when serving on loopback.
var contract = sync.OnceValues(func() (routers.Router, error) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/openapi.json")
	if err != nil {
		return nil, err
	}
	if !doc.IsOpenAPI31OrLater() {
		return nil, fmt.Errorf("expected OpenAPI 3.1, got %s", doc.OpenAPI)
	}
	doc.Servers = nil
	return gorillamux.NewRouter(doc)
})

func validateRequest(r *http.Request) (*openapi3filter.RequestValidationInput, error) {
	router, err := contract()
	if err != nil {
		return nil, err
	}
	route, params, err := router.FindRoute(r)
	if err != nil {
		return nil, err
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	// /v1 rejects undeclared parameters, even on operations with no query.
	for name := range query {
		if route.Operation.Parameters.GetByInAndName("query", name) == nil && route.PathItem.Parameters.GetByInAndName("query", name) == nil {
			return nil, fmt.Errorf("undeclared query parameter %q", name)
		}
	}
	input := &openapi3filter.RequestValidationInput{
		Request: r, PathParams: params, QueryParams: query, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc, RejectWhenRequestBodyNotSpecified: true, SkipSettingDefaults: true},
	}
	return input, openapi3filter.ValidateRequest(r.Context(), input)
}

func validateResponse(in *openapi3filter.RequestValidationInput, reply mockReply) error {
	// The default response documents failures only. Never accept it for
	// undocumented success codes, even if the body looks like an ApiError.
	if reply.status < 400 && in.Route.Operation.Responses.Status(reply.status) == nil {
		return fmt.Errorf("undeclared response status %d", reply.status)
	}
	if reply.status == http.StatusNoContent && reply.body != "" {
		return fmt.Errorf("unexpected body for 204")
	}
	out := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: in, Status: reply.status, Header: http.Header{"Content-Type": {"application/json"}},
		Options: &openapi3filter.Options{IncludeResponseStatus: true, ExcludeResponseBody: reply.skipBodyValidation},
	}
	return openapi3filter.ValidateResponse(in.Request.Context(), out.SetBodyBytes([]byte(reply.body)))
}

func TestOpenAPIRequest(t *testing.T) {
	const project = "/v1/projects/demo-project"
	for _, tc := range []struct {
		name, method, path, body, media string
		valid                           bool
	}{
		{"create", "POST", "/v1/projects", `{"name":"Demo"}`, "application/json", true},
		{"unknown field", "POST", "/v1/projects", `{"name":"Demo","typo":1}`, "application/json", false},
		{"clear", "PATCH", project + "/limits", `{"token":null}`, "application/json", true},
		{"non-nullable", "PATCH", project, `{"name":null}`, "application/json", false},
		{"wrong type", "PATCH", project + "/limits", `{"remote":"1"}`, "application/json", false},
		{"wrong media", "PATCH", project, `{"name":"Demo"}`, "text/plain", false},
		{"declared query", "DELETE", project + "/recordings?rule=r", "", "", true},
		{"unknown query", "DELETE", project + "/recordings?rule=r&typo=1", "", "", false},
		{"missing query", "DELETE", project + "/recordings", "", "", false},
		{"removed route", "GET", project + "/removed", "", "", false},
		{"wrong method", "PUT", project, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.media != "" {
				req.Header.Set("Content-Type", tc.media)
			}
			if _, err := validateRequest(req); (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}

func TestOpenAPIResponse(t *testing.T) {
	req := httptest.NewRequest("GET", "/v1/projects/demo-project", nil)
	in, err := validateRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		reply mockReply
		valid bool
	}{
		{"stale response", mockReply{status: 200, body: `{"id":"demo-project"}`}, false},
		{"bad status", mockReply{status: 201, body: `{"code":"invalid","message":"error"}`}, false},
		{"billing URL", mockReply{status: 402, body: `{"code":"payment_required","message":"payment required","billingUrl":"https://kixel.ai/billing"}`}, true},
		{"outage", mockReply{status: 503}, false},
		{"intentional outage", mockReply{status: 503, skipBodyValidation: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateResponse(in, tc.reply); (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}
