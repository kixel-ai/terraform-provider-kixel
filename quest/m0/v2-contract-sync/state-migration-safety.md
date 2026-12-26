# [M] Add zero-destruction moq_* to kixel_* MoveState and v0-to-v1 UpgradeState

## Goal

Guarantee zero-destruction, secret-preserving Terraform 1.8+ and OpenTofu 1.8+
state migrations from legacy `moq-dev/moq` (`moq_*` v0) and intermediate
pre-sync `kixel_*` (v0) states onto the settled `kixel-ai/kixel` (`kixel_*` v1)
resources via `ResourceWithMoveState` and `ResourceWithUpgradeState`, without
re-introducing `moq_*` resource aliases.

## Plan

Why this matters:

- Without `ResourceWithMoveState`, any `moved { from = moq_*.x; to = kixel_*.x }`
  block fails with `The target resource implementation does not include move
  resource state support`.
- Without `moved` support, renaming `moq_*` to `kixel_*` in HCL plans
  `destroy + create` — cascading-deleting live projects (and every key, stream
  key, bucket, rule, webhook, and recording inside them) or destroying live
  signing keys (invalidating active media tokens and permanently deleting
  derived stream keys).
- Falling back to `terraform state rm` + `terraform import` permanently loses
  creation-only secrets that `/v1` never returns on `GET`: asymmetric
  `ES256`/`ES384` `private_key` on `kixel_signing_key`, `whsec_...` `secret`
  and credentialed `url` on `kixel_webhook`, and credentialed `url` on
  `kixel_sync_target` — breaking downstream secret-manager resources and live
  token signing or webhook verification.
- Because [kixel-rename.md](/quest/m0/kixel-rename.md) renames `moq_*` to
  `kixel_*` ahead of the `v2-contract-sync` schema changes, bumping
  `Schema.Version` to `1` with `ResourceWithUpgradeState` (`UpgradeState[0]`)
  also upgrades any pre-sync `kixel_*` v0 state cleanly and establishes the
  schema-evolution pattern before 1.0.

Implementation:

- **Schema version bump & shared v0→v1 converters (`internal/provider/`):**
  - Set `Schema.Version = 1` on `kixel_project`, `kixel_signing_key`,
    `kixel_recording_rule`, `kixel_sync_target`, and `kixel_webhook`.
  - Implement `resource.ResourceWithMoveState` and
    `resource.ResourceWithUpgradeState` on all 5 resources, sharing one pure
    v0→v1 state-conversion function per resource (parsing v0 JSON raw state
    directly via `SourceRawState` / `RawState` or a narrow v0 prior schema so
    deprecated v0 attributes never fail `UnmarshalWithOpts`).
  - In every `StateMover`, match `req.SourceTypeName == "moq_<resource>"`,
    `req.SourceSchemaVersion == 0`, and a `req.SourceProviderAddress` ending in
    either `/moq-dev/moq` or `/kixel-ai/kixel` (ignoring registry hostname so
    `registry.terraform.io`, `registry.opentofu.org`, private mirrors, and
    users who ran `terraform state replace-provider` before `moved` all work).
    Leave responses unmodified (skipped) for any unrecognized source so the
    framework's standard error surfaces.
