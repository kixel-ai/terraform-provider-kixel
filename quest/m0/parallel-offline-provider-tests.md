# [S] Parallelize offline provider tests and fail loud without Terraform

## Goal

Cut `internal/provider` test wall time from ~15–20s (after Terraform is on
`PATH`, down from 106–144s before) to ~2–4s by running all 13 offline
Terraform CLI test suites in parallel, failing fast in `TestMain` when
Terraform is missing instead of silently downloading it per test, splitting the
shared `buckets_recordings_usage_test.go` conflict hotspot, and eliminating
unnecessary unit-test sleeps and 16 MiB allocations.

## Plan

Decided 2026-12-28 (`quest-plan`, audited from CI run `52421253779` and
`internal/provider/*_test.go` + `internal/client/client_test.go`):

- ✅ Parallelize all 13 offline `resource.Test` / `resource.UnitTest` cases via
  a shared `unitParallelTest(t, tc)` helper (`t.Parallel()` +
  `resource.UnitTest`) while keeping `TestValidateProviderConfig` (`t.Setenv`)
  non-parallel (Go runs non-parallel tests to completion before resuming
  `t.Parallel()` tests, and `kixelProvider` in `internal/provider/provider.go`
  holds only an immutable `version string` with fresh `proto6server.Server`
  instances per factory call). (Rejected: leaving offline CLI tests serial or
  removing `t.Setenv` coverage from `TestValidateProviderConfig`.)
- ✅ Fail loud in `TestMain` when `TF_ACC_TERRAFORM_PATH` and
  `TF_ACC_TERRAFORM_VERSION` are unset and `terraform` is missing from `PATH`,
  rather than silently falling back to `hc-install` downloading Terraform 13
  times into `/tmp` (aligned with fail-loud engineering rules; requires
  `/quest/m0/fast-ci-and-local-checks.md` so CI `build` and `just check` supply
  `terraform` explicitly). (Rejected: silently auto-downloading Terraform in
  `TestMain`.)
- ✅ Split `internal/provider/buckets_recordings_usage_test.go` (711 LOC) into
  `bucket_resource_test.go` and `recording_rule_resource_test.go` (dropping the
  retired `usage` suffix) so parallel `m0` schema/validator PRs stop colliding
  on one shared test file.

Implementation:

- **Fail-loud `TestMain` Terraform check (`internal/provider/provider_test.go`):**
  - Before calling `resource.TestMain(m)` (skipping when `-sweep` is passed or
    when `TF_ACC_TERRAFORM_PATH` / `TF_ACC_TERRAFORM_VERSION` is set), check
    `exec.LookPath("terraform")` and fail loudly with a clear diagnostic
    instructing callers to run via `just check` / `just ci` / `nix develop` or
    set `TF_ACC_TERRAFORM_PATH`.
  - Add a small `unitParallelTest(t *testing.T, tc resource.TestCase)` helper
    that calls `t.Helper()`, `t.Parallel()`, and `resource.UnitTest(t, tc)`.
- **Parallelize all 13 offline Terraform CLI tests (`internal/provider/*_test.go`):**
  - Convert all offline `resource.Test(..., IsUnitTest: true)` and
    `resource.UnitTest` calls in `mock_test.go` (`TestMockV1Resources`,
    `TestMockV1RefreshFailures`, both `TestMockV1DeleteDiagnostics` subtests),
    `keys_webhooks_test.go` (`TestKeysWebhooksProviderCRUD`, both
    `TestKeysWebhooksPostImport` subtests), `secret_rotation_test.go` (both
    `TestSecretRotation` subtests, `TestAuthEndpointRecreatedDuringUpdate`),
    and the split bucket/recording-rule test files
    (`TestOfflineBucketAndRuleLifecycle`,
    `TestOfflineRecordingRuleManagedToNewBucket`) to `unitParallelTest`,
    ensuring parent tests with parallel subtests call `t.Parallel()` safely.
  - Keep `TestValidateProviderConfig` (`config_test.go`) non-parallel so its
    `t.Setenv` subtests finish before parallel tests resume.
  - Replace `TestWebhookInvalidConfiguration` (`keys_webhooks_test.go`) with a
    direct `server.ValidateResourceConfig` call (matching
    `TestOfflineRecordingRuleValidation`) so static validation tests take
    `0.00s` with zero Terraform CLI subprocesses.
- **Split shared test hotspot (`internal/provider/buckets_recordings_usage_test.go`):**
  - Split into `internal/provider/bucket_resource_test.go` and
    `internal/provider/recording_rule_resource_test.go` (keeping any shared
    helpers like `nullResourcePlan`, `nullResourceState`, `resourceSchema` in
    `provider_test.go` or a small shared test helper), and remove
    `buckets_recordings_usage_test.go`.
- **Eliminate minor unit-test sleep and 16 MiB allocation:**
  - In `internal/provider/keys_webhooks_test.go` (`TestKeysWebhooksHTTPFailures`),
    disable real retry sleep (e.g., via a test option or small helper instead of
    waiting on the 200ms production `baseWait` backoff, which currently adds
    `0.16s`).
  - In `internal/client/client.go` and `internal/client/client_test.go`
    (`TestOversizedResponseRejected`), store `maxResponseBytes` as a field on
    `Client` initialized to `16 << 20` and override it to a small value (e.g.
    `1024`) in `TestOversizedResponseRejected` so the test runs in `<1ms` and
    `<4 KiB` instead of allocating and streaming a 16 MiB string under `-race`
    (`0.42s`–`0.50s` and ~32–48 MiB transient allocation).

Verification: `just ci` passes with `-race`, `go test -race -v ./internal/provider/...`
shows all offline CLI tests executing concurrently (`=== PAUSE` / `=== CONT`),
`TestOversizedResponseRejected` and `TestKeysWebhooksHTTPFailures` pass in
`<0.01s`, and running `env PATH=/usr/bin:/bin go test ./internal/provider/`
fails immediately in `TestMain` without downloading Terraform.

## Required

- [Eliminate redundant CI/local check work and bound agent concurrency](/quest/m0/fast-ci-and-local-checks.md) - installs Terraform in CI `build` and `just check` before `TestMain` fails loud on missing `terraform`

## Related

- [Move bucket credentials to WriteOnly and fix auth endpoint Update retry](/quest/m0/write-only-bucket-secrets.md) - benefits from splitting `buckets_recordings_usage_test.go` into `bucket_resource_test.go`
- [Simplify kixel_recording_rule schema to archive and hls blocks](/quest/m0/simplify-recording-rule-schema.md) - benefits from splitting `buckets_recordings_usage_test.go` into `recording_rule_resource_test.go`
- [Prune policy and enum validators to drift traps only](/quest/m0/prune-policy-validators.md) - touches validator tests across `internal/provider/`
- [Anchor internal/client and mock tests to the /v1 OpenAPI 3.1 spec](/quest/m1/openapi-contract-alignment.md) - consolidates the offline mock handlers post-`v0.1.0`
