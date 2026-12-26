# [M] Simplify pre-1.0 resource schemas, semantic-equality types, and dual-state quirks

## Goal

Eliminate redundant/overlapping schema attributes, caller-dependent or
telemetry-churn computed fields, and unnecessary `Optional`+`Computed`
dual-state quirks across `kixel_*` resources and data sources before the
unpublished 1.0 release, replacing ad-hoc normalization and post-import
workarounds with native Terraform Plugin Framework semantic-equality custom
string types.

## Plan

Because the provider is unpublished (pre-1.0), `AGENTS.md` directs us to change
resource and data-source schemas directly for the cleanest long-term HCL shape
without keeping legacy shims.

Decided 2026-12-26 (W8-P6 structural simplification audit, maintainer delegated
concrete decisions):

- ✅ Make `kixel_recording_rule.format` **`Computed` only** (derived strictly
  from `bucket_id`: `"hls"` when `bucket_id != null`, `"archive"` when
  `bucket_id == null`). Because `/v1` enforces a strict 1:1 bijection between
  `bucket_id` presence and `format`, this removes a redundant locked input,
  lets `bucket_id = kixel_bucket.x.id` work on the first try without a
  `ValidateConfig` conflict against a default `"archive"`, simplifies
  `ModifyPlan` to inspect only `bucket_id`, and stays 100% backwards-compatible
  if `/v1` later adds a second format per storage backend (`Computed` ->
  `Optional`+`Computed` is non-breaking). (Rejected: keeping static default
  `"archive"` or an `Optional`+`Computed` dual-state input.)
- ✅ Omit caller-dependent `role` from `resource.kixel_project` (keeping `role`
  exclusively on `data.kixel_project`, matching legacy `project_resource.go`)
  and omit live-traffic telemetry `last_used_at` from
  `resource.kixel_project_token`. Declarative resource state must stay
  independent of which API token ran `plan` and of runtime API usage,
  eliminating perpetual `Objects have changed outside of Terraform` refresh
  drift in CI plans. (Rejected: exposing every `/v1` response field on managed
  resources despite perpetual refresh drift.)
- ✅ Make `secret_rotation_overlap_seconds` on `kixel_webhook` and
  `kixel_auth_endpoint` purely **`Optional: true`** (no `Computed`, no static
  `Default`, with `AlsoRequires(path.MatchRoot("secret_rotation_version"))`),
  omitting `overlapSeconds` from `POST .../rotate` when null so `/v1` applies
  its own `86400` default. This eliminates fake rotation state on non-rotating
  resources, removes the `Read` import coalescing workaround, and rejects
  silent no-op configs that set overlap without `secret_rotation_version`.
  (Rejected: `Optional`+`Computed` with `Default: 86400`.)
- ✅ Implement self-contained `basetypes.StringType` /
  `basetypes.StringValuableWithSemanticEquals` types in
  `internal/provider/types.go` (`jwkPublicKeyType`, `originStringType`,
  `rfc3339StringType`) instead of ad-hoc normalization hooks or pulling an
  external `timetypes` dependency (rejected: `replaceIfKnown()` / post-import
  skip-`PATCH` hacks and per-resource timestamp/origin normalizers).

Implementation:

- **Native semantic-equality custom string types (`internal/provider/types.go`):**
  - Implement three small, zero-dependency `basetypes.StringType` /
    `basetypes.StringValuableWithSemanticEquals` types replacing scattered
    normalization and plan-modifier workarounds:
    1. **`jwkPublicKeyType` (for `kixel_signing_key.public_key`):** Parses raw
       JSON or base64url-encoded JWK and compares canonical public key material
       (`kty`, `crv`, `x`, `y`), ignoring `kid`, `alg`, `use`, whitespace, and
       JSON key ordering (returning `false, nil` if either side is unparseable
       so Terraform plans replacement rather than failing semantic comparison).
       On `Read` of an imported BYO key (`!key.CanSign && !key.Managed &&
       state.PublicKey.IsNull()`), populate `state.PublicKey` from the server's
       returned public JWK. This replaces `replaceIfKnown()`, custom
       `ModifyPlan` JWK comparison, and the post-import no-op skip-`PATCH`
       workaround with plain `stringplanmodifier.RequiresReplace()` — matching
       post-import HCL produces zero diff (`ImportStateVerify: true` without
       ignoring `public_key`), while a mismatched key or generated↔BYO switch
       triggers clean replacement automatically.
    2. **`originStringType` (for `kixel_bucket.endpoint`):** Compares origins
       after normalizing scheme/host case, stripping default `:443`, and
       ignoring a trailing `/` so copy-pasted S3/R2 endpoints (such as
       `https://account.r2.cloudflarestorage.com/`) neither fail validation nor
       trigger `inconsistent result after apply` or destructive replacement
       against the API's `url.origin().ascii_serialization()`.
    3. **`rfc3339StringType` (for `data.kixel_usage.{from,to}`,
       `kixel_stream_key.expires_at`, and `kixel_project_token.expires_at`):**
       Compares parsed `time.Time` instants so non-UTC offsets (such as
       `+02:00`) stay stable in state against UTC `Z` API responses without
       adding an external `timetypes` dependency.
