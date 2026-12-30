# [S] Prune eval-hcl harness and derive OpenAPI route coverage from tools/wire

## Goal

Delete the opt-in cold-start LLM eval harness (`internal/provider/eval_hcl_test.go`,
`just eval-hcl`, and its direct `go-plugin` and `hcl/v2` dependencies) and
eliminate the duplicate hand-maintained `implementedRoutes` map in
`internal/provider/openapi_coverage_test.go` by deriving implemented `/v1`
routes directly from `tools/wire`'s generated client operations.

Non-goals: removing `llms.txt` / `internal/llmsgen`, `TestExamples`, fuzzers,
`TestLifecycleSimulation`, or `TestOpenAPICoverage`'s classification of
`plannedRoutes`, `deferredRoutes`, and `nonGoalRoutes`.

## Plan

Decided 2026-12-30 (`quest-plan`, maintainer):

- ✅ Delete `eval_hcl_test.go` / `just eval-hcl` (and direct `hcl/v2` +
  `go-plugin` deps) and derive `implementedRoutes` from `tools/wire`, while
  keeping `llms.txt`, `TestExamples`, fuzzers, and `lifecycle_sim_test.go`
  (trimmed of bucket/HLS in
  [remove-bucket-and-hls.md](/quest/m0/remove-bucket-and-hls.md)). `eval_hcl_test.go`
  (615 LOC) never runs in CI, hardcodes the retiring `kixel_bucket`/HLS
  topology, and duplicates `TestExamples` offline, whereas `implementedRoutes`
  duplicates `tools/wire`'s `operations` allowlist. (Rejected: also deleting
  `lifecycle_sim_test.go`, or keeping all of PR #73 and PR #76 as-is.)

Implementation:

- **Delete `eval-hcl` harness and direct test dependencies:**
  - Delete `internal/provider/eval_hcl_test.go`.
  - Remove `eval-hcl`, `_eval-hcl`, `_eval-hcl-terraform`, and `_eval-hcl-tofu`
    from `justfile`.
  - Remove the `just eval-hcl` line and paragraph from `README.md`.
  - Run `go mod tidy` so `github.com/hashicorp/go-plugin` and
    `github.com/hashicorp/hcl/v2` are removed from direct `require` entries in
    `go.mod` (staying indirect only if pulled in by framework/testing deps).
- **Derive implemented routes from `tools/wire` (`tools/wire/main.go`, `internal/client/ops_gen.go`, `internal/provider/openapi_coverage_test.go`, `internal/provider/mock_test.go`):**
  - Have `tools/wire/main.go` emit an exported `var OperationRoutes = map[string]string{...}`
    (sorted by route key, mapping `"METHOD /v1/..."` to `operationId`) in
    `internal/client/ops_gen.go` from the same `operations` slice that builds
    `*Client` methods, then run `go generate ./internal/client`.
  - In `internal/provider/openapi_coverage_test.go`, delete the hand-maintained
    `implementedRoutes` map and derive it from `client.OperationRoutes` minus
    the two test-only client helper routes that remain in `nonGoalRoutes`
    (`GET /v1/projects` for the acceptance sweeper and
    `GET /v1/security/tokens/current` for `TestAccOrgBillingSettings`),
    asserting those excluded helpers exist in both `client.OperationRoutes` and
    `nonGoalRoutes`.
  - Update `internal/provider/mock_test.go` (`mockV1.ServeHTTP`) to check
    `client.OperationRoutes[route]` (or the derived implemented map) so any
    unregistered provider call still fails loudly.
  - Drop the resource-name cross-check loop that only guarded the removed
    manual `implementedRoutes` map (`TestExamples` and `TestLifecycleSimulation`
    already fail if any registered resource lacks an example or simulation),
    and update `TestCoverageProblems` if needed.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift
on `internal/client/*_gen.go`, `docs/`, `llms.txt`, and `examples/`, `go.mod`
no longer directly requires `hashicorp/go-plugin` or `hashicorp/hcl/v2`, and
`TestOpenAPICoverage` still fails on an unclassified or removed OpenAPI route.

## Related

- [Remove kixel_bucket and HLS recording rules](/quest/m0/remove-bucket-and-hls.md) - runs cleanly afterward without rewriting `eval_hcl_test.go` or a duplicate route map
