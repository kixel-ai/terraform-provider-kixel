# [S] Ship cold-start LLM docs, generated llms.txt, and validated examples

## Goal

Make Terraform Registry documentation, copy-pasteable HCL examples, guides, and
a schema-generated `llms.txt` complete, drift-proof, and validated in `just
check` so both humans and cold-start LLMs write valid HCL on the first try.

## Plan

Decided 2026-12-25 (`quest-plan`, maintainer delegated decisions):

- ✅ Generate `llms.txt` from the live provider schema during `just docs` and
  gate drift in `just ci` / CI (rejected: hand-maintained `llms.txt`, which
  drifts from schemas and enums).
- ✅ Validate every `examples/**/*.tf` configuration against the provider
  schema in `go test` (rejected: `terraform fmt`-only checks, which let
  drifted attributes and invalid enums pass CI).

Implementation:

- **Schema markdown hygiene (`internal/provider/*.go`):**
  - Enumerate every allowed enum value, default, and `RequiresReplace`
    consequence directly in each attribute's `MarkdownDescription`.
  - Keep every resource/data-source opening sentence plain text (moving links
    and `~>` callouts below the first paragraph) so `tfplugindocs` YAML
    frontmatter `description` renders cleanly without stripped raw URLs or
    callout tokens.
- **Examples & guides (`examples/`, `templates/guides/`, `templates/index.md.tmpl`, `README.md`):**
  - Update `examples/quickstart/main.tf` to show version-constraint guidance
    and a `sensitive = true` `private_key` output so quickstart users can mint
    media tokens immediately.
  - Add declarative `import-by-string-id.tf` (`import {}` blocks) alongside
    `import.sh` for every resource.
  - Author concise Registry guide sources in `templates/guides/` (rendered into
    `docs/guides/` by `just docs`, since `tfplugindocs` wipes `docs/guides/` on
    every run), covering the resources currently registered in `provider.go`
    (the `m0` resources plus any `m1` quests already landed; `m1` quests that
    land later extend these guides in their own PRs): least-privilege
    Organization vs Project token permissions matrix (including the `Write` vs
    `Owner` split on `kixel_project` destroy and `write:recording` +
    `write:recordings` for `force_destroy`), zero-downtime rotation (signing
    keys via two overlapping `kixel_signing_key` resources — add the new key,
    move signers, wait for outstanding tokens to expire, remove the old key in
    a second apply — and bucket credentials via in-place `PUT`), and BYOB
    bucket + recording setup with `prevent_destroy` and media-token ingest
    (WHIP/MoQ).
  - Document `just install` before `dev_overrides` and the local plugin-dir
    build flow in `README.md`.
- **Example schema validation test (`internal/provider/examples_test.go`):**
  - Run a Go test (`terraform-plugin-testing` `PlanOnly` or framework
    `ValidateResourceConfig` / `ValidateDataResourceConfig`) over every
    `examples/**/*.tf` file (injecting fixture stubs for shared references like
    `kixel_project.example` and `var.*`) so invalid or drifted examples fail
    `just check`.
- **Generated `llms.txt` (`tools/` + `justfile` + `.github/workflows/test.yml`):**
  - Add a small generator invoked by `just docs` that inspects the provider's
    live schemas and emits root `llms.txt`: provider config/env vars, all
    resources and data sources with exact attribute types, defaults, allowed
    enums, `RequiresReplace` flags, import ID formats, `SingleNestedAttribute`
    vs block syntax notes, and minimal HCL snippets.
  - Include `llms.txt` in `just _ci` and `.github/workflows/test.yml`'s
    `generate` drift check.

Verification: `just ci` passes, `examples_test.go` validates every example HCL
file, and `docs/` + `llms.txt` regenerate with zero diff.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - finalize settled `/v1` schemas, env vars, and `kixel.ai` URLs before generating final Registry docs, guides, and `llms.txt`

## Related

- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - included in `llms.txt`, validated examples, and ingest guide when landed
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - included in `llms.txt` and least-privilege token guide when landed
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - included in `llms.txt` and zero-downtime rotation guide when landed
- [Add kixel_transcode_rule and kixel_transcribe_rule resources](/quest/m1/transcode-and-transcribe-rules.md) - included in `llms.txt` and validated examples when landed
- [Add zero-destruction moq_* to kixel_* MoveState and v0-to-v1 UpgradeState](/quest/m0/v2-contract-sync/state-migration-safety.md) - documents the `moved {}` and `import {}` upgrade path in Registry guides
- [Add Terraform 1.11+ WriteOnly (*_wo) secret attributes for zero-secret state](/quest/m1/write-only-secrets.md) - included in `llms.txt` and secret-hygiene guides when landed
