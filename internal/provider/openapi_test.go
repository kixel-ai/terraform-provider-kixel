package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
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

// Call every operation on the client and match what it sent against the
// contract, parsed here by kin-openapi rather than the generator's ogen.
func TestOpenAPIOperations(t *testing.T) {
	router, err := contract()
	if err != nil {
		t.Fatal(err)
	}
	methods := reflect.TypeFor[*client.Client]()
	if methods.NumMethod() == 0 {
		t.Fatal("the client has no operations")
	}
	for i := range methods.NumMethod() {
		method := methods.Method(i)
		t.Run(method.Name, func(t *testing.T) {
			t.Parallel()
			var keys []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				keys = append(keys, r.Header.Get("Idempotency-Key"))
				route, params, err := router.FindRoute(r)
				if err != nil {
					t.Errorf("%s %s: %v", r.Method, r.URL, err)
					return
				}
				op := route.Operation
				if !strings.EqualFold(op.OperationID, method.Name) {
					t.Errorf("%s %s reached %s", r.Method, r.URL, op.OperationID)
				}
				// Arguments are numbered in order: path parameters, then queries.
				for name, want := range map[string]string{"oid": "arg-1", "pid": "arg-1", "id": "arg-2"} {
					if got, ok := params[name]; ok && got != want {
						t.Errorf("%s = %q, want %q", name, got, want)
					}
				}
				query := r.URL.Query()
				for name := range query {
					if op.Parameters.GetByInAndName("query", name) == nil {
						t.Errorf("undeclared query parameter %q", name)
					}
				}
				for _, p := range op.Parameters {
					if p.Value.In == "query" && p.Value.Required && query.Get(p.Value.Name) == "" {
						t.Errorf("missing query parameter %q", p.Value.Name)
					}
				}
				if (r.ContentLength > 0) != (op.RequestBody != nil) {
					t.Errorf("body length %d, declared body %t", r.ContentLength, op.RequestBody != nil)
				}
				if declared := op.Parameters.GetByInAndName("header", "Idempotency-Key") != nil; declared != (keys[0] != "") {
					t.Errorf("Idempotency-Key = %q, declared %t", keys[0], declared)
				}
				// Only a repeatable request retries an ambiguous 500.
				if len(keys) == 1 {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = w.Write([]byte("{}"))
			}))
			defer server.Close()
			c, err := client.New(server.URL+"/v1", "kixel_test", "test")
			if err != nil {
				t.Fatal(err)
			}
			args := []reflect.Value{reflect.ValueOf(c), reflect.ValueOf(t.Context())}
			for i := len(args); i < method.Type.NumIn(); i++ {
				arg := method.Type.In(i)
				switch arg.Kind() {
				case reflect.String:
					args = append(args, reflect.ValueOf(fmt.Sprintf("arg-%d", i-1)))
				case reflect.Pointer:
					args = append(args, reflect.New(arg.Elem()))
				default:
					args = append(args, reflect.Zero(arg))
				}
			}
			results := method.Func.Call(args)
			if err := results[len(results)-1]; !err.IsNil() {
				t.Fatal(err)
			}
			if len(keys) != 2 || keys[0] != keys[1] {
				t.Errorf("Idempotency-Keys = %q, want the same one twice", keys)
			}
		})
	}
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
