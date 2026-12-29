# [S] Eliminate redundant CI/local check work and bound agent concurrency

## Goal

Remove repeated Terraform downloads in CI, redundant runner and build steps,
nested `nix develop` invocations in `.githooks/pre-push`, and unbounded
multi-core fan-out in local checks so CI `Tests` and concurrent multi-agent
`just ci` runs are fast, cheap, and safe on shared hosts.

## Plan

Decided 2026-12-28 (`quest-plan`, audited from CI runs `52421253779` and
`52418018948` and local hook/build configs):

- ✅ Install Terraform once in `.github/workflows/test.yml`'s `build` job and
  fold `generate` into `build`, instead of keeping `generate` on a separate
  runner without Terraform in `build`. (Evidence: `build` lacked
  `setup-terraform`, causing `terraform-plugin-testing`'s `hc-install` to
  download, unpack, and delete Terraform 13 times per run — 106–144s wall time
  and ~390 MB download — while `generate` spent 18s on duplicate VM/checkout/Go
  setup for a 2s `go generate` check. Rejected: keeping `generate` as a second
  runner after `build` already needs the identical Go + Terraform toolchain.)
- ✅ Filter `just acc` and CI `acceptance` with `-run '^TestAcc'` so neither the
  Terraform nor the OpenTofu acceptance leg re-runs all 13 offline mock tests
  while holding the global `acceptance` lock, while keeping `concurrency: acceptance`
  (without `cancel-in-progress: true`) so overlapping two-leg matrix runs cannot
  cross-cancel each other's legs or abort Terraform mid-apply. (Rejected: adding
  job-level `cancel-in-progress: true`, which would cause commit A's queued second
  matrix leg to cancel commit B's first leg.)
- ✅ Keep `golangci-lint` version-pinned via `tools/go.mod` (`go tool` caches
  the compiled binary in `GOCACHE`) while converting `tfplugindocs` from
  uncached `go run` to a cached `go tool` directive, and cap default local
  `GOMAXPROCS` (overridable by caller) to `4` in `justfile` for this 3-package
  repo so concurrent agents on shared hosts do not each fan out across all host
  cores. (Rejected: pulling an unpinned `pkgs.golangci-lint` from `nixpkgs`
  that can drift from CI's pinned `v2.16.0`.)

Implementation:

- **CI `build` + `generate` consolidation (`.github/workflows/test.yml`):**
  - Add `hashicorp/setup-terraform` (`terraform_version: "1.17.*"`,
    `terraform_wrapper: false`) to `build`, and set `setup-go`'s
    `cache-dependency-path` to include both `go.sum` and `tools/go.sum`.
  - Remove the redundant `go vet ./...` step (`govet` already runs in
    `.golangci.yml` and `go test`).
  - Move `cd tools && go generate ./...` and the clean-working-tree drift check
    into `build`, deleting the separate `generate` job (and update the job-list
    mention in `quest/m0/publish-v0-1-0.md` if still present).
- **CI `acceptance` & `just acc` scoping (`.github/workflows/test.yml`, `justfile`):**
  - Change `go test -v -timeout 15m ./internal/provider/` to
    `go test -v -timeout 15m -run '^TestAcc' ./internal/provider/` in both
    `.github/workflows/test.yml` and `justfile`'s `acc` recipe (preserving
    `{{ args }}` in `justfile` so callers can still override or narrow tests).
  - Keep `concurrency: acceptance` (without `cancel-in-progress: true`) so
    two-leg matrix runs (`terraform` + `tofu`) never cross-cancel each other.
- **Local `justfile`, `.githooks/pre-push`, and `tools/` efficiency:**
  - In `.githooks/pre-push`, delete the unconditional `if [ -f flake.nix ]; then exec nix develop --command just ci; fi` branch and call `exec just ci`
    directly so pushes from environments that already have `go` and `terraform`
    on `PATH` (including inside `nix develop`) skip a redundant nested Nix flake
    evaluation; `just ci` already falls back to `nix develop` when either tool
    is missing.
  - In `justfile`:
    - Wrap `check` with the same `command -v go && command -v terraform` ->
      `nix develop` fallback as `ci` (extracting `_check`) so local `just check`
      runs never silently trigger 13× `hc-install` Terraform downloads.
    - Drop the redundant `go vet ./...` line from `_check`.
    - Export `GOMAXPROCS := env("GOMAXPROCS", "4")` so `go build`,
      `go test -race`, `golangci-lint`, and `tfplugindocs` bound thread/memory
      fan-out on shared multi-agent hosts while remaining caller-overridable.
  - In `tools/go.mod` and `tools/tools.go`:
    - Add `tool github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs` to
      `tools/go.mod` and update `tools/tools.go`'s `//go:generate` line from
      `go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs ...`
      to `go tool tfplugindocs ...` so Go caches the linked binary in `GOCACHE`
      instead of re-linking into `/tmp` on every `just docs` / `just ci` run.

Verification: `just check`, `just ci`, and `git push` (via `.githooks/pre-push`)
succeed cleanly with `docs/` and `examples/` drift-free, `just acc -list .`
matches only `TestAcc*`, and CI `Tests` completes in a single `build` job with
zero per-test Terraform downloads.

## Related

- [Parallelize offline provider tests and fail loud without Terraform](/quest/m0/parallel-offline-provider-tests.md) - builds on `setup-terraform` in `build` and `just check` to parallelize all 13 offline CLI test suites and fail loud in `TestMain` if Terraform is missing
- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - restores push-triggered `acceptance` runs that benefit from `-run '^TestAcc'`
- [Polish Registry docs and validate examples for v0.1.0](/quest/m0/registry-docs-and-examples.md) - adds `examples/` `terraform validate` directly into the consolidated `build` job