- **Per-resource v0→v1 state conversion rules:**
  - **`moq_project` → `kixel_project`:** carry `id`, `name`, and `created_at`;
    leave `org` and `role` null for the immediate post-move `Read` to populate.
    If legacy `public` was non-null, emit a non-blocking warning diagnostic
    directing the user to adopt `kixel_public_access` via an `import {}` block;
    warn if retired `domain_access` or `spend_cap_micros` were set.
  - **`moq_signing_key` → `kixel_signing_key`:** carry `project_id`, `id`,
    `algorithm`, `public_key`, `label` (coalescing `null` → `""` to match v2
    `Default: ""`), `enabled`, **`private_key`** (preserving asymmetric private
    keys!), and `created_at`; leave v2 computed fields (`public_jwk`,
    `revoked_at`, `can_sign`, `managed`) null for immediate post-move `Read`.
    Refuse cleanly with an actionable diagnostic if legacy `algorithm` is
    retired (not `ES256`, `ES384`, or `HS256`) or if legacy `publish`/`subscribe`
    key scopes were set (explain the v2 key contract instead of silently
    dropping scope restrictions).
  - **`moq_recording_rule` → `kixel_recording_rule`:** carry `project_id`,
    `id`, `bucket_id`, `retention_days`, and `created_at`; map `vod_enabled` →
    `enabled`; infer `format` (`"hls"` when `bucket_id != null`, else
    `"archive"`); set `transcribe = false`, `force_destroy = false`, and
    `prefix = ""` (immediately refreshed from the live `/v1` rule by post-move
    `Read`, avoiding spurious `RequiresReplace` when HCL matches the server's
    migrated prefix); leave `refusal` and `updated_at` null for `Read`. If a
    legacy inline `bucket` object was present, emit a warning reminding the
    user to adopt the bucket via `import { to = kixel_bucket.x; id =
    "${project_id}/${bucket_id}" }` so subsequent applies manage credentials in
    place without replacement.
  - **`moq_sync_target` → `kixel_sync_target`:** carry `project_id`, `id`,
    `label`, `updated_at`, **`publish_url` → `url`** (preserving the
    credentialed URL), and `publish_origin` → `origin`; set `enabled = true`
    and `created_at = null` for post-move `Read`; map `publish_prefixes` (0 →
    `""`, 1 → single canonical prefix stripped of leading/trailing `/`, >1 →
    actionable error diagnostic rather than silently dropping prefixes). If
    `publish_url` was null in legacy state, keep `url` null so the user supplies
    the required v2 `url` on apply.
  - **`moq_webhook` → `kixel_webhook`:** carry `project_id`, `id`, **`url`**
    (full credentialed URL), `events`, `enabled`, and **`secret`** (coercing
    `""` → `null` so empty secrets are never treated as set); leave `origin`
    and `previous_secret_expires_at` null for post-move `Read` (which keeps
    `url` when `origin` matches). Refuse cleanly with actionable diagnostics if
    legacy `format` was `slack`/`discord` or `events` contained retired
    `billing.*` events.
- **Offline tests (`internal/provider/migration_test.go`):**
  - Unit-test `MoveState` on all 5 resources with real v0 raw JSON state
    fixtures across `registry.terraform.io/moq-dev/moq`,
    `registry.opentofu.org/moq-dev/moq`, and
    `registry.terraform.io/kixel-ai/kixel`, plus mismatch-rejection tests
    (unknown source type/provider/version must skip cleanly).
  - Unit-test `UpgradeState[0]` (v0→v1) on all 5 resources.
  - End-to-end offline mock tests verifying move → `Read` → `Plan` produces
    **zero `DELETE` or `POST` calls** and preserves `kixel_signing_key.private_key`,
    `kixel_webhook.secret`, `kixel_webhook.url`, and `kixel_sync_target.url`
    byte-for-byte.
  - If `templates/guides/` exists when this lands, document the zero-destruction
    `moved {}` + `import {}` migration workflow and run `just docs`.

Verification: `go test -race -v ./internal/provider/...` and `just ci` pass.

## Waiting

- Maintainer: Because the provider is unpublished (pre-1.0), should `kixel-ai/kixel` include cross-provider `moq_*` → `kixel_*` `ResourceWithMoveState` alongside `Schema.Version = 1` + `ResourceWithUpgradeState`, or only `Schema.Version = 1` + `UpgradeState` + an `import {}` migration guide?
  - Ship both `ResourceWithMoveState` (`moq_*` → `kixel_*`) and `UpgradeState` (v0→v1) (Recommended) - adds zero schema or resource-alias surface, prevents catastrophic project/key deletion and irreversible asymmetric `private_key` / webhook `secret` loss on existing from-source and staging stacks, and can be deleted cleanly in 2.0
  - Ship only `Schema.Version = 1` + `UpgradeState` + `import {}` guide - avoids `moq_*` mover code, but any existing `moq_*` state must use `state rm` + `import` and permanently loses asymmetric `private_key` and webhook `secret` from state

## Required

- [Sync projects and add public access, limits, and auth endpoint](/quest/m0/v2-contract-sync/projects-access-limits.md) - settles the `kixel_project` v2 schema
- [Sync signing keys, sync targets, and webhooks to v2](/quest/m0/v2-contract-sync/keys-sync-webhooks.md) - settles the `kixel_signing_key`, `kixel_sync_target`, and `kixel_webhook` v2 schemas
- [Add standalone buckets and sync recording rules, recordings, and usage](/quest/m0/v2-contract-sync/buckets-recordings-usage.md) - settles the `kixel_recording_rule` and `kixel_bucket` v2 schemas

## Related

- [Move the repository and provider to kixel-ai/kixel](/quest/m0/kixel-rename.md) - renames `moq_*` resources to `kixel_*` ahead of v2 contract sync
- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - documents the `moved {}` + `import {}` upgrade guide
