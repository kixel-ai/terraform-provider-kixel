# [M] Add kixel_transform resource

## Goal

Add a single `kixel_transform` resource backed by OpenAPI-generated union and
nested merge-patch wire bindings for `/v1/projects/{pid}/transforms` (starting
with `transcribe` live captions, failing closed on unknown additive kinds and
stale revisions, and keeping runtime `refusal` state out of Terraform), with
full offline proofs, docs, examples, and live staging acceptance.

Non-goals: listing transforms (`GET /v1/projects/{pid}/transforms` is a
non-goal listing route), exposing reserved `targets` (unconditionally rejected
with `400` until caption translation launches) or runtime `refusal` state, or
adding future transform kinds (`transcode`, etc.) before `/v1` publishes them.

## Plan

Decided 2027-01-01 (`quest-import`, orchestrator):

- ✅ Model `/v1/projects/{pid}/transforms` as a single `kixel_transform`
  resource using kind-as-nested-attribute (`transcribe = { ... }`
  `SingleNestedAttribute` with `ExactlyOneOf` ready for future kinds; switching
  kinds will require replacement once a second kind ships) and read-only
  computed `kind` (`UseStateForUnknown`). This makes kind/config mismatches
  unrepresentable, avoids null-vs-empty-object drift when future kinds ship,
  avoids a `contractExemptions` carve-out in `TestContractValidators`, and
  matches `kixel_signing_key`'s precedent
  (`internal/provider/signing_key_resource.go:80-83`). (Rejected: one resource
  per kind such as `kixel_transcribe_transform`, which contradicts
  `moq-dev/moq.pro#8079`'s unified `/transforms` envelope/ID namespace and
  duplicates 9 common attributes, revision CAS, simulator, and acceptance
  harnesses per kind; flat `config = { ... }` with required `kind`, which
  degrades into an untyped bag of mutually exclusive fields once
  `transcode`/other kinds land.)
- ✅ Store `revision` in Plugin Framework Private State
  (`resp.Private.SetKey` / `req.Private.GetKey` with JSON-encoded string under
  key `"revision"`) instead of exposing a `Computed: true` `revision` HCL
  attribute. Verified against `AGENTS.md` ("never expose volatile or
  caller-dependent state"), `VISION.md`, Plugin Framework v1.19.0 (`ModifyPlan`
  automatically forwards `req.Private` to `resp.Private` without plan diffs;
  `ImportState` is immediately followed by `Read`, which populates `Private`,
  so `ImportStateVerify: true` needs no ignore list), `TestSchemaGuards`,
  `TestLifecycleSimulation`, and `internal/llmsgen`. (Rejected: exposing
  `revision` as a `Computed: true` HCL attribute, which leaks a server-internal
  optimistic-concurrency token into state/docs/plan diffs and adds extra
  `ModifyPlan` boilerplate.)
- ✅ Omit `targets` (unconditionally rejected with `400` in `/v1` as reserved
  until caption translation launches) and omit `refusal` (runtime worker state
  per `VISION.md` and `internal/provider/recording_rule_resource_test.go:28-32`).
  (Rejected: exposing non-functional reserved fields or runtime state.)
- ✅ Apply drift-trap validators only (`AGENTS.md`): `prefix`
  (`trimmedStringValidator{name: "prefix"}` + no leading/trailing `/`), `name`
  (`trimmedStringValidator{name: "name"}`), and `description`
  (`trimmedStringValidator{name: "description"}`). Let `/v1` own lengths,
  `trigger` enum values, BCP 47 `language` validation, and
  `keyterms`/`dub_targets` limits; prove via `TestContractValidators` with zero
  `contractExemptions`. (Rejected: duplicating server length/enum/BCP 47
  validators on the client.)

Implementation:

- **Wire bindings and OpenAPI coverage (`tools/wire/main.go`, `internal/client/*_gen.go`, `internal/provider/openapi_coverage_test.go`):**
  - Add `createTransform`, `getTransform`, `updateTransform`, and
    `deleteTransform` to `operations` in `tools/wire/main.go` and regenerate
    `internal/client/*_gen.go` via `go generate ./internal/client`.
  - Reclassify all 5 transform routes in
    `internal/provider/openapi_coverage_test.go`: remove all 5 from
    `deferredRoutes` (and remove the unused `transforms` constant), let the 4
    CRUD routes be covered by `client.OperationRoutes`, and move
    `GET /v1/projects/{pid}/transforms` to `nonGoalRoutes` with `listing`.
