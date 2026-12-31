# [S] Convert recurring agent-context rules into mechanical schema and safety guards

## Goal

Replace prose rules in `AGENTS.md` with fail-closed mechanical checks that run
automatically in `just check` and `just ci`: protocol-level null/unknown/destroy
guards across every resource and data source, exhaustive attribute coverage in
`TestContractValidators`, mechanical live acceptance (`TestAcc*`) coverage
checks across every registered resource, mandatory non-empty schema descriptions
in `internal/llmsgen`, and a fail-closed production endpoint guard in acceptance
tests and the sweeper.

Non-goals: editing `AGENTS.md` or `VISION.md` (owned by
[tighten-agents-md-and-vision.md](/quest/m0/tighten-agents-md-and-vision.md)),
changing provider HCL schemas, or duplicating the simulator/mock upgrades in
[strengthen-sim-and-codegen-proofs.md](/quest/m1/strengthen-sim-and-codegen-proofs.md).

## Plan

Decided 2026-12-31 (`quest-plan`, orchestrator, following maintainer direction
to prefer mechanical guards over prose rules):

- ✅ Convert every mechanically checkable invariant from our PR/transcript audit
  into Go tests, generator errors, or runtime fail-closed guards rather than
  adding prose checklists to `AGENTS.md`, so `tighten-agents-md-and-vision.md`
  can delete the corresponding prose completely once these guards land.
  (Rejected: encoding null/unknown/destroy checklists, schema description
  reminders, and `just acc` production warnings as prose in `AGENTS.md`.)
- ✅ Fail closed in `internal/provider/provider_test.go` (`preCheck` and the
  `kixel_project` sweeper) when `KIXEL_ENDPOINT` is empty or targets production
  `api.kixel.ai` (without `KIXEL_ACC_ALLOW_PROD=1`), while keeping the shipped
  provider binary's default at `https://api.kixel.ai/v1`. This protects live
  runs regardless of whether they start via `just acc`, `just sweep`, or raw
  `TF_ACC=1 go test`. (Rejected: guarding only inside `justfile`, or keeping a
  prose warning in `AGENTS.md`.)

Implementation:

