# [S] Publish v0.1.0 to the Terraform and OpenTofu registries

## Goal

Cut and verify the first public `v0.1.0` release of `kixel-ai/kixel` on both
the Terraform Registry and the OpenTofu Registry, dogfooded end-to-end against
live staging on Terraform and OpenTofu, and update repository docs and agent
rules to reflect the published 0.x lifecycle.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer) and refined 2026-12-29
(`quest-plan`, delegated maintainer follow-up):

- ✅ Ship a lean `v0.1.0` on the settled `m0` declarative surface first
  (`kixel_project`, `kixel_public_access`, `kixel_session_limits`,
  `kixel_auth_endpoint`, `kixel_signing_key`, `kixel_bucket`,
  `kixel_recording_rule`, `kixel_webhook`, `data.kixel_project`;
  `kixel_sync_target` was removed via
  [#38](https://github.com/kixel-ai/terraform-provider-kixel/issues/38)) backed
  by OpenAPI-aligned wire types ([openapi-contract-alignment.md](/quest/m0/openapi-contract-alignment.md))
  and the frozen signing-key contract ([align-signing-keys-pre-freeze.md](/quest/m0/align-signing-keys-pre-freeze.md)).
  (Rejected: holding first publish for additional `m1` resources, or tagging
  `v0.1.0` before the upstream `/v1` pre-publish cut.)
- ✅ Follow `v0.1.0` immediately in `m1` with the settled zero-dashboard API
  token resources ([api-token-resources.md](/quest/m1/api-token-resources.md))
  and atomic auth-endpoint `POST`/`PATCH` ([auth-endpoint-post-patch.md](/quest/m1/auth-endpoint-post-patch.md)),
  while keeping media/AI pipeline resources deferred until
  `moq-dev/moq.pro`'s `pipelines-spike.md` settles `/v1` route shapes and
  `v0.1.0` dogfooding demonstrates demand. (Rejected: leaving `m1` empty of
  settled token resources, or speculating on unsettled media/AI pipeline
  routes.)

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
- [Anchor internal/client and mock tests to the /v1 OpenAPI 3.1 spec](/quest/m0/openapi-contract-alignment.md) - lands OpenAPI-generated wire types, unified validated fake `/v1` server, `Client.Do` update cleanups, and OpenTofu offline CI parity before `v0.1.0`
- [Align kixel_signing_key with pre-freeze /v1 custody, scope, jwk, and enabled contracts](/quest/m0/align-signing-keys-pre-freeze.md) - migrates `kixel_signing_key` off legacy `publicKey`/`revokedAt`/implicit-custody before upstream `pre-publish-contract-cut.md` drops them

## Waiting

- moq-dev/moq.pro: [moq-dev/moq.pro#7970](https://github.com/moq-dev/moq.pro/issues/7970) (Postgres-canonical microsecond timestamps and `jsonb` `publicKey` order on `POST` responses) and the `/v1` pre-publish contract freeze (`quest/m2/pre-publish-contract-cut.md` and the outcome of `quest/m2/pipelines-spike.md`; if `pipelines-spike.md` replaces `/v1/projects/{pid}/recording/rules` with `/pipelines` before `@kixel/api` publish, plan a follow-up `m0` alignment quest before tagging) must be deployed to both `api.kixel.wtf` (staging) and `api.kixel.ai` (production) so `v0.1.0` ships on a frozen `/v1` contract and `Tests` on `main` passes both `Acceptance: terraform` and `Acceptance: tofu` (resolving alerts [#59](https://github.com/kixel-ai/terraform-provider-kixel/issues/59) and [#61](https://github.com/kixel-ai/terraform-provider-kixel/issues/61)). Verify: (1) `gh issue view 7970 --repo moq-dev/moq.pro --json state --jq .state` prints `CLOSED`; (2) confirm the merged `moq-dev/moq.pro` PRs that completed `pipelines-spike.md` and `pre-publish-contract-cut.md` (not relying solely on a 404, which could reflect a move/rename), and confirm `/v1/projects/{pid}/recording/rules` remains unchanged in `https://doc.kixel.ai/api.json` (or that any follow-up `m0` alignment quest has landed); (3) `curl -sf https://doc.kixel.ai/api.json | jq -e '(.components.schemas.KeyInput.required | index("custody") != null) and (.components.schemas.SigningKey.properties | has("revokedAt") | not) and (.components.schemas.ImportInput.properties | has("publicKey") | not)'` exits 0; (4) verify both `#7970` and `pre-publish-contract-cut.md` are deployed to production `https://api.kixel.ai/v1`—confirming `moq-dev/moq.pro`'s production `live-v2` deploy includes the merge commits for both `#7970` and `pre-publish-contract-cut.md` (or verifying both live against `https://api.kixel.ai/v1`: a `POST /v1/projects` + `GET /v1/projects/{pid}` returns identical `createdAt`, AND a `POST /v1/projects/{pid}/keys` with `custody: "api"` returns `enabled` without `revokedAt` while omitting `custody` fails with `400`); and (5) `gh run list --branch main --workflow Tests --limit 1 --json conclusion --jq '.[0].conclusion'` prints `success`.
- Maintainer (action): once all required quests and upstream `/v1` pre-freeze waits have cleared and the `Tests` workflow on `main` is green across `build`, `Acceptance: terraform`, and `Acceptance: tofu`, confirm the `release` GitHub environment holds an **RSA** `GPG_PRIVATE_KEY` (not ECC/ed25519, which the Terraform Registry rejects) and `PASSPHRASE`, register the RSA public key on both the Terraform Registry and OpenTofu Registry *before* tagging, then push an annotated `v0.1.0` tag on `main` to trigger `.github/workflows/release.yml` and wire the Terraform Registry webhook / OpenTofu provider entry. Verify: `gh release view v0.1.0` lists the signed checksums and both registries resolve `kixel-ai/kixel` `0.1.0`.

## Related

- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - additive post-`v0.1.0` wire migration once `moq-dev/moq.pro#7938` deploys
- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - post-`v0.1.0` zero-dashboard app and CI token provisioning
