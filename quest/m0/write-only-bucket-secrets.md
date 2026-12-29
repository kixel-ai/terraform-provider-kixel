# [S] Move bucket credentials to WriteOnly and fix auth endpoint Update retry

## Goal

Keep S3 bucket credentials completely out of Terraform plan and state files by
converting `kixel_bucket.access_key_id` and `kixel_bucket.secret_access_key`
to Protocol 6 `WriteOnly` attributes with a `credentials_version` trigger
before `v0.1.0`, and fix `kixel_auth_endpoint.Update` so retrying a recreating
`PUT /auth/endpoint` cannot silently lose its one-time signing secret.

## Plan

Decided 2026-12-28 (`quest-plan`, maintainer):

- ✅ Convert `kixel_bucket.access_key_id` and `kixel_bucket.secret_access_key`
  to Protocol 6 `WriteOnly: true` attributes paired with an optional
  `credentials_version` string trigger (requires Terraform >= 1.11 / OpenTofu
  >= 1.11, matching CI's 1.17 / 1.13 matrix), and keep `kixel_webhook.url` and
  `kixel_auth_endpoint.url` as normal `Sensitive: true` strings. (Rejected:
  also making webhook/auth `url` write-only with a `url_version` trigger on
  every endpoint, or keeping `kixel_bucket` credentials state-backed in
  `terraform.tfstate`.)
- ✅ Fix `kixel_auth_endpoint.Update` immediately against today's `/v1`
  upsert `PUT /auth/endpoint` by sending an `Idempotency-Key` instead of
  `Safe: true`, while tracking upstream `/v1` improvements
  ([moq-dev/moq.pro#7938](https://github.com/moq-dev/moq.pro/issues/7938) for
  `PATCH /auth/endpoint` and
  [moq-dev/moq.pro#7939](https://github.com/moq-dev/moq.pro/issues/7939) for
  `urlSha256`/`credentialsSha256` digests) independently without gating
  `v0.1.0`.

Implementation:

- **`kixel_bucket` write-only credentials (`internal/provider/bucket_resource.go`):**
  - Mark `access_key_id` and `secret_access_key` as `Required: true`,
    `WriteOnly: true`, `Sensitive: true` (never stored in plan or state;
    supports `ephemeral` secret sources directly and yields zero-diff
    `terraform import`).
  - Add `credentials_version` (`schema.StringAttribute`, `Optional: true`) using
    the same rotation-trigger semantics as `secret_rotation_version`
    (`internal/provider/secret_rotation.go`): setting it at creation records
    the initial version; setting or changing it on an existing bucket triggers
    `PUT /buckets/{id}/credentials`; removing it does not rotate.
  - Read `access_key_id` and `secret_access_key` from `req.Config` (not
    `req.Plan`, where write-only values are always null) in `Create` and in
    `Update` when `credentials_version` changes; keep partial-state persistence
    when a `PATCH` succeeds and a subsequent `PUT /credentials` fails so the
    failed rotation leaves the prior `credentials_version` in state for retry.
  - Keep `credentials_updated_at` computed with a plan modifier that preserves
    state unless `credentials_version` is changing or unknown (mirroring
    `useStateUnlessRotating` in `internal/provider/secret_rotation.go`).
  - Update `examples/resources/kixel_bucket/resource.tf`,
    `examples/resources/kixel_recording_rule/resource.tf`,
    `templates/index.md.tmpl` (noting the Terraform >= 1.11 / OpenTofu >= 1.11
    requirement for write-only bucket credentials and `credentials_version`
    rotation), and regenerate `docs/` with `just docs`.
- **`kixel_auth_endpoint` `Update` idempotent retry (`internal/provider/access_resources.go`):**
  - Replace `Safe: true` with `IdempotencyKey: client.NewIdempotencyKey()` on
    the `PUT /auth/endpoint` call in `authEndpointResource.Update` so a
    mid-body drop on a recreating `PUT` replays with the same `Idempotency-Key`
    and recovers the one-time signing secret instead of silently dropping it.
- **Tests (`internal/provider/`):**
  - Update bucket unit/offline lifecycle tests (`buckets_recordings_usage_test.go`)
    to cover `WriteOnly` create, non-credential `PATCH` without `PUT`,
    `credentials_version` rotation, partial `PATCH` + failed `PUT` leaving old
    `credentials_version` in state, and zero-diff `import`.
  - Add a unit test in `secret_rotation_test.go` proving a mid-body EOF retry
    on a recreating `PUT /auth/endpoint` in `Update` reuses `Idempotency-Key`
    and recovers the recreated secret.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and
write-only bucket tests verify zero credentials stored in state and clean
`credentials_version` rotation.

## Related

- [Simplify kixel_recording_rule schema to archive and hls blocks](/quest/m0/simplify-recording-rule-schema.md) - parallel pre-`v0.1.0` schema cleanup
- [Prune policy and enum validators to drift traps only](/quest/m0/prune-policy-validators.md) - parallel pre-`v0.1.0` validator cleanup
- [Polish Registry docs and validate examples for v0.1.0](/quest/m0/registry-docs-and-examples.md) - validates final `v0.1.0` examples and docs after schema cleanups land