- **Protocol-level null, unknown, and destroy guard (`internal/provider/schema_guards_test.go`):**
  - Add `TestSchemaGuards` walking every registered resource and data source
    from `GetProviderSchema` (automatically covering future resources without a
    manual list):
    - Call `ValidateResourceConfig` and `ValidateDataResourceConfig` with an
      all-null config (must not panic) and a configurable-unknown config (every
      `Optional` or `Required` attribute set to unknown; computed-only
      attributes set to null so the framework does not reject read-only
      attributes—must not panic or return error diagnostics).
    - For every resource, construct a valid non-null prior state (using minimal
      valid values for each attribute's Terraform type) and call
      `PlanResourceChange` for:
      1. **Create with unknowns** (null prior state, configurable attributes
         unknown, computed-only attributes null): must not panic or return error
         diagnostics.
      2. **Destroy** (non-null prior state, null proposed state): exercises
         resource-level `ModifyPlan`; must not panic, must not return error
         diagnostics, and must not set `RequiresReplace`.
      3. **Update with unknowns** (non-null prior state, proposed config with
         unknown configurable values, plus single-attribute-unknown updates):
         must not panic or fail with `"Value Conversion Error"` (catches
         struct-pointer decoding crashes and unguarded unknown nested
         attributes).
    - Because Plugin Framework v1.19.0 skips attribute-level plan modifiers when
      `PlannedState.Raw` is null, also walk every resource's schema
      `PlanModifiers` (string, bool, int64, set, and nested object) directly
      with a truly null raw plan
      (`tfsdk.Plan{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}`,
      not `nullResourcePlan`, whose object value is non-null with null fields)
      and a null `PlanValue` paired with a non-null `State.Raw` and
      `StateValue`, asserting no panic, no errors, and
      `RequiresReplace == false` (directly enforcing `req.Plan.Raw.IsNull()`
      guards such as `jsonEquivalentPlanModifier`).
- **Exhaustive attribute coverage in `TestContractValidators` (`internal/provider/mock_test.go`):**
  - Assert that every resource in `schemas.ResourceSchemas` is present in
    `TestContractValidators`'s forward-compatibility map.
  - Walk every configurable (`Optional` or `Required`) `string`, `int64`, and
    `set(string)` attribute (including nested attributes) on every resource and
    fail the test if any attribute is neither exercised in the
    forward-compatibility map nor listed in an explicit, audited allowlist of
    drift-trap / semantic-typed attributes (`id`, `project_id`, `org_id`,
    `public_key`, `url`, `prefix`, `path`, `expires_at`, `billing_contact`,
    `custody`, `read`, `write`, `secret_rotation_version`, etc.), preventing
    future PRs from adding unchecked attributes or client-side enum validators
    (such as a `set(string)` `OneOf` validator) without forward-compatibility
    coverage.
- **Mechanical live acceptance coverage check (`internal/provider/schema_guards_test.go`):**
  - Parse `internal/provider/*_test.go` with `go/parser` and assert that every
    registered resource type (`kixel_<name>`) in `schemas.ResourceSchemas` is
    referenced by a `TestAcc*` test function—following package-level constants
    and helper functions called from the `TestAcc*` body (e.g.
    `orgBillingAddr` / `orgBillingConfig` in `TestAccOrgBillingSettings`)—so a
    new resource cannot land without live staging acceptance coverage.
- **Fail-closed schema descriptions (`internal/llmsgen/main.go`, `internal/llmsgen/main_test.go`):**
  - In `render`, `writeResource`, data-source rendering, and `attributeRows`,
    return an error if the provider, any resource, any data source, or any
    attribute (including nested attributes) has an empty trimmed
    `MarkdownDescription`.
  - Add unit tests in `internal/llmsgen/main_test.go` verifying that an omitted
    description on a resource or nested attribute fails generation.
- **Fail-closed production guard for acceptance tests and sweeper (`internal/provider/provider_test.go`, `README.md`):**
  - Extract a small helper `acceptanceEndpoint(env func(string) string) (string, error)`
    used by both `preCheck` and the `kixel_project` sweeper:
    - Refuse empty `KIXEL_ENDPOINT` with a clear error pointing to
      `https://api.kixel.wtf/v1` (never fall back to `client.DefaultEndpoint`).
    - Parse the endpoint URL and refuse host `api.kixel.ai` (case-insensitive,
      trimmed trailing dot) unless `KIXEL_ACC_ALLOW_PROD=1` is set.
  - Add unit tests covering unset `KIXEL_ENDPOINT`, `https://api.kixel.ai/v1`
    with and without `KIXEL_ACC_ALLOW_PROD=1`, `https://API.KIXEL.AI./v1`, and
    `https://api.kixel.wtf/v1`.
  - Update the acceptance-tests paragraph under `## Development` in `README.md`
    to note that `just acc` and `just sweep` require an explicit
    `KIXEL_ENDPOINT` and refuse `api.kixel.ai` by default.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift
on `docs/`, `llms.txt`, `examples/`, and `internal/client/*_gen.go`.

## Required

- [Harden resource lifecycles, plan modifiers, and input validators](/quest/m0/harden-resource-lifecycle-and-validators.md) - adds the `orgPermissionValidator` null/unknown guard and `jsonEquivalentPlanModifier` destroy guard that `TestSchemaGuards` enforces

## Related

- [Tighten AGENTS.md and remove CI-plumbing duplication from VISION.md](/quest/m0/tighten-agents-md-and-vision.md) - deletes the prose rules replaced by these mechanical guards
- [Harden signing key scope, custody, and JWK handling](/quest/m0/harden-signing-key-scope-and-custody.md) - sibling `m0` quest adding unknown-safe `scope` plan modification
- [Strengthen lifecycle simulator, mock fidelity, and generator proofs](/quest/m1/strengthen-sim-and-codegen-proofs.md) - mechanically enforces post-commit `missSecret` cleanup, independent `mockV1` scope encoding, and plan-time semantic equality
