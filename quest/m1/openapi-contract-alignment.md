# [M] Anchor internal/client and mock tests to the /v1 OpenAPI spec

## Goal

Eliminate silent wire-contract drift between `moq-dev/moq.pro`'s `/v1` API and
`kixel-ai/terraform-provider-kixel` by generating `internal/client/` response
and create wire types from a checked-in snapshot of `/v1`'s published OpenAPI
specification (`api/openapi.json`), validating every provider request and
offline mock response in `go test` against that spec, and running a scheduled
upstream drift check in CI—while keeping the Terraform Plugin Framework
resource layer (`internal/provider/`) hand-written.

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
  explicit `map[string]any` RFC 7396 merge-patch bodies), wrap offline
  `httptest` mock servers in OpenAPI request/response validation middleware in
  `go test`, and detect upstream `/v1` changes automatically via a scheduled
  spec-drift workflow wired into `.github/workflows/alert.yml`. Keep
  `internal/provider/` HCL schemas hand-written for clean singletons,
  `RequiresReplace`, write-only secrets, and in-place rotation. (Rejected:
  generating Terraform resources from OpenAPI, leaving `httptest` mocks
  unvalidated against `api.json`, or relying solely on manual `just sync-spec`
  runs to discover upstream drift.)

Implementation:

- **Vendored OpenAPI snapshot & codegen (`api/openapi.json`, `tools/go.mod`, `justfile`):**
  - Check in the published `/v1` OpenAPI document at `api/openapi.json` so
    `just check` and `just ci` remain offline and deterministic.
  - Check the published `api.json`'s OpenAPI version (`3.0.x` vs `3.1.x`) first
    and pin a compatible Go generator (`oapi-codegen` or a 3.1-capable
    equivalent) in `tools/go.mod` wired via `go generate` to emit
    `internal/client/types_gen.go` (response and create wire types), deleting
    duplicated hand-written structs from `internal/client/types.go`.
  - Configure generator type overrides so `Key.PublicKey` remains
    `json.RawMessage` (stored verbatim in state without key-order re-encoding)
    and RFC 3339 timestamps (`createdAt`, `updatedAt`, etc.) remain plain
    `string` (preserving exact server formatting and fractional seconds); add a
    unit test verifying verbatim round-trip preservation for both.
  - Add a `just sync-spec` recipe that fetches `https://doc.kixel.ai/api.json`
    (overridable via `KIXEL_OPENAPI_URL` for staging or a local `moq.pro`
    export), writes formatted JSON to `api/openapi.json`, and regenerates
    `internal/client/types_gen.go`.
  - Gate `internal/client/types_gen.go` drift in `just ci` and
    `.github/workflows/test.yml`'s `generate` job.
- **OpenAPI request/response validation middleware (`internal/provider/openapi_test.go`):**
  - Add a test-only OpenAPI validator compatible with `api/openapi.json`'s
    OpenAPI version (e.g., `kin-openapi` for 3.0 or `libopenapi-validator` for
    3.1; verify `go list -deps .` pulls no OpenAPI validator into the
    production provider binary).
  - Wrap the offline `httptest` mock server handlers in validation middleware
    that checks every incoming request (route, HTTP method, query parameters,
    `Content-Type`, and JSON request body including unknown fields and
    merge-patch `null`s) and every outgoing JSON response status/body against
    `api/openapi.json`.
  - Add an explicit undeclared-query-parameter check against the matched
    OpenAPI operation's declared query parameters (since validators such as
    `kin-openapi` ignore unknown query parameters by default, whereas `/v1`
    rejects them with `400`).
  - Provide an opt-in helper flag on the mock server to exempt deliberate
    fault-injection responses (such as bare body-less 404/5xx outage tests)
    from response-body schema validation while still validating their requests.
  - Route all offline provider tests through this wrapper so a removed
    endpoint, renamed field, or stale mock response fails `go test ./...`
    immediately, and add negative tests proving an unknown JSON field, unknown
    query parameter, or removed path fails validation.
- **Scheduled upstream drift detection (`.github/workflows/openapi-drift.yml`, `.github/workflows/alert.yml`):**
  - Add a read-only scheduled GitHub Actions workflow (`name: OpenAPI Drift`,
    running daily on `schedule` and `workflow_dispatch` on `main`) that runs
    `just sync-spec` against `https://doc.kixel.ai/api.json` and fails if
    `git status --porcelain -- api/openapi.json internal/client/types_gen.go`
    is non-empty.
  - Add `OpenAPI Drift` to `.github/workflows/alert.yml`'s `workflows:` list so
    upstream `/v1` contract drift alerts maintainers automatically.

Verification: `just ci` passes offline with generated `types_gen.go` drift
checked, every provider mock test validated against `api/openapi.json`,
`go list -deps .` confirming no runtime OpenAPI dependency in the provider
binary, verbatim `PublicKey`/timestamp round-trip tests passing, negative
contract tests catching unknown JSON/query fields and removed routes, and the
`OpenAPI Drift` workflow wired into `alert.yml`.

## Waiting

- moq-dev/moq.pro: `/v1` OpenAPI specification must be published at `https://doc.kixel.ai/api.json` (on 2026-12-27 from an unrestricted host, `curl` returned DNS NXDOMAIN `Could not resolve host` for both `doc.kixel.ai` and `doc.moq.pro`). Cleared once `curl -sf https://doc.kixel.ai/api.json | jq -e '.openapi and .paths'` exits 0.

## Required

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - ships `v0.1.0` before refactoring `internal/client/` onto OpenAPI codegen and validation
