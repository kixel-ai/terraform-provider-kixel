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
  align-signing-keys-pre-freeze.md)
  and restore production contract tracking (`https://doc.kixel.ai/api.json`
  plus the staging compatibility leg in `.github/workflows/openapi-drift.yml`)
  in pre-tag prerequisite
  [restore-prod-openapi-tracking.md](/quest/m0/restore-prod-openapi-tracking.md)
  once production deploys `#7984`, `#8003`, and `#8035`, so `v0.1.0` is never
  tagged from an unverified staging snapshot. (Rejected: staying blocked on
  production while staging acceptance fails on `main`, or restoring production
  tracking only after tagging `v0.1.0`.)

- ✅ Ship `v0.1.0` from `main` once the `m0` core surface (`kixel_project`,
  `kixel_public_access`, `kixel_session_limits`, `kixel_auth_endpoint`,
  `kixel_signing_key`, `kixel_recording_rule`, `kixel_webhook`,
  `data.kixel_project`; `kixel_sync_target` removed via
  [#38](https://github.com/kixel-ai/terraform-provider-kixel/issues/38)) is aligned
  with the frozen signing-key contract
  (align-signing-keys-pre-freeze.md)
  and gated CI/release checks
  ([#74](https://github.com/kixel-ai/terraform-provider-kixel/pull/74)),
  including any decoupled `m1` resources already landed on `main` at tag time
  (rather than holding `v0.1.0` for `m1` or holding `m1` merges behind the
  tag). (Rejected: holding first publish for `m1` waits, or tagging `v0.1.0`
  before the upstream `/v1` pre-publish cut.)
- ✅ Gate `v0.1.0` on
  [#74](https://github.com/kixel-ai/terraform-provider-kixel/pull/74),
  [#86](https://github.com/kixel-ai/terraform-provider-kixel/pull/86), and
  align-signing-keys-pre-freeze.md
  so the first public release ships through a mechanically gated `release.yml`
  with complete live project-scoped acceptance coverage on the frozen `/v1`
  contract. Run decoupled `m1` topology quests in parallel. (Rejected: publishing
  `v0.1.0` through an ungated release workflow or serializing ready `m1` resources
  behind the first release.)

Decided 2026-12-31 (maintainer, /quest-run):

- ✅ Register the existing release key (RSA 4096, key ID `016D883941A41741`)
  before tagging. The Terraform Registry lists it for `kixel-ai`, and
  OpenTofu accepted it on 2026-12-31 in
  [opentofu/registry#7682](https://github.com/opentofu/registry/pull/7682).
  Its user ID still names `moq-dev/terraform-provider-moq`, which does not
  affect verification. (Rejected: replacing the key only to change its label.)

Decided 2027-01-01 (maintainer, /quest-run):

- ✅ Tag `v0.1.0` once production OpenAPI tracking and the three hardening
  quests in `## Required` are on `main` with green `Tests`, so the first public
  version ships without those known lifecycle, signing-key, and retry bugs. The
  orchestrator may push the tag once every condition holds; registry account
  setup stays with the maintainer. (Rejected: tagging as soon as production
  tracking lands and shipping the fixes in `0.1.x`, or holding the tag for the
  maintainer.)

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

- [Restore production OpenAPI tracking before tagging v0.1.0](/quest/m0/restore-prod-openapi-tracking.md) - restores `doc.kixel.ai` tracking and verifies `just ci` against production's OpenAPI 3.1 contract once `#7984`, `#8003`, and `#8035` deploy to production
- [Harden resource lifecycles, plan modifiers, and input validators](/quest/m0/harden-resource-lifecycle-and-validators.md) - fixes wedged singletons and unbounded drains before the first public version
- [Harden signing key scope, custody, and JWK handling](/quest/m0/harden-signing-key-scope-and-custody.md) - stops equivalent `scope` edits from replacing live signing keys
- [Harden HTTP client retry policy, Retry-After handling, and diagnostic redaction](/quest/m0/harden-http-client-retries-and-redaction.md) - fixes retries and token redaction before the first public version

## Waiting

- Maintainer (action): once every quest in `## Required` has landed on `main` and the `Tests` workflow on `main` is green (`gh run list --branch main --workflow Tests --limit 1 --json conclusion --jq '.[0].conclusion'` prints `success` across `build`, `Acceptance: terraform`, and `Acceptance: tofu`), push an annotated `v0.1.0` tag on `main` to trigger `.github/workflows/release.yml` (the orchestrator may push the tag, as decided 2027-01-01). Then the maintainer wires the Terraform Registry webhook / OpenTofu provider entry. Verify: `gh release view v0.1.0` lists the signed checksums and both registries resolve `kixel-ai/kixel` `0.1.0`.
