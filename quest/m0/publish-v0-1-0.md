# [S] Publish v0.1.0 to the Terraform and OpenTofu registries

## Goal

Cut and verify the first public `v0.1.0` release of `kixel-ai/kixel` on both
the Terraform Registry and the OpenTofu Registry, dogfooded end-to-end against
live staging on Terraform and OpenTofu, and update repository docs and agent
rules to reflect the published 0.x lifecycle.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer):

- ✅ Ship a lean `v0.1.0` on the settled `m0` declarative surface first
  (`kixel_project`, `kixel_public_access`, `kixel_session_limits`,
  `kixel_auth_endpoint`, `kixel_signing_key`, `kixel_bucket`,
  `kixel_recording_rule`, `kixel_webhook`, `data.kixel_project`;
  `kixel_sync_target` is removed via
  [#38](https://github.com/kixel-ai/terraform-provider-kixel/issues/38) before
  tagging) and drop the speculative `m1` resource backlog until real `v0.1.0`
  dogfooding demonstrates demand. (Rejected: holding first publish for
  additional `m1` resources, or pausing the repo indefinitely.)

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
  - Update `AGENTS.md` to replace "The provider is unpublished (pre-1.0)" with
    the published `0.x` policy: keep `0.1.x` patch releases backwards-compatible
    and reserve breaking schema changes for `0.x` minor bumps until `1.0`.
  - File a lightweight follow-up GitHub issue to link the published provider
    from `doc.kixel.ai` and track real-world dogfooding feedback for future
    resources.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and both
`terraform init` and `tofu init` resolve `kixel-ai/kixel` `0.1.0` cleanly from
the public registries with `version = "~> 0.1.0"`.

## Required

- [Fix recording-rule format/drain bugs, rotation acceptance, and README drift](/quest/m0/fix-recording-rule-and-acceptance-drift.md) - fixes recording-rule wire/delete bugs, adds live rotation `ImportStateVerify` coverage, and resolves #56 before tagging `v0.1.0`

## Waiting

- moq-dev/moq.pro: [moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) (Postgres-canonical microsecond timestamps and `jsonb` `publicKey` order on `POST` responses) must be closed and deployed to both `api.kixel.wtf` (staging) and `api.kixel.ai` (production) so `Tests` on `main` passes both `Acceptance: terraform` and `Acceptance: tofu` (resolving alerts [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59) and [#61](https://github.com/kixel-ai/terraform-provider-kixel/issues/61)) and the default production endpoint matches `POST` and `GET`. Verify: `gh issue view 7970 --repo moq-dev/moq.pro --json state --jq .state` prints `CLOSED`, the `moq-dev/moq.pro` production deployment including `#7970`'s fix has succeeded on `api.kixel.ai` (or a live `POST /v1/projects` + `GET /v1/projects/{pid}` against `https://api.kixel.ai/v1` returns identical `createdAt`), and `gh run list --branch main --workflow Tests --limit 1 --json conclusion --jq '.[0].conclusion'` prints `success`.
- Maintainer (action): once all required quests and `moq-dev/moq.pro#7970` have landed and the `Tests` workflow on `main` is green across `build`, `Acceptance: terraform`, and `Acceptance: tofu`, confirm the `release` GitHub environment holds an **RSA** `GPG_PRIVATE_KEY` (not ECC/ed25519, which the Terraform Registry rejects) and `PASSPHRASE`, register the RSA public key on both the Terraform Registry and OpenTofu Registry *before* tagging, then push an annotated `v0.1.0` tag on `main` to trigger `.github/workflows/release.yml` and wire the Terraform Registry webhook / OpenTofu provider entry. Verify: `gh release view v0.1.0` lists the signed checksums and both registries resolve `kixel-ai/kixel` `0.1.0`.

## Related

- [Anchor internal/client and mock tests to the /v1 OpenAPI spec](/quest/m1/openapi-contract-alignment.md) - eliminates manual wire-contract drift after `v0.1.0` ships
