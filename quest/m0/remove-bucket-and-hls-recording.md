# [M] Remove kixel_bucket and HLS recording rule support before v0.1.0

## Goal

Remove `kixel_bucket` and HLS recording rule support from the unpublished
provider before `v0.1.0`, flattening `kixel_recording_rule` to managed-only
`archive` recordings and unblocking `Tests` and `release.yml` from
[moq-dev/moq.pro#8020](https://github.com/moq-dev/moq.pro/issues/8020)'s
staging bucket.

Upstream `moq-dev/moq.pro` approved removing BYOB storage
(`/v1/projects/{pid}/buckets*`) and HLS recording rules (`bucketId`,
`format: "hls"`) from `/v1` before `@kixel/api` publishes
([moq-dev/moq.pro#8031](https://github.com/moq-dev/moq.pro/issues/8031),
`quest/m0/byob-hls-v1-removal.md`,
[moq-dev/moq.pro#8047](https://github.com/moq-dev/moq.pro/pull/8047)), while
keeping managed `archive` recording rules at
`/v1/projects/{pid}/recording/rules` (confirmed unchanged per
[#78](https://github.com/kixel-ai/terraform-provider-kixel/issues/78) /
[moq-dev/moq.pro#8046](https://github.com/moq-dev/moq.pro/pull/8046)). Because
`kixel-ai/kixel` has never been published to the Terraform or OpenTofu
registries, removing these surfaces now avoids shipping a `v0.1.0` resource
that is about to break.

This also resolves CI alert
[#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59)
(`[alert] Tests failed on main`): the latest `Tests` run (`52630191111` on
`ca8371f`) failed on `/v1` timestamp/JWK `ImportStateVerify` drift (now fixed
upstream in
[moq-dev/moq.pro#7984](https://github.com/moq-dev/moq.pro/pull/7984) and
deployed to staging `api.kixel.wtf`) and on `TestAccBucket` deterministically
failing on 0/7 unset `KIXEL_ACC_BUCKET_*` variables/secrets (abandoned upstream
per `moq-dev/moq.pro#8020` → `#8031`/`#8047`). Removing `TestAccBucket`
restores green `Tests` on `main` and unblocks `release.yml`.

Non-goals: patching `api/openapi.json` locally before production
`https://doc.kixel.ai/api.json` removes the bucket routes (handled via
`just sync-spec` once `openapi-drift.yml` flags the upstream removal), or
changing `/v1/projects/{pid}/recording/rules`.

## Plan

Decided 2026-12-29 (`quest-import`, maintainer and triage picks):

- ✅ **Flatten `retention_days` (`Optional`, `Computed`, `Default: 7`) to a
  top-level attribute on `kixel_recording_rule` and remove both `hls` and the
  `archive` nested wrapper** (maintainer pick). The `archive = { retention_days }`
  wrapper was introduced in `1cee5cd` solely as a discriminated union against
  `hls`; flattening yields minimal agent-first HCL matching `/v1`'s flat
  `RecordingRuleInput` and eliminates `archive = {}` boilerplate. (Rejected:
  keeping the nested `archive = { retention_days = ... }` wrapper.)
- ✅ **Remove `kixel_bucket` and HLS recording support directly in `m0` and
  fold `#59` into `## Closes`** with no deprecation shims or state-migration
  ceremony (matches `AGENTS.md` and
  [#38](https://github.com/kixel-ai/terraform-provider-kixel/issues/38) /
  [PR #40](https://github.com/kixel-ai/terraform-provider-kixel/pull/40), since
  the provider is unpublished). Folding `#59` keeps the alert open for
  `t3-alerts` dedup while `main` is red and closes it once this quest removes
  `TestAccBucket` and `Tests` turns green. (Rejected: handling `#77` as a
  standalone fix without `/quest-plan`, waiting for upstream
  `byob-hls-v1-removal.md` deployment before removing, closing `#59` while
  `main` is red, or adding a standalone skip/delete of `TestAccBucket`.)
- ✅ **Stay forward-compatible with `openapi-drift.yml` and
  `TestOpenAPICoverage` while live specs still publish bucket routes and
  `bucketId`.** Drop the 5 bucket operations from `tools/wire/main.go` and
  regenerate `internal/client/*_gen.go`, temporarily move those 5 routes from
  `implementedRoutes` to `nonGoalRoutes` in
  `internal/provider/openapi_coverage_test.go` (marked as retiring BYOB
  storage; `openapi-drift.yml` will flag them and existing
  `GET /v1/projects/{pid}/buckets` for final deletion once upstream removes
  them), and eliminate every reference to `RecordingRule*.BucketID` in provider
  and test code so `openapi-drift.yml`'s `staging` leg (`just sync-spec &&
  just check`) compiles cleanly the instant upstream drops `bucketId`.
  (Rejected: locally patching `api/openapi.json`, which violates `AGENTS.md`,
  or continuing to inspect `rule.BucketID`, which breaks the `staging` drift
  leg as soon as upstream removes the field.)

Implementation:

- **Delete `kixel_bucket` files and clean provider registrations/prose:**
  - Delete `internal/provider/bucket_resource.go`,
    `internal/provider/bucket_origin.go`,
    `internal/provider/bucket_resource_test.go`,
    `internal/provider/bucket_acc_test.go`,
    `examples/resources/kixel_bucket/resource.tf`,
    `examples/resources/kixel_bucket/import.sh`, and
    `docs/resources/bucket.md`.
  - Remove `newBucketResource` (`internal/provider/provider.go:134`) and
    `"customer buckets, "` from the provider description
    (`internal/provider/provider.go:41`).
  - Remove `"buckets, "` from `kixel_project`'s description
    (`internal/provider/project_resource.go:45`).
  - Remove `"or credentials "` from `useStateUnlessRotating.Description`
    (`internal/provider/secret_rotation.go:108`).
  - Remove the `TestAccBucket` comment from
    `internal/provider/provider_test.go:26`.
- **Wire generator and client tests (`tools/wire/main.go`, `internal/client/`):**
  - Remove `"createBucket", "getBucket", "updateBucket", "deleteBucket",
    "setBucketCredentials"` from `operations` (`tools/wire/main.go:34`) and run
    `go generate ./internal/client` so `Bucket*` operations and wire types
    disappear from `internal/client/ops_gen.go` and
    `internal/client/types_gen.go` (do not hand-edit `api/openapi.json` or
    `*_gen.go`).
  - Update `internal/client/types_test.go:38` (`TestMergePatch`) to replace
    `{BucketPatch{Prefix: Set("")}, ...}` with an equivalent empty-string merge
    patch on a retained patch type (e.g., `KeyPatch{Label: Set("")}` or
    `RecordingRulePatch{Prefix: Set("")}`).
  - Update `internal/client/client_test.go:453` (`TestParallelProbeDrain`) to
    replace `Path: "/projects/p/buckets"` with a retained keyed `POST` path
    (e.g., `"/projects/p/webhooks"` or `"/projects/p/recording/rules"`).
- **Flatten `kixel_recording_rule` to managed-only `archive`
  (`internal/provider/recording_rule_resource.go`):**
  - Remove `recordingArchiveModel`, `recordingHLSModel`, `destination()`, the
    unused `objectvalidator` import (`line 10`), and the `archive` / `hls`
    nested attributes (`lines 34-53, 72-87, 149-158`).
  - Add top-level `retention_days` (`Int64Attribute`, `Optional: true`,
    `Computed: true`, `Default: int64default.StaticInt64(7)`), documenting the
    managed presets (`1`, `7`, `30`, `90`, `180`, `365`) in
    `MarkdownDescription` without adding a client-side enum validator (let `/v1`
    own policy limits per `AGENTS.md`).
  - Update the resource `MarkdownDescription` (`line 64`) for managed archive
    recordings only, strip `(unlike kixel_bucket.prefix)` from `prefix`'s
    validator message (`line 70`), and strip `"readable bucket, "` from
    `addRuleAPIError` (`line 362`).
  - Update `ModifyPlan` (`lines 127-146`) to compare `retention_days`
    (`types.Int64`), `transcribe`, and `enabled` when carrying `updated_at`
    across `force_destroy`-only updates, leaving `updated_at` unknown whenever
    `retention_days` is unknown or changed.
  - Update `Create` (`lines 166-174`) to send `Format: &format` (`"archive"`),
    `Prefix`, `RetentionDays: plan.RetentionDays.ValueInt64Pointer()`,
    `Transcribe`, and `Enabled`, omitting `BucketID` completely.
  - Update `Update` (`lines 231-251`) to patch only changed `RetentionDays`
    (`client.Set(plan.RetentionDays.ValueInt64())`), `Transcribe`, and
    `Enabled`, never referencing `patch.BucketID` or `patch.Format`.
  - Update `ruleRecovery` and `ruleState` (`lines 327-346`) to check only
    `rule.Format != "archive"` (never referencing `rule.BucketID`), set
    `m.RetentionDays = types.Int64PointerValue(rule.RetentionDays)`, and return
    an unsupported-format diagnostic citing `rule.Format` alongside updated
    `ruleRecovery` guidance (`outside Terraform`, `upgrade`, `already in state`,
    `terraform state rm`).
- **Route classification, mock/contract/unit/acceptance tests, fuzzing,
  lifecycle sim, and HCL evals (`internal/provider/`, `internal/llmsgen/`):**
  - `internal/provider/openapi_coverage_test.go`: move the 5 bucket routes
    (`lines 43-47`) from `implementedRoutes` to `nonGoalRoutes` with a retiring
    BYOB storage reason (noting they and existing
    `GET /v1/projects/{pid}/buckets` at `line 122` will be deleted once
    upstream drops them from `doc.kixel.ai/api.json`).
  - `internal/provider/mock_test.go`: remove `buckets`, `credentials`,
    `saveCredentials`, all 5 bucket operation handlers
    (`lines 49, 57, 80, 85, 117-119, 380-404, 440-446`), and the `bucketId`
    comment (`line 216`). In `TestContractValidators` (`lines 715-755`), remove
    `"bucket"`, its `"credentials_version"` map entry, the unused `"endpoint"`
    loop entry, and the `if kind == "bucket"` block; update `"recording_rule"`
    to pass a flat out-of-preset `retention_days` (e.g., `{"retention_days":
    3651}`) with no `hls` attribute.
  - `internal/provider/recording_rule_resource_test.go`:
    - Update `TestSimplifiedSchemas` (`lines 25-31`) to assert
      `kixel_recording_rule` omits `bucket_id`, `format`, `refusal`, `archive`,
      and `hls`, exposes top-level `retention_days` (`Optional`, `Computed`,
      with `Default != nil`), and assert `kixel_bucket` is not registered by
      `kixelProvider`.
    - Replace `TestOfflineRecordingRuleValidation` and
      `TestOfflineRecordingRuleMissingDestination` (`lines 60-114`) with
      negative config/validation tests proving `kixel_bucket` resource blocks
      and `hls`, `archive`, and `bucket_id` arguments on `kixel_recording_rule`
      are rejected while omitted and explicit `retention_days` validate.
    - Update `TestOfflineRecordingRuleUnsupportedFormatDiagnostics`
      (`lines 116-209`) to cover `format: "hls"`, `format: "future"`, and
      missing format/ID without referencing `bucketId`/`BucketID`, and update
      `recordingRuleModel` fixtures in
      `TestOfflineRecordingRuleForceDestroyBatchesAndDisablesFirst` (`line 229`)
      and `TestOfflineRecordingRuleDeleteRefusalDiagnostics` (`line 280`) to
      flat `RetentionDays`.
    - Replace `TestOfflineRecordingRuleManagedToNewBucket` (`lines 304-361`)
      with `TestOfflineRecordingRuleLifecycle` migrated from deleted
      `bucket_resource_test.go`'s `TestOfflineBucketAndRuleLifecycle`: cover
      managed archive create (default `retention_days = 7` and explicit `30`),
      in-place updates (`retention_days`, `transcribe`, `enabled`,
      `force_destroy` preserving `updated_at`), import (`p/r` with
      `ImportStateVerify`), empty second plan, `mock.checkBodies` asserting flat
      `archive` payloads with no `bucketId`, and destroy.
    - Update `TestOfflineRecordingRuleReplacement` (`lines 363-399`) to remove
      `archive = {}` and test unknown `retention_days` (e.g.,
      `retention_days = timestamp() != "" ? 7 : 30`) keeping `updated_at`
      unknown during planning.
  - `internal/provider/validators_fuzz_test.go`: replace `FuzzBucketOrigin`
    (`lines 186-261`) with fuzz coverage (e.g., `FuzzOriginAndWithheldURL`) over
    `normalizeOrigin` and `withheldURL` (`internal/provider/common.go:84-128`,
    used by `kixel_webhook` and `kixel_auth_endpoint`), checking origin
    idempotency, ASCII lowercasing, IDNA punycode, default `:443` stripping on
    `https` (including padded ports like `:0443`), custom/non-HTTPS port
    preservation, IPv6 zone escaping, invalid port rejection, and `withheldURL`
    preserving configured full URLs across equivalent origins while surfacing
    origin, path, query, or fragment drift.
  - `internal/provider/lifecycle_sim_test.go`: remove `simS3Secret`,
    `simBucket`, `"kixel_bucket"` in `simTypes`, `simBucket` in `rotates()`,
    `simBuckets`, `failRotation(simBucket)`, bucket `respell`, bucket fields,
    and write-only checks; render flat `retention_days` on `simRule` (omitting
    when `0` to test default `7`), remove HLS toggling in `update`, drift
    managed rule `RetentionDays` (e.g., `new(int64(90))`, always distinct from
    configured `{0 (default 7), 1, 30}`), `Transcribe`, or `Enabled` in `drift`
    without referencing `BucketID`, and assert `rule.Prefix, rule.Format,
    rule.RetentionDays, rule.Transcribe, rule.Enabled` against `"archive"` in
    `checkServer` without referencing `rule.BucketID`.
  - `internal/provider/eval_hcl_test.go`: rewrite `evalCases` (`topology` with
    a managed archive rule `retention_days = 90` and no bucket/S3 variables;
    `rotation` rotating webhook and auth endpoint secrets only), `evalTopology`,
    `checkEvalTopology` (asserting `rule.Format == "archive"` and
    `rule.RetentionDays == 90` without referencing `m.buckets` or
    `rule.BucketID`), `evalCLI` (drop `TF_VAR_s3_access_key_id` /
    `TF_VAR_s3_secret_access_key` and the unused credential parameter), and
    `TestEvalPrompt` (`line 559`: replace `"docs/resources/bucket.md"` with
    `"docs/resources/recording_rule.md"`).
  - `internal/provider/examples_test.go`: remove the unused bucket/HLS variable
    injection loop (`lines 84-90`).
  - `internal/provider/resources_test.go`: update `TestAccRecordingRule`
    (`lines 320-362`) to use flat `retention_days` (`7` → `1`), dropping
    `archive.retention_days` and `hls.bucket_id` assertions while keeping
    `ImportStateVerify: true`.
  - `internal/llmsgen/main_test.go`: remove `"bucket"` (`line 35`) and the
    `secret_access_key` and `hls.bucket_id` assertions (`lines 63-64`),
    replacing them with retained attribute checks (e.g., `retention_days` on
    `kixel_recording_rule`).
- **Workflows, examples, templates, docs, and `VISION.md`:**
  - `.github/workflows/test.yml`: delete the 7 unset `KIXEL_ACC_BUCKET_*` env
    vars and comment (`lines 81-88`, verified 0/7 exist in the `acceptance`
    environment) and update the concurrent-projects comment (`lines 68-69`)
    from `14` to `12` projects (6 project-creating acceptance tests × 2 CLI
    legs), keeping the `moq-dev/moq.pro#8020` note about a planned per-org cap.
  - `examples/resources/kixel_recording_rule/resource.tf`: replace the
    `archive = { ... }` / `kixel_bucket` / `hls` snippets with managed-only
    archive examples showing default retention and explicit
    `retention_days = 30`.
  - `templates/index.md.tmpl`: remove `"customer buckets, "` (`lines 4, 9`),
    `` `kixel_bucket`, `` (`line 36`), the bucket-credentials sentences under
    `Imports and withheld values` (`line 38`), and the `### Bucket credentials`
    section (`lines 64-68`).
  - `README.md`: delete the `kixel_bucket` table row (`line 36`), update
    `kixel_recording_rule`'s description (`line 37`) to managed archive
    recording rules, and delete the `TestAccBucket` paragraph (`line 95`).
  - `VISION.md`: remove `"BYOB buckets, "` from the North Star bullet
    (`line 9`), keeping `line 5`'s external-buckets phrasing ("beside your
    buckets, DNS, and secrets").
  - Run `just docs` to format `examples/` and regenerate `docs/` and `llms.txt`.

Verification:

- `just ci` passes locally with clean regenerated `internal/client/*_gen.go`,
  `docs/`, `llms.txt`, and `examples/` (zero drift), green `-race` tests on
  both Terraform and OpenTofu, `golangci-lint`, binary dep-boundary check, and
  dual-CLI `validate-examples`.
- `just fuzz` passes all fuzz targets (including the new
  `normalizeOrigin`/`withheldURL` fuzzer) and `TestLifecycleSimulation` passes
  covering every remaining managed resource.
- No references to `BucketID`, `kixel_bucket`, or `KIXEL_ACC_BUCKET_` remain
  outside `api/openapi.json`, `internal/client/*_gen.go`, and
  `openapi_coverage_test.go`'s temporary retiring-route entries in
  `nonGoalRoutes`.
- After merge to `main`, confirm
  `gh run list --branch main --workflow Tests --limit 1` succeeds across
  `build`, `Acceptance: terraform`, and `Acceptance: tofu` against staging
  `https://api.kixel.wtf/v1` (verifying both `TestAccBucket` removal and
  staging's `moq-dev/moq.pro#7984` fix across all 6 live project suites;
  `TestAccOrgBillingSettings` intentionally skips without
  `KIXEL_ACC_ORG_BILLING=1`).

## Closes

- [#77](https://github.com/kixel-ai/terraform-provider-kixel/issues/77)
- [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59)

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest so `v0.1.0` ships without retiring BYOB/HLS surfaces and with green `Tests` on `main`
