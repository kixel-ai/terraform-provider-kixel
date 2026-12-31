# [S] Publish v0.1.0 to the Terraform and OpenTofu registries

## Goal

Cut and verify the first public `v0.1.0` release of `kixel-ai/kixel` on both
the Terraform Registry and the OpenTofu Registry, dogfooded end-to-end against
live staging on Terraform and OpenTofu, and update repository docs and agent
rules to reflect the published 0.x lifecycle.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer), refined 2026-12-29
(`quest-plan`, delegated maintainer follow-up), updated 2026-12-30
(`quest-plan`, maintainer), and updated 2026-12-31 (`quest-plan`, maintainer):

- ✅ Track staging (`https://doc.kixel.wtf/api.json`) on `main` while
  pre-`v0.1.0` (in
  [align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md))
  and restore production contract tracking (`https://doc.kixel.ai/api.json`
  plus the staging compatibility leg in `.github/workflows/openapi-drift.yml`)
  here once production deploys `#8003` (and `#8035` if
  [auth-endpoint-post-patch.md](/quest/m1/auth-endpoint-post-patch.md) has
  landed). (Rejected: staying blocked on production while staging acceptance
  fails on `main`.)

- ✅ Ship `v0.1.0` from `main` once the `m0` core surface (`kixel_project`,
  `kixel_public_access`, `kixel_session_limits`, `kixel_auth_endpoint`,
  `kixel_signing_key`, `kixel_recording_rule`, `kixel_webhook`,
  `data.kixel_project`; `kixel_sync_target` removed via
  [#38](https://github.com/kixel-ai/terraform-provider-kixel/issues/38)) is aligned
  with the frozen signing-key contract
  ([align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md))
  and gated CI/release checks
  ([#74](https://github.com/kixel-ai/terraform-provider-kixel/pull/74)),
  including any decoupled `m1` resources already landed on `main` at tag time
  (rather than holding `v0.1.0` for `m1` or holding `m1` merges behind the
  tag). (Rejected: holding first publish for `m1` waits, or tagging `v0.1.0`
  before the upstream `/v1` pre-publish cut.)
- ✅ Gate `v0.1.0` on
  [#74](https://github.com/kixel-ai/terraform-provider-kixel/pull/74),
  [#86](https://github.com/kixel-ai/terraform-provider-kixel/pull/86), and
  [align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md)
  so the first public release ships through a mechanically gated `release.yml`
  with complete live project-scoped acceptance coverage on the frozen `/v1`
  contract. Run decoupled `m1` topology quests in parallel. (Rejected: publishing
  `v0.1.0` through an ungated release workflow or serializing ready `m1` resources
  behind the first release.)

Implementation (runs once `v0.1.0` is tagged and published):

- **Registry install & staging dogfood check:**
  - Verify `gh release view v0.1.0` contains all OS/arch zips from
    `.goreleaser.yml`, `_manifest.json`, `_SHA256SUMS`, and `_SHA256SUMS.sig`.
  - In a throwaway directory (`.tmp/smoke-v0-1-0`, removed before commit) with
    no `dev_overrides`, run `terraform init` and `tofu init` against
    `kixel-ai/kixel` `version = "~> 0.1.0"` to confirm both registries resolve
    `0.1.0`.
  - Apply `examples/quickstart/main.tf` against `https://api.kixel.wtf/v1`,
    confirm a follow-up `plan` reports zero diff, and destroy cleanly.
- **Post-publish repository updates (`justfile`, `.github/workflows/openapi-drift.yml`, `api/openapi.json`, `README.md`, `AGENTS.md`):**
  - Restore `justfile` `sync-spec` default URL to
    `https://doc.kixel.ai/api.json`, restore `.github/workflows/openapi-drift.yml`'s
    dual `prod` + `staging` matrix (with `KIXEL_SKIP_OPENAPI_COVERAGE=1` on the
    `staging` leg), and run `just sync-spec` against
    `https://doc.kixel.ai/api.json` (reconciling any staging-only non-goal
    routes in `internal/provider/openapi_coverage_test.go` if production lags
    on non-goal routes).
  - Remove the "Not yet published to the registries" note from `README.md`
    (the `version = "~> 0.1.0"` example constraints and regenerated `docs/`
    landed in PR #58).
  - Update `AGENTS.md`'s pre-1.0 rule to reflect the published `0.x` lifecycle:
    keep `0.1.x` patch releases backwards-compatible and reserve breaking
    schema changes for `0.x` minor bumps until `1.0`, while still forbidding
    legacy compatibility shims.
  - File a lightweight follow-up GitHub issue to link the published provider
    from `doc.kixel.ai` and track real-world dogfooding feedback for future
    resources.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and both
`terraform init` and `tofu init` resolve `kixel-ai/kixel` `0.1.0` cleanly from
the public registries with `version = "~> 0.1.0"`.

## Required

- [Align kixel_signing_key with pre-freeze /v1 custody, scope, jwk, and enabled contracts](/quest/m0/align-signing-keys-pre-freeze.md) - migrates `kixel_signing_key` onto the single-stage frozen `/v1` contract (`moq-dev/moq.pro#8003`)

## Waiting

- moq-dev/moq.pro: [moq-dev/moq.pro#7984](https://github.com/moq-dev/moq.pro/pull/7984) (merged, deployed to staging `api.kixel.wtf`, and cut for `live-v2` in [moq-dev/moq.pro#8039](https://github.com/moq-dev/moq.pro/pull/8039); fixes [#7970](https://github.com/moq-dev/moq.pro/issues/7970) Postgres-canonical microsecond timestamps and `jsonb` `publicKey` order on `POST` responses), the single-stage `/v1` signing-key contract hardening (`quest/m2/signing-key-contract-hardening.md` / [moq-dev/moq.pro#8003](https://github.com/moq-dev/moq.pro/pull/8003), merged and deployed to staging `api.kixel.wtf`), and atomic auth-endpoint `POST`/`PATCH` ([moq-dev/moq.pro#8035](https://github.com/moq-dev/moq.pro/pull/8035), merged before `#8003` and deployed to staging `api.kixel.wtf`, required before tagging if `auth-endpoint-post-patch.md` lands ahead of `v0.1.0`) must be deployed to `api.kixel.ai` (production) so `v0.1.0` ships on the frozen `/v1` contract and `Tests` on `main` passes both `Acceptance: terraform` and `Acceptance: tofu`. Note: [moq-dev/moq.pro#8046](https://github.com/moq-dev/moq.pro/pull/8046) settled `pipelines-spike.md` by keeping `/v1/projects/{pid}/recording/rules` unchanged (closing [#78](https://github.com/kixel-ai/terraform-provider-kixel/issues/78)), and [moq-dev/moq.pro#8031](https://github.com/moq-dev/moq.pro/pull/8031) retired BYOB buckets (making the bucket half of [moq-dev/moq.pro#8020](https://github.com/moq-dev/moq.pro/issues/8020) moot). Verify: (1) `curl -sf https://doc.kixel.ai/api.json | jq -e '(.components.schemas.KeyInput.required | index("custody") != null) and (.components.schemas.SigningKey.properties | has("enabled") and (has("revokedAt") | not)) and (.components.schemas.ImportInput.properties | has("jwk") and (has("publicKey") | not)) and (.paths["/v1/projects/{pid}/auth/endpoint"] | has("post") and has("patch"))'` exits 0; (2) verify `#7984`, `#8003`, and `#8035` are deployed to production `https://api.kixel.ai/v1`—confirming `moq-dev/moq.pro`'s production `live-v2` deploy includes those merge commits (or verifying live against `https://api.kixel.ai/v1`: a `POST /v1/projects` + `GET /v1/projects/{pid}` returns identical `createdAt`, AND a `POST /v1/projects/{pid}/keys` with `custody: "api"` returns `enabled` without `revokedAt` while omitting `custody` fails with `400`); and (3) `gh run list --branch main --workflow Tests --limit 1 --json conclusion --jq '.[0].conclusion'` prints `success`.
- Maintainer (action): once all required quests and upstream `/v1` pre-freeze waits have cleared and the `Tests` workflow on `main` is green across `build`, `Acceptance: terraform`, and `Acceptance: tofu`, confirm the `release` GitHub environment holds an **RSA** `GPG_PRIVATE_KEY` (not ECC/ed25519, which the Terraform Registry rejects) and `PASSPHRASE`, register the RSA public key on both the Terraform Registry and OpenTofu Registry *before* tagging, then push an annotated `v0.1.0` tag on `main` to trigger `.github/workflows/release.yml` and wire the Terraform Registry webhook / OpenTofu provider entry. Verify: `gh release view v0.1.0` lists the signed checksums and both registries resolve `kixel-ai/kixel` `0.1.0`.

## Related

- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - additive wire migration once `moq-dev/moq.pro#7938` deploys
- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - zero-dashboard app and CI token provisioning
