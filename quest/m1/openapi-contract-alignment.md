# [M] Anchor internal/client and mock tests to the /v1 OpenAPI 3.1 spec

## Goal

Eliminate silent wire-contract drift between `moq-dev/moq.pro`'s `/v1` OpenAPI
3.1 API and `kixel-ai/terraform-provider-kixel` by generating typed response,
create, and RFC 7396 merge-patch structs from a checked-in `api/openapi.json`
snapshot, consolidating the scattered hand-rolled test mocks into one
OpenAPI-validated fake `/v1` server, cleaning up inconsistent `Client.Do`
update calls, and running a scheduled upstream drift check in CI—while keeping
the Terraform Plugin Framework resource layer (`internal/provider/`)
hand-written.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer + `VISION.md`) and refined
2026-12-28 (`quest-plan`, maintainer):

- ✅ Keep the hand-written `internal/client/` for `v0.1.0`, then anchor wire
  contracts to `/v1`'s published OpenAPI 3.1 specification post-release once
  `https://doc.kixel.ai/api.json` is live. (Rejected: blocking `v0.1.0` on
  OpenAPI work before `api.json` is published, or relying indefinitely on
  manual Rust-to-Go transcription.)
- ✅ Generate `internal/client/types_gen.go` from a checked-in
  `api/openapi.json` snapshot (for response, create, AND typed 3-state
  `Patch[T]` / `OptNil[T]` RFC 7396 merge-patch bodies, eliminating untyped
  `map[string]any` payloads while keeping `internal/client/client.go`
  hand-written for retries, `Idempotency-Key`, and response safety), collapse
  the scattered ad-hoc `httptest.NewServer` mocks into one minimal stateful
  fake `/v1` handler wrapped in OpenAPI 3.1 request/response/query validation
  middleware, and detect upstream `/v1` changes automatically via a scheduled
  spec-drift workflow wired into `.github/workflows/alert.yml`. Keep
  `internal/provider/` HCL schemas hand-written for clean singletons,
  `RequiresReplace`, write-only secrets, and in-place rotation. (Rejected:
  generating Terraform resources from OpenAPI, keeping untyped `map[string]any`
  patch bodies and fragmented mocks, or relying solely on manual
  `just sync-spec` runs to discover upstream drift.)

Implementation:

- **Vendored OpenAPI 3.1 snapshot & typed wire codegen (`api/openapi.json`, `tools/go.mod`, `justfile`):**
  - Check in the published `/v1` OpenAPI 3.1 document (`rs/api-schema/src/v1/mod.rs`
    in `moq-dev/moq.pro` emits OpenAPI `3.1.0` with `x-extensible-enum`) at
    `api/openapi.json` so `just check` and `just ci` remain offline and
    deterministic.
  - Pin an OpenAPI 3.1-capable Go code generator in `tools/go.mod` (`ogen`,
    which natively supports OpenAPI 3.1 and 3-state `OptNil[T]` merge-patch
    types, or an equivalent 3.1-capable generator paired with a small local
    3-state `Patch[T]` generic type) wired via `go generate` to emit
    `internal/client/types_gen.go`, deleting duplicated hand-written structs
    from `internal/client/types.go` and replacing stringly-typed
    `map[string]any` request/patch bodies across `internal/provider/*.go`.
  - Configure type overrides so `Key.PublicKey` remains `json.RawMessage`
    (stored verbatim in state without key-order re-encoding, relying on
    [moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) so
    `POST` and `GET` return matching Postgres `jsonb` order) and RFC 3339
    timestamps (`createdAt`, `updatedAt`, etc.) remain plain `string`
    (preserving exact server formatting and microsecond precision); add a unit
    test verifying verbatim round-trip preservation for both. Confirm the synced
    `api/openapi.json` includes `ApiError.billingUrl` (present in `moq-dev/moq.pro`
    `rs/api-schema/src/v1/error.rs`) so `402` response validation accepts it.
  - Clean up inconsistent `Client.Do` update calls while migrating to typed
    requests: decode `PATCH /projects/{pid}` directly into `client.Project`
    instead of discarding `Out: nil` and making a redundant `GET`
    (`internal/provider/project_resource.go`), and set `Safe: true`
    consistently on idempotent merge-patch calls (`PATCH /projects/{pid}`,
    `PATCH /limits`, `PATCH /keys/{kid}`).
  - Add a `just sync-spec` recipe that fetches `https://doc.kixel.ai/api.json`
    (overridable via `KIXEL_OPENAPI_URL` for staging or a local `moq.pro`
    export), writes formatted JSON to `api/openapi.json`, and regenerates
    `internal/client/types_gen.go`.
  - Gate `internal/client/types_gen.go` drift in `just ci` and
    `.github/workflows/test.yml`'s `build` job.
