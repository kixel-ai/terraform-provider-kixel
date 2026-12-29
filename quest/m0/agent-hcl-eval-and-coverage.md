# [S] Add schema-generated llms.txt, OpenAPI route coverage gate, and cold-start HCL eval

## Goal

Mechanically verify `VISION.md`'s "Agent-first HCL" and "zero dashboard"
commitments:

1. Generate a compact, drift-checked root `llms.txt` directly from the live
   provider schema during `just docs`.
2. Add a deterministic OpenAPI static-route coverage test against
   `api/openapi.json` so every `/v1` operation is explicitly classified as
   implemented, quest-tracked, or a documented non-goal—making uncovered static
   click-ops surfaces impossible to miss silently.
3. Add an opt-in cold-start LLM HCL evaluation harness (`just eval-hcl`) that
   hands a model only generated docs (`llms.txt` / `docs/`) and proves the
   emitted HCL applies cleanly and produces an empty second `plan` against
   `mockV1` on both Terraform and OpenTofu (with deterministic offline harness
   tests in `just check`).

Non-goals: making `just ci` or `.githooks/pre-push` call paid/networked LLM
APIs (only `llms.txt` drift, OpenAPI coverage, and fixture tests for the eval
runner belong in offline `just ci`).

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Reverse PR #35/#41's drop of `llms.txt` and pair it with an OpenAPI
  route-coverage gate and an opt-in cold-start HCL eval harness, matching the
  updated `VISION.md` North Star. (Rejected: keeping `Agent-first HCL` as
  untested prose, or relying only on `tfplugindocs` + `terraform validate`.)
- ✅ Place in `m0` so agents can land it immediately without gating
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md). (Rejected: deferring to
  `m1` or blocking `v0.1.0` publish.)

Implementation:

- **Schema-generated `llms.txt` (`internal/llmsgen/main.go`, `justfile`, `.github/workflows/test.yml`):**
  - Add a small generator in the **root module** (`internal/llmsgen/main.go`,
    not under the separate `tools/` module, so it can import
    `internal/provider` directly while remaining outside `go list -deps .`)
    invoked by `just docs` (`go run ./internal/llmsgen`) that inspects
    `provider.New("docs")()` live schemas and writes root `llms.txt`: provider
    source & auth env vars, every resource and data-source attribute table
    (type, required/optional/computed, sensitive, write-only, `RequiresReplace`
    hints, import ID format), zero-downtime rotation rules, and doc links.
  - Add `llms.txt` to `justfile`'s `_committed` and `_ci` git-status drift
    checks and `.github/workflows/test.yml` so schema changes cannot drift from
    `llms.txt`.
- **OpenAPI route-coverage test (`internal/provider/openapi_coverage_test.go`):**
  - Load `api/openapi.json` via `kin-openapi` (test-only dependency) and verify
    every `METHOD /path` is listed in exactly one of:
    1. `implementedRoutes` (mapped to the `kixel_*` resource/data source using
       it),
    2. `plannedRoutes` (pointing to its active `/quest/...` file—e.g. tokens,
       stream keys, org billing settings),
    3. `deferredRoutes` (static `VISION.md` surfaces awaiting `/v1` ergonomics
       or upstream spikes—e.g. `POST`/`PATCH`/`DELETE /v1/orgs`,
       `/v1/orgs/{oid}/members/{accountId}`, and `/v1/projects/{pid}/transcribe/rules`
       under `pipelines-spike.md`—with a one-line upstream reason), or
    4. `nonGoalRoutes` (runtime/ephemeral operations, media JWT minting, usage/
       recording browsing, interactive OAuth/device/invite/payment flows, with
       a concise rationale).
  - Fail if any route in `api/openapi.json` is unclassified or if a listed
    route no longer exists in `api/openapi.json`.
- **Cold-start HCL eval harness (`internal/provider/eval_hcl_test.go`, `justfile`):**
  - Add an opt-in Go test in `internal/provider/eval_hcl_test.go` (gated behind
    `KIXEL_EVAL_HCL=1`, invoked by `just eval-hcl`) so it directly uses
    `mockV1` and `factories` without crossing module boundaries or exporting
    test helpers. Provide a fixed prompt suite (full project topology with
    public access, session limits, auth endpoint, signing key, BYOB bucket +
    HLS recording rule, webhook, and secret rotation) that gives a cold-start
    LLM only `llms.txt` + `docs/`, extracts HCL, and runs `apply` -> `plan`
    (asserting exit 0 and empty second plan) against `mockV1` on Terraform and
    OpenTofu.
  - Keep deterministic unit tests in `internal/provider/eval_hcl_test.go`
    exercising the HCL extraction + `mockV1` apply/second-plan verifier against
    canned HCL fixtures inside `just check` so the eval runner stays verified
    without network access.

Verification: `just ci` passes on Terraform and OpenTofu with zero drift in
`llms.txt` and `docs/`; `TestOpenAPICoverage` accounts for 100% of operations
in `api/openapi.json`; and the eval harness passes its offline fixture suite.

## Related

- [Add fuzz, property, lifecycle simulation, and applied-example proofs](/quest/m0/fuzz-and-lifecycle-proofs.md) - deterministic offline apply + second-plan tests on `examples/`
- [Compile-time typed OpenAPI wire client and legacy cleanup](/quest/m0/typed-openapi-client-and-cleanup.md) - sibling `m0` contract proof quest
