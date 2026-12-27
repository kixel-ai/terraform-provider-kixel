# [M] Add kixel_transcode_rule and kixel_transcribe_rule resources

## Goal

Expose Kixel's live compute pipeline rules in Terraform and OpenTofu —
`kixel_transcode_rule` (`/v1/projects/{pid}/transcode/rules`) and
`kixel_transcribe_rule` (`/v1/projects/{pid}/transcribe/rules`) — including
`PATCH /transcode/rules/{id}`'s mandatory `original` reviewed-state snapshot,
basic client-side validation, and clear diagnostics for closed pipelines
(`501`) and missing payment methods (`409`).

## Plan

Decided 2026-12-26 (W8-P7 prune):

- ✅ Keep client-side `kixel_transcribe_rule` validation to trimmed non-empty
  `language`/`keyterms` plus the English-language requirement for
  `redact`/`detect_entities`, letting `/v1` enforce BCP 47 tag regexes and
  keyterm byte/separator budgets authoritatively (rejected: duplicating
  server-side parser rules in the provider).

Verified against `moq-dev/moq.pro` `rs/api-schema/src/v1/rules.rs` and
`rs/api/src/v1/rules.rs`:

- **Client types (`internal/client/types.go`):**
  - Add `TranscodeRule` (`id`, `prefix`, `quality`, `enabled`, `createdAt`,
    `updatedAt`) and `TranscribeRule` (`id`, `prefix`, `language`, `diarize`,
    `redact`, `detectEntities`, `keyterms`, `enabled`, `createdAt`,
    `updatedAt`).
- **New `kixel_transcode_rule` resource (`internal/provider/transcode_rule_resource.go`,
  registered in `provider.go`):**
  - Attributes:
    - `project_id` (`Required`, `RequiresReplace`, non-empty/no-slash).
    - `id` (`Computed`, `UseStateForUnknown`).
    - `prefix` (`Optional`, `Computed`, `Default: ""` — **mutable in place** on
      transcode rules, unlike recording rules; validate canonical prefix with
      no leading/trailing `/` so server-side `trim_matches('/')` never causes
      inconsistent-apply diffs).
    - `quality` (`Required`, `OneOf("hd", "sd")`).
    - `enabled` (`Optional`, `Computed`, `Default: true`).
    - `created_at` (`Computed`, `UseStateForUnknown`), `updated_at` (`Computed`).
  - CRUD & Import:
    - `Create`: `POST /v1/projects/{pid}/transcode/rules` with
      `IdempotencyKey: client.NewIdempotencyKey()`.
    - `Read`: `GET /v1/projects/{pid}/transcode/rules/{id}`; remove from state
      on `404`.
    - `Update`: `PATCH /v1/projects/{pid}/transcode/rules/{id}` sending changed
      fields plus **`"original": {"prefix": state.Prefix, "quality": state.Quality,
      "enabled": state.Enabled}`** (required by the API whenever enabling a
      rule, widening `prefix`, or increasing `quality` while enabled; omitting
      it returns `400`, and a stale `original` returns `409 invalid_state` to
      surface concurrent out-of-band edits safely).
    - `Delete`: `DELETE /v1/projects/{pid}/transcode/rules/{id}` (ignore `404`).
    - `ImportState`: `project_id/id` via `importParts`.
- **New `kixel_transcribe_rule` resource (`internal/provider/transcribe_rule_resource.go`,
  registered in `provider.go`):**
  - Attributes:
    - `project_id` (`Required`, `RequiresReplace`, non-empty/no-slash).
    - `id` (`Computed`, `UseStateForUnknown`).
    - `prefix` (`Optional`, `Computed`, `Default: ""` — mutable in place,
      canonical prefix validator).
    - `language` (`Optional` — trimmed non-empty BCP 47 tag, omit/null to
      auto-detect, send `"language": null` on `PATCH` when cleared; let `/v1`
      enforce exact BCP 47 tag syntax).
    - `diarize` (`Optional`, `Computed`, `Default: false`).
    - `redact` (`Optional`, `Computed`, `Default: false`).
    - `detect_entities` (`Optional`, `Computed`, `Default: false`).
    - `keyterms` (`Optional`, `Computed`, `Default: []`, `List of String` —
      trimmed non-empty phrases; let `/v1` enforce separator and total-byte
      limits).
    - `enabled` (`Optional`, `Computed`, `Default: true`).
    - `created_at` (`Computed`, `UseStateForUnknown`), `updated_at` (`Computed`).
    - Omit `targets` until live caption translation launches (`rules.rs` refuses
      non-empty `targets` with `400`).
  - `ValidateConfig` (guarding `IsUnknown()` on `language`, `redact`,
    `detect_entities`, and `keyterms` so unknown variables/expressions never
    fail `validate` or `plan`): enforce that `redact = true` or
    `detect_entities = true` requires an explicit English `language` (`en` or
    `en-*`), matching `doc/recording.md` and
    `model::transcript::Options::validate()`.
  - CRUD & Import against `/v1/projects/{pid}/transcribe/rules` (`POST` with
    `Idempotency-Key`, `GET /{id}`, `PATCH /{id}`, `DELETE /{id}`, import
    `project_id/id`).
- **Actionable diagnostics (both resources):**
  - `501 not_implemented`: explain that the transcode/transcribe pipeline is
    disabled on the target endpoint/deployment.
  - `409 invalid_state` (payment method): explain that enabling paid compute
    rules requires a payment method on the org (or set `enabled = false`).
  - `409 already_exists` / `409 limit_reached`: explain duplicate prefix or
    20-rule project cap clearly.
- **Tests, examples, docs:**
  - Add offline `httptest` provider tests covering full CRUD, import, `PATCH`
    `original` snapshot (and `409` stale-original drift error), `language`
    clearing via `null`, `redact`/`detect_entities` English-language validation,
    `keyterms` validation, `501 not_implemented`, and `409` payment-method
    diagnostics.
  - Add `examples/resources/kixel_transcode_rule/` and
    `examples/resources/kixel_transcribe_rule/` and run `just docs`.

Verification: `just ci` passes with offline mock tests and validated examples
covering both resources.

## Waiting

- kixel-ai/terraform-provider-kixel: publish and dogfood `v0.1.0` and wait for upstream `/v1` transcode/transcribe pipelines to freeze before expanding `m1` (`VISION.md`). Check: `gh release view v0.1.0 --repo kixel-ai/terraform-provider-kixel` exits 0.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - builds on the renamed `kixel_*` provider, `mock_test.go` harness, and `kixel.ai` defaults

## Related

- [Polish Registry docs and validate examples for v0.1.0](/quest/m0/registry-docs-and-examples.md) - establishes Registry doc and example validation standards for both compute rule resources
