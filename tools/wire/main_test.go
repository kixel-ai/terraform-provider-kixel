package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ogen-go/ogen"
	"github.com/ogen-go/ogen/gen"
	"github.com/ogen-go/ogen/openapi"
)

// Exercise the actual OpenAPI parser and ogen's boxing of nullable and
// recursive references. The same object can be rendered in each body role.
const fixture = `
openapi: 3.1.0
info: {title: Test, version: "1"}
paths:
  /v1/things:
    get:
      operationId: listThings
      parameters:
        - {in: query, name: limit, schema: {type: integer}}
        - {in: query, name: cursor, schema: {type: string}}
      responses:
        "200":
          description: Page
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Page'}
    post:
      operationId: createThing
      parameters:
        - {in: header, name: Idempotency-Key, schema: {type: string}}
      responses:
        "204": {description: Created}
components:
  schemas:
    Page:
      type: object
      required: [items]
      properties:
        items: {type: array, items: {$ref: '#/components/schemas/Thing'}}
        nextCursor: {type: [string, "null"]}
    Thing:
      type: object
      required: [primary, name]
      properties:
        name: {type: string}
        primary:
          oneOf: [{$ref: '#/components/schemas/Detail'}, {type: "null"}]
        secondary:
          oneOf: [{$ref: '#/components/schemas/Detail'}, {type: "null"}]
        parent: {$ref: '#/components/schemas/Thing'}
    Detail:
      type: object
      properties:
        id: {type: string}
`

func parseFixture(t *testing.T, source string) (model, map[string]*openapi.Operation) {
	t.Helper()
	spec, err := ogen.Parse([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	g, err := gen.NewGenerator(spec, gen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]*openapi.Operation{}
	for _, op := range g.Operations() {
		op.Spec.HTTPMethod = strings.ToUpper(op.Spec.HTTPMethod)
		ops[op.Spec.OperationID] = op.Spec
	}
	return model{types: g.Types(), structs: map[string]structKind{}}, ops
}

func TestRender(t *testing.T) {
	for _, tc := range []struct {
		kind      structKind
		secondary string
	}{
		{response, "Secondary *Detail `json:\"secondary\"`"},
		{request, "Secondary *Detail `json:\"secondary,omitzero\"`"},
		{patch, "Secondary Patch[Detail] `json:\"secondary,omitzero\"`"},
	} {
		m, _ := parseFixture(t, fixture)
		m.visit(m.types["Thing"], tc.kind)
		var b bytes.Buffer
		m.render(&b, "Thing")
		for _, field := range []string{"Name string `json:\"name\"`", "Primary *Detail `json:\"primary\"`", tc.secondary} {
			if !strings.Contains(b.String(), field) {
				t.Errorf("missing %s in %s", field, b.String())
			}
		}
		if tc.kind == response && !strings.Contains(b.String(), "Parent *Thing `json:\"parent,omitzero\"`") {
			t.Errorf("recursive reference in %s", b.String())
		}
	}
}

func TestMethod(t *testing.T) {
	m, ops := parseFixture(t, fixture)
	for id, want := range map[string]string{"listThings": "return list[Thing]", "createThing": "IdempotencyKey: newIdempotencyKey()"} {
		var b bytes.Buffer
		m.method(&b, ops[id])
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %s in %s", want, b.String())
		}
	}
}

func TestRejectUnsupportedContracts(t *testing.T) {
	for _, tc := range []struct{ from, to, want string }{
		{"name: cursor", "name: filter", "pagination requires both limit and cursor"},
		{"name: limit, schema: {type: integer}", "name: filter, schema: {type: string}", "pagination requires both limit and cursor"},
		{"nextCursor:", "other:", "unsupported page member other"},
		{"items: {type: array, items: {$ref: '#/components/schemas/Thing'}}", "items: {type: string}", "expected an items array"},
		{"in: header, name: Idempotency-Key", "in: query, name: filter", "a POST needs an Idempotency-Key"},
		{"in: header, name: Idempotency-Key", "in: header, name: Other", "unsupported header parameter Other"},
		{"/v1/things", "/v2/things", "expected a /v1 path"},
		{"\"204\":", "\"201\": {description: Also created}\n        \"204\":", "expected one success response"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			m, ops := parseFixture(t, strings.Replace(fixture, tc.from, tc.to, 1))
			defer func() {
				if got, ok := recover().(string); !ok || !strings.Contains(got, tc.want) {
					t.Errorf("panic = %q, want %q", got, tc.want)
				}
			}()
			m.method(&bytes.Buffer{}, ops["listThings"])
			m.method(&bytes.Buffer{}, ops["createThing"])
		})
	}
}
