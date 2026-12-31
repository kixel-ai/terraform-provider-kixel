# [S] Expose optional name and description on kixel_recording_rule

## Goal

Expose `/v1` Release 5's optional, mutable `name` and `description` attributes
on `kixel_recording_rule` (already generated on `RecordingRule`,
`RecordingRuleInput`, and `RecordingRulePatch` in `internal/client/types_gen.go`)
so Terraform and OpenTofu users can label and document recording rules
declaratively without dashboard click-ops.

Non-goals: adding client-side max-length validators (let `/v1` own the 100-char
and 500-char limits per `AGENTS.md` / `TestContractValidators`), or blocking
`v0.1.0` publish (purely additive schema extension in `m1`).

## Plan

Decided 2026-12-31 (`quest-plan`, maintainer):

- ✅ Add optional mutable `name` and `description` to `kixel_recording_rule` in
  a small decoupled `m1` quest, matching `label` on `kixel_signing_key` and
  `kixel_stream_key` while keeping `v0.1.0` unblocked. (Rejected: omitting
  `name`/`description` permanently, or delaying `v0.1.0` in `m0`.)

Implementation:

- **Schema & CRUD (`internal/provider/recording_rule_resource.go`):**
  - Add `Name types.String` (`tfsdk:"name"`) and `Description types.String`
    (`tfsdk:"description"`) to `recordingRuleModel`.
  - Add optional, computed `name` (`Default: stringdefault.StaticString("")`,
    validator `trimmedStringValidator{name: "name"}`) and `description`
    (`Default: stringdefault.StaticString("")`, validator
    `trimmedStringValidator{name: "description"}`). `/v1` trims both fields on
    create and update (`moq-dev/moq.pro` `rs/api/src/v1/rules.rs:described`), so
    `trimmedStringValidator` prevents plan/apply drift while `/v1` continues to
    enforce length limits (`100` / `500` characters).
  - `ModifyPlan`: include `plan.Name.Equal(state.Name)` and
    `plan.Description.Equal(state.Description)` in the `updated_at`
    preservation check (`recording_rule_resource.go:93`) so updating `name` or
    `description` marks `updated_at` unknown instead of predicting a stale
    timestamp.
  - `Create`: pass `Name: plan.Name.ValueStringPointer()` and
    `Description: plan.Description.ValueStringPointer()` in
    `client.RecordingRuleInput`.
  - `Read` / `ruleState`: populate `m.Name = types.StringValue(rule.Name)` and
    `m.Description = types.StringValue(rule.Description)`.
  - `Update`: set `patch.Name = client.Set(plan.Name.ValueString())` and/or
    `patch.Description = client.Set(plan.Description.ValueString())` when
    changed (clearing back to `""` sends `""`, matching `/v1`'s non-null string
    response).
- **Mocks, tests, simulation, examples, and docs:**
  - Update `mock_test.go` to store, trim/validate, and return `name` and
    `description` on `POST` and `PATCH` `/v1/projects/{pid}/recording/rules*`
    against `api/openapi.json`.
  - Update `internal/provider/recording_rule_resource_test.go` to cover default
    empty strings, explicit `name`/`description`, in-place `PATCH` updates and
    clearing back to `""`, untrimmed whitespace rejection, empty second plan,
    and `updated_at` plan behavior.
  - Update `internal/provider/lifecycle_sim_test.go` to vary `name` and
    `description` on `simRule`.
  - Update `TestAccRecordingRule` in `internal/provider/resources_test.go` to
    cover `name` and `description` creation, import, and in-place update on
    staging.
  - Update `examples/resources/kixel_recording_rule/resource.tf` and regenerate
    `docs/` and `llms.txt` via `just docs`.

Verification: `just ci` passes on both Terraform and OpenTofu with zero `docs/`,
`llms.txt`, or `examples/` drift, `TestContractValidators` confirms no
max-length validator was added, `TestLifecycleSimulation` passes with the
extended `simRule` state, and `Tests` on `main` passes `TestAccRecordingRule`.
