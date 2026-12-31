Terraform and OpenTofu provider (`kixel-ai/kixel`, Plugin Framework Protocol 6) for the Kixel `/v1` management API.

# Rules

- **Pre-1.0, bold rewrites, ruthless pruning:** Change schemas, codegen, and internals directly for the best long-term shape—never add compatibility shims or keep temporary workarounds once `/v1` is fixed.
- **OpenAPI 3.1 is the wire source of truth:** Never hand-edit `internal/client/*_gen.go`, invent endpoints/fields/enums, or add new local patches to `api/openapi.json`. Refresh via `just sync-spec` (`KIXEL_OPENAPI_URL` accepts staging or `file://` exports) and delete any temporary spec patch as soon as upstream publishes the fix. If `/v1` lacks an atomic verb, field, or Terraform-ergonomic shape, fix it upstream in `moq-dev/moq.pro` instead of adding provider workarounds.
- **Validate drift traps only; fail closed:** Let `/v1` own policy limits and extensible enums (checked by `TestContractValidators`). Put client-side validators only on normalization/drift traps and destructive-misuse `ModifyPlan` guards. Never expose volatile or caller-dependent state.
- **Prove invariants mechanically:** Keep every `mockV1` route validated against `api/openapi.json`, cover parsers/normalizers and lifecycle/rotation fault paths with fuzz, property, or seeded state-machine tests, and keep every project-scoped resource covered in CI live staging acceptance (`TestAcc*`) on both Terraform and OpenTofu under the least-privilege `acceptance` environment (`KIXEL_WTF_TOKEN`, `write:projects`). Run org- and token-scoped resources in the isolated CI-only staging organization under `acceptance-org` with its dedicated `KIXEL_WTF_ORG_TOKEN`; local org acceptance remains opt-in via dedicated env flags.

# Development

- `just check`: build, vet, `-race` tests on Terraform and OpenTofu, lint, binary dep-boundary check, and dual-CLI `validate-examples` (enters `nix develop` automatically if tools are missing).
- `just ci`: requires clean `docs/`, `llms.txt`, `examples/`, and `internal/client/*_gen.go` first (`_committed`), then runs `check` and verifies zero drift on regenerated wire types, docs, `llms.txt`, and examples. Also run by `.githooks/pre-push` (PRs run no GitHub CI; avoid redundant back-to-back runs right before `git push`).
- `just fuzz [time]`: run every `Fuzz*` target. `just check` runs only their seeds, plus `TestLifecycleSimulation` with a fixed `KIXEL_SIM_SEED`, which must cover every managed resource.
- `just sync-spec`: refresh `api/openapi.json` and regenerate `internal/client/*_gen.go`.
- `just docs`: format `examples/` and regenerate `docs/` and `llms.txt`.
- `just acc` / `just sweep`: real-API acceptance tests (`just acc` exports `TF_ACC=1`) and `tfacc-*` cleanup; export `KIXEL_ENDPOINT=https://api.kixel.wtf/v1` and a staging `KIXEL_TOKEN` first (both default to production `https://api.kixel.ai/v1`).

Quests: before any work, run `quest context` and follow it, or read https://github.com/kixel-ai/quest/blob/main/docs/context.md where `quest` is not installed, unless this session already holds its rules.
