# [S] Fix recording-rule format/drain bugs, rotation acceptance, and README drift

## Goal

Fix two pre-`v0.1.0` recording-rule bugs introduced in PRs #52 and #63 (decode
wire `format` and fail loud on unsupported destinations, and report
disabled-rule state on every `force_destroy` failure after disabling), add live
staging secret-rotation verification to `TestAccWebhook`, and bring `README.md`
into sync with the consolidated CI/local check setup (closing #56).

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
    - In `Create`, if `POST /recording/rules` returned an unsupported
      format/bucket combination, attempt `DELETE /recording/rules/{id}` when an
      ID was returned (matching `webhookResource.Create`) and name the rule ID
      plus any cleanup failure in the diagnostic so a live rule is not orphaned.
    - In `Read`, include concrete recovery guidance in the error diagnostic
      (switch the rule back outside Terraform, upgrade the provider, or remove
      it from state with `terraform state rm`) so a single out-of-band rule in a
      future format does not leave refresh/plan/destroy with a dead-end error.
  - Guard `recordingRuleModel.destination()` defensively when both `m.Archive`
    and `m.HLS` are nil instead of dereferencing `m.Archive.RetentionDays`.
  - Add offline unit/protocol tests proving `format: "archive"` + non-null
    `bucketId`, `format: "hls"` + `bucketId: null`, and an unknown format fail
    loud with actionable diagnostics (including `Create` cleanup and `Read`
    recovery guidance).
- **Report disabled-rule side effect on all `force_destroy` failures after
  disabling (`internal/provider/recording_rule_resource.go`,
  `internal/provider/recording_rule_resource_test.go`):**
  - In `recordingRuleResource.Delete` (`force_destroy = true`), once
    `PATCH enabled=false` succeeds, every subsequent failure—during
    `DELETE /recordings?rule=...` (not only `403 forbidden`, including
    `invalid_state`, `5xx`, `402`, or zero-progress `deleted.Pending == 0`) AND
    during the final `DELETE /recording/rules/{id}`—must tell the user that the
    rule was already disabled (and recording deletion may already be in
    progress), while keeping the `write:recording` + `write:recordings` grant
    hint for `403` and preserving `API error: %s`.
  - Add offline tests in `TestOfflineRecordingRuleDeleteRefusalDiagnostics`
    covering a non-`403` drain failure and a failure on the final rule `DELETE`
    after disabling.
- **Add live staging secret-rotation acceptance verification
  (`internal/provider/resources_test.go`):**
  - Extend `TestAccWebhook` with an in-place secret-rotation sequence (set
    `secret_rotation_version = "v1"`, rotate to `"v2"` with a positive
    `secret_rotation_overlap_seconds`, verify `secret` changes and
    `previous_secret_expires_at` is set), followed by an `ImportStateVerify`
    step ignoring only `url`, `secret`, `secret_rotation_version`, and
    `secret_rotation_overlap_seconds` so `previous_secret_expires_at` returned
    by `POST /v1/projects/{pid}/webhooks/{id}/rotate` is compared verbatim
    against `GET /v1/projects/{pid}/webhooks/{id}` once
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
cover unsupported `RecordingRule.Format`/bucket combinations (`Create` cleanup
and `Read` recovery guidance) and non-`403` drain plus post-drain rule `DELETE`
errors under `force_destroy`. Live staging acceptance (`Tests` on `main` across
Terraform and OpenTofu) verifies `TestAccProject`, `TestAccSigningKey`, and the
new `TestAccWebhook` rotation + `ImportStateVerify` step once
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
