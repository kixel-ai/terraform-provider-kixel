package provider

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/kixel-ai/terraform-provider-kixel/internal/client"
)

func TestTransformAcceptanceOffline(t *testing.T) {
	m, server := newMockV1(t)
	steps := transformSteps("Demo")
	for i := range steps {
		if steps[i].Config != "" {
			steps[i].Config = fmt.Sprintf("provider \"kixel\" {\n  endpoint = %q\n  token = \"kixel_test\"\n}\n", server.URL+"/v1") + steps[i].Config
		}
	}
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps, CheckDestroy: func(*terraform.State) error { return m.checkEmpty() }})
}

const (
	transformCollection = "/v1/projects/p/transforms"
	transformItem       = transformCollection + "/t"
)

func TestTransformLifecycle(t *testing.T) {
	const addr = "kixel_transform.test"
	m, server := newMockV1(t)
	config := func(fields, settings string) string {
		return fmt.Sprintf(`
provider "kixel" {
  endpoint = %q
  token = "kixel_test"
}
resource "kixel_transform" "test" {
  project_id = "p"
  %s
  transcribe = { %s }
}`, server.URL+"/v1", fields, settings)
	}
	base := config("", "")
	const fields = `prefix = "live"
  name = "Speech"
  description = "Talks"
  enabled = false`
	const settings = `diarize = true, redact = true, detect_entities = true, keyterms = ["Kixel"], dub_targets = ["fr"]`
	update := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}}
	steps := []resource.TestStep{
		{Config: base, Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttr(addr, "enabled", "true"),
			resource.TestCheckResourceAttr(addr, "updated_at", createdAt),
			resource.TestCheckNoResourceAttr(addr, "transcribe.language"),
			resource.TestCheckResourceAttr(addr, "transcribe.redact", "false"),
			resource.TestCheckResourceAttr(addr, "transcribe.detect_entities", "false"),
			resource.TestCheckResourceAttr(addr, "transcribe.keyterms.#", "0"),
			resource.TestCheckResourceAttr(addr, "transcribe.dub_targets.#", "0"),
		)},
	}
	for _, reason := range []string{"capacity", "billing", ""} {
		steps = append(steps, resource.TestStep{Config: base, PlanOnly: true, PreConfig: func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			tr := m.transforms["p/t"]
			tr.Refusal = nil
			if reason != "" {
				tr.Refusal = &client.TransformRefusal{Reason: reason, Since: createdAt}
			}
			m.transforms["p/t"] = tr
		}, ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}})
	}
	steps = append(steps,
		resource.TestStep{Config: config(fields, ""), ConfigPlanChecks: update, PreConfig: func() {
			// The request contract currently only accepts on_subscribe. Drift from
			// an additive response value exercises changing it back in place.
			m.mu.Lock()
			defer m.mu.Unlock()
			tr := m.transforms["p/t"]
			tr.Trigger = "future"
			m.revision++
			tr.Revision = fmt.Sprint(m.revision)
			m.transforms["p/t"] = tr
		}},
		resource.TestStep{Config: config(fields, settings+`, language = "en-us"`), ConfigPlanChecks: update},
		resource.TestStep{ResourceName: addr, ImportState: true, ImportStateIdFunc: importID(addr), ImportStateVerify: true},
		resource.TestStep{Config: config(fields, settings+`, language = "en-GB"`), ConfigPlanChecks: update},
		resource.TestStep{Config: config(fields, `language = null, keyterms = [], dub_targets = []`), ConfigPlanChecks: update},
		resource.TestStep{Config: base, ConfigPlanChecks: update},
	)
	unitParallelTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps, CheckDestroy: func(*terraform.State) error { return m.checkEmpty() }})
	m.checkBodies("PATCH "+transformItem,
		`{"revision":"2","prefix":"live","name":"Speech","description":"Talks","enabled":false,"trigger":"on_subscribe"}`,
		`{"revision":"3","config":{"diarize":true,"redact":true,"detectEntities":true,"language":"en-us","keyterms":["Kixel"],"dubTargets":["fr"]}}`,
		`{"revision":"4","config":{"language":"en-GB"}}`,
		`{"revision":"5","config":{"language":null,"diarize":false,"redact":false,"detectEntities":false,"keyterms":[],"dubTargets":[]}}`,
		`{"revision":"6","prefix":"","name":"","description":"","enabled":true}`)
}

