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
  before tagging, once production deploys `#7984`, `#8003`, and `#8035`, so `v0.1.0` is never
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

- ✅ Tag `v0.1.0` once production OpenAPI tracking
  ([#103](https://github.com/kixel-ai/terraform-provider-kixel/pull/103)) and the
  lifecycle ([#99](https://github.com/kixel-ai/terraform-provider-kixel/pull/99)),
  signing-key ([#101](https://github.com/kixel-ai/terraform-provider-kixel/pull/101)),
  and retry ([#102](https://github.com/kixel-ai/terraform-provider-kixel/pull/102))
  hardening are on `main` with green `Tests`, so the first public version ships
  without those known bugs. The orchestrator may push the tag once every
  condition holds; registry account setup stays with the maintainer. (Rejected:
  tagging as soon as production tracking lands and shipping the fixes in
  `0.1.x`, or holding the tag for the maintainer.)

Done 2027-01-01:

- ✅ `v0.1.0` is tagged and released with signed checksums, and the Terraform
  Registry lists it with its release webhook active.
- ✅ `terraform init` with no `dev_overrides` installs `0.1.0` from the public
  registry. `examples/quickstart/main.tf` applied against staging, planned no
  changes, and destroyed cleanly.
- ✅ `README.md` and `AGENTS.md` describe the published `0.x` lifecycle.
- ✅ [#110](https://github.com/kixel-ai/terraform-provider-kixel/issues/110)
  tracks the `doc.kixel.ai` link and dogfooding feedback.

Implementation (once OpenTofu merges
[opentofu/registry#7697](https://github.com/opentofu/registry/pull/7697)):

- In a throwaway `.tmp/` directory with no `dev_overrides`, run `tofu init`
  against `kixel-ai/kixel` `version = "~> 0.1.0"`. Then apply
  `examples/quickstart/main.tf` against `https://api.kixel.wtf/v1`, confirm a
  follow-up `plan` reports no changes, and destroy.
- Replace the pending OpenTofu note in `README.md` with a registry link.

Verification: `tofu init` resolves `kixel-ai/kixel` `0.1.0` from the public
registry, and `just ci` passes with zero `docs/` or `examples/` drift.

## Waiting

- opentofu/registry: its maintainers merge [opentofu/registry#7697](https://github.com/opentofu/registry/pull/7697). Verify: `curl -fsS https://registry.opentofu.org/v1/providers/kixel-ai/kixel/versions` lists `0.1.0`.