- **Unified OpenAPI 3.1-validated fake `/v1` server (`internal/provider/mock_test.go`, `internal/provider/openapi_test.go`):**
  - Add a test-only OpenAPI 3.1 validator (e.g., `libopenapi-validator`, since
    `kin-openapi` targets 3.0 and `v1` emits OpenAPI `3.1.0`; verify
    `go list -deps .` pulls no OpenAPI validator into the production provider
    binary).
  - Consolidate the scattered hand-rolled `httptest.NewServer` handlers across
    `mock_test.go`, `keys_webhooks_test.go`, `bucket_resource_test.go`,
    `recording_rule_resource_test.go`, and `secret_rotation_test.go` into
    **one** small stateful in-memory fake `/v1` server covering all 8 resources
    and `data.kixel_project`, with a lightweight fault-injection queue for
    error, mid-body EOF, and retry tests.
  - Wrap the fake `/v1` handler in OpenAPI 3.1 validation middleware that
    checks every incoming request (route, HTTP method, query parameters,
    `Content-Type`, and JSON request body including unknown fields and
    merge-patch `null`s) and every outgoing JSON response status/body against
    `api/openapi.json`.
  - Add an explicit undeclared-query-parameter check against the matched
    OpenAPI operation's declared query parameters (since validators often
    ignore unknown query parameters by default, whereas `/v1` rejects them
    with `400`).
  - Provide an opt-in helper flag on the fake server to exempt deliberate
    fault-injection responses (such as bare body-less 404/5xx outage tests)
    from response-body schema validation while still validating their requests.
  - Route all offline provider tests through this validated fake `/v1` server
    so a removed endpoint, renamed field, or stale mock response fails
    `go test ./...` immediately, and add negative tests proving an unknown JSON
    field, unknown query parameter, or removed path fails validation.
- **Scheduled upstream drift detection (`.github/workflows/openapi-drift.yml`, `.github/workflows/alert.yml`):**
  - Add a read-only scheduled GitHub Actions workflow (`name: OpenAPI Drift`,
    running daily on `schedule` and `workflow_dispatch` on `main`) that runs
    `just sync-spec` against `https://doc.kixel.ai/api.json` and fails if
    `git status --porcelain -- api/openapi.json internal/client/types_gen.go`
    is non-empty.
  - Add `OpenAPI Drift` to `.github/workflows/alert.yml`'s `workflows:` list so
    upstream `/v1` contract drift alerts maintainers automatically.

Note: the former OpenAPI publication wait was cleared on 2026-12-28
(`https://doc.kixel.ai/api.json` serves OpenAPI 3.1.0).

Verification: `just ci` passes offline with generated `types_gen.go` drift
checked, no untyped `map[string]any` request bodies remaining in
`internal/provider/`, all offline provider tests routed through the single
OpenAPI 3.1-validated fake `/v1` server, `go list -deps .` confirming no
runtime OpenAPI dependency in the provider binary, verbatim
`PublicKey`/timestamp round-trip tests passing, negative contract tests
catching unknown JSON/query fields and removed routes, and the `OpenAPI Drift`
workflow wired into `alert.yml`.

## Required

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - ships `v0.1.0` before refactoring `internal/client/` onto OpenAPI codegen and validation

## Related

- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - migrates auth endpoint CRUD onto the additive `POST`/`PATCH` routes once published in `api.json`
