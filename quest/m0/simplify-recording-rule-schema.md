# [S] Simplify kixel_recording_rule schema to archive and hls blocks

## Goal

Replace `kixel_recording_rule`'s polymorphic flat `bucket_id`/`format`/
`retention_days` schema and volatile `refusal` attribute with mutually
exclusive `archive` and `hls` blocks before `v0.1.0`, deleting the ~100-line
unknown-bucket `ModifyPlan` state machine while preserving in-place
`archive` ↔ `hls` migration.

## Plan

Decided 2026-12-28 (`quest-plan`, maintainer):

- ✅ Replace flat `bucket_id`, derived `format`, and cross-dependent
  `retention_days` with mutually exclusive single-nested `archive` and `hls`
  blocks (still migrating in place via `PATCH /recording/rules/{id}`), and drop
  computed `format` and volatile runtime `refusal` (aligning with `VISION.md`'s
  no-volatile-state rule). (Rejected: keeping flat `bucket_id`/`retention_days`
  without defaults, or keeping the current flat schema and `ModifyPlan` state
  machine while dropping only `refusal`.)
- ✅ Keep `kixel_recording_rule` working against today's `/v1` wire contract
  (sending `format`, `bucketId`, and `retentionDays` on create/patch and
  keeping `force_destroy` draining until upstream
  [moq-dev/moq.pro#7940](https://github.com/moq-dev/moq.pro/issues/7940) lands
  server-derived `format` and `DELETE ?force=true`).

Implementation:

- **Schema rewrite (`internal/provider/recording_rule_resource.go`):**
  - Remove top-level `bucket_id`, `format`, `retention_days`, and `refusal`.
  - Add two mutually exclusive `SingleNestedAttribute` blocks enforced with
    `objectvalidator.ExactlyOneOf`:
    - `archive` (`Optional: true`): contains `retention_days` (`Optional: true`,
      `Computed: true`, `Default: int64default.StaticInt64(7)`).
    - `hls` (`Optional: true`): contains `bucket_id` (`Required: true`) and
      `retention_days` (`Optional: true`; null keeps recordings until deleted).
  - Delete `ModifyPlan`, `recordingFormatForBucket`,
    `recordingRetentionForBucket`, `recordingRetentionForUpdate`, and
    `refusalTypes` — static block defaults and `ExactlyOneOf` make unknown
    `hls.bucket_id` plans trivial with zero custom plan modification.
  - Derive wire `format` (`"archive"` vs `"hls"`), `bucketId`, and
    `retentionDays` directly from which nested block is non-null in `Create`
    and `Update`, emitting explicit `null` merge-patch fields when migrating
    in place between `archive` and `hls` (e.g. `archive` → `hls` sets
    `format: "hls"`, `bucketId: <id>`, and `retentionDays: <val or null>`;
    `hls` → `archive` sets `format: "archive"`, `bucketId: null`, and
    `retentionDays: <val>`).
  - Populate the matching `archive` or `hls` block in `ruleState()` (from
    `rule.BucketID == nil` vs non-nil) so `Read` and `terraform import`
    populate the right block cleanly with zero diff.
- **Examples, docs, and tests:**
  - Update `examples/resources/kixel_recording_rule/resource.tf` to show both
    `archive = { retention_days = 30 }` and `hls = { bucket_id = ... }` forms,
    and regenerate `docs/` with `just docs`.
  - Update `internal/provider/buckets_recordings_usage_test.go` and
    `internal/provider/resources_test.go` for the new block schema, keeping
    coverage of fresh unknown `kixel_bucket.id` references, in-place
    `archive` ↔ `hls` migration, `import`, and `force_destroy`.

Verification: `just ci` passes with zero `docs/` or `examples/` drift,
`kixel_recording_rule` no longer implements `ResourceWithModifyPlan`, and
offline lifecycle tests confirm clean plans on unknown `kixel_bucket.id`
references and zero-diff `archive` ↔ `hls` transitions.

## Related

- [Move bucket credentials to WriteOnly and fix auth endpoint Update retry](/quest/m0/write-only-bucket-secrets.md) - parallel pre-`v0.1.0` schema cleanup
- [Prune policy and enum validators to drift traps only](/quest/m0/prune-policy-validators.md) - parallel pre-`v0.1.0` validator cleanup
- [Polish Registry docs and validate examples for v0.1.0](/quest/m0/registry-docs-and-examples.md) - validates final `v0.1.0` examples and docs after schema cleanups land
