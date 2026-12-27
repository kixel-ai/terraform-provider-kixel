# [M] Anchor internal/client and mock tests to the /v1 OpenAPI spec

## Goal

Eliminate silent wire-contract drift between `moq-dev/moq.pro`'s `/v1` API and
`kixel-ai/terraform-provider-kixel` by generating `internal/client/` response
and create wire types from a checked-in snapshot of `/v1`'s published OpenAPI
specification (`api/openapi.json`) and validating every provider request and
offline mock response in `go test` against that spec, while keeping the
Terraform Plugin Framework resource layer (`internal/provider/`) hand-written.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer + `VISION.md`):

- ✅ Keep the hand-written `internal/client/` for `v0.1.0`, then anchor wire
  contracts to `/v1`'s published OpenAPI spec post-release once
  `https://doc.kixel.ai/api.json` is live. (Rejected: blocking `v0.1.0` on
  OpenAPI work before `api.json` is published, or relying indefinitely on
  manual Rust-to-Go transcription.)
- ✅ Generate `internal/client/types_gen.go` from a checked-in
  `api/openapi.json` snapshot (for response/create wire types, keeping
  `internal/client/client.go` hand-written for retries, `Idempotency-Key`, and
  explicit `map[string]any` RFC 7396 merge-patch bodies) AND wrap offline
  `httptest` mock servers in OpenAPI request/response validation middleware in
  `go test`. Keep `internal/provider/` HCL schemas hand-written for clean
  singletons, `RequiresReplace`, write-only secrets, and in-place rotation.
  (Rejected: generating Terraform resources from OpenAPI, or leaving `httptest`
  mocks unvalidated against `api.json`.)

Implementation:

- **Vendored OpenAPI snapshot & codegen (`api/openapi.json`, `tools/go.mod`, `justfile`):**
  - Check in the published `/v1` OpenAPI document at `api/openapi.json` so
    `just check` and `just ci` remain offline and deterministic.
  - Pin `oapi-codegen` in `tools/go.mod` and wire `go generate` to emit
    `internal/client/types_gen.go` (response and create wire types) from
    `api/openapi.json`, deleting duplicated hand-written structs from
    `internal/client/types.go`.
  - Add a `just sync-spec` recipe that fetches `https://doc.kixel.ai/api.json`
    (overridable via `KIXEL_OPENAPI_URL` for staging or a local `moq.pro`
    export), writes formatted JSON to `api/openapi.json`, and regenerates
    `internal/client/types_gen.go`.
  - Gate `internal/client/types_gen.go` drift in `just ci` and
    `.github/workflows/test.yml`'s `generate` job.
- **OpenAPI request/response validation middleware (`internal/provider/openapi_test.go`):**
  - Add a test-only OpenAPI validator (e.g., `github.com/getkin/kin-openapi`
    loaded from `api/openapi.json`; verify `go list -deps .` pulls no OpenAPI
    validator into the production provider binary).
  - Wrap the offline `httptest` mock server handlers in validation middleware
    that checks every incoming request (route, HTTP method, query parameters,
    `Content-Type`, and JSON request body including unknown fields and
    merge-patch `null`s) and every outgoing JSON response status/body against
    `api/openapi.json`.
  - Route all offline provider tests through this wrapper so a removed
    endpoint, renamed field, or stale mock response fails `go test ./...`
    immediately, and add negative tests proving an unknown JSON field, unknown
    query parameter, or removed path fails validation.

Verification: `just ci` passes offline with generated `types_gen.go` drift
checked, every provider mock test validated against `api/openapi.json`,
`go list -deps .` confirming no runtime OpenAPI dependency in the provider
binary, and negative contract tests catching unknown fields and removed routes.

## Waiting

- moq-dev/moq.pro: `/v1` OpenAPI specification must be published at `https://doc.kixel.ai/api.json` (on 2026-12-27 `doc.kixel.ai` did not resolve and `https://doc.moq.pro/api.json` also failed to resolve). Cleared once `curl -sf https://doc.kixel.ai/api.json | jq -e '.openapi and .paths'` exits 0.

## Required

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - ships `v0.1.0` before refactoring `internal/client/` onto OpenAPI codegen and validation
