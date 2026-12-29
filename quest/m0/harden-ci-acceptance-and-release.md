# [M] Harden CI, live acceptance coverage, drift checks, and release gates

## Goal

Eliminate live acceptance blind spots, ungated public releases, prod-only
OpenAPI drift checks, and artificial compute caps before `v0.1.0` ships:

1. Add live staging acceptance coverage for `kixel_bucket`,
   `kixel_recording_rule.hls` (including archive<->HLS migration and
   `force_destroy = true`), and `kixel_auth_endpoint` secret rotation, and make
   `README.md` accurately describe how bucket acceptance tests work.
2. Mechanically gate `.github/workflows/release.yml` on full offline `just ci`,
   `goreleaser release --snapshot --clean --skip=sign`, and green `Tests`
   (including live acceptance) on the tagged `main` commit before signing and
   publishing.
3. Upgrade `.github/workflows/openapi-drift.yml` to check production
   (`https://doc.kixel.ai/api.json`) for drift + compatibility and staging
   (`https://doc.kixel.wtf/api.json`) for forward compatibility (`just check`
   against the synced spec without failing on expected prod-vs-staging spec
   diffs) so breaking `/v1` changes surface before deploy.
4. Remove hardcoded `GOMAXPROCS=4` throttling in `justfile`, and parallelize
   Terraform/OpenTofu acceptance legs in `.github/workflows/test.yml` (after
   isolating sweep prefixes or moving the sweep to one post-matrix cleanup job,
   reworking the concurrency group, and confirming staging org project quota)
   plus `TestAccProjectAccess` in `internal/provider/resources_test.go`.

Non-goals: running staging acceptance on untrusted PRs (PRs stay read-only and
offline per repository rules), or introducing paid S3 test infrastructure.

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Land this quest in `m0` and require it before
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) so `v0.1.0` is never tagged
  through an ungated `release.yml` or without live acceptance coverage on every
  project-scoped shipped resource (org-mutating resources use opt-in live tests
  so `Tests` on `main` does not mutate shared org settings). (Rejected:
  publishing `v0.1.0` with manual release checks and zero live `kixel_bucket` /
  HLS / auth-rotation acceptance.)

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
  - Update `README.md`'s acceptance note (`README.md:87`) so its description of
    bucket acceptance tests matches what `TestAccBucket` actually executes.
- **Mechanically gate `.github/workflows/release.yml`:**
  - Add a `verify` job before `goreleaser` that runs full `just ci`, runs
    `goreleaser release --snapshot --clean --skip=sign` (avoiding any GPG key
    requirement outside the protected `release` environment) to validate all
    target OS/arch archives, `terraform-registry-manifest.json`, and checksums,
    and checks via `gh api` that the `Tests` workflow succeeded on the tagged
    commit SHA on `main` (fail closed if `Tests` is missing, queued, or failed).
  - Keep the `goreleaser` job dependent on `needs: verify` so no `v*` tag can
    publish unverified binaries to the Terraform or OpenTofu registries.
- **Upgrade `.github/workflows/openapi-drift.yml`:**
  - Matrix over `prod` (`https://doc.kixel.ai/api.json`) and `staging`
    (`https://doc.kixel.wtf/api.json`), installing the Go + Terraform +
    OpenTofu toolchain (or `nix develop`), running `KIXEL_OPENAPI_URL=... just
    sync-spec`, and running `just check` against the synced spec on both legs.
  - Keep the `git status` spec/generated-file drift failure **strictly on the
    `prod` leg** (since `api/openapi.json` tracks production while staging
    routinely carries additive changes ahead of prod); treat the `staging` leg
    as a forward-compatibility check (`sync-spec` + `just check`) so harmless
    staging-ahead-of-prod diffs never fire false `alert.yml` alerts.
- **Remove artificial compute throttling (`justfile`, `.github/workflows/test.yml`, `internal/provider/resources_test.go`):**
  - Delete `export GOMAXPROCS := env("GOMAXPROCS", "4")` from `justfile`
    (`quest gate` already manages shared-host concurrency).
  - Before parallelizing the Terraform and OpenTofu acceptance legs, eliminate
    cross-leg sweep collisions and concurrency serialization: move the `if:
    always()` `kixel_project` sweep out of the matrix legs into one
    post-matrix cleanup job (or give each leg an isolated `tfacc-<cli>-`
    prefix), move `concurrency: { group: acceptance, queue: max }` to scope
    across workflow runs rather than serializing sibling matrix jobs, and check
    the staging `KIXEL_WTF_TOKEN` org's concurrent project limit on
    `moq-dev/moq.pro`. If staging quota accommodates concurrent legs plus
    parallel `TestAccProjectAccess`, drop `max-parallel: 1` from
    `.github/workflows/test.yml` and switch `TestAccProjectAccess` to
    `resource.ParallelTest`. If staging quota is too small, keep serial
    execution, file an upstream issue on `moq-dev/moq.pro` to raise the staging
    test-org cap, and document the measured ceiling beside the limit.

Verification: `just ci` passes with zero drift; `goreleaser release --snapshot
--clean --skip=sign` succeeds locally; workflow YAML is valid; and live staging
`just acc` passes `TestAccBucket`, `TestAccRecordingRule`, and
`TestAccProjectAccess` (including auth rotation) once upstream `#7970` deploys.

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest
- [Add fuzz, property, lifecycle simulation, and applied-example proofs](/quest/m0/fuzz-and-lifecycle-proofs.md) - offline counterpart to live staging acceptance
