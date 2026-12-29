# [M] Harden CI, live acceptance coverage, drift checks, and release gates

## Goal

Eliminate live acceptance blind spots, ungated public releases, prod-only
OpenAPI drift checks, and artificial compute caps before `v0.1.0` ships:

1. Add live staging acceptance coverage for `kixel_bucket`,
   `kixel_recording_rule.hls` (including archive<->HLS migration and
   `force_destroy = true`), and `kixel_auth_endpoint` secret rotation, and make
   `README.md` accurately describe how bucket acceptance tests work.
2. Mechanically gate `.github/workflows/release.yml` on full offline `just ci`,
   `goreleaser release --snapshot --clean`, and green `Tests` (including live
   acceptance) on the tagged `main` commit before signing and publishing.
3. Upgrade `.github/workflows/openapi-drift.yml` to check both production
   (`https://doc.kixel.ai/api.json`) and staging
   (`https://doc.kixel.wtf/api.json`) specs and run `just check` against the
   synced spec so breaking `/v1` changes surface before deploy.
4. Remove hardcoded `GOMAXPROCS=4` throttling in `justfile:2`, and parallelize
   Terraform/OpenTofu acceptance legs in `.github/workflows/test.yml` (and
   `TestAccProjectAccess` in `internal/provider/resources_test.go`) where
   staging org project quota permits.

Non-goals: running staging acceptance on untrusted PRs (PRs stay read-only and
offline per repository rules), or introducing paid S3 test infrastructure.

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Land this quest in `m0` and require it before
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) so `v0.1.0` is never tagged
  through an ungated `release.yml` or without live acceptance coverage on every
  shipped resource. (Rejected: publishing `v0.1.0` with manual release checks
  and zero live `kixel_bucket` / HLS / auth-rotation acceptance.)

Implementation:

- **Close live acceptance blind spots (`internal/provider/resources_test.go`, `README.md`):**
  - Add `TestAccBucket`: create `kixel_bucket` using write-only ephemeral
    credentials (confirming how staging `api.kixel.wtf` handles `POST /buckets`
    — if `/v1` validates origin syntax without probing S3, test directly with a
    valid public HTTPS endpoint and dummy credentials; if staging probes S3,
    document the exact contract and wire an ephemeral HTTPS target or staging
    fixture cleanly), verify `ImportStateVerify`, update `prefix`/`readable`,
    rotate credentials via `credentials_version`, attach a
    `kixel_recording_rule` with `hls = { bucket_id = ... }`, switch
    archive<->HLS in place, test `force_destroy = true`, and destroy cleanly.
  - Extend `TestAccProjectAccess` to test `kixel_auth_endpoint` in-place secret
    rotation (`secret_rotation_version` + `secret_rotation_overlap_seconds`,
    asserting rotated secret, `previous_secret_expires_at`, and post-rotation
    `ImportStateVerify` matching `TestAccWebhook`).
  - Update `README.md:88` so its description of bucket acceptance tests matches
    what `TestAccBucket` actually executes.
- **Mechanically gate `.github/workflows/release.yml`:**
  - Add a `verify` job before `goreleaser` that runs full `just ci`, runs
    `goreleaser release --snapshot --clean` to validate all target OS/arch
    archives, `terraform-registry-manifest.json`, and checksums, and checks via
    `gh api` that the `Tests` workflow succeeded on the tagged commit SHA on
    `main` (fail closed if `Tests` is missing, queued, or failed).
  - Keep the `goreleaser` job dependent on `needs: verify` so no `v*` tag can
    publish unverified binaries to the Terraform or OpenTofu registries.
- **Upgrade `.github/workflows/openapi-drift.yml`:**
  - Matrix over `prod` (`https://doc.kixel.ai/api.json`) and `staging`
    (`https://doc.kixel.wtf/api.json`), installing the Go + Terraform +
    OpenTofu toolchain (or `nix develop`), running `KIXEL_OPENAPI_URL=... just
    sync-spec`, checking for spec/generated drift, AND running `just check`
    against the synced spec so incompatibilities fail with concrete compiler/
    test diagnostics instead of only `git status`.
- **Remove artificial compute throttling (`justfile`, `.github/workflows/test.yml`, `internal/provider/resources_test.go`):**
  - Delete `export GOMAXPROCS := env("GOMAXPROCS", "4")` from `justfile:2`
    (`quest gate` already manages shared-host concurrency).
  - Check the staging `KIXEL_WTF_TOKEN` org's concurrent project limit on
    `moq-dev/moq.pro`; if quota accommodates concurrent `terraform` and `tofu`
    acceptance runs plus parallel `TestAccProjectAccess`, drop
    `max-parallel: 1` from `.github/workflows/test.yml:69` and switch
    `TestAccProjectAccess` (`internal/provider/resources_test.go:116`) to
    `resource.ParallelTest`. If staging quota is too small, file an upstream
    issue on `moq-dev/moq.pro` to raise the staging test-org cap and record the
    measured ceiling beside the limit.

Verification: `just ci` passes with zero drift; `goreleaser release --snapshot
--clean` succeeds locally; workflow YAML is valid; and live staging `just acc`
passes `TestAccBucket`, `TestAccRecordingRule`, and `TestAccProjectAccess`
(including auth rotation) once upstream `#7970` deploys.

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest
- [Add fuzz, property, lifecycle simulation, and applied-example proofs](/quest/m0/fuzz-and-lifecycle-proofs.md) - offline counterpart to live staging acceptance
