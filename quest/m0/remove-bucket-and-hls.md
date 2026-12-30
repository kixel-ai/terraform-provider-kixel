# [S] Remove kixel_bucket and HLS recording rules

## Goal

Delete `kixel_bucket`, all BYOB/HLS code, tests, docs, examples, and
`KIXEL_ACC_BUCKET_*` CI wiring, and simplify `kixel_recording_rule` to managed
archive recording with a flat top-level `retention_days` attribute before
`v0.1.0` ships—matching upstream
[moq-dev/moq.pro#8031](https://github.com/moq-dev/moq.pro/pull/8031)'s removal
of BYOB buckets and HLS recordings from `/v1`.

Non-goals: waiting on `moq-dev/moq.pro`'s `quest/m0/byob-hls-v1-removal.md` to
deploy before landing this PR (removing unused resources/attributes is safe
against today's `/v1`), or removing `format: "archive"` on the wire (upstream
keeps `format` in `/v1`, accepting only `"archive"`).

## Plan

Decided 2026-12-30 (`quest-plan`, maintainer):

- ✅ Flatten `kixel_recording_rule.archive.retention_days` to a top-level
  optional `retention_days` attribute (default `7`) and drop the `archive`
  nested block, while continuing to send `format: "archive"` on the wire and
  failing loud on any non-`archive` or non-null `bucketId` response. Pre-`v0.1.0`
  has no published users, and `archive = {}` was only a wrapper for the deleted
  `archive`/`hls` union. (Rejected: keeping the single-field
  `archive = { retention_days = 7 }` wrapper block for hypothetical future
  formats.)
- ✅ Land this removal in `m0` gating
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) right after
  [prune-eval-hcl-and-route-map.md](/quest/m0/prune-eval-hcl-and-route-map.md)
  so `v0.1.0` never ships a retiring resource, `Tests` on `main` stops failing
  on missing `KIXEL_ACC_BUCKET_*` variables, and this PR does not churn
  `eval_hcl_test.go` or a hand-maintained route map before they are deleted.

Implementation:

- **Delete `kixel_bucket` and its wire/test/doc footprint:**
  - Delete `internal/provider/bucket_resource.go`,
    `internal/provider/bucket_origin.go`,
    `internal/provider/bucket_resource_test.go`,
    `internal/provider/bucket_acc_test.go`, `docs/resources/bucket.md`, and
    `examples/resources/kixel_bucket/`.
  - Delete `FuzzBucketOrigin` from `internal/provider/validators_fuzz_test.go`.
  - Unregister `newBucketResource` and remove "customer buckets" from
    `internal/provider/provider.go`.
  - Remove `"createBucket"`, `"getBucket"`, `"updateBucket"`, `"deleteBucket"`,
    and `"setBucketCredentials"` from `tools/wire/main.go` and regenerate
    `internal/client/*_gen.go` (`go generate ./internal/client`).
  - Classify the 5 `/v1/projects/{pid}/buckets*` routes under `nonGoalRoutes`
    in `internal/provider/openapi_coverage_test.go` (noting `moq-dev/moq.pro#8031`
    is retiring BYOB buckets before `/v1` freezes; they will be removed on the
    first `just sync-spec` after upstream deletes them from `api/openapi.json`).
  - Remove bucket state/handlers from `internal/provider/mock_test.go`,
    `simBucket` and HLS simulation branches from
    `internal/provider/lifecycle_sim_test.go`, bucket variables from
    `internal/provider/examples_test.go`, the `TestAccBucket` comment from
    `internal/provider/provider_test.go`, and `"bucket"` / `secret_access_key`
    / `hls.bucket_id` assertions from `internal/llmsgen/main_test.go`.
- **Flatten `kixel_recording_rule` (`internal/provider/recording_rule_resource.go`):**
  - Remove `Archive`, `HLS`, `recordingArchiveModel`, `recordingHLSModel`, and
    `destination()`.
  - Add top-level `retention_days` (`schema.Int64Attribute`, `Optional: true`,
    `Computed: true`, `Default: int64default.StaticInt64(7)`), documenting the
    managed presets (`1`, `7`, `30`, `90`, `180`, `365`) and letting `/v1` own
    preset validation.
  - On `Create`, always send `Format: ptr("archive")` and `RetentionDays` (never
    `BucketID`). On `Update`, send `RetentionDays` when changed (never
    `Format` or `BucketID`).
  - In `ModifyPlan`, keep `updated_at` from prior state when `retention_days`,
    `transcribe`, and `enabled` are unchanged.
  - In `ruleState()`, accept only `rule.Format == "archive" && rule.BucketID == nil`;
    fail loud on any other format or non-null `bucketId` (cleaning up orphaned
    rules on `Create` and keeping recovery guidance on `Read`/`Update`).
  - Update resource/attribute descriptions and errors (drop `kixel_bucket`,
    `archive`/`hls`, `(unlike kixel_bucket.prefix)`, and `readable bucket`).
  - Update `internal/provider/recording_rule_resource_test.go` to cover flat
    `retention_days` CRUD/import/update/`force_destroy`, negative HCL schema
    tests confirming `hls` and `archive` arguments are rejected, and fail-loud
    tests for non-`archive` or non-null `bucketId` API responses.
  - Update `TestAccRecordingRule` (`internal/provider/resources_test.go`) to
    use flat `retention_days`, drop the `hls.bucket_id` assertion, and exercise
    `force_destroy = true` (previously only covered by `TestAccBucket`,
    ignoring `force_destroy` on `ImportStateVerify`).
- **Docs, examples, and CI workflow:**
  - Simplify `examples/resources/kixel_recording_rule/resource.tf` to managed
    archive recording with `retention_days = 30` (removing the bucket and HLS
    example).
  - Remove `kixel_bucket` and bucket-credential sections/notes from
    `templates/index.md.tmpl` and `README.md` (including the `TestAccBucket`
    paragraph), and run `just docs` to regenerate `docs/` and `llms.txt`.
  - Remove all seven `KIXEL_ACC_BUCKET_*` env lines from
    `.github/workflows/test.yml` (none exist in the GitHub `acceptance`
    environment, so no environment secret/variable cleanup is needed).

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift
on `internal/client/*_gen.go`, `docs/`, `llms.txt`, and `examples/`;
`just fuzz 5s` passes; `TestLifecycleSimulation` passes across all remaining
managed resources; offline tests prove `hls`/`archive` HCL blocks and
non-`archive`/bucket API responses are rejected; and `TestAccRecordingRule`
passes on staging (once upstream `#7984` deploys or with the rest of `Tests`).

## Required

- [Prune eval-hcl harness and derive OpenAPI route coverage from tools/wire](/quest/m0/prune-eval-hcl-and-route-map.md) - removes `eval_hcl_test.go` and the manual `implementedRoutes` map first so this quest does not churn deleted code

## Closes

- [#77](https://github.com/kixel-ai/terraform-provider-kixel/issues/77) - Remove `kixel_bucket` and HLS recording rules

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest so `v0.1.0` ships without retiring BYOB/HLS surfaces
