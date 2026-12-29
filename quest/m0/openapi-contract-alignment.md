# [M] Anchor internal/client and mock tests to the /v1 OpenAPI 3.1 spec

## Goal

Eliminate silent wire-contract drift between `moq-dev/moq.pro`'s `/v1` OpenAPI
3.1 API and `kixel-ai/terraform-provider-kixel` before `v0.1.0` by generating
typed response, create, and RFC 7396 merge-patch structs from a checked-in
`api/openapi.json` snapshot, consolidating the scattered hand-rolled test mocks
into one OpenAPI-validated fake `/v1` server, cleaning up inconsistent
`Client.Do` update calls, verifying offline provider tests and example
validation on both Terraform and OpenTofu in CI, and running a scheduled
upstream drift check—while keeping the Terraform Plugin Framework resource
layer (`internal/provider/`) hand-written.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer + `VISION.md`), refined 2026-12-28
(`quest-plan`, maintainer), and promoted from `m1` to `m0` on 2026-12-29
(`quest-plan`, delegated maintainer follow-up):

- ✅ Move OpenAPI wire alignment from `m1` into `m0` (unblocked as soon as
  `fix-recording-rule-and-acceptance-drift.md` merges) and add OpenTofu offline
  test/example parity in CI `build`. `https://doc.kixel.ai/api.json` is already
  live, and upstream `/v1` is actively moving through pre-freeze contract
  hardening (`signing-key-contract-hardening.md`, `pre-publish-contract-cut.md`,
  `pipelines-spike.md`, `#7970`); anchoring `internal/client/` and test mocks to
  OpenAPI 3.1 now gives compile-time drift detection for every pre-`v0.1.0`
  sync, ships the `Client.Do` update fixes in `v0.1.0`, and verifies write-only
  `kixel_bucket` credentials on OpenTofu in CI. (Rejected: keeping OpenAPI
  alignment deferred to `m1` while manually tracking upstream `/v1` pre-freeze
  changes across scattered mocks.)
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
- **OpenTofu offline test & example-validation parity (`flake.nix`, `justfile`, `.github/workflows/test.yml`, `tools/validate-examples.sh`):**
  - Parameterize `tools/validate-examples.sh` with `TERRAFORM_BIN="${TERRAFORM_BIN:-terraform}"`
    so the same validation script runs cleanly against both `terraform` and
    `tofu`.
  - Add `pkgs.opentofu` to `flake.nix`'s default `devShell`, update `justfile`'s
    `_offline` check to require `tofu` alongside `go` and `terraform` (updating
    `README.md`'s local prerequisite note to match), and run
    the OpenTofu offline provider tests
    (`TF_ACC_PROVIDER_HOST=registry.opentofu.org TF_ACC_PROVIDER_NAMESPACE=hashicorp TF_ACC_TERRAFORM_PATH=$(command -v tofu) go test -race ./internal/provider`,
    setting those env vars only on the OpenTofu invocation so Terraform tests
    are unaffected) plus `TERRAFORM_BIN=tofu ./tools/validate-examples.sh` in
    `just check` / `just ci` so local checks and `.githooks/pre-push` match CI
    `build` (since PRs run no CI).
  - In `.github/workflows/test.yml`'s `build` job, install OpenTofu (`1.13.*`,
    `tofu_wrapper: false`) alongside Terraform (`1.17.*`) and run the same
    OpenTofu offline provider tests
    (`TF_ACC_PROVIDER_HOST=registry.opentofu.org TF_ACC_PROVIDER_NAMESPACE=hashicorp TF_ACC_TERRAFORM_PATH=$(command -v tofu) go test -race ./internal/provider`)
    plus `TERRAFORM_BIN=tofu bash tools/validate-examples.sh` (verifying
    `tofu validate` with `TF_CLI_CONFIG_FILE` `dev_overrides` locally) so
    Protocol 6 `WriteOnly` `kixel_bucket` tests and all offline suites are
    verified on both Terraform and OpenTofu locally and on every `main` push.

Note: the former OpenAPI publication wait was cleared on 2026-12-28
(`https://doc.kixel.ai/api.json` serves OpenAPI 3.1.0).

Verification: `just ci` passes offline with generated `types_gen.go` drift
checked, no untyped `map[string]any` request bodies remaining in
`internal/provider/`, all offline provider tests routed through the single
OpenAPI 3.1-validated fake `/v1` server and passing under both Terraform and
OpenTofu, `go list -deps .` confirming no runtime OpenAPI dependency in the
provider binary, verbatim `PublicKey`/timestamp round-trip tests passing,
negative contract tests catching unknown JSON/query fields and removed routes,
and the `OpenAPI Drift` workflow wired into `alert.yml`.

## Required

- [Fix recording-rule format/drain bugs, rotation acceptance, and README drift](/quest/m0/fix-recording-rule-and-acceptance-drift.md) - avoids merge conflicts on `internal/client/types.go` and test files while PR #66 lands

## Related

- [Align kixel_signing_key with pre-freeze /v1 custody, scope, jwk, and enabled contracts](/quest/m0/align-signing-keys-pre-freeze.md) - uses `just sync-spec` and the validated fake `/v1` server to adopt the hardened signing-key contract before `v0.1.0`
- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - ships `v0.1.0` backed by OpenAPI-generated wire types and dual-CLI offline coverage
- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - migrates auth endpoint CRUD onto the additive `POST`/`PATCH` routes once published in `api.json`
- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - reuses generated `ApiToken`/`Org` wire types and the validated fake `/v1` server