// Drive the RPCs directly so there is no implicit refresh between a plan,
// a concurrent write, and the apply. Private state remains opaque throughout.
type transformRPC struct {
	*mockV1
	server tfprotov6.ProviderServer
}

func newTransformRPC(t *testing.T) transformRPC {
	t.Helper()
	m, httpServer := newMockV1(t)
	server, err := factories["kixel"]()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{Config: &tfprotov6.DynamicValue{JSON: []byte(fmt.Sprintf(`{"endpoint":%q,"token":"kixel_test"}`, httpServer.URL+"/v1"))}})
	if err != nil || errorText(resp.Diagnostics) != "" {
		t.Fatalf("configure: %v, %v", err, resp)
	}
	return transformRPC{m, server}
}

func (r transformRPC) plan(prior *tfprotov6.ApplyResourceChangeResponse, name string) *tfprotov6.ApplyResourceChangeRequest {
	r.t.Helper()
	if prior == nil {
		prior = &tfprotov6.ApplyResourceChangeResponse{NewState: &tfprotov6.DynamicValue{JSON: []byte("null")}}
	}
	config := &tfprotov6.DynamicValue{JSON: []byte(fmt.Sprintf(`{"project_id":"p","name":%q,"transcribe":{}}`, name))}
	resp, err := r.server.PlanResourceChange(r.t.Context(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: "kixel_transform", Config: config, ProposedNewState: config, PriorState: prior.NewState, PriorPrivate: prior.Private,
	})
	if err != nil || errorText(resp.Diagnostics) != "" {
		r.t.Fatalf("plan: %v, %v", err, resp)
	}
	return &tfprotov6.ApplyResourceChangeRequest{TypeName: "kixel_transform", Config: config, PriorState: prior.NewState, PlannedState: resp.PlannedState, PlannedPrivate: resp.PlannedPrivate}
}

func (r transformRPC) apply(req *tfprotov6.ApplyResourceChangeRequest, want string) *tfprotov6.ApplyResourceChangeResponse {
	r.t.Helper()
	resp, err := r.server.ApplyResourceChange(r.t.Context(), req)
	if err != nil {
		r.t.Fatal(err)
	}
	got := errorText(resp.Diagnostics)
	if !strings.Contains(got, want) || (want == "" && (got != "" || len(resp.Private) == 0)) {
		r.t.Fatalf("apply: %s (private %q), want %q", got, resp.Private, want)
	}
	return resp
}

func TestTransformRevision(t *testing.T) {
	r := newTransformRPC(t)
	r.inject("POST "+transformCollection, mockReply{truncate: true})
	prior := r.apply(r.plan(nil, "first"), "")
	calls := r.requests()
	if len(calls) != 2 || calls[0].key == "" || calls[0] != calls[1] {
		t.Fatalf("non-idempotent create: %+v", calls)
	}
	req := r.plan(prior, "next")
	missing := *req
	missing.PlannedPrivate = nil
	r.apply(&missing, "terraform plan")
	r.apply(r.plan(prior, "first"), "")
	r.inject("PATCH "+transformItem, mockReply{truncate: true})
	after := r.apply(req, "")
	if bytes.Equal(after.Private, prior.Private) {
		t.Fatal("failed to advance revision after lost response")
	}
	r.apply(r.plan(after, "last"), "")
	r.checkBodies("PATCH "+transformItem, `{"name":"next","revision":"1"}`, `{"name":"next","revision":"1"}`, `{"name":"last","revision":"2"}`)
	if !slices.Equal(r.routes(), []string{"POST " + transformCollection, "POST " + transformCollection, "PATCH " + transformItem, "PATCH " + transformItem, "GET " + transformItem, "PATCH " + transformItem}) {
		t.Fatalf("unexpected calls: %v", r.routes())
	}
}