- **Resource schema (`internal/provider/transform_resource.go`, `internal/provider/provider.go`):**
  - Register `newTransformResource` in `internal/provider/provider.go` and
    update `kixelProvider.Schema`'s `MarkdownDescription` to include transforms.
  - Top-level attributes:
    - `project_id`: `projectIDAttribute()` (Required, `RequiresReplace`,
      `projectIDValidator`).
    - `id`: Computed String (`UseStateForUnknown`).
    - `kind`: Computed String (`UseStateForUnknown`).
    - `prefix`: Optional, Computed String, Default `""`, **mutable in place**
      (verified in `api/openapi.json:4802-4804`, `TransformPatch.prefix` — no
      `RequiresReplace`, unlike `kixel_recording_rule`), validators:
      `trimmedStringValidator{name: "prefix"}` and
      `stringvalidator.RegexMatches(regexp.MustCompile("(?s)^$|^[^/](?:.*[^/])?$"), "must be empty or have no leading or trailing '/'")`.
    - `name`: Optional, Computed String, Default `""`, validator:
      `trimmedStringValidator{name: "name"}`.
    - `description`: Optional, Computed String, Default `""`, validator:
      `trimmedStringValidator{name: "description"}`.
    - `trigger`: Optional, Computed String, Default `"on_subscribe"`, no client
      enum validator.
    - `enabled`: Optional, Computed Bool, Default `true`.
    - `transcribe`: Optional `SingleNestedAttribute` with
      `objectvalidator.ExactlyOneOf(path.MatchRoot("transcribe"))` (ready for
      sibling kind attributes). Do **not** attach a `RequiresReplace` plan
      modifier yet: while `transcribe` is the only kind, every change inside
      `transcribe` is an in-place `PATCH` and adding a null-to-object replace
      modifier would cause `internal/llmsgen/main.go:379-415` to falsely mark
      `transcribe` as `replaces` in `llms.txt`; add the presence-flip replace
      modifier when a second kind lands:
      - `language`: Optional String (nullable — omit or `null` to auto-detect;
        no client BCP 47 validator). Verify against staging / `moq-dev/moq.pro`
        whether `/v1` stores BCP 47 case verbatim or canonicalizes it (and
        whether `keyterms`/`dub_targets` are trimmed or deduplicated); add a
        drift-trap validator only if `/v1` silently rewrites inputs, otherwise
        document verbatim storage and prove it in `TestAccTransform`.
      - `diarize`: Optional, Computed Bool, Default `false`.
      - `redact`: Optional, Computed Bool, Default `false`.
      - `detect_entities`: Optional, Computed Bool, Default `false`.
      - `keyterms`: Optional, Computed `SetAttribute` (`ElementType:
        types.StringType`), Default `[]` (`setdefault.StaticValue(stringSet(nil))`).
        (`SetAttribute` is supported by `internal/provider/schema_guards_test.go:349-407`
        and `internal/llmsgen/main.go:355-378`, which reject `ListAttribute`.)
      - `dub_targets`: Optional, Computed `SetAttribute` (`ElementType:
        types.StringType`), Default `[]`, documenting its deployment/billing
        feature gate.
    - `created_at`: Computed String (`UseStateForUnknown`).
    - `updated_at`: Computed String; preserved from prior state in `ModifyPlan`
      when no mutable top-level or `transcribe` attribute changes (handling
      unknown objects/fields safely so `TestSchemaGuards` never sees a value
      conversion error).
