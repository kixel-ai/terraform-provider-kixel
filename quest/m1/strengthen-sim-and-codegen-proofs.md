# [M] Strengthen lifecycle simulator, mock fidelity, and generator proofs

## Goal

Close verified mechanical-proof blind spots in `mockV1`,
`TestLifecycleSimulation`, `tools/wire`, and `internal/llmsgen` so the test
suite independently exercises client-custody signing keys, post-commit
secret-loss cleanup, distinct replacement timestamps, OpenAPI 3.1 `oneOf`
nullability, and all attribute replacement plan modifiers.

Non-goals: changing provider runtime behavior or HCL schemas (tracked in the
`m0` hardening quests), or adding live acceptance tests.

## Plan

Decided 2026-12-31 (`quest-plan`, orchestrator):

- ✅ Decouple proof, mock, and generator hardening into `m1` rather than gating
  `v0.1.0` publish on it: the `m0` bug-fix quests each carry targeted unit and
  fuzz regressions, while this quest upgrades the shared simulator, mock API,
  wire codegen, and `llmsgen` harnesses cleanly for ongoing topology expansion.
  (Rejected: blocking `v0.1.0` on test-harness and generator rewrites.)
- ✅ Replace `mockV1`'s circular call to provider helper `normalizeSigningScope`
  with an independent mock encoding of `/v1`'s JWK `scope` format (`put`/`get`
  with `/**` globs) so the fake server proves the provider's decoder rather
  than mirroring it. (Rejected: continuing to share provider normalization code
  inside the fake server.)

Implementation:

- **`mockV1` fidelity and post-commit fault injection (`internal/provider/mock_test.go`):**
  - Add a post-commit reply hook/mode (executed *after* `m.handle` persists
    state) so `missSecret` tests simulate a server committing the resource
    before returning a secret-less `201`, mechanically proving that every
    secret-issuing resource deletes/revokes on cleanup and leaves `mockV1`
    empty.
  - Advance mock timestamps monotonically across creates and updates instead of
    returning constant `createdAt`/`patchedAt` so stale computed timestamps on
    replacement fail loudly.
  - Replace `mockV1.createKey`'s call to `normalizeSigningScope` with an
    independent JWK `put`/`get` + `/**` encoder, canonicalize `mockOrigin`
    (lowercase host, default `:443`, IDNA), trim whitespace on `importKey`
    base64url inputs, and reject duplicate `createProject` IDs with
    `409 already_exists`.
- **`TestLifecycleSimulation` expansion (`internal/provider/lifecycle_sim_test.go`):**
  - Extend `simKey` to cover both `custody = "api"` and `custody = "client"`,
    `scope` (including equivalent-scope respelling in `respell()`), and
    `enabled = false` at creation; restore `missSecret(simKey)` into `scenarios`
    and verify `simWorld.privateKey` in `checkState` (removing dead state and
    dead scenario code).
  - Add `expires_at` (including equivalent RFC 3339 spellings in `respell()`)
    to `simProjectToken` and `simOrgToken`.
  - Simulate multi-batch `kixel_recording_rule` `force_destroy` draining
    (`more: true` followed by `more: false`).
- **`tools/wire` OpenAPI 3.1 nullability and tests (`tools/wire/main.go`, `tools/wire/main_test.go`):**
  - Check ogen IR nullability (`f.Type.IsGeneric() && f.Type.GenericVariant.Nullable`)
    alongside `p.Schema.Nullable` in `render()` so required OpenAPI 3.1
    `oneOf: [{$ref}, {type: "null"}]` fields emit pointer types instead of
    non-pointer values.
  - Handle `ir.KindPointer` in `goType()`, reject undeclared `limit` query
    parameters on non-paginated routes, and delete the dead `readOnly := false`
    variable and stale `readOnlyPosts` comment.
  - Add `tools/wire/main_test.go` covering OpenAPI 3.1 `oneOf` nullability
    (required and optional), merge-patch `Patch[T]` rendering, pagination
    validation, `Idempotency-Key` enforcement, and panic guards.
- **`internal/llmsgen` replacement detection (`internal/llmsgen/main.go`, `internal/llmsgen/main_test.go`):**
  - Invoke `PlanModifyBool` for `BoolAttribute` and `PlanModifyObject` for
    `SingleNestedAttribute` in `replaces()` instead of hardcoding `false` for
    bools and `len(PlanModifiers) > 0` for nested objects.
  - Add unit tests in `internal/llmsgen/main_test.go` covering both replacing
    and non-replacing plan modifiers on `BoolAttribute` and
    `SingleNestedAttribute`.

Verification: `just ci` passes on both Terraform and OpenTofu, `go test -race ./...`
passes in both root and `tools/`, and `TestLifecycleSimulation` passes across
`KIXEL_SIM_SEED=1`, `2`, and `3`.

## Related

- [Harden resource lifecycles, plan modifiers, and input validators](/quest/m0/harden-resource-lifecycle-and-validators.md) - fixes the `kixel_auth_endpoint` cleanup and `kixel_recording_rule` replacement timestamp bugs exercised by the upgraded simulator
- [Harden signing key scope, custody, and JWK handling](/quest/m0/harden-signing-key-scope-and-custody.md) - fixes the `kixel_signing_key` scope/custody behavior exercised by `simKey` expansion