func TestTransformConcurrentEdit(t *testing.T) {
	r := newTransformRPC(t)
	prior := r.apply(r.plan(nil, "first"), "")
	req := r.plan(prior, "next")
	// The other writer made the same name edit, plus a nested change.
	r.mu.Lock()
	tr := r.transforms["p/t"]
	r.revision++
	tr.Name, tr.Revision, tr.Config.Language = "next", fmt.Sprint(r.revision), new("fr")
	r.transforms["p/t"] = tr
	r.mu.Unlock()
	resp := r.apply(req, "stale revision")
	if got := errorText(resp.Diagnostics); !strings.Contains(got, "terraform plan") || !strings.Contains(got, "terraform apply") {
		t.Error(got)
	}
	if !reflect.DeepEqual(resp.NewState, prior.NewState) || !bytes.Equal(resp.Private, prior.Private) {
		t.Fatal("adopted conflicting state")
	}
	if !slices.Equal(r.routes(), []string{"POST " + transformCollection, "PATCH " + transformItem, "GET " + transformItem}) {
		t.Fatalf("unexpected calls: %v", r.routes())
	}
	r.checkBodies("PATCH "+transformItem, `{"revision":"1","name":"next"}`)
}

func TestTransformCreateErrors(t *testing.T) {
	unknown := jsonReply(201, map[string]string{"kind": "transcode", "id": "t"})
	missing := client.TransformTranscribe{Kind: "transcribe", ID: "t", Trigger: "on_subscribe", CreatedAt: createdAt, UpdatedAt: createdAt}
	for _, tc := range []struct {
		name           string
		reply, cleanup mockReply
		want           string
	}{
		{"unknown", unknown, mockReply{status: 204}, "removed during cleanup"},
		{"gone", unknown, failure(404, "not_found", "gone"), "removed during cleanup"},
		{"forbidden", unknown, failure(403, "forbidden", "denied"), "Cleanup failed"},
		{"no ID", jsonReply(201, map[string]string{"kind": "transcode"}), mockReply{}, "usable transform ID"},
		{"unsafe ID", jsonReply(201, map[string]string{"kind": "transcode", "id": ".."}), mockReply{}, "usable transform ID"},
		{"no revision", jsonReply(201, missing), mockReply{status: 204}, "missing transform revision"},
		{"billing", failure(402, "payment_required", "payment"), mockReply{}, "payment method"},
		{"deployment", failure(501, "not_implemented", "unsupported"), mockReply{}, "dub_targets"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newTransformRPC(t)
			r.inject("POST "+transformCollection, tc.reply)
			routes := []string{"POST " + transformCollection}
			if tc.cleanup.status != 0 {
				r.inject("DELETE "+transformItem, tc.cleanup)
				routes = append(routes, "DELETE "+transformItem)
			}
			resp := r.apply(r.plan(nil, "first"), tc.want)
			if len(resp.Private) != 0 || !slices.Equal(r.routes(), routes) {
				t.Fatalf("private %q, calls %v", resp.Private, r.routes())
			}
		})
	}
	t.Run("conflict", func(t *testing.T) {
		r := newTransformRPC(t)
		r.apply(r.plan(nil, "first"), "")
		resp := r.apply(r.plan(nil, "second"), "another prefix or import")
		if strings.Contains(errorText(resp.Diagnostics), "different name") {
			t.Fatal("prefix conflict suggested a rename")
		}
	})
}

