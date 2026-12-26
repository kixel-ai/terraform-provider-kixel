# [S] Simplify pre-1.0 schemas and delete post-sync dead client code

## Goal

Cut redundant, drifting, and crash-prone pre-1.0 schema attributes across the
settled `m0` resources and data sources before publishing 1.0, and delete the
client/provider code left dead once `v2-contract-sync` finishes switching every
resource to single-item `GET`.

## Plan

Because the provider is unpublished (pre-1.0), `AGENTS.md` directs us to change
resource and data-source schemas directly for the cleanest long-term HCL shape
without keeping legacy shims.

Decided 2026-12-26 (W8-P6 structural simplification audit, pruned to
high-leverage schema cuts and dead-code deletion):

- ✅ Make `kixel_recording_rule.format` **`Computed` only** (derived strictly
  from `bucket_id`: `"hls"` when `bucket_id != null`, `"archive"` when
  `bucket_id == null`). Because `/v1` enforces a strict 1:1 bijection between
  `bucket_id` presence and `format`, this deletes a redundant locked input,
  lets `bucket_id = kixel_bucket.x.id` work without a `ValidateConfig` conflict
  against a default `"archive"`, simplifies `ModifyPlan` to inspect only
  `bucket_id`, and remains backwards-compatible if `/v1` later adds a second
  format per storage backend (`Computed` -> `Optional`+`Computed` is
  non-breaking). (Rejected: keeping static default `"archive"` or an
  `Optional`+`Computed` dual-state input.)
- ✅ Omit caller-dependent `role` from `resource.kixel_project` (keeping `role`
  exclusively on `data.kixel_project`, matching legacy `project_resource.go`).
  Declarative resource state must stay independent of which API token ran
  `plan`, eliminating spurious refresh drift across mixed-role CI tokens.
  (Rejected: exposing every `/v1` response field on the managed resource.)
- ✅ Drop the redundant per-item `project` attribute from `data.kixel_usage`
  (every returned row already belongs to the required `project_id` input) and
  keep `granularity`, `from`, and `to` strictly `Optional` (never `Computed`,
  avoiding perpetual `now`-timestamp plan churn when omitted). (Rejected:
  repeating `project_id` on every row of a potentially 10,000-row list.)
- ✅ Delete dead `client.Find`, collapse `each` directly into `client.List[T]`,
  and delete `Client.WithMaxPages`, the unused `maxPages` field, and
  `objectAsOptions` rather than carrying unused pre-v2 pagination search and
  copy helpers.
- ✅ Drop hardcoded client-side server-policy lists (`reservedProjectIDs` from
  `projects-access-limits.md` and exhaustive `meter`/`tier` `OneOf` tables from
  `buckets-recordings-usage.md`, if those PRs still carry them when they land)
  during `validators.go` consolidation so `/v1` stays the single source of truth
  without drifting when slugs, meters, or tiers change (deliberate reversal of
  those two sync-quest clauses without editing the claimed files mid-flight).

Implementation:

