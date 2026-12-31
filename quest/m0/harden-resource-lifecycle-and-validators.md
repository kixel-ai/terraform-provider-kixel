# [S] Harden resource lifecycles, plan modifiers, and input validators

## Goal

Fix verified resource lifecycle, plan-time, and validation bugs across
`kixel_auth_endpoint`, `kixel_recording_rule`, and shared validators/import
parsers so partial creation failures never wedge singletons, replacements never
pin stale computed timestamps, `force_destroy` draining cannot spin forever, and
invalid path segments or drift traps fail closed at `validate` and `import`
time.

Non-goals: changing HCL attribute names or wire contracts, or modifying
`kixel_signing_key` scope/custody logic (tracked in
[harden-signing-key-scope-and-custody.md](/quest/m0/harden-signing-key-scope-and-custody.md)).

## Plan

Decided 2026-12-31 (`quest-plan`, orchestrator):

- ✅ Clean up a newly created `kixel_auth_endpoint` when `POST` returns `201`
  without a `secret`, matching `kixel_webhook`, `kixel_stream_key`,
  `kixel_signing_key`, and `kixel_*_token`. Leaving an unrecorded singleton
  behind wedges subsequent applies on `409 already_exists` and exposes live
  traffic to an endpoint whose secret the caller never received. (Rejected:
  leaving cleanup to manual import/deletion.)
- ✅ Bound `kixel_recording_rule`'s `force_destroy` batch drain loop with a
  finite batch ceiling and context check rather than looping forever on
  repeated `more: true, pending > 0` responses. (Rejected: requiring `pending`
  to strictly decrease, which would break legitimate fixed-size batch drains
  such as 100 recordings per call.)

Implementation:

- **`kixel_auth_endpoint` missing-secret cleanup (`internal/provider/access_resources.go`):**
  - When `CreateAuthEndpoint` returns `endpoint.Secret == nil || *endpoint.Secret == ""`,
    call `DeleteAuthEndpoint(ctx, pid)` before returning the error. Treat `404`
    as already cleaned up; on any other delete error, report the cleanup failure
    with manual removal guidance.
- **`kixel_recording_rule` plan modifier, drain bound, and `prefix` validator (`internal/provider/recording_rule_resource.go`):**
  - In `ModifyPlan`, copy `state.UpdatedAt` onto `resp.Plan` only when
    `prefix` and `project_id` are also known and equal to `state`, so
    `prefix`/`project_id` replacements plan `updated_at` as unknown
    (`(known after apply)`).
  - In `Delete` (`force_destroy = true`), check `ctx.Err()` before each
    `DeleteRuleRecordings` call and enforce a finite upper bound on drain
    batches (for example, `1000` batches), returning an actionable error naming
    `ruleDisabled` if the server still reports `more: true`.
  - Add `trimmedStringValidator{name: "prefix"}` and the `(?s)` regex flag
    (`(?s)^$|^[^/](?:.*[^/])?$`) to `prefix`, matching `kixel_stream_key.path`
    so leading/trailing whitespace cannot trigger a replacement drift loop and
    multiline strings without slashes do not produce a misleading slash error.
- **Shared validators and import parsers (`internal/provider/validators.go`, `internal/provider/common.go`, `internal/provider/token_resources.go`, single-part `ImportState` methods):**
  - Reject `"."` and `".."` in `idValidator`, `importParts`, and single-part
    `ImportState` methods (consolidated behind a shared helper for
    `project`, `public_access`, `session_limits`, `auth_endpoint`, and
    `org_billing_settings`) so invalid path segments fail closed at
    `validate`/`import` time rather than during `apply` inside `client.do`.
  - Add the standard `if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() { return }`
    guard to `orgPermissionValidator.ValidateString`.
  - In `canonicalEmailValidator`, inspect the domain for non-ASCII runes only
    when `@` is present so non-email values without `@` do not produce a
    misleading punycode-domain error while `/v1` continues to own email syntax.
  - Guard `if req.Plan.Raw.IsNull() { return }` in
    `jsonEquivalentPlanModifier.PlanModifyString` for consistency with
    `rfc3339RequiresReplace` and `useStateUnlessURLChanged`.
- **Tests and fuzz proofs:**
  - Add unit tests for `kixel_auth_endpoint` missing-secret cleanup (`204`,
    `404`, and `403` cleanup failure), `kixel_recording_rule` replacement
    planning `updated_at` as unknown, `force_destroy` batch-ceiling refusal,
    and `prefix` whitespace/multiline validation.
  - Extend `TestContractValidators` and import tests to verify `"."` and `".."`
    rejection across resources and data sources, plus add fuzz/property tests
    for `canonicalEmailValidator` and `importParts`.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift,
and `just fuzz 15s` passes cleanly.

## Related

- [Strengthen lifecycle simulator, mock fidelity, and generator proofs](/quest/m1/strengthen-sim-and-codegen-proofs.md) - upgrades `mockV1` post-commit fault injection and advancing timestamps so `TestLifecycleSimulation` mechanically catches these bug classes
- [Harden signing key scope, custody, and JWK handling](/quest/m0/harden-signing-key-scope-and-custody.md) - sibling `m0` provider hardening quest
