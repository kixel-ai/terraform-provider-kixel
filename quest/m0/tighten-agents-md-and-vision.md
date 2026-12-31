# [XS] Tighten AGENTS.md and remove CI-plumbing duplication from VISION.md

## Goal

Replace stateful CI environment/secret plumbing, obsolete temporary spec-patch
wording, and duplicated recipe internals in `AGENTS.md` with the durable
Terraform lifecycle, non-circular proof, and documentation invariants repeatedly
caught across PR reviews (#51–#97) and the PR #97 bug hunt, and strip
duplicated CI environment names from `VISION.md`.

Non-goals: changing Go code, provider schemas, CI workflows, `justfile`, or
quest-managed skills under `.agents/skills/` and `.claude/skills/`.

## Plan

Grounded in a cross-host audit of 235 sessions (`azure-arm`, `mini`, `fedora`,
`azure-x64`), PRs #51–#97, and 110 structured `quest-review` findings:

- **Why tighten `AGENTS.md`:**
  - `AGENTS.md` was edited 10 times in 6 days largely because it hardcoded
    volatile CI environment/secret plumbing (`acceptance`, `KIXEL_WTF_TOKEN`,
    `acceptance-org`, `KIXEL_WTF_ORG_TOKEN`) and generated path globs (`_committed`,
    `llms.txt`, `*_gen.go`). That caused stale-rule findings on PR #74 and
    PR #87, drift with `VISION.md:12`, and a `trust_boundary` / rule-edit PR
    hold on PR #94.
  - The temporary `jq` `ApiError.billingUrl` patch in `justfile` was deleted in
    PR #92, making the "delete any temporary spec patch" clause obsolete.
  - Meanwhile, the top three recurring bug classes across the 110 review
    findings and PR #97 were absent from `AGENTS.md`: (1) Terraform lifecycle
    invariants (null/unknown/destroy guards in validators/`ModifyPlan`/plan
    modifiers, plan-time semantic equality instead of `Read`-only suppression,
    post-commit delete/revoke on missing one-time secrets, and `null` withheld
    secrets on import/read); (2) non-circular, end-to-end test coverage of new
    attributes/modes in Terraform plan/apply tests, `TestContractValidators`,
    and `TestLifecycleSimulation` (`checkServer` + drift + faults) without
    sharing provider normalizers in `mockV1`; and (3) updating
    `templates/index.md.tmpl` and schema `Description`s because both feed
    `docs/` and `llms.txt`.

Implementation (once the `Maintainer:` decision below is settled):

- **Replace `AGENTS.md` with the tightened text below** (keeping the verbatim
  `Quests:` footer line):

```markdown
Terraform and OpenTofu provider (`kixel-ai/kixel`, Plugin Framework Protocol 6) for the Kixel `/v1` management API.

# Rules

- **OpenAPI 3.1 is the wire source of truth:** Never hand-edit `api/openapi.json` or `internal/client/*_gen.go` or invent endpoints/fields/enums. Refresh via `just sync-spec`. Pre-1.0, break schemas directly without compat shims, and fix missing `/v1` verbs, fields, or ergonomics upstream in `moq-dev/moq.pro` instead of adding provider workarounds.
- **Validate drift traps only; fail closed:** Let `/v1` own policy limits and extensible enums (exercise every new attribute in `TestContractValidators`). Put client-side validators only on normalization/drift traps and destructive-misuse `ModifyPlan` guards. Never expose volatile or caller-dependent state.
- **Terraform lifecycle invariants:** Guard null, unknown, and destroy states in every validator, `ModifyPlan`, and custom plan modifier; enforce semantic equality at plan time (not only `Read`) so cleanup edits never replace live resources; delete/revoke on missing one-time secrets in `Create` before failing; keep withheld secrets `null` on `Import`/`Read`.
- **Non-circular proofs & least-privilege acceptance:** Exercise every new resource, attribute, and mode in Terraform plan/apply tests, `TestLifecycleSimulation` (`checkServer`, drift, and faults), and `TestOpenAPICoverage`, with `mockV1` independent of provider normalizers. Cover parsers/normalizers and client guards with fuzz/property tests. Keep default CI project acceptance least-privilege (`write:projects`); org- and token-scoped acceptance stays isolated in CI and opt-in locally (see `README.md`).

# Development

- `just check`: full offline verification on Terraform and OpenTofu (build, vet, `-race`, lint, dep boundary, example validation; runs fuzz seeds + fixed-seed `TestLifecycleSimulation`). Iterate with this.
- `just ci`: drift-checked `check` (requires clean generated files first). Run automatically by `.githooks/pre-push` — avoid running `just ci` right before `git push`.
- `just fuzz [time]`: run all `Fuzz*` targets after editing parsers, normalizers, or client guards.
- `just sync-spec` / `just docs`: refresh `api/openapi.json` + `internal/client/*_gen.go` (`KIXEL_OPENAPI_URL` accepts staging or `file://`) or regenerate `docs/` and `llms.txt`. Update `templates/index.md.tmpl` when auth, behavior, or rotation semantics change, and keep schema `Description`s complete for cold-start agents.
- `just acc` / `just sweep`: live staging acceptance and `tfacc-*` cleanup. **Defaults to production `https://api.kixel.ai/v1`** — always export `KIXEL_ENDPOINT=https://api.kixel.wtf/v1` and a staging `KIXEL_TOKEN`.

Quests: before any work, run `quest context` and follow it, or read https://github.com/kixel-ai/quest/blob/main/docs/context.md where `quest` is not installed, unless this session already holds its rules.
```

- **Prune duplicated CI environment names in `VISION.md` (`VISION.md:12`):**
  - Replace the trailing phrase *"for every project-scoped resource under the least-privilege `acceptance` token, and isolated CI-only staging acceptance for org- and token-scoped resources under `acceptance-org`"* with *"least-privilege live staging acceptance across Terraform and OpenTofu for project-scoped resources, and isolated CI-only staging acceptance for org- and token-scoped resources"* so `VISION.md` stays a durable strategic north star without duplicating GitHub environment names from `.github/workflows/test.yml` and `README.md`.

Verification: `quest check` passes, `git diff --check` is clean, and `just ci`
passes via `.githooks/pre-push` with zero drift.

## Waiting

- Maintainer: Approve the proposed `AGENTS.md` rule changes (cutting CI environment/secret plumbing, obsolete spec-patch text, and duplicated recipe internals while adding Terraform lifecycle invariants, non-circular proof rules, and `templates/index.md.tmpl` doc guidance) and prune duplicated CI environment names from `VISION.md`?
  - Approve and tighten `AGENTS.md` + `VISION.md` as drafted in Plan (Recommended) - eliminates stateful CI rules that churned `AGENTS.md` 10 times in 6 days and held PRs #87/#94, while encoding the exact Terraform lifecycle and test-coverage invariants behind PR #92's 4 review rounds and PR #97's bug hunt.
  - Keep `AGENTS.md` unchanged and only prune `VISION.md` - avoids any rule edit, but leaves obsolete spec-patch wording and omits the recurring Terraform plan/unknown/cleanup invariants.
  - Drop - leave `AGENTS.md` and `VISION.md` unchanged.

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - updates `AGENTS.md`'s pre-1.0 rule after `v0.1.0` ships
- [Auto-enter Nix dev shell in remaining justfile recipes and sync README drift note](/quest/m0/auto-nix-justfile-and-readme-sync.md) - sibling `m0` context and Nix ergonomics cleanup