- **Simplify redundant, drifting, and dual-state schema attributes:**
  - **`kixel_recording_rule.format`:** Change to `Computed: true` only; derive
    `"hls"` when `bucket_id` is non-null and `"archive"` when `bucket_id` is
    null inside `ModifyPlan` alongside `retention_days` (marking `updated_at`
    unknown when either changes), and remove the now-unnecessary
    `format`/`bucket_id` cross-field `ValidateConfig` rejection.
  - **`kixel_project.role` & `kixel_project_token.last_used_at`:** Remove
    `role` from `resource.kixel_project` (keeping it on `data.kixel_project`)
    and remove `last_used_at` from `resource.kixel_project_token`.
  - **`kixel_webhook` & `kixel_auth_endpoint` `secret_rotation_overlap_seconds`:**
    Change to purely `Optional: true` (remove `Computed`, static `Default`, and
    the `Read` null-to-86400 coalescing workaround), add
    `int64validator.AlsoRequires(path.MatchRoot("secret_rotation_version"))`,
    and omit `overlapSeconds` in `POST .../rotate` when null.
  - **`kixel_auth_endpoint.timeout_ms`:** Set `Optional: true, Computed: true`
    with an explicit `int64default.StaticInt64` matching `/v1`'s exact server
    default constant in `moq-dev/moq.pro` `rs/api/src/v1/access.rs` (instead of
    plain `Optional`, which crashes with `inconsistent result after apply` when
    omitted and echoed by `/v1`, or default-less `Optional`+`Computed`, which
    gets stuck at an old value when removed from HCL).
  - **`kixel_public_access.{publish,subscribe}`:** Ensure both sets are
    `Optional: true, Computed: true, Default: []` (matching
    `kixel_project_token.{read,write}` and `kixel_transcribe_rule.keyterms`) so
    omitting one set never triggers `null` vs `[]` inconsistency and removing
    the attribute from HCL resets it cleanly to `[]`.
  - **`data.kixel_usage`:** Keep `granularity`, `from`, and `to` strictly
    `Optional` (never `Computed`, avoiding perpetual `now`-timestamp plan churn
    when omitted), and drop the redundant per-item `project` attribute because
    every returned row already belongs to the required `project_id` input.
- **Tests, examples, and docs:**
  - Update offline mock tests, acceptance tests, and `examples/`, and
    regenerate `docs/` via `just docs`.

Verification: `just ci` passes with offline mock tests covering `jwkPublicKeyType`
(including `ImportStateVerify: true` on BYO signing keys without ignoring
`public_key`), `originStringType` (`:443`, trailing `/`, uppercase host),
`rfc3339StringType` (non-UTC offsets), `kixel_recording_rule` BYOB creation
without specifying `format`, `kixel_auth_endpoint.timeout_ms` omission/reset,
`kixel_public_access` single-set omission/reset, `secret_rotation_overlap_seconds`
omission and `AlsoRequires` validation, and `data.kixel_project` vs
`resource.kixel_project` (`role` omitted on resource) / `kixel_project_token`
(`last_used_at` omitted).

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - runs against the full settled `kixel_*` schemas before first publish
- [Collapse repeated resource CRUD plumbing, state mappers, and shared schema helpers](/quest/m0/unify-provider-crud-and-helpers.md) - builds custom semantic-equality types alongside the unified schema/validator helpers
- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - adds `kixel_stream_key.expires_at` migrated to `rfc3339StringType`
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - adds `kixel_project_token` (`expires_at` -> `rfc3339StringType`, omits `last_used_at`)
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - adds `secret_rotation_overlap_seconds` simplified to purely `Optional`

## Related

- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - reflects simplified schemas and defaults in `llms.txt` and Registry docs
