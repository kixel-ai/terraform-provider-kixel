# [S] Publish v0.1.0 to the Terraform and OpenTofu registries

## Goal

Cut and verify the first public `v0.1.0` release of `kixel-ai/kixel` on both
the Terraform Registry and the OpenTofu Registry, dogfooded end-to-end against
live staging on Terraform and OpenTofu, and update the repo docs and quickstart
examples to install from the registries.

## Plan

Decided 2026-12-27 (`quest-plan`, maintainer):

- ✅ Ship a lean `v0.1.0` on the settled `m0` declarative surface first
  (`kixel_project`, `kixel_public_access`, `kixel_session_limits`,
  `kixel_auth_endpoint`, `kixel_signing_key`, `kixel_bucket`,
  `kixel_recording_rule`, `kixel_webhook`, `data.kixel_project`) and drop the
  speculative `m1` backlog (`kixel_stream_key`, `kixel_project_token`,
  `kixel_transcode_rule`, `kixel_transcribe_rule`, custom `llms.txt` tooling)
  until real `v0.1.0` usage demonstrates demand. (Rejected: holding first
  publish for the 4-quest `m1` backlog, or pausing the repo indefinitely.)

Implementation (runs once `v0.1.0` is tagged and published):

- **Registry install & staging dogfood check:**
  - Verify `gh release view v0.1.0` contains all OS/arch zips from
    `.goreleaser.yml`, `_manifest.json`, `_SHA256SUMS`, and `_SHA256SUMS.sig`.
  - In a throwaway directory (`.tmp/smoke-v0-1-0`, removed before commit) with
    no `dev_overrides`, run `terraform init` and `tofu init` against
    `kixel-ai/kixel` `~> 0.1` to confirm both registries resolve `0.1.0`.
  - Apply `examples/quickstart/main.tf` against `https://api.kixel.wtf/v1`,
    confirm a follow-up `plan` reports zero diff, and destroy cleanly.
- **Post-publish docs & examples (`README.md`, `examples/`, `docs/`):**
  - Remove the "Not yet published to the registries" note from `README.md`, and
    document `just install` ahead of `dev_overrides` for local development.
  - Add `version = "~> 0.1"` to `examples/quickstart/main.tf` and
    `examples/provider/provider.tf`, then regenerate `docs/` with `just docs`.
  - File a lightweight follow-up GitHub issue to link the published provider
    from `doc.kixel.ai` and track real-world dogfooding feedback for future
    resources.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and both
`terraform init` and `tofu init` resolve `kixel-ai/kixel` `0.1.0` cleanly from
the public registries.

## Waiting

- Maintainer (action): once `kixel-cutover.md` lands and the `Tests` workflow on `main` is green across `build`, `generate`, `Acceptance: terraform`, and `Acceptance: tofu`, confirm the `release` GitHub environment holds `GPG_PRIVATE_KEY` and `PASSPHRASE`, push an annotated `v0.1.0` tag on `main` to trigger `.github/workflows/release.yml`, and register `kixel-ai/kixel` and its GPG public key on the Terraform Registry (webhook) and OpenTofu Registry. Verify: `gh release view v0.1.0` lists the signed checksums and both registries resolve `kixel-ai/kixel` `0.1.0`.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - finalizes `kixel.ai` defaults, docs, and green Terraform and OpenTofu staging acceptance CI on `main`

## Related

- [Anchor internal/client and mock tests to the /v1 OpenAPI spec](/quest/m1/openapi-contract-alignment.md) - eliminates manual wire-contract drift after `v0.1.0` ships
