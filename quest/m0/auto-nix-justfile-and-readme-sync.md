# [XS] Auto-enter Nix dev shell in remaining justfile recipes and sync README drift note

## Goal

Make `just docs`, `just sync-spec`, `just validate-examples`, `just install`,
`just acc`, and `just sweep` automatically enter the pinned `flake.nix`
development shell when required tools (`go`, `terraform`, `tofu`, `jq`) are
missing from `PATH`—matching `just check`, `just ci`, and `just fuzz`—and
reconcile `README.md` with both the expanded Nix auto-entry and the current
staging-only `.github/workflows/openapi-drift.yml`.

Non-goals: editing `AGENTS.md` or `flake.lock`, changing provider Go code, or
restoring production OpenAPI tracking (owned by
[restore-prod-openapi-tracking.md](/quest/m0/restore-prod-openapi-tracking.md)).

## Plan

Decided 2026-12-31 (`quest-plan`, orchestrator):

- ✅ Fix Nix-host missing-tool failures mechanically in `justfile` rather than
  documenting `nix develop --command` caveats in `AGENTS.md`. On Nix hosts
  (`azure-arm`), Dec 30 Codex transcripts (`22-46-19`, `22-58-27`) hit
  `go: command not found` on bare `just sync-spec` while 7 Claude sessions
  redundantly wrapped `just check`/`just ci` in `nix develop --command`; PR #57
  review also flagged `just acc` lacking a `nix develop` fallback after
  `TestMain` started failing loud without Terraform. (Rejected: documenting
  per-recipe `nix develop` exceptions in `AGENTS.md`.)

Implementation:

- **Auto-enter `nix develop` across all tool-using `justfile` recipes (`justfile`):**
  - Route `validate-examples` through the existing `_offline` wrapper (which
    clears `TF_ACC` and enters `nix develop` when `go`, `terraform`, or `tofu`
    is missing from `PATH`) via an internal `_validate-examples` recipe. Inside
    `_check`, all three tools are already on `PATH`, so `_offline` runs directly
    without nesting `nix develop`.
  - Add a shared `_nix tools recipe *args` helper (preserving the caller's
    environment, including `KIXEL_OPENAPI_URL`, `KIXEL_ENDPOINT`, `KIXEL_TOKEN`,
    `KIXEL_ACC_*`, and `TF_ACC`) that checks only the space-separated tools
    passed for that recipe and, if any is missing from `PATH`, runs
    `nix develop --command "{{ just_executable() }}" {{ recipe }} {{ args }}`
    (without checking `IN_NIX_SHELL`, matching `_offline`, so running inside
    another project's Nix shell that lacks Go/Terraform/`jq` still enters this
    repo's shell). Route each recipe with only the tools it needs so Go-only or
    OpenTofu-only hosts without Nix never regress:
    - `install` (`_install`): `go`
    - `sweep` (`_sweep`): `go`
    - `sync-spec` (`_sync-spec`): `go jq`
    - `docs` (`_docs`): `go terraform`
  - For `[positional-arguments] acc *args`, keep the `#!/bin/sh` shebang so
    regex/flag arguments (such as `-run '^TestAcc(ProjectToken|OrgToken|OrgDataSource)$'`)
    are never word-split: if `_KIXEL_NIX_ACC` is unset and either `go` is
    missing or (both `TF_ACC_TERRAFORM_PATH` and `TF_ACC_TERRAFORM_VERSION` are
    empty and `terraform` is missing), re-exec via
    `exec env _KIXEL_NIX_ACC=1 nix develop --command "{{ just_executable() }}" acc "$@"`
    before exporting `TF_ACC=1` and executing `go test`.
- **Reconcile `README.md` (`## Development`):**
  - Update the Nix development-shell paragraph under `## Development` to state
    that `just` recipes enter the pinned Nix development shell automatically
    when their required tools (`go`, `terraform`, `tofu`, or `jq`) are missing
    from `PATH`.
  - Update the `OpenAPI Drift` sentence under `## Development` so it accurately
    describes the current staging-only `.github/workflows/openapi-drift.yml`
    (`https://doc.kixel.wtf/api.json`), noting that production tracking
    (`https://doc.kixel.ai/api.json`) is restored ahead of `v0.1.0`.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift.
Under a restricted `PATH` containing `nix`, `just`, and standard system tools
(without `go`, `terraform`, `tofu`, or `jq`), verify `just validate-examples`,
`just docs`, `KIXEL_OPENAPI_URL="file://$PWD/api/openapi.json" just sync-spec`
(leaving a clean git tree), and `just acc -list .` (including a regex arg like
`-run '^TestAccProject$'` with `-list .`) all enter `nix develop` cleanly and
succeed without nesting or argument splitting.

## Related

- [Restore production OpenAPI tracking before tagging v0.1.0](/quest/m0/restore-prod-openapi-tracking.md) - restores the dual prod + staging drift workflow and updates the `OpenAPI Drift` note in `README.md` back to match
- [Convert recurring agent-context rules into mechanical schema and safety guards](/quest/m0/mechanical-schema-and-safety-guards.md) - sibling `m0` mechanical-guard quest replacing prose rules in `AGENTS.md`
- [Tighten AGENTS.md and remove CI-plumbing duplication from VISION.md](/quest/m0/tighten-agents-md-and-vision.md) - requires this quest before dropping the `nix develop` note from `AGENTS.md`
