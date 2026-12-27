# [M] Add standalone buckets and sync recording rules, recordings, and usage

## Goal

Add the standalone `kixel_bucket` resource with in-place credential rotation,
sync `kixel_recording_rule`, `data.kixel_recordings`, and `data.kixel_usage` to the
settled `/v1` contract, eliminate the `bucket` + `retention_days` apply crash
and non-empty rule delete trap, and add offline `httptest` provider tests.

## Plan

Advances [#8](https://github.com/kixel-ai/terraform-provider-kixel/issues/8)
(closed by [kixel-cutover.md](/quest/m0/v2-contract-sync/kixel-cutover.md)).
Decided 2026-12-25 (`quest-plan`, maintainer delegated decisions):

- ✅ Expose `/v1/projects/{pid}/buckets` as a first-class `kixel_bucket` resource
  (referencing `kixel_bucket.x.id` from `kixel_recording_rule.bucket_id`) rather
  than keeping an inline `bucket` block (rejected: inline bucket block, which
  the settled `/v1` recording-rule API removed and which forced destructive
  rule replacement on S3 key rotation).
- ✅ Rotate `kixel_bucket` credentials in place via
  `PUT /v1/projects/{pid}/buckets/{id}/credentials` (standard `Sensitive: true`
  attributes, no `RequiresReplace`) so rotating S3 keys never replaces buckets
  or rules.
- ✅ Add opt-in `force_destroy` (default `false`) on `kixel_recording_rule` to
  disable the rule first, loop `DELETE /v1/projects/{pid}/recordings?rule={id}`
  until `more == false`, and then delete the rule — otherwise surfacing a clear
  diagnostic on `409 invalid_state` explaining how to remove recordings first
  (rejected: silently deleting customer recordings on destroy, calling bulk
  delete once without looping `more`, or leaving the rule enabled while
  draining recordings so live broadcasts immediately recreate them).

Implementation:

- **New `kixel_bucket` resource (`internal/provider/bucket_resource.go`, registered in `provider.go`):**
  - CRUD + `ImportState` (`project_id/id`) against
    `/v1/projects/{pid}/buckets` (`POST`, `GET /{id}`, `PATCH /{id}`,
    `DELETE /{id}`, `PUT /{id}/credentials` with `Safe: true`).
  - Attributes: `project_id` (`RequiresReplace`), `id`, `endpoint`
    (`RequiresReplace`, HTTPS public-host URL without path/query/userinfo, max
    2000; canonical origin handling or validator matching the API's
    `url.origin().ascii_serialization()` normalization so trailing `/`, `:443`,
    or uppercase host never causes inconsistent-apply or spurious replacement
    diffs), `bucket` (`RequiresReplace`, 3–63 `^[a-z0-9.-]+$`), `region`
    (optional/computed default `""`, `RequiresReplace`, max 64
    `^[A-Za-z0-9_-]*$`), `prefix` (optional/computed `""`, canonical trailing
    `/` handling or validator preventing slash-normalization diffs), `readable`
    (bool, default `false`), `access_key_id` & `secret_access_key` (required,
    sensitive, 1–256 visible ASCII, updated in place via `PUT .../credentials`),
    `credentials_updated_at`, `created_at`, `updated_at`. Note in docs that
    replacing a bucket referenced by a `kixel_recording_rule` requires moving
    the rule first or `lifecycle { create_before_destroy = true }` so `DELETE`
    does not conflict.
  - `Update` sends only changed `prefix` and/or `readable` in
    `PATCH /v1/projects/{pid}/buckets/{id}` (per
    [moq-dev/moq.pro#7650](https://github.com/moq-dev/moq.pro/pull/7650),
    `BucketPatch` rejects `endpoint`, `bucket`, and `region` with `400`),
    skipping `PATCH` when only credentials changed, and continues calling
    `PUT /v1/projects/{pid}/buckets/{id}/credentials` (`Safe: true`) for
    in-place credential rotation. On partial failure (e.g., `PATCH` succeeds
    and `PUT .../credentials` fails), persist the refreshed bucket state before
    returning the error so state stays accurate. Surface actionable `409
    invalid_state` diagnostics when disabling `readable` or deleting a bucket
    blocked by an active recording rule or pending recording transcription.
- **`internal/provider/recording_rule_resource.go` & `internal/client/types.go`:**
  - Update schema to `project_id` (`RequiresReplace`), `id`, `prefix`
    (optional/computed canonical string, default `""`, `RequiresReplace`,
    rejecting leading/trailing `/` so server-side `trim_matches('/')` never
    causes inconsistent-apply diffs), `format` (`archive` | `hls`, default
    `archive`), `bucket_id` (optional), `retention_days` (optional/computed
    `*int64`: `1|7|30|90|180|365` default `7` for managed `archive`; `1..3650`
    or `null` for `bucket_id` `hls`), `transcribe` (bool, default `false`),
    `enabled` (bool, default `true`), `force_destroy` (bool, default `false`),
    `refusal` (computed nested `{reason, by, since}` or null), `created_at`,
    `updated_at`. Drop `patterns`, `label`, inline `bucket`, `vod_enabled`,
    `upload_refusal`.
  - Add `ValidateConfig` enforcing `bucket_id != null` requires `format == "hls"`,
    `bucket_id == null` requires `format == "archive"`, and `retention_days`
    bounds per format (fixing the default-7 inconsistent-apply crash), and add
    `ModifyPlan` so omitted `retention_days` plans as `7` when `format ==
    "archive"` and `null` when `format == "hls"` (preventing inconsistent-apply
    crashes when transitioning between managed `archive` and BYOB `hls`).
    Whenever `ModifyPlan` changes `retention_days` (including when a user
    removes `retention_days` on an `archive` rule to reset it to `7` or on
    dashboard drift), it must also mark `updated_at` unknown so the `PATCH`
    response's new `updatedAt` never triggers "inconsistent result after apply".
    In `Update`, explicitly send `"retentionDays": null` and/or `"bucketId": null`
    in the merge patch when cleared. Surface actionable diagnostics on `409
    invalid_state` when `transcribe = true` lacks a payment method or targets a
    non-`readable` HLS bucket, and on `501 not_implemented` when transcription
    is disabled on the deployment.
  - Switch `Read` from `client.Find` to `GET /v1/projects/{pid}/recording/rules/{id}`
    and always refresh `prefix` from the API (fixing silent drift).
  - In `Delete`: when `force_destroy = true`, first disable the rule
    (`PATCH /v1/projects/{pid}/recording/rules/{id}` `{"enabled": false}`,
    ignoring `404`) so live broadcasts cannot spawn new recordings mid-delete,
    then loop `DELETE /v1/projects/{pid}/recordings?rule={id}` while
    `resp.More == true` (the API marks rows `status = 'deleted'` synchronously
    in batches of `DELETE_BATCH = 200` and sets `pending` to the batch count
    queued for async object cleanup, so `pending > 0` with `more == false`
    requires no wait; guard against zero-progress loops if `pending == 0 &&
    more == true`); then call `DELETE /v1/projects/{pid}/recording/rules/{id}`
    (no disable PATCH when `force_destroy = false`), surfacing distinct `409
    invalid_state` diagnostics when `force_destroy = false` (suggest removing
    recordings or setting `force_destroy = true`) vs `force_destroy = true` (a
    concurrent broadcast created a recording during destroy; re-run `terraform
    destroy`).
- **`internal/provider/data_sources.go` & `internal/client/types.go`:**
  - Sync `data.kixel_recordings` to `GET /v1/projects/{pid}/recordings` with
    optional `rule_id` filter mapped explicitly to query parameter `rule` (the
    API rejects `?rule_id=` with `400`); expose `id`, `path`, `format`,
    `status` (`live`/`ended`), `rule_id`, `bucket_id`, `object_prefix`,
    `duration_ms` (nullable `Int64`), `storage_bytes` (`Int64`),
    `transcript_status`, `started_at`, `ended_at`, `expires_at`.
  - Sync `data.kixel_usage` to `GET /v1/projects/{pid}/usage` (passing
    `limit=10000` to avoid 50× extra paginated calls against the 300 req/10s
    burst limit) with `granularity` (`hour` | `day` | `month`), `from`/`to`
    (RFC 3339 validator + `from < to` cross-check, exposing resolved `from`/
    `to` or documenting API span limits: 31d/35d retention for `hour`, 366d for
    `day`, 3660d for `month`), optional `meter` (`OneOf` the 8 billed meters:
    `delivery`, `recording_delivery`, `recording`, `storage`, `transcode`,
    `transcribe`, `transcribe_recording`, `transcribe_addon`) and `tier`
    (`OneOf` the 11 customer-visible metered tiers: `moq`, `webtransport`,
    `websocket`, `rtmp`, `srt`, `webrtc`, `sync`, `hls`, `fetch`, `byob`,
    `record`) filters, and long-format `items` (`start`, `project`, `meter`,
    `tier`, `quantity` string, `cost_micros` `Int64`, plus nullable
    `eligible_quantity` string and `eligible_cost_micros` `Int64`).
- **Tests, examples, docs:**
  - Add offline `httptest` provider tests for `kixel_bucket` (including
    `RequiresReplace` on `endpoint`, `bucket`, and `region`, `PATCH` sending
    only `prefix`/`readable` and skipping `PATCH` on credential-only updates,
    in-place credential rotation, and partial-update state safety),
    `kixel_recording_rule` (managed `archive` vs BYOB `hls` validation and
    in-place transitions via `ModifyPlan`, removing only `retention_days` on an
    `archive` rule to reset it to `7` without an `updated_at` inconsistent-apply
    error, `retention_days` nullability, multi-batch `force_destroy` disabling
    first and looping `more: true` -> `more: false`, and `409` delete refusal
    diagnostics for both `force_destroy = false` and `force_destroy = true`),
    `data.kixel_recordings` (verifying
    `?rule=` query parameter), and `data.kixel_usage` (RFC 3339, `from < to`,
    `meter`/`tier` validation, `limit=10000`, and `eligible_*` fields).
  - Update `TestAccRecordingRule`, affected `examples/`, and regenerate `docs/`.

Verification: `just ci` passes with offline mock tests covering `kixel_bucket`,
`kixel_recording_rule`, `data.kixel_recordings`, and `data.kixel_usage`.

## Closes

- [#23](https://github.com/kixel-ai/terraform-provider-kixel/issues/23)
