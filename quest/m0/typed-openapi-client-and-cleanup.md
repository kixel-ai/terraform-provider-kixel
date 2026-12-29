# [M] Compile-time typed OpenAPI wire client and legacy cleanup

## Goal

Replace `tools/wire/main.go`'s hand-maintained struct allowlist/special cases
and `internal/provider`'s untyped `client.Do` calls with OpenAPI 3.1-generated
typed operation bindings so endpoint path, HTTP method, query parameter, and
payload mismatches fail at `go build` instead of runtime tests—and delete the
pre-rename `moqpro_` token shim.

Non-goals: pulling `ogen`, `kin-openapi`, or `jsonschema` into the compiled
provider binary (`go list -deps .` must stay clean), or deleting the local
`ApiError.billingUrl` `jq` patch in `just sync-spec` (`justfile`) before
production `doc.kixel.ai/api.json` deploys it (handled in
[align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md)).

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Place this cleanup in `m0` so agents can land it immediately without
  blocking [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md), rewriting
  `tools/wire` cleanly rather than bolting more struct special cases onto it
  as new resources land in `m1`. (Rejected: keeping untyped string paths +
  `Body: any` calls across resources, or waiting until post-`v0.1.0`.)
- ✅ Delete the legacy `moqpro_` token prefix hint in `Error.remediation`
  (`internal/client/client.go`) and `TestLegacyTokenHint`
  (`internal/client/client_test.go`)—the provider is unpublished under
  `kixel-ai/kixel` and carries no pre-rename shims per `VISION.md` and
  `AGENTS.md`. (Rejected: keeping pre-rename `moqpro_` diagnostics.)

Implementation:

- **Operation-driven OpenAPI codegen (`tools/wire/main.go`, `internal/client/types_gen.go`, `internal/client/ops_gen.go`):**
  - Drive generation from an explicit list of OpenAPI `operationId`s used by
    the provider rather than a fragile `PathRegex` plus hardcoded 28-struct
    name list, pulling transitive request/response/patch schemas directly from
    `api/openapi.json` via `ogen/gen`.
  - Eliminate per-struct naming/tag hacks (`SigningKey -> Key`, `name !=
    "AuthEndpoint"`, hardcoded `AuthEndpointInput.timeoutMs` check) in favor
    of uniform OpenAPI 3.1 schema rules (merge-patch `Patch[T]` on `PATCH`
    request schemas and nullable/optional pointers derived directly from
    OpenAPI `required` and `nullable` metadata).
  - Emit typed per-operation methods on `*Client` (e.g., `CreateProject`,
    `UpdateRecordingRule`, `DeleteRuleRecordings`, `RotateWebhook`) that bind
    exact HTTP method, escaped path template, typed query params, typed request
    body, typed decoded response, and retry/idempotency policy (`Idempotency-Key`
    vs `Safe: true`) from the OpenAPI operation spec.
  - Migrate every caller in `internal/provider/` (and the sweeper in
    `internal/provider/provider_test.go`) to the generated `*Client` methods
    and unexport `Client.Do` / `Request` (or confine raw `Do` to `client`
    tests) so resources cannot construct untyped paths or bodies.
  - Update `justfile` (`_ci` / `_committed`), `.github/workflows/test.yml`, and
    `.github/workflows/openapi-drift.yml` to check every generated file under
    `internal/client/*_gen.go`, while preserving the `go list -deps .`
    exclusion gate.
- **Prune legacy `moqpro_` shim (`internal/client/client.go`, `internal/client/client_test.go`):**
  - Delete the `strings.HasPrefix(token, "moqpro_")` branch in
    `Error.remediation` (`internal/client/client.go`) and
    `TestLegacyTokenHint` (`internal/client/client_test.go`).

Verification: `just ci` passes on Terraform and OpenTofu with zero drift in
`internal/client/*_gen.go`, `docs/`, and `examples/`; `go list -deps .`
contains zero OpenAPI/ogen/jsonschema dependencies; and `internal/provider/`
contains zero raw string API paths or `Body: any` client calls.

## Related

- [Align kixel_signing_key with pre-freeze /v1 custody, scope, jwk, and enabled contracts](/quest/m0/align-signing-keys-pre-freeze.md) - drops the temporary `ApiError.billingUrl` `jq` patch when syncing `doc.kixel.ai/api.json`
- [Add fuzz, property, lifecycle simulation, and applied-example proofs](/quest/m0/fuzz-and-lifecycle-proofs.md) - sibling `m0` verification quest