- **Pre-1.0 `m0` schema cuts & apply-consistency fixes (`internal/provider/`):**
  - **`kixel_recording_rule.format`:** Change to `Computed: true` only. In
    `ModifyPlan`, return early on destroy (`req.Plan.Raw.IsNull()`), leave
    `format` and omitted `retention_days` unknown when `plan.BucketID.IsUnknown()`,
    otherwise derive `format = "hls"` (omitted `retention_days = null`) when
    `plan.BucketID` is non-null and `format = "archive"` (omitted
    `retention_days = 7`) when `plan.BucketID.IsNull()`, marking `updated_at`
    unknown whenever `ModifyPlan` changes `format` or `retention_days` relative
    to `state`. In `Create` and `Update`, always derive wire `format` and
    omitted `retentionDays` from the now-known `bucket_id` (never reading
    `plan.Format.ValueString()` or `plan.RetentionDays.ValueInt64()` when
    unknown from `bucket_id = kixel_bucket.x.id` on first apply). Delete the
    now-unnecessary `format`/`bucket_id` cross-field `ValidateConfig`
    rejection.
  - **`kixel_project.role`:** Remove `role` from `resource.kixel_project`
    (keep it on `data.kixel_project`).
  - **`kixel_auth_endpoint.timeout_ms`:** Set `Optional: true, Computed: true`
    with an explicit `int64default.StaticInt64` matching `/v1`'s exact server
    default constant in `moq-dev/moq.pro` `rs/api/src/v1/access.rs` (preventing
    `inconsistent result after apply` when omitted and allowing clean reset
    when removed from HCL).
  - **`kixel_session_limits.{token,remote}`:** Ensure both are purely
    `Optional: true` (not `Computed`) so removing a limit from HCL resets it to
    `null` (unlimited) instead of planning `Unknown` and skipping `PATCH`.
  - **`kixel_public_access.{publish,subscribe}`:** Ensure both sets are
    `Optional: true, Computed: true, Default: []` so omitting one set never
    triggers `null` vs `[]` inconsistency and removing the attribute from HCL
    resets it cleanly to `[]`.
  - **`data.kixel_usage`:** Keep `granularity`, `from`, and `to` strictly
    `Optional` (never `Computed`), and drop the redundant per-item `project`
    attribute.
- **Deduplicate shared helpers from `v2-contract-sync` & delete post-sync dead
  code (`internal/client/`, `internal/provider/`):**
  - Consolidate only the helpers duplicated across the parallel
    `v2-contract-sync` PRs (`#31`/`#32`/`#33`): shared validators in
    `internal/provider/validators.go` (dropping any hardcoded server-policy
    lists such as `reservedProjectIDs` or exhaustive `meter`/`tier` `OneOf`
    tables if still present), one `normalizeOrigin`/withheld-URL helper
    (`kixel_webhook`, `kixel_sync_target`, `kixel_auth_endpoint`,
    `kixel_bucket`), shared `importParts`/single-ID import in `common.go`, and
    one `resolveConfig` helper in `internal/provider/provider.go` (no CRUD
    framework or generic wrappers).
  - Delete `client.Find`, collapse `each` directly into `client.List[T]`, and
    delete `Client.WithMaxPages`, the unused `maxPages` field, its loop check,
    and its page-limit tests (the repeated-cursor cycle check already bounds
    loops).
  - Delete dead `objectAsOptions` in `internal/provider/common.go` (and
    `replaceIfKnown` if no caller remains).
- **Tests, examples, and docs:**
  - Update affected offline mock tests, acceptance tests, and `examples/`
    (covering `kixel_recording_rule` BYOB creation without specifying `format`,
    unknown `bucket_id` / destroy safety in `ModifyPlan`,
    `kixel_auth_endpoint.timeout_ms` omission/reset, `kixel_public_access`
    single-set omission/reset, `resource.kixel_project` omitting `role`, and
    `data.kixel_usage` omitting per-item `project`), and regenerate `docs/` via
    `just docs`.

Verification: `just ci` passes with offline mock tests covering all simplified
schemas and `go test -race ./...` green after dead-code removal.

## Required

- [Sync projects and add public access, limits, and auth endpoint](/quest/m0/v2-contract-sync/projects-access-limits.md) - settles `kixel_project`, `kixel_public_access`, and `kixel_auth_endpoint`
- [Sync signing keys, sync targets, and webhooks to v2](/quest/m0/v2-contract-sync/keys-sync-webhooks.md) - moves signing keys and sync targets off `client.Find`
- [Add standalone buckets and sync recording rules, recordings, and usage](/quest/m0/v2-contract-sync/buckets-recordings-usage.md) - settles `kixel_recording_rule` and `data.kixel_usage` and moves recording rules off `client.Find`

## Related

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - runs staging acceptance across the simplified `m0` schemas
- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - reflects the simplified schemas in `llms.txt` and Registry docs