func TestTransformCleanupDiagnostics(t *testing.T) {
	for _, reply := range []mockReply{{status: 204}, failure(403, "forbidden", "denied kixel_test")} {
		r := newTransformRPC(t)
		r.inject("POST "+transformCollection, jsonReply(201, map[string]string{"kind": "kind-kixel_test", "id": "id-kixel_test"}))
		r.inject("DELETE "+transformCollection+"/id-kixel_test", reply)
		resp := r.apply(r.plan(nil, "first"), "unsupported transform kind")
		if strings.Contains(errorText(resp.Diagnostics), "kixel_test") {
			t.Fatal("cleanup diagnostic exposed the provider token")
		}
	}
}

func TestTransformInvalidResponse(t *testing.T) {
	for _, kind := range []string{"transcode", "transcribe", "kind-kixel_test"} {
		t.Run(kind, func(t *testing.T) {
			r := newTransformRPC(t)
			prior := r.apply(r.plan(nil, "first"), "")
			bad := jsonReply(200, client.TransformTranscribe{Kind: kind, ID: "t", Trigger: "on_subscribe", CreatedAt: createdAt, UpdatedAt: patchedAt})
			r.inject("GET "+transformItem, bad)
			read, err := r.server.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{TypeName: "kixel_transform", CurrentState: prior.NewState, Private: prior.Private})
			if err != nil || !strings.Contains(errorText(read.Diagnostics), "terraform state rm") || !reflect.DeepEqual(read.NewState, prior.NewState) || !bytes.Equal(read.Private, prior.Private) {
				t.Fatalf("invalid read: %v, %+v", err, read)
			}
			r.inject("PATCH "+transformItem, bad)
			resp := r.apply(r.plan(prior, "next"), "API accepted the update")
			if strings.Contains(errorText(read.Diagnostics)+errorText(resp.Diagnostics), "kixel_test") {
				t.Fatal("diagnostic exposed the provider token")
			}
			if !reflect.DeepEqual(resp.NewState, prior.NewState) || !bytes.Equal(resp.Private, prior.Private) {
				t.Fatal("invalid update replaced state")
			}
		})
	}
}

// Every combination of omitted switches and empty arrays must be equivalent
// to explicit defaults. Reordered or repeated vocabulary is still a set.
func TestTransformNormalization(t *testing.T) {
	ctx := t.Context()
	obj, ok := resourceSchema(t, &transformResource{}).Attributes["transcribe"].GetType().(types.ObjectType)
	if !ok {
		t.Fatal("transcribe must be an object")
	}
	load := func(c client.TranscribeTransformConfigResponse) transformModel {
		m := transformModel{ProjectID: types.StringValue("p"), ID: types.StringUnknown(), Transcribe: types.ObjectNull(obj.AttrTypes)}
		if err := m.load(ctx, client.Transform{Kind: "transcribe", Transcribe: &client.TransformTranscribe{ID: "t", Revision: "1", Config: c}}); err != nil {
			t.Fatal(err)
		}
		return m
	}
	base := load(client.TranscribeTransformConfigResponse{})
	for mask := range 32 {
		var c client.TranscribeTransformConfigResponse
		if mask&1 != 0 {
			c.Diarize = new(false)
		}
		if mask&2 != 0 {
			c.Redact = new(false)
		}
		if mask&4 != 0 {
			c.DetectEntities = new(false)
		}
		if mask&8 != 0 {
			c.Keyterms = []string{}
		}
		if mask&16 != 0 {
			c.DubTargets = []string{}
		}
		other := load(c)
		var diags diag.Diagnostics
		if !other.matches(base) || other.patch(ctx, base, &diags) != (client.TransformPatch{}) || diags.HasError() {
			t.Fatalf("omission mask %d changed the plan", mask)
		}
	}
	terms := func(terms ...string) transformModel {
		return load(client.TranscribeTransformConfigResponse{Keyterms: terms})
	}
	plan := terms("Kixel", "MoQ")
	if !terms("MoQ", "Kixel", "MoQ").matches(plan) || terms("Kixel", "Kixel").matches(plan) {
		t.Fatal("duplicate vocabulary changed set equality")
	}
}
