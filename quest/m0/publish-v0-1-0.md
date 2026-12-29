# [S] Publish v0.1.0 to the Terraform and OpenTofu registries

## Goal

Cut and verify the first public `v0.1.0` release of `kixel-ai/kixel` on both
the Terraform Registry and the OpenTofu Registry, dogfooded end-to-end against
live staging on Terraform and OpenTofu, and update repository docs and agent
rules to reflect the published 0.x lifecycle.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer) and refined 2026-12-29
(`quest-plan`, delegated maintainer follow-up):

- ✅ Ship `v0.1.0` from `main` once the `m0` core surface (`kixel_project`,
  `kixel_public_access`, `kixel_session_limits`, `kixel_auth_endpoint`,
  `kixel_signing_key`, `kixel_bucket`, `kixel_recording_rule`, `kixel_webhook`,
  `data.kixel_project`; `kixel_sync_target` was removed via
  [#38](https://github.com/kixel-ai/terraform-provider-kixel/issues/38)) is
  aligned with the frozen signing-key contract
  ([align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md))
  and gated CI/release checks
  ([harden-ci-acceptance-and-release.md](/quest/m0/harden-ci-acceptance-and-release.md)),
  including any decoupled `m1` resources already landed on `main` at tag time
  (rather than holding `v0.1.0` for `m1` or holding `m1` merges behind the
  tag). (Rejected: holding first publish for `m1` waits, or tagging `v0.1.0`
  before the upstream `/v1` pre-publish cut.)
- ✅ Gate `v0.1.0` on
  [harden-ci-acceptance-and-release.md](/quest/m0/harden-ci-acceptance-and-release.md)
  and
  [align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md)
  so the first public release ships through a mechanically gated `release.yml`
  with complete live acceptance coverage on the frozen signing-key contract,
  while running `m0` fuzz/typed-wire/`llms.txt` quests and `m1` zero-dashboard
  topology quests (`kixel_stream_key`, `kixel_org_billing_settings`, API
  tokens, atomic auth-endpoint `POST`/`PATCH`) in parallel without waiting on
  `v0.1.0` tagging. (Rejected: publishing `v0.1.0` through an ungated release
  workflow, or serializing ready `m1` resources behind `v0.1.0` publish.)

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
- **Post-publish repository updates (`README.md`, `AGENTS.md`):**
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
- [Harden CI, live acceptance coverage, drift checks, and release gates](/quest/m0/harden-ci-acceptance-and-release.md) - adds live `TestAccBucket`/HLS/auth-rotation acceptance and mechanically gates `.github/workflows/release.yml` before public publish

## Waiting

- moq-dev/moq.pro: [moq-dev/moq.pro#7984](https://github.com/moq-dev/moq.pro/pull/7984) (merged; fixes [#7970](https://github.com/moq-dev/moq.pro/issues/7970) Postgres-canonical microsecond timestamps and `jsonb` `publicKey` order on `POST` responses) and the single-stage `/v1` pre-publish contract freeze (`quest/m2/signing-key-contract-hardening.md` / [moq-dev/moq.pro#8003](https://github.com/moq-dev/moq.pro/pull/8003) and the outcome of `quest/m2/pipelines-spike.md`; if `pipelines-spike.md` replaces `/v1/projects/{pid}/recording/rules` with `/pipelines` before `@kixel/api` publish, plan a follow-up `m0` alignment quest before tagging) must be deployed to both `api.kixel.wtf` (staging) and `api.kixel.ai` (production) so `v0.1.0` ships on a frozen `/v1` contract and `Tests` on `main` passes both `Acceptance: terraform` and `Acceptance: tofu` (resolving alert [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59)). Verify: (1) confirm the merged `moq-dev/moq.pro` PRs that completed `pipelines-spike.md` and `signing-key-contract-hardening.md` (`#8003`), and confirm `/v1/projects/{pid}/recording/rules` remains unchanged in `https://doc.kixel.ai/api.json` (or that any follow-up `m0` alignment quest has landed); (2) `curl -sf https://doc.kixel.ai/api.json | jq -e '(.components.schemas.KeyInput.required | index("custody") != null) and (.components.schemas.SigningKey.properties | has("enabled") and (has("revokedAt") | not)) and (.components.schemas.ImportInput.properties | has("jwk") and (has("publicKey") | not))'` exits 0; (3) verify both `#7984` and `#8003` are deployed to production `https://api.kixel.ai/v1`—confirming `moq-dev/moq.pro`'s production `live-v2` deploy includes both merge commits (or verifying live against `https://api.kixel.ai/v1`: a `POST /v1/projects` + `GET /v1/projects/{pid}` returns identical `createdAt`, AND a `POST /v1/projects/{pid}/keys` with `custody: "api"` returns `enabled` without `revokedAt` while omitting `custody` fails with `400`); and (4) `gh run list --branch main --workflow Tests --limit 1 --json conclusion --jq '.[0].conclusion'` prints `success`.
- Maintainer (action): once all required quests and upstream `/v1` pre-freeze waits have cleared and the `Tests` workflow on `main` is green across `build`, `Acceptance: terraform`, and `Acceptance: tofu`, confirm the `release` GitHub environment holds an **RSA** `GPG_PRIVATE_KEY` (not ECC/ed25519, which the Terraform Registry rejects) and `PASSPHRASE`, register the RSA public key on both the Terraform Registry and OpenTofu Registry *before* tagging, then push an annotated `v0.1.0` tag on `main` to trigger `.github/workflows/release.yml` and wire the Terraform Registry webhook / OpenTofu provider entry. Verify: `gh release view v0.1.0` lists the signed checksums and both registries resolve `kixel-ai/kixel` `0.1.0`.

## Related

- [Add fuzz, property, lifecycle simulation, and applied-example proofs](/quest/m0/fuzz-and-lifecycle-proofs.md) - parallel `m0` verification quest
- [Compile-time typed OpenAPI wire client and legacy cleanup](/quest/m0/typed-openapi-client-and-cleanup.md) - parallel `m0` codegen and cleanup quest
- [Add schema-generated llms.txt, OpenAPI route coverage gate, and cold-start HCL eval](/quest/m0/agent-hcl-eval-and-coverage.md) - parallel `m0` agent-ergonomics proof quest
- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - additive wire migration once `moq-dev/moq.pro#7938` deploys
- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - zero-dashboard app and CI token provisioning
- [Add kixel_stream_key resource](/quest/m1/stream-key-resource.md) - declarative RTMPS/SRT ingest keys
- [Add kixel_org_billing_settings resource](/quest/m1/org-billing-settings-resource.md) - declarative org billing contact settings
