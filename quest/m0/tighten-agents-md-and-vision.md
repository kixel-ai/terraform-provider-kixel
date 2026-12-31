# [XS] Tighten AGENTS.md and remove CI-plumbing duplication from VISION.md

## Goal

Strip stateful CI environment/secret plumbing, obsolete spec-patch wording,
duplicated recipe internals, and every prose rule replaced by mechanical guards
out of `AGENTS.md` (cutting it by >50% to durable principles and non-obvious
workflow pointers only), and strip duplicated CI environment names from
`VISION.md`.

Non-goals: changing Go code, provider schemas, CI workflows, `justfile`, or
quest-managed skills under `.agents/skills/` and `.claude/skills/`.

## Plan

Grounded in a cross-host audit of 235 sessions (`azure-arm`, `mini`, `fedora`,
`azure-x64`), PRs #51–#97, and 110 structured `quest-review` findings, plus
maintainer direction to replace prose rules with mechanical guards wherever
possible:

- **What moves from prose to mechanical guards (prerequisites in `## Required`):**
  - Null/unknown/destroy guards in validators, `ModifyPlan`, and plan modifiers
    → `TestSchemaGuards` in
    [mechanical-schema-and-safety-guards.md](/quest/m0/mechanical-schema-and-safety-guards.md).
  - Mandatory attribute coverage in `TestContractValidators` → reflective
    schema check in
    [mechanical-schema-and-safety-guards.md](/quest/m0/mechanical-schema-and-safety-guards.md).
  - Complete schema `Description`s for cold-start agents → fail-closed check in
    `internal/llmsgen` in
    [mechanical-schema-and-safety-guards.md](/quest/m0/mechanical-schema-and-safety-guards.md).
  - Live `TestAcc*` acceptance coverage for every registered resource → AST
    check across `internal/provider/*_test.go` in
    [mechanical-schema-and-safety-guards.md](/quest/m0/mechanical-schema-and-safety-guards.md).
  - Production-default safety warning for `just acc` / `just sweep` →
    fail-closed endpoint guard in `provider_test.go` in
    [mechanical-schema-and-safety-guards.md](/quest/m0/mechanical-schema-and-safety-guards.md).
  - Missing-tool `nix develop` caveats across `just` recipes → automatic Nix
    shell entry in `justfile` in
    [auto-nix-justfile-and-readme-sync.md](/quest/m0/auto-nix-justfile-and-readme-sync.md).
  - Post-commit secret cleanup, independent `mockV1` normalizers, and semantic
    equality under respelling → `TestLifecycleSimulation` +
    [strengthen-sim-and-codegen-proofs.md](/quest/m1/strengthen-sim-and-codegen-proofs.md).