- **CRUD, private state, normalization, and errors (`internal/provider/transform_resource.go`):**
  - **Omitted zero-value normalization:** `/v1` uses `skip_serializing_if` on
    `TranscribeTransformConfigResponse` booleans and slices; `Create`, `Read`,
    and `Update` must normalize omitted (`nil`) booleans to `false`, omitted
    (`nil`) slices to empty sets (`stringSet(nil)`), and `nil` `language` to
    `types.StringNull()`.
  - **Private state (`"revision"`):**
    - Encode `revision` as a JSON string (`json.Marshal(rev)`) when calling
      `resp.Private.SetKey(ctx, "revision", ...)` in `Create`, `Read`, and
      `Update`, and decode via `req.Private.GetKey(ctx, "revision")` in
      `Update`.
    - `Create`: send `POST /v1/projects/{pid}/transforms` with `Idempotency-Key`.
      If the `201` response carries an unexpected/unknown `kind`
      (`out.Transcribe == nil`) or omits `out.Transcribe.Revision` /
      `out.Transcribe.ID`, fail closed and attempt
      `DELETE /v1/projects/{pid}/transforms/{id}` cleanup (extracting `id` from
      `out.Transcribe.ID` or from `out.Unknown` JSON when kind is unknown,
      matching `internal/provider/recording_rule_resource.go:126-139` and
      `internal/provider/signing_key_resource.go:174-187`) without writing
      state.
    - `Read`: `GET /v1/projects/{pid}/transforms/{id}`; treat `404` as
      `RemoveResource`. If `out.Transcribe == nil` (unknown additive kind) or
      `out.Transcribe.Revision == ""`, fail closed with recovery guidance
      (`terraform state rm <resource-address>` or upgrade the provider) without
      mutating `resp.State` or `resp.Private`. Ignore `refusal`.
    - `Update`: read `"revision"` from `req.Private` (fail closed with refresh
      guidance if missing or empty). Build a minimal `client.TransformPatch`
      with `Revision: rev`, setting only changed top-level fields and setting
      `Config` only when at least one `transcribe` field changed (sending
      `Language: client.SetPtr[string](nil)` when `language` transitions from
      non-null to null so RFC 7396 clears it without touching other config
      fields, and `client.Set([]string{})` when `keyterms`/`dub_targets` clear
      to `[]`). Skip `PATCH` if nothing changed.
      - **Dropped-commit retry reconciliation on `409 invalid_state`:** because
        `UpdateTransform` keeps `Safe: true`, a dropped/truncated response
        after the server commits the `PATCH` (exercised by
        `internal/provider/lifecycle_sim_test.go:617-623`'s `truncate: true`
        fault) retries with the old `revision` and receives `409 invalid_state`.
        When `UpdateTransform` returns `client.HasCode(err, "invalid_state")`,
        call `GetTransform` once. If that `GET` succeeds with
        `out.Transcribe != nil`, non-empty `out.Transcribe.Revision`, and
        **every managed attribute** of the normalized response already equals
        `plan` (not just the patched subset, so a concurrent writer's edit to
        any other field is never silently overwritten), adopt `out` and its new
        `out.Transcribe.Revision` as success; otherwise return the actionable
        stale-revision concurrency error below while leaving prior state and
        private state unchanged.
      - On `200`, if `out.Transcribe == nil` or `out.Transcribe.Revision == ""`,
        return an error stating that the API accepted the update while leaving
        prior state and private state unchanged (matching
        `internal/provider/recording_rule_resource.go:206-209`). Otherwise
        update `resp.State` and `resp.Private`.
    - `Delete`: `DELETE /v1/projects/{pid}/transforms/{id}`, treating `404` as
      success.
    - `ImportState`: `<project_id>/<id>` via `importParts(req.ID, "project_id", "id")`;
      Terraform's immediate post-import `Read` populates attributes and private
      `"revision"`.
  - **Actionable API error diagnostics:**
    - `409 invalid_state` (`client.HasCode(err, "invalid_state")`, for which
      `internal/client/client.go:463-466` intentionally emits no generic hint):
      on `Update`, explain that the transform changed concurrently (stale
      revision) and instruct the user to run `terraform plan` / `terraform apply`
      to refresh state and retry.
    - `409 already_exists`: prefix conflict guidance (choose another `prefix`
      or import the existing transform).
    - `402 payment_required`: surface `client.Error`'s payment/billing guidance
      (noting that `enabled = true` triggers billing checks while `enabled = false`
      skips them).
    - `501 not_implemented`: deployment feature-gate guidance (transcription or
      `dub_targets` dubbing unavailable on this endpoint).
