package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Compile bindings for the committed contract's transforms, which operations
// does not list yet, and for unions.yaml into the real client, then run
// testdata/unions_test.go and the provider's check of every client method.
func TestGeneratedUnions(t *testing.T) {
	contract, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/unions.yaml")
	if err != nil {
		t.Fatal(err)
	}
	ids := slices.Clone(operations)
	for _, id := range []string{"createTransform", "getTransform", "updateTransform", "deleteTransform"} {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	ops, types := generate(contract, ids)
	_, unions := generate(fixture, []string{"putOne", "patchOne", "putTwo", "patchTwo"})

	// An overlay replaces files for one build without touching the checkout.
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	tests, err := filepath.Abs("testdata/unions_test.go")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	client := filepath.Join(root, "internal/client")
	replace := map[string]string{filepath.Join(client, "unions_gen_test.go"): tests}
	for name, source := range map[string][]byte{"ops_gen.go": ops, "types_gen.go": types, "unions_gen.go": unions} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, source, 0600); err != nil {
			t.Fatal(err)
		}
		replace[filepath.Join(client, name)] = path
	}
	overlay, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(path, overlay, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-v", "-overlay", path, "-run", "^(TestUnionMarshal|TestUnionUnmarshal|TestUpdateTransformRetries|TestOpenAPIOperations)$", "./internal/client", "./internal/provider")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// A filter that matches nothing passes too.
	for _, name := range []string{"TestUnionMarshal", "TestUnionUnmarshal", "TestUpdateTransformRetries", "TestOpenAPIOperations/CreateTransform", "TestOpenAPIOperations/GetTransform", "TestOpenAPIOperations/UpdateTransform", "TestOpenAPIOperations/DeleteTransform"} {
		if !strings.Contains(string(out), "--- PASS: "+name+" ") {
			t.Errorf("%s did not run in\n%s", name, out)
		}
	}
}

func TestRejectUnsupportedSchemas(t *testing.T) {
	const (
		circle = `{type: object, required: [kind], properties: {kind: {type: string, const: circle}}}`
		square = `{type: object, required: [kind], properties: {kind: {type: string, const: square}}}`
		open   = `{type: object, additionalProperties: true, required: [kind], properties: {kind: {type: string}}}`
		plain  = `{type: object, properties: {side: {type: string}}}`
	)
	for name, tc := range map[string]struct{ method, schema, want string }{
		"untagged":               {"put", `{oneOf: [` + plain + `, ` + plain + `]}`, "exactly one member with a constant string"},
		"partly tagged":          {"put", `{oneOf: [` + circle + `, ` + plain + `]}`, "exactly one member with a constant string"},
		"optional tag":           {"put", `{oneOf: [` + strings.Replace(circle, "required: [kind], ", "", 1) + `]}`, "exactly one member with a constant string"},
		"two tags":               {"put", `{oneOf: [{type: object, required: [a, b], properties: {a: {type: string, const: x}, b: {type: string, const: y}}}]}`, "exactly one member with a constant string"},
		"duplicate tag":          {"put", `{oneOf: [` + circle + `, ` + circle + `]}`, `two branches have the kind "circle"`},
		"colliding tags":         {"put", `{oneOf: [` + circle + `, ` + strings.Replace(circle, "const: circle", "const: Circle", 1) + `]}`, "two schemas share this name"},
		"tag named as the field": {"put", `{oneOf: [` + strings.Replace(circle, "const: circle", "const: unknown", 1) + `, ` + open + `]}`, "two members are named Unknown"},
		"unnameable tag":         {"put", `{oneOf: [` + strings.Replace(circle, "const: circle", "const: '2d'", 1) + `]}`, "no Go name"},
		"two catch-alls":         {"put", `{oneOf: [` + circle + `, ` + open + `, ` + open + `]}`, "two catch-all branches"},
		"only a catch-all":       {"put", `{oneOf: [` + open + `]}`, "no tagged branch"},
		"constrained catch-all":  {"put", `{oneOf: [` + circle + `, ` + strings.Replace(open, "{type: string}", "{type: string, enum: [a, b]}", 1) + `]}`, "needs an unconstrained kind"},
		"untagged catch-all":     {"put", `{oneOf: [` + circle + `, ` + strings.Replace(open, "required: [kind], ", "", 1) + `]}`, "needs an unconstrained kind"},
		"scalar branch":          {"put", `{oneOf: [` + circle + `, {type: string}]}`, "branch is not an object"},
		"nullable tagged union":  {"put", `{oneOf: [` + circle + `, ` + square + `, {type: "null"}]}`, "branch is not an object"},
		"shared members":         {"put", `{required: [id], oneOf: [` + circle + `]}`, "its own members"},
		"oneOf in a patch":       {"patch", `{oneOf: [` + circle + `]}`, "oneOf in a merge patch"},
		"anyOf outside a patch":  {"put", `{anyOf: [` + plain + `]}`, "anyOf outside a merge patch"},
		"scalar anyOf":           {"patch", `{anyOf: [` + plain + `, {type: string}]}`, "branch is not an object"},
		"open object":            {"put", open, "additional properties are not supported"},
		"repeated allOf member":  {"put", `{allOf: [` + circle + `, ` + circle + `]}`, "allOf repeats the member kind"},
		"allOf of a union":       {"put", `{allOf: [{oneOf: [` + circle + `]}]}`, "expected an object"},
		"nullable items":         {"put", `{type: object, properties: {a: {type: array, items: {type: [string, "null"]}}}}`, "nullable array items"},
		"scalar body":            {"put", `{type: string}`, "expected a named object schema"},
	} {
		t.Run(name, func(t *testing.T) {
			wantPanic(t, tc.want, func() {
				generate(fmt.Appendf(nil, `
openapi: 3.1.0
info: {title: Test, version: "1"}
paths:
  /v1/body:
    %s:
      operationId: send
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Body'}}}}
      responses: {"204": {description: OK}}
components:
  schemas:
    Body: %s
`, tc.method, tc.schema), []string{"send"})
			})
		})
	}
}

// A schema encodes absence in one way, whichever body reaches it first.
func TestRejectSharedPatch(t *testing.T) {
	schema := success(parseFixture(fixture)["listThings"]).Properties[0].Schema.Item
	for _, roles := range [][2]role{{patch, response}, {request, patch}} {
		wantPanic(t, "used both as a merge patch and elsewhere", func() {
			m := model{}
			m.goType(schema, "", roles[0])
			m.goType(schema, "", roles[1])
		})
	}
}