- **Why strip the rest:**
  - `AGENTS.md` was edited 10 times in 6 days largely due to hardcoded CI
    environment/secret names (`acceptance`, `KIXEL_WTF_TOKEN`, `acceptance-org`,
    `KIXEL_WTF_ORG_TOKEN`) and generated path globs (`_committed`, `llms.txt`,
    `*_gen.go`), triggering stale-rule findings (PR #74, PR #87), `VISION.md`
    drift, and a `trust_boundary` hold on PR #94.
  - The temporary `jq` `ApiError.billingUrl` patch in `justfile` was deleted in
    PR #92, making the temporary spec-patch clause obsolete.
  - Only judgment and workflow that no static check can enforce remain:
    co-evolving `/v1` in `moq-dev/moq.pro` instead of provider workarounds,
    pre-1.0 schema posture, drift-trap-only validation, least-privilege CI
    acceptance boundary, iterating with `just check` (avoiding double `just ci`
    before `git push`), `just fuzz`, and `templates/index.md.tmpl`.

Implementation (once the prerequisites and `Maintainer:` decision clear):

- **Replace `AGENTS.md` with the lean text below** (keeping the verbatim
  `Quests:` footer line). **Ordering note with `publish-v0-1-0.md`:** if
  `v0.1.0` has already shipped and `AGENTS.md` already carries the published
  `0.x` compatibility rule (*keep `0.1.x` patch releases backwards-compatible
  and reserve breaking schema changes for `0.x` minor bumps until `1.0`, with no
  compat shims*), preserve that `0.x` sentence instead of reverting to the
  pre-`v0.1.0` wording:

```markdown
Terraform and OpenTofu provider (`kixel-ai/kixel`, Plugin Framework Protocol 6) for the Kixel `/v1` management API.

# Principles

- **OpenAPI 3.1 is wire truth; co-evolve `/v1`:** Never hand-edit `api/openapi.json` or `internal/client/*_gen.go` (`just sync-spec`). Pre-1.0, break HCL schemas directly without compat shims; fix missing `/v1` verbs, fields, or ergonomics upstream in `moq-dev/moq.pro` instead of adding provider workarounds.
- **Validate drift traps only; fail closed:** Let `/v1` own policy limits and extensible enums. Put client-side validators only on normalization/drift traps and destructive-misuse `ModifyPlan` guards; never expose volatile or caller-dependent state.
- **Least-privilege CI acceptance:** Keep default CI project acceptance at `write:projects`; org- and token-scoped acceptance stays isolated in CI and opt-in locally (see `README.md`).

# Workflow

- Iterate with `just check` (full offline dual-CLI verification); `git push` runs `just ci` via `.githooks/pre-push` (avoid running `just ci` right before pushing). Add and run `just fuzz` / property tests when editing parsers, normalizers, or client guards.
- Regenerate docs and `llms.txt` with `just docs`; update `templates/index.md.tmpl` when auth, behavior, or rotation semantics change.

Quests: before any work, run `quest context` and follow it, or read https://github.com/kixel-ai/quest/blob/main/docs/context.md where `quest` is not installed, unless this session already holds its rules.
```

- **Prune duplicated CI environment names in `VISION.md` (`VISION.md:12`):**
  - Replace *"live staging acceptance across Terraform and OpenTofu for every project-scoped resource under the least-privilege `acceptance` token, and isolated CI-only staging acceptance for org- and token-scoped resources under `acceptance-org`"* with *"least-privilege live staging acceptance across Terraform and OpenTofu for project-scoped resources, and isolated CI-only staging acceptance for org- and token-scoped resources"* so `VISION.md` stays a durable strategic north star without duplicating GitHub environment names from `.github/workflows/test.yml` and `README.md`.

Verification: `quest check` passes, `git diff --check` is clean, and `just ci`
passes via `.githooks/pre-push` with zero drift.

## Required

- [Convert recurring agent-context rules into mechanical schema and safety guards](/quest/m0/mechanical-schema-and-safety-guards.md) - enforces schema guards, `TestContractValidators` attribute coverage, non-empty `llmsgen` descriptions, and the fail-closed production acceptance guard before removing the corresponding prose
- [Auto-enter Nix dev shell in remaining justfile recipes and sync README drift note](/quest/m0/auto-nix-justfile-and-readme-sync.md) - makes Nix dev-shell auto-entry universal across `just` recipes before removing the `nix develop` note

## Waiting

- Maintainer: Approve replacing `AGENTS.md` with the lean version in Plan (cutting it by >50% once its mechanical-guard prerequisites land, removing stateful CI plumbing, obsolete spec-patch text, and prose replaced by guards) and pruning duplicated CI environment names from `VISION.md`?
  - Approve and strip `AGENTS.md` + `VISION.md` as drafted in Plan (Recommended) - cuts always-loaded context by >50%, eliminates the stateful CI prose that churned `AGENTS.md` 10 times in 6 days and held PRs #87/#94, and delegates enforceable checks to mechanical guards.
  - Keep `AGENTS.md` unchanged and only prune `VISION.md` - avoids any rule edit, but leaves stateful CI names, obsolete spec-patch wording, and redundant prose in every session.
  - Drop - leave `AGENTS.md` and `VISION.md` unchanged.

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - updates `AGENTS.md`'s pre-1.0 rule after `v0.1.0` ships
- [Strengthen lifecycle simulator, mock fidelity, and generator proofs](/quest/m1/strengthen-sim-and-codegen-proofs.md) - complements the `m0` mechanical guards with simulator and mock fidelity proofs
