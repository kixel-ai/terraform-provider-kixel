# [S] Ship cold-start LLM docs, generated llms.txt, and validated examples

## Goal

Make Terraform Registry documentation, copy-pasteable HCL examples, and a
schema-generated `llms.txt` complete, drift-proof, and validated in `just
check` so both humans and cold-start LLMs write valid HCL on the first try.

## Plan

Decided 2026-12-25 (`quest-plan`) and trimmed 2026-12-26 (W8-P7 prune):

- ✅ Generate `llms.txt` from the live provider schema during `just docs` and
  gate drift in `just ci` / CI (rejected: hand-maintained `llms.txt`, which
  drifts from schemas and enums).
- ✅ Validate `examples/**/*.tf` directly against the provider's Go schemas
  using `github.com/hashicorp/hcl/v2` (already in `go.mod`) rather than a
  `terraform-plugin-testing` `PlanOnly` stub-injection harness (rejected:
  `terraform fmt`-only checks, which miss drifted attributes, and `PlanOnly`
  fixture stubs for `kixel_project.example`/`var.*`, which are brittle to
  maintain).
- ✅ Fold concise auth/token and rotation guidance into `templates/index.md.tmpl`
  and keep `import.sh` only (rejected: maintaining a multi-guide
  `templates/guides/` suite across every `m1` PR and duplicating
  `import-by-string-id.tf` beside `import.sh` pre-1.0).

Implementation:

- **Schema markdown hygiene (`internal/provider/*.go`):**
  - Enumerate every allowed enum value, default, and `RequiresReplace`
    consequence directly in each attribute's `MarkdownDescription`.
  - Keep every resource/data-source opening sentence plain text (moving links
    and `~>` callouts below the first paragraph) so `tfplugindocs` YAML
    frontmatter `description` renders cleanly without stripped raw URLs or
    callout tokens.
- **Examples & provider index (`examples/`, `templates/index.md.tmpl`, `README.md`):**
  - Update `examples/quickstart/main.tf` to show version-constraint guidance
    and a `sensitive = true` `private_key` output so quickstart users can mint
    media tokens immediately.
  - Add concise sections in `templates/index.md.tmpl` covering Organization vs
    Project token permissions (including `Owner` role on `kixel_project`
    destroy and `write:recording` + `write:recordings` for `force_destroy`)
    and zero-downtime rotation (signing keys via two overlapping
    `kixel_signing_key` resources — add the new key, move signers, wait for
    outstanding tokens to expire, then remove the old key in a second apply,
    never single-resource `create_before_destroy` — and bucket credentials via
    in-place `PUT`).
  - Document `just install` before `dev_overrides` and the local plugin-dir
    build flow in `README.md`.
- **Example schema validation test (`internal/provider/examples_test.go`):**
  - Parse every `examples/**/*.tf` file with `hcl/v2` and verify against the
    provider's live `Schema` (zero fake stubs or `terraform` subprocesses) that
    every `resource` and `data` block targets a registered provider type,
    sets every `Required` attribute, uses no unknown or `Computed`-only
    (non-`Optional`) attributes, and that direct `kixel_<type>.<name>.<attr>`
    and `data.kixel_<type>.<name>.<attr>` expression traversals reference real
    schema attributes (`for`-loop item variables are out of scope) so drifted
    examples fail `just check`.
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

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - finalize settled `/v1` schemas, env vars, and `kixel.ai` URLs before generating final Registry docs and `llms.txt`

## Related

- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - included in `llms.txt` and validated examples when landed
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - included in `llms.txt` and validated examples when landed
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - included in `llms.txt` and validated examples when landed
- [Add kixel_transcode_rule and kixel_transcribe_rule resources](/quest/m1/transcode-and-transcribe-rules.md) - included in `llms.txt` and validated examples when landed
