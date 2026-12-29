# [S] Prune policy and enum validators to drift traps only

## Goal

Align `internal/provider/` validation with `VISION.md` ("Validate only drift
traps; let `/v1` own policy and enums") by deleting ~220 LOC of hardcoded
server enums, numeric limits, and duplicate URL validators, applying
`project_id` path validation uniformly across all resources, and using Plugin
Framework semantic equality for `kixel_bucket.endpoint` and
`kixel_signing_key.public_key`.

## Plan

Decided 2026-12-28 (`quest-plan`, maintainer):

- ✅ Prune server-policy and enum validators (keeping known values and ranges
  documented in attribute `MarkdownDescription`s for humans and cold-start
  LLMs) AND accept equivalent `kixel_bucket.endpoint` origins (such as
  `https://S3.EXAMPLE.COM:443/`) and `kixel_signing_key.public_key` JWKs with
  zero diff. Because `terraform-plugin-framework v1.19.0` runs
  `StringSemanticEquals` only in `Create`/`Update`/`Read` (not in
  `PlanResourceChange` or `stringplanmodifier.RequiresReplace()`), pair
  plan-time equivalence modifiers (keeping `jsonEquivalentPlanModifier` with
  its null-state import guard, and adding `canonicalOriginPlanModifier`) with
  `canonicalOriginType` / `publicJWKType` `StringSemanticEquals` custom types
  for `Create`/`Read` normalization. (Rejected: keeping strict non-canonical
  endpoint rejection, or keeping client-side policy/enum validators that block
  forward-compatible `/v1` additions such as new `x-extensible-enum` webhook
  events or algorithms.)

Implementation:

- **Delete duplicated server policy and enum validators (`internal/provider/validators.go`, resource schemas):**
  - Remove hardcoded enum `OneOf` checks (`webhookEvents` in
    `webhook_resource.go`, `keyAlgorithms` in `signing_key_resource.go`) so
    new `/v1` `x-extensible-enum` values work without waiting for a provider
    release.
  - Remove server numeric ceilings and regex/length policy checks:
    `publicPrefixValidator` and `setvalidator.SizeAtMost(20)`
    (`access_resources.go`), `session_limits` `Between(1, 1_000_000)`
    (`access_resources.go`), `auth_endpoint.timeout_ms` `Between(100, 10_000)`
    (`access_resources.go`), `secret_rotation_overlap_seconds`
    `Between(0, 604_800)` (`secret_rotation.go`), `recording_rule`
    `retention_days` `Between(1, 3650)` and `prefix` regex/length
    (`recording_rule_resource.go`), `customProjectIDValidator` and
    `projectNameValidator` (`validators.go` — keep only trimming via
    `trimmedStringValidator`), bucket `bucket`/`region`/`access_key_id`/
    `secret_access_key` regex/length checks (`bucket_resource.go`), and the
    three divergent URL/hostname validators (`httpsURLValidator`,
    `authEndpointURLValidator`, `publicHostname`).
  - Keep known enum values, defaults, and ranges clearly listed in each
    attribute's `MarkdownDescription` (coordinating with any doc updates from
    PR #48 if merged).
- **Keep true drift traps, safety guardrails, and uniform `project_id`:**
  - Introduce a shared `projectIDAttribute()` helper in `common.go` applying
    `projectIDValidator` (non-empty, no `/`) and `RequiresReplace` uniformly
    across all project-scoped resources (fixing the 5 resources currently
    missing it: `kixel_public_access`, `kixel_session_limits`,
    `kixel_auth_endpoint`, `kixel_bucket`, `kixel_recording_rule`) and keep
    `projectIDValidator` on `data.kixel_project`.
  - Keep `trimmedStringValidator` on server-trimmed strings (`project.name`,
    `signing_key.label`), the trailing-slash drift check on `kixel_bucket.prefix`
    (empty or ending in `/`), `publicJWKValidator` blocking private/symmetric
    JWK material (`d`, `k`, `p`, `q`, `dp`, `dq`, `qi`, `oth`, `kty == "oct"`),
    and provider `endpoint`/`token` validation.
  - Handle canonicalization drift traps safely across both planning and
    apply/read (`terraform-plugin-framework v1.19.0` calls
    `StringSemanticEquals` only in `Create`/`Update`/`Read`, never in
    `PlanResourceChange`, and `stringplanmodifier.RequiresReplace()` uses
    strict `Equal`):
    - **`kixel_bucket.endpoint`:** Add a `canonicalOriginPlanModifier` that
      compares normalized HTTPS origins (lowercase host, no trailing `/`, no
      default `:443`), restores `req.StateValue` when equivalent, and sets
      `resp.RequiresReplace = true` only when semantically different (replacing
      plain `stringplanmodifier.RequiresReplace()`). Pair it with a
      `canonicalOriginType` custom type (`StringSemanticEquals`) so `Create`
      and `Read` accept the server's canonicalized origin without inconsistent
      apply errors, and preserve `updated_at` and `credentials_updated_at` from
      prior state during planning when no mutable bucket field changes so an
      equivalent endpoint respelling yields a genuinely empty plan.
    - **`kixel_signing_key.public_key`:** Keep `jsonEquivalentPlanModifier`
      (including its `if req.StateValue.IsNull() { return }` guard so an
      imported signing key whose `public_key` is null in state adopts the
      configured JWK on first apply without triggering replacement), and pair
      it with a `publicJWKType` custom type (`StringSemanticEquals`) only if
      `Create`/`Read` normalization needs it.
- **Tests (`internal/provider/`):**
  - Update validator tests (`mock_test.go`, `keys_webhooks_test.go`,
    `buckets_recordings_usage_test.go`, `secret_rotation_test.go`) to drop
    assertions on deleted server-policy validators and add tests covering:
    - equivalent respellings of `kixel_bucket.endpoint` (e.g.,
      `https://s3.example.com` ↔ `https://S3.EXAMPLE.COM:443/`) producing an
      empty plan (no replacement and no unknown `updated_at` /
      `credentials_updated_at`), while a genuinely different endpoint still
      plans replacement;
    - equivalent respellings of `kixel_signing_key.public_key` producing an
      empty plan (no replacement), and `terraform import` followed by first
      apply adopting `public_key` with **zero `DELETE` calls**;
    - private-JWK rejection, uniform `project_id` rejection across all
      resources, and forward-compatibility (validating a hypothetical new
      webhook event and signing algorithm offline).
  - Regenerate `docs/` with `just docs` if schema descriptions change.

Verification: `just ci` passes with zero `docs/` or `examples/` drift,
`internal/provider/validators.go` shrinks to drift traps and safety guardrails
only, and offline validation accepts future `/v1` enum values while still
catching drift traps and private-key leaks.

## Related

- [Move bucket credentials to WriteOnly and fix auth endpoint Update retry](/quest/m0/write-only-bucket-secrets.md) - parallel pre-`v0.1.0` schema cleanup
- [Simplify kixel_recording_rule schema to archive and hls blocks](/quest/m0/simplify-recording-rule-schema.md) - parallel pre-`v0.1.0` schema cleanup
- [Polish Registry docs and validate examples for v0.1.0](/quest/m0/registry-docs-and-examples.md) - validates final `v0.1.0` examples and docs after schema cleanups land
