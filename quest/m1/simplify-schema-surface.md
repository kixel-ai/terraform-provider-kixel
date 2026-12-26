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

Settled structural simplifications (no wire-contract ambiguity):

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
    3. **`rfc3339StringType` (for `data.kixel_usage.{from,to}` and `m1`
       `expires_at` on `kixel_stream_key` / `kixel_project_token`):** Compares
       parsed `time.Time` instants so non-UTC offsets (such as `+02:00`) stay
       stable in state against UTC `Z` API responses without adding an external
       `timetypes` dependency.
- **Eliminate `null`-vs-default dual-state traps across settled resources and
  data sources:**
  - **`kixel_auth_endpoint.timeout_ms`:** Make `Optional: true, Computed: true`
    with an explicit `int64default.StaticInt64` matching `/v1`'s exact server
    default (verified against `rs/api/src/v1/access.rs` before editing) rather
    than plain `Optional` (which causes `inconsistent result after apply` when
    omitted and echoed by `/v1`) or default-less `Optional`+`Computed` (which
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
- **Apply settled `## Waiting` schema decisions below**, update affected
  offline mock tests, acceptance tests, and `examples/`, and regenerate `docs/`
  via `just docs`.

Verification: `just ci` passes with offline mock tests covering `jwkPublicKeyType`
(including `ImportStateVerify: true` on BYO signing keys without ignoring
`public_key`), `originStringType` (`:443`, trailing `/`, uppercase host),
`rfc3339StringType` (non-UTC offsets), `kixel_auth_endpoint.timeout_ms`
omission/reset, `kixel_public_access` single-set omission/reset, and each
settled `## Waiting` schema simplification.

## Waiting

- Maintainer: On `kixel_recording_rule`, `/v1` currently enforces a strict 1:1 bijection (`bucket_id != null` iff `format == "hls"`, and `bucket_id == null` iff `format == "archive"`), so a static `format` default of `"archive"` causes `bucket_id = kixel_bucket.x.id` alone to fail validation unless the user also sets `format = "hls"`. How should `kixel_recording_rule.format` be modeled pre-1.0?
  - Make `format` `Computed` only (derived strictly from `bucket_id`) (Recommended) - removes the redundant locked input, lets `bucket_id = kixel_bucket.x.id` work on the first try, simplifies `ModifyPlan` to one input (`bucket_id`), and stays 100% backwards-compatible if `/v1` later adds a second format per backend (`Computed` -> `Optional`+`Computed` is non-breaking)
  - Make `format` `Optional` + `Computed` inferred from `bucket_id` with no static default - lets users omit `format` when setting `bucket_id` while still permitting explicit `format = "hls"` in HCL, at the cost of keeping a dual-state attribute and cross-field validation
  - Keep `format` `Optional` with static default `"archive"` - mirrors `/v1` JSON literally, but forces users to specify both `bucket_id` and `format = "hls"` together
- Maintainer: `kixel_project.role` reflects the calling API token's role rather than project state (causing spurious refresh diffs whenever CI plan and apply tokens have different roles; legacy `project_resource.go` already kept `role` only on `data.kixel_project`), and `kixel_project_token.last_used_at` updates on every API request the backend makes (causing perpetual refresh drift on every `terraform plan`). Should both be omitted from managed resources?
  - Omit `role` from `resource.kixel_project` (keep on `data.kixel_project`) and omit `last_used_at` from `resource.kixel_project_token` (Recommended) - keeps declarative resource state independent of caller credentials and live traffic telemetry, eliminating noisy refresh drift in CI plans
  - Keep `role` and `last_used_at` as `Computed` attributes on both resources - exposes every `/v1` response field on the resource, accepting refresh diffs whenever caller roles differ or tokens are actively used
- Maintainer: For inline rotation on `kixel_webhook` and `kixel_auth_endpoint` (`quest/m1/zero-downtime-secret-rotation.md`), `secret_rotation_overlap_seconds` is a client-side request parameter not stored by `/v1`. Modeling it as `Optional` + `Computed` with `Default: 86400` stores fake rotation state on non-rotating resources, requires a `Read` import coalescing hack, and triggers a no-op `Update` if changed without rotating. Should it instead be purely `Optional`?
  - Make `secret_rotation_overlap_seconds` purely `Optional` (no `Computed`, no static `Default`, with `AlsoRequires(secret_rotation_version)`), omitting `overlapSeconds` when unset so `/v1` applies its own `86400` default (Recommended) - eliminates fake state on non-rotating resources, removes the `Read` import coalescing workaround, and rejects setting overlap without `secret_rotation_version`
  - Keep `secret_rotation_overlap_seconds` `Optional` + `Computed` with `Default: 86400` - displays the `86400` default in state even when rotation is unused, keeping the `Read` import coalescing and no-op `Update` handling

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - runs against the full settled `kixel_*` schemas before first publish
- [Collapse repeated resource CRUD plumbing, state mappers, and shared schema helpers](/quest/m0/unify-provider-crud-and-helpers.md) - builds custom semantic-equality types alongside the unified schema/validator helpers

## Related

- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - reflects simplified schemas and defaults in `llms.txt` and Registry docs
- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - shares `rfc3339StringType` for `expires_at`
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - shares `rfc3339StringType` for `expires_at` and applies the `last_used_at` decision
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - applies the `secret_rotation_overlap_seconds` decision
