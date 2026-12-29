# [S] Fix recording-rule format/plan bugs, rotation acceptance, and README drift

## Goal

Fix three pre-`v0.1.0` recording-rule bugs introduced in PRs #52, #62, and #63
(decode wire `format` and fail loud on unsupported destinations, stop stamping
stale `updated_at` onto planned replacements, and report disabled-rule state on
all `force_destroy` drain failures), add live staging secret-rotation coverage
to `TestAccWebhook`, and bring `README.md` into sync with the consolidated
CI/local check setup (closing #56).

Non-goals: expanding the `v0.1.0` HCL schema (no `archive.bucket_id`, `name`, or
`description`), normalizing `created_at` or `public_jwk` client-side in the
provider (fixed upstream in
[moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970)), or
consolidating offline `httptest.NewServer` mocks (owned by
[openapi-contract-alignment.md](/quest/m1/openapi-contract-alignment.md)).

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Fix `POST` vs `GET` timestamp truncation and `publicKey` JSONB key-order
  drift upstream in
  [moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) and wait
  for the staging deploy before tagging `v0.1.0`, keeping
  `terraform-provider-kixel` faithful to raw server strings. (Rejected:
  normalizing `public_jwk` and RFC 3339 timestamps inside the provider.)
- ✅ Bundle the recording-rule fixes, live secret-rotation acceptance test, and
  #56 `README.md` cleanup into one `[S]` `m0` quest gating `publish-v0-1-0.md`.
  (Rejected: splitting into two `[S]` quests, or deferring rotation acceptance
  and #56 to `m1`.)

Implementation:

- **Decode `RecordingRule.Format` and fail loud on unsupported destinations
  (`internal/client/types.go`, `internal/provider/recording_rule_resource.go`,
  `internal/provider/recording_rule_resource_test.go`):**
  - Restore `Format string` (`json:"format"`) on `client.RecordingRule` (dropped
    in PR #52). Upstream triage in
    [moq-dev/moq.pro#7940](https://github.com/moq-dev/moq.pro/issues/7940)
    confirmed `format` remains independent of `bucketId` because
    `quest/m2/byob-archive-spike.md` allows `format: "archive"` with a BYOB
    bucket.
  - Update `ruleState` to accept `*diag.Diagnostics` (or return `diag.Diagnostics`)
    and switch explicitly on `rule.Format`:
    - `"archive"` with `rule.BucketID == nil` populates `m.Archive` and clears
      `m.HLS`.
    - `"hls"` with `rule.BucketID != nil` populates `m.HLS` and clears
      `m.Archive`.
    - Any other combination (`"archive"` with a non-null `bucketId`, `"hls"`
      with `bucketId == nil`, empty `format`, or an unknown future format) adds
      an error diagnostic naming the unsupported format/bucket combination and
      returns without writing corrupt state in `Create`, `Read`, and `Update`.
  - Guard `recordingRuleModel.destination()` defensively when both `m.Archive`
    and `m.HLS` are nil instead of dereferencing `m.Archive.RetentionDays`.
  - Add offline unit/protocol tests proving `format: "archive"` + non-null
    `bucketId`, `format: "hls"` + `bucketId: null`, and an unknown format fail
    loud with a clear diagnostic.
- **Prevent stale `updated_at` on planned replacements
  (`internal/provider/recording_rule_resource.go`,
  `internal/provider/recording_rule_resource_test.go`):**
  - In `recordingRuleResource.ModifyPlan`, require
    `planPrefix.Equal(statePrefix) && planProject.Equal(stateProject)` before
    setting `updated_at` from prior state (matching `bucketResource.ModifyPlan`),
    so changing or leaving unknown `prefix` or `project_id` keeps `updated_at`
    unknown on replacement.
  - Assert `plancheck.ExpectUnknownValue(addr, tfjsonpath.New("updated_at"))` on
    replacement in `TestOfflineRecordingRuleReplacement`.
- **Report disabled-rule side effect on all `force_destroy` drain failures
  (`internal/provider/recording_rule_resource.go`,
  `internal/provider/recording_rule_resource_test.go`):**
  - In `recordingRuleResource.Delete` (`force_destroy = true`), once
    `PATCH enabled=false` succeeds, every failure during
    `DELETE /recordings?rule=...` (not only `403 forbidden`, including
    `invalid_state`, `5xx`, `402`, or zero-progress `deleted.Pending == 0`) must
    tell the user that the rule was already disabled before recording deletion
    failed, while keeping the `write:recording` + `write:recordings` grant hint
    for `403` and preserving `API error: %s`.
  - Add a non-`403` drain-failure case to
    `TestOfflineRecordingRuleDeleteRefusalDiagnostics`.
- **Add live staging secret-rotation acceptance coverage
  (`internal/provider/resources_test.go`):**
  - Extend `TestAccWebhook` with an in-place secret-rotation step (setting
    `secret_rotation_version` to `"v1"` then rotating to `"v2"` with a positive
    `secret_rotation_overlap_seconds`, checking that `secret` rotates and
    `previous_secret_expires_at` is set and produces an empty follow-up plan) so
    live staging exercises `POST /v1/projects/{pid}/webhooks/{id}/rotate` and
    catches `previousSecretExpiresAt` drift once
    [moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) is
    deployed.
- **Update `README.md` for consolidated CI/local checks (`README.md`):**
  - Under `## Development`, include `just check` alongside `just ci` for both
    the Terraform prerequisite and automatic Nix shell selection when Go or
    Terraform is missing from `PATH`.
  - Document `just validate-examples` in the command list and note that `just ci`
    validates examples too.

Verification: `just ci` passes offline with race tests, lint, regenerated `docs/`
and `examples/` drift checks, and `tools/validate-examples.sh`. Offline tests
cover unsupported `RecordingRule.Format`/bucket combinations, unknown
`updated_at` during recording-rule replacement, and non-`403` `force_destroy`
drain errors. Live staging acceptance (`Tests` on `main` across Terraform and
OpenTofu) verifies `TestAccProject`, `TestAccSigningKey`, and the new
`TestAccWebhook` rotation step once
[moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) is
deployed to `api.kixel.wtf`.

## Closes

- [Update development and quest instructions for the consolidated CI checks](https://github.com/kixel-ai/terraform-provider-kixel/issues/56)

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest and green staging acceptance on `main`
- [Anchor internal/client and mock tests to the /v1 OpenAPI 3.1 spec](/quest/m1/openapi-contract-alignment.md) - post-`v0.1.0` mock consolidation and OpenAPI validation
- [moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) - upstream Postgres-canonical timestamp and `publicKey` fix unblocking green staging acceptance
- [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59) - `main` `Tests` failure alert caused by upstream timestamp/JWK drift
- [#61](https://github.com/kixel-ai/terraform-provider-kixel/issues/61) - `main` `Tests` failure alert caused by upstream timestamp/JWK drift
