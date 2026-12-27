# [M] Anchor internal/client and mock tests to the /v1 OpenAPI spec

## Goal

Eliminate silent wire-contract drift between `moq-dev/moq.pro`'s `/v1` API and
`kixel-ai/terraform-provider-kixel` by validating every provider request and
offline mock response in `go test` against a checked-in snapshot of `/v1`'s
published OpenAPI specification (`api/openapi.json`), while keeping the
Terraform Plugin Framework resource layer and small wire structs hand-written.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer + delegated design):

- ✅ Keep the hand-written `internal/client/` for `v0.1.0`, then anchor wire
  contracts to `/v1`'s published OpenAPI spec post-release once
  `https://doc.kixel.ai/api.json` is live. (Rejected: blocking `v0.1.0` on
  OpenAPI work before `api.json` is published, or relying indefinitely on
  manual Rust-to-Go transcription.)
- ✅ Validate all provider requests and `httptest` mock responses against a
  checked-in `api/openapi.json` snapshot in `go test` (via a lightweight
  OpenAPI validation helper), keeping `internal/client/types.go` (~100 LOC)
  and `internal/provider/` hand-written. (Rejected: generating Terraform
  resources from OpenAPI, which produces unidiomatic HCL for singletons and
  secret rotation, or replacing `types.go` with verbose `oapi-codegen`
  nullable-patch boilerplate.)

Implementation:

- **Vendored OpenAPI snapshot & refresh recipe (`api/openapi.json`, `justfile`):**
  - Check in the published `/v1` OpenAPI document at `api/openapi.json` so
    `just check` and `just ci` remain offline and deterministic.
  - Add a `just sync-spec` recipe that fetches `https://doc.kixel.ai/api.json`
    (overridable via `KIXEL_OPENAPI_URL` for staging or a local `moq.pro`
    export) and writes formatted JSON to `api/openapi.json`.
- **OpenAPI request/response validation middleware (`internal/provider/openapi_test.go`):**
  - Add a test-only OpenAPI validator (e.g., `github.com/getkin/kin-openapi`
    loaded from `api/openapi.json`, with no production binary dependency unless
    kept in `go.mod` test-only imports—verify `go list -deps .` does not pull
    it into the provider binary).
  - Wrap the offline `httptest` mock server handlers in a validation
    middleware that checks every incoming request (route, HTTP method, query
    parameters, `Content-Type`, and JSON request body including unknown fields)
    and every outgoing JSON response status/body against `api/openapi.json`.
  - Ensure all offline provider tests (`mock_test.go`,
    `keys_webhooks_test.go`, `secret_rotation_test.go`, and bucket/recording
    rule tests) run through this wrapper so a removed endpoint, renamed field,
    or stale mock response fails `go test ./...` immediately.
  - Add a dedicated negative test verifying that an unknown JSON field, an
    unknown query parameter, or a removed endpoint path fails the middleware.

Verification: `just ci` passes offline with every provider mock test validated
against `api/openapi.json`, `go list -deps .` confirms the provider binary adds
no runtime OpenAPI dependency, and the negative contract tests catch unknown
fields and removed routes.

## Waiting

- moq-dev/moq.pro: `/v1` OpenAPI specification must be published at `https://doc.kixel.ai/api.json` (on 2026-12-27 `doc.kixel.ai` did not resolve and `https://doc.moq.pro/api.json` also failed to resolve). Cleared once `curl -sf https://doc.kixel.ai/api.json | jq -e '.openapi and .paths'` exits 0.

## Required

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - ships `v0.1.0` before adding OpenAPI contract-validation tooling