- **Mock, offline tests, simulator, examples, and docs:**
  - `internal/provider/mock_test.go`: add `/v1/projects/{pid}/transforms`
    (`POST`) and `/v1/projects/{pid}/transforms/{id}` (`GET`, `PATCH`, `DELETE`)
    validated by `kin-openapi` against `api/openapi.json` (verified to accept
    both `transcribe` and unknown additive kinds via
    `not: { enum: ["transcribe"] }`). Track monotonic `revision`, enforce CAS
    (`409 invalid_state` on mismatch), enforce per-project unique `prefix`
    (`409 already_exists`), apply RFC 7396 merge patch to nested `config`
    (clearing `language` on explicit `null`, leaving omitted fields untouched),
    omit zero-value booleans/empty slices on responses (`skip_serializing_if`
    fidelity), and allow injecting `refusal` and unknown-kind responses.
  - `internal/provider/transform_resource_test.go`: drive tests through full
    Protocol 6 (`unitParallelTest` or `providerserver.NewProtocol6WithError`) so
    `Private` state is always initialized (never calling `r.Create`/`r.Read`/`r.Update`
    directly with `Private: nil`). Cover:
    - Full CRUD lifecycle: create, in-place `prefix`/`name`/`description`/`trigger`/`enabled`
      updates, `language` set/change/clear to `null`, `diarize`/`redact`/`detect_entities`
      toggles, `keyterms`/`dub_targets` set and clear to `[]`,
      `ImportStateVerify: true`, no-op `updated_at` stability, and destroy.
    - Stale-revision `409 invalid_state` on `Update`: (a) genuine concurrent
      edit (another writer bumps revision and diverges a managed field) returns
      actionable refresh guidance while preserving prior state; (b) dropped
      response after commit (`truncate: true` retry hitting `409 invalid_state`
      when `GET` matches every planned attribute) reconciles cleanly and updates
      private `"revision"`.
    - `409 already_exists`, `402 payment_required`, and `501 not_implemented`
      diagnostics.
    - Unknown additive `kind` (e.g., `"transcode"`) on `Create` (with `DELETE`
      cleanup on `204`, `404`, `403` cleanup failure, and missing-ID failure),
      `Read` (prior state and private revision preserved, recovery hint), and
      `Update` (prior state preserved, "API accepted the update" hint).
    - Server `refusal` transitions (appearing, changing, clearing) producing
      empty plans and never leaking into state.
    - Omitted zero-value booleans/slices normalized cleanly with empty second
      plan.
    - Validators: reject leading/trailing whitespace on `prefix`/`name`/`description`,
      leading/trailing `/` on `prefix`, and missing `transcribe` block.
    - Extend `TestSimplifiedSchemas` (`internal/provider/recording_rule_resource_test.go:28-32`)
      to verify `kixel_transform` does not expose `refusal`, `targets`, or
      `revision`.
  - `internal/provider/mock_test.go` (`TestContractValidators`): add
    `"transform"` entry exercising future `prefix`, `name`, `description`,
    `trigger`, `transcribe.language`, `transcribe.keyterms`, and
    `transcribe.dub_targets` with zero `contractExemptions`.
  - `internal/provider/lifecycle_sim_test.go`: add `simTransform` covering
    create, in-place updates (including `prefix`, `language` null/non-null,
    `keyterms`, `dub_targets`, `enabled`), external drift (including server
    `refusal` and concurrent revision bumps), `ImportState`, and destroy across
    `KIXEL_SIM_SEED=1`, `2`, and `3`.
  - Add `examples/resources/kixel_transform/{resource.tf,import.sh}` (covered
    by `TestExamples` and `tools/validate-examples.sh` on Terraform and
    OpenTofu).
  - Update `templates/index.md.tmpl` (provider summary, `Idempotency-Key` and
    revision-CAS `PATCH` notes), `README.md` (resource table), and regenerate
    `docs/` and `llms.txt` with `just docs`.
- **Live staging acceptance (`internal/provider/resources_test.go`):**
  - Add `TestAccTransform` covering create, `ImportStateVerify: true`, in-place
    update (including `prefix`, `name`, `description`, `language` set and clear,
    `diarize`, `keyterms`), and destroy against `https://api.kixel.wtf/v1` with
    least-privilege `write:projects`.
  - **Staging billing catch:** `enabled = true` triggers `/v1`'s
    `require_payable()` (`402 payment_required`) unless the staging org has a
    payment method on file or `billing_exempt = true`, whereas `enabled = false`
    skips it. Check whether the staging acceptance org is billing-exempt; if
    not (or to keep local runs against non-exempt staging orgs reliable), run
    `TestAccTransform` with `enabled = false` by default and avoid non-empty
    `dub_targets` (feature-gated).

Verification: `just ci` passes on both Terraform and OpenTofu with zero diff in
generated client/docs/examples/`llms.txt`, `TestLifecycleSimulation` passes
across `KIXEL_SIM_SEED=1`, `2`, and `3`, and `Tests` on `main` passes live
staging `TestAccTransform` on Terraform and OpenTofu.

## Required

- [Support tagged oneOf unions and nested merge patches in tools/wire](/quest/m1/wire-unions-and-nested-patches.md) - generates `Transform`, `TransformInput`, and `TransformPatch`/`TransformConfig` wire bindings from `api/openapi.json`

## Closes

- [#105](https://github.com/kixel-ai/terraform-provider-kixel/issues/105)
