# [S] Remove kixel_bucket and HLS recording rules

## Goal

Delete `kixel_bucket`, all BYOB/HLS code, tests, docs, examples, and
`KIXEL_ACC_BUCKET_*` CI wiring, and simplify `kixel_recording_rule` to managed
archive recording with a flat top-level `retention_days` attribute before
`v0.1.0` ships—matching upstream
[moq-dev/moq.pro#8031](https://github.com/moq-dev/moq.pro/pull/8031)'s removal
of BYOB buckets and HLS recordings from `/v1` (`quest/m0/byob-hls-v1-removal.md`,
[moq-dev/moq.pro#8047](https://github.com/moq-dev/moq.pro/pull/8047)), while
keeping `/v1/projects/{pid}/recording/rules` unchanged per
[#78](https://github.com/kixel-ai/terraform-provider-kixel/issues/78) /
[moq-dev/moq.pro#8046](https://github.com/moq-dev/moq.pro/pull/8046).

This also resolves CI alert
[#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59)
(`[alert] Tests failed on main`): the latest `Tests` run (`52630191111` on
`ca8371f`) failed on `/v1` timestamp/JWK `ImportStateVerify` drift (now fixed
upstream in
[moq-dev/moq.pro#7984](https://github.com/moq-dev/moq.pro/pull/7984) and
deployed to staging `api.kixel.wtf`) and on `TestAccBucket` deterministically
failing on 0/7 unset `KIXEL_ACC_BUCKET_*` variables/secrets (abandoned upstream
per [moq-dev/moq.pro#8020](https://github.com/moq-dev/moq.pro/issues/8020) →
`#8031`/`#8047`). Removing `TestAccBucket` unblocks both `Tests` on `main` and
`release.yml`.

Non-goals: waiting on `moq-dev/moq.pro`'s `quest/m0/byob-hls-v1-removal.md` to
deploy before landing this PR (removing unused resources/attributes is safe
against today's `/v1`), patching `api/openapi.json` locally before upstream
drops the bucket routes, or removing `format: "archive"` on the wire (upstream
keeps `format` in `/v1`, accepting only `"archive"`).

## Plan

Decided 2026-12-30 (`quest-plan`, maintainer):

- ✅ Flatten `kixel_recording_rule.archive.retention_days` to a top-level
  optional `retention_days` attribute (default `7`) and drop the `archive`
  nested block, while continuing to send `format: "archive"` on the wire and
  failing loud on any non-`archive` response. Pre-`v0.1.0` has no published
  users, and `archive = {}` was only a wrapper for the deleted `archive`/`hls`
  union. (Rejected: keeping the single-field `archive = { retention_days = 7 }`
  wrapper block for hypothetical future formats.)
- ✅ Land this removal in `m0` gating
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) right after
  [prune-eval-hcl-and-route-map.md](/quest/m0/prune-eval-hcl-and-route-map.md)
  so `v0.1.0` never ships a retiring resource, `Tests` on `main` stops failing
  on missing `KIXEL_ACC_BUCKET_*` variables, and this PR does not churn
  `eval_hcl_test.go` or a hand-maintained route map before they are deleted.

Refined 2026-12-30 (`quest-import`, triage & forward-compat picks):

- ✅ Fold CI alert
  [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59) into
  `## Closes` alongside `#77` so `#59` stays open for `t3-alerts` dedup while
  `main` is red and closes once this quest removes `TestAccBucket` and restores
  green `Tests` on `main`. (Rejected: closing `#59` while `main` is still red,
  leaving `#59` without a `## Closes` owner, or skipping `TestAccBucket` in a
  standalone PR.)
- ✅ Stop referencing `RecordingRule*.BucketID` anywhere in provider or test
  code (`ruleState()` checks only `rule.Format != "archive"`, `Create`/`Update`
  omit `BucketID`, and tests drop `BucketID`/`bucketId`) so
  `openapi-drift.yml`'s `staging` leg (`just sync-spec && just check`) compiles
  cleanly the moment upstream removes `bucketId` from `RecordingRule`.
  (Rejected: checking `rule.BucketID == nil` in `ruleState()`, which breaks the
  `staging` drift leg as soon as upstream deletes `bucketId`.)

Implementation:

- **Delete `kixel_bucket` and its wire/test/doc footprint:**
  - Delete `internal/provider/bucket_resource.go`,
    `internal/provider/bucket_origin.go`,
    `internal/provider/bucket_resource_test.go`,
    `internal/provider/bucket_acc_test.go`, `docs/resources/bucket.md`, and
    `examples/resources/kixel_bucket/`.
  - Replace `FuzzBucketOrigin` (`internal/provider/validators_fuzz_test.go:186-261`)
    with fuzz coverage (e.g., `FuzzOriginAndWithheldURL`) over `normalizeOrigin`
    and `withheldURL` (`internal/provider/common.go:84-128`, still used by
    `kixel_webhook` and `kixel_auth_endpoint`), verifying origin normalization
    idempotency, ASCII lowercasing, IDNA punycode, default `:443` stripping on
    `https` (including padded ports like `:0443`), custom/non-HTTPS port
    preservation, IPv6 zone escaping, invalid port rejection, and `withheldURL`
    preserving configured URLs across equivalent origins while surfacing origin,
    path, query, or fragment drift.
  - Unregister `newBucketResource` (`internal/provider/provider.go:134`) and
    remove `"customer buckets, "` from `internal/provider/provider.go:41`,
    `"buckets, "` from `internal/provider/project_resource.go:45`, `"or
    credentials "` from `internal/provider/secret_rotation.go:108`, and the
    `TestAccBucket` comment from `internal/provider/provider_test.go:26`.
  - Remove `"createBucket"`, `"getBucket"`, `"updateBucket"`, `"deleteBucket"`,
    and `"setBucketCredentials"` from `tools/wire/main.go:34` and regenerate
    `internal/client/*_gen.go` (`go generate ./internal/client`).
  - Update `internal/client/types_test.go:38` (`TestMergePatch`: replace
    `BucketPatch{Prefix: Set("")}` with a retained patch type such as
    `KeyPatch{Label: Set("")}` or `RecordingRulePatch{Prefix: Set("")}`) and
    `internal/client/client_test.go:453` (`TestParallelProbeDrain`: replace
    `Path: "/projects/p/buckets"` with a retained keyed `POST` path such as
    `"/projects/p/webhooks"`).
  - Classify the 5 `/v1/projects/{pid}/buckets*` routes under `nonGoalRoutes`
    in `internal/provider/openapi_coverage_test.go` (alongside existing
    `GET /v1/projects/{pid}/buckets`; `prune-eval-hcl-and-route-map.md` already
    derives implemented routes from `tools/wire`; note `moq-dev/moq.pro#8031`
    is retiring BYOB buckets before `/v1` freezes so `openapi-drift.yml` flags
    them for final deletion on the first `just sync-spec` after upstream drops
    them).
  - Update `internal/provider/mock_test.go`: remove bucket state/handlers and
    `saveCredentials` (`lines 49, 57, 80, 85, 117-119, 216, 380-404, 440-446`),
    and in `TestContractValidators` (`lines 715-755`) remove `"bucket"`, its
    `"credentials_version"` map entry, the unused `"endpoint"` loop entry, and
    the `if kind == "bucket"` block, updating `"recording_rule"` to test a flat
    out-of-preset `retention_days` (e.g., `{"retention_days": 3651}`) without
    `hls`.
  - Update `internal/provider/lifecycle_sim_test.go`: remove `simS3Secret`,
    `simBucket`, `simBuckets`, `failRotation(simBucket)`, bucket `respell`,
    write-only checks, and HLS branches; render flat `retention_days` (omitting
    `0` to exercise default `7`), drift managed rule `RetentionDays` (e.g.,
    `new(int64(90))`, always distinct from configured `{0 (default 7), 1, 30}`),
    `Transcribe`, or `Enabled` without referencing `BucketID`, and assert
    `rule.Prefix, rule.Format, rule.RetentionDays, rule.Transcribe,
    rule.Enabled` against `"archive"` in `checkServer` without referencing
    `rule.BucketID`.
  - Remove the unused bucket/HLS variable injection loop from
    `internal/provider/examples_test.go:84-90`, and remove `"bucket"` (`line 35`)
    and `secret_access_key` / `hls.bucket_id` assertions (`lines 63-64`) from
    `internal/llmsgen/main_test.go` (replacing them with retained attribute
    checks such as `retention_days` on `kixel_recording_rule`).
- **Flatten `kixel_recording_rule` (`internal/provider/recording_rule_resource.go`):**
  - Remove `Archive`, `HLS`, `recordingArchiveModel`, `recordingHLSModel`,
    `destination()`, and the unused `objectvalidator` import.
  - Add top-level `retention_days` (`schema.Int64Attribute`, `Optional: true`,
    `Computed: true`, `Default: int64default.StaticInt64(7)`), documenting the
    managed presets (`1`, `7`, `30`, `90`, `180`, `365`) and letting `/v1` own
    preset validation.
  - On `Create`, always send `Format: ptr("archive")` and `RetentionDays` (never
    `BucketID`). On `Update`, send only changed `RetentionDays`
    (`client.Set(plan.RetentionDays.ValueInt64())`), `Transcribe`, and `Enabled`
    (never `Format` or `BucketID`).
  - In `ModifyPlan`, keep `updated_at` from prior state when `retention_days`,
    `transcribe`, and `enabled` are unchanged, leaving `updated_at` unknown when
    `retention_days` is unknown or changed.
  - In `ruleState()` (`lines 327-346`), check only `rule.Format != "archive"`
    (never referencing `rule.BucketID`); set
    `m.RetentionDays = types.Int64PointerValue(rule.RetentionDays)` and fail
    loud on any non-`archive` format (cleaning up orphaned rules on `Create`
    and keeping `ruleRecovery` guidance on `Read`/`Update`).
  - Update resource/attribute descriptions and errors (drop `kixel_bucket`,
    `archive`/`hls`, `(unlike kixel_bucket.prefix)`, and `readable bucket`).
  - Update `internal/provider/recording_rule_resource_test.go`:
    - Update `TestSimplifiedSchemas` (`lines 25-31`) to assert
      `kixel_recording_rule` omits `bucket_id`, `format`, `refusal`, `archive`,
      and `hls`, exposes top-level `retention_days` (`Optional`, `Computed`,
      with `Default != nil`), and assert `kixel_bucket` is not registered.
    - Migrate a managed `TestOfflineRecordingRuleLifecycle` (plan/apply with
      default `7` and explicit `30`, in-place updates preserving `updated_at`
      on `force_destroy`-only edits, `p/r` `ImportStateVerify`, empty second
      plan, `mock.checkBodies` asserting flat `archive` payloads with no
      `bucketId`, and destroy) from deleted `bucket_resource_test.go`'s
      `TestOfflineBucketAndRuleLifecycle` (replacing
      `TestOfflineRecordingRuleManagedToNewBucket`).
    - Add negative HCL/validation checks confirming `kixel_bucket`, `hls`,
      `archive`, and `bucket_id` are rejected, update
      `TestOfflineRecordingRuleUnsupportedFormatDiagnostics` for `format: "hls"`,
      `format: "future"`, and missing format/ID without touching
      `bucketId`/`BucketID`, update `recordingRuleModel` fixtures in
      `TestOfflineRecordingRuleForceDestroyBatchesAndDisablesFirst` and
      `TestOfflineRecordingRuleDeleteRefusalDiagnostics` (`lines 229, 280`) to
      flat `RetentionDays`, and update `TestOfflineRecordingRuleReplacement`
      (replacing `archive = {}` / unknown `archive` with flat `retention_days` /
      unknown `retention_days`).
  - Update `TestAccRecordingRule` (`internal/provider/resources_test.go:320-362`)
    to use flat `retention_days`, drop the `hls.bucket_id` assertion, and
    exercise `force_destroy = true` (previously only covered by `TestAccBucket`,
    ignoring `force_destroy` on `ImportStateVerify`).
- **Docs, examples, and CI workflow:**
  - Simplify `examples/resources/kixel_recording_rule/resource.tf` to managed
    archive recording with `retention_days = 30` (removing the bucket and HLS
    example).
  - Remove `kixel_bucket` and bucket-credential sections/notes from
    `templates/index.md.tmpl` (`lines 4, 9, 36, 38, 64-68`) and `README.md`
    (`lines 36-37, 95`, including the `TestAccBucket` paragraph), and run
    `just docs` to regenerate `docs/` and `llms.txt`.
  - Remove all seven `KIXEL_ACC_BUCKET_*` env lines from
    `.github/workflows/test.yml:81-88` (none exist in the GitHub `acceptance`
    environment, so no environment secret/variable cleanup is needed) and update
    the concurrent-projects comment (`lines 68-69`) from `14` to `12` projects
    (6 project-creating acceptance suites × 2 CLI legs, keeping the
    `moq-dev/moq.pro#8020` per-org cap note).

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift
on `internal/client/*_gen.go`, `docs/`, `llms.txt`, and `examples/`;
`just fuzz` passes (including the new `normalizeOrigin`/`withheldURL` fuzzer);
`TestLifecycleSimulation` passes across all remaining managed resources;
offline tests prove `kixel_bucket`, `hls`/`archive`/`bucket_id` HCL inputs, and
non-`archive` API responses are rejected; no references to `BucketID`,
`kixel_bucket`, or `KIXEL_ACC_BUCKET_` remain outside `api/openapi.json`,
`internal/client/*_gen.go`, and `openapi_coverage_test.go`'s retiring
`nonGoalRoutes` entries; and after merge,
`gh run list --branch main --workflow Tests --limit 1` succeeds across `build`,
`Acceptance: terraform`, and `Acceptance: tofu` against staging
`https://api.kixel.wtf/v1` (validating `TestAccBucket` removal and staging's
`#7984` fix across all 6 live project suites; `TestAccOrgBillingSettings`
intentionally skips without `KIXEL_ACC_ORG_BILLING=1`).

## Required

- [Prune eval-hcl harness and derive OpenAPI route coverage from tools/wire](/quest/m0/prune-eval-hcl-and-route-map.md) - removes `eval_hcl_test.go` and the manual `implementedRoutes` map first so this quest does not churn deleted code

## Closes

- [#77](https://github.com/kixel-ai/terraform-provider-kixel/issues/77) - Remove `kixel_bucket` and HLS recording rules
- [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59) - [alert] Tests failed on main

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest so `v0.1.0` ships without retiring BYOB/HLS surfaces
