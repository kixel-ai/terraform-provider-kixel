# [S] Polish Registry docs and validate examples for v0.1.0

## Goal

Make Terraform and OpenTofu Registry documentation (`tfplugindocs`) and
copy-pasteable HCL examples complete, drift-proof, and validated via
`terraform validate` so both humans and cold-start LLMs write valid HCL on the
first try for `v0.1.0`.

## Plan

Decided 2026-12-25 (`quest-plan`), trimmed 2026-12-26 (W8-P7 prune), and
reconciled 2026-12-27 (`VISION.md`, maintainer-delegated):

- ✅ Rely on `tfplugindocs` (`docs/`) + Kixel's main `/llms.txt` as the single
  doc surface for humans and cold-start LLMs (rejected: maintaining a custom
  `tools/` `llms.txt` schema generator and CI drift gate in this repository).
- ✅ Validate `examples/` with `terraform validate` / `tofu validate` against
  the built provider rather than a custom Go `hcl/v2` AST schema linter or
  `terraform fmt`-only checks (rejected: bespoke AST validation code to
  maintain beside Terraform's own validator).
- ✅ Fold concise auth/token and rotation guidance into `templates/index.md.tmpl`
  and keep `import.sh` only (rejected: maintaining a multi-guide
  `templates/guides/` suite and duplicating `import-by-string-id.tf` beside
  `import.sh` pre-1.0).

Implementation:

- **Schema markdown hygiene (`internal/provider/*.go`):**
  - Enumerate every allowed enum value, default, and `RequiresReplace`
    consequence directly in each attribute's `MarkdownDescription`.
  - Keep every resource/data-source opening sentence plain text (moving links
    and `~>` callouts below the first paragraph) so `tfplugindocs` YAML
    frontmatter `description` renders cleanly without stripped raw URLs or
    callout tokens.
- **Examples & provider index (`examples/`, `templates/index.md.tmpl`, `README.md`):**
  - Update `examples/quickstart/main.tf` and `examples/provider/provider.tf`
    to pin `version = "~> 0.1.0"` (locking to patch updates so breaking 0.x
    minor releases are never pulled implicitly, and ensuring the tagged `v0.1.0`
    Registry docs publish with the constraint already in place), and add a
    `sensitive = true` `private_key` output to `examples/quickstart/main.tf` so
    quickstart users can mint media tokens immediately.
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
- **Example validation (`justfile` + `.github/workflows/test.yml`):**
  - Wire a lightweight `terraform validate` check over `examples/` against the
    locally built provider binary (via a local filesystem mirror or
    `dev_overrides`) in `just ci` / CI: validate `examples/quickstart/`
    directly and validate `examples/resources/*/*.tf` +
    `examples/data-sources/*/*.tf` together in a temp module with
    `examples/provider/provider.tf` (declaring any `var.*` or `file(...)`
    fixture referenced by the snippets, such as `public.jwk`) so drifted
    resource types, attributes, or syntax fail automatically without custom Go
    AST parsing.

Verification: `just ci` passes, `examples/` validate cleanly with Terraform,
and `docs/` regenerate via `just docs` with zero diff.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - finalize settled `v0.1.0` `/v1` schemas, env vars, and `kixel.ai` URLs before generating final Registry docs
- [Move bucket credentials to WriteOnly and fix auth endpoint Update retry](/quest/m0/write-only-bucket-secrets.md) - settle write-only `kixel_bucket` credentials and `credentials_version` before validating final examples and docs
- [Fail closed on recording-rule replacement, signing-key mode switches, and prefix/name drift](/quest/m0/fail-closed-plan-and-drift-guards.md) - finalize `kixel_project.name` default and fail-closed plan/drift descriptions before generating final `v0.1.0` docs
- [Harden rotation version/overlap guards, origin stability, and auth-endpoint create safety](/quest/m0/harden-rotation-and-auth-create-guards.md) - finalize rotation version/overlap descriptions before validating final `v0.1.0` docs and examples
- [Require HTTPS for non-loopback endpoints and surface billingUrl and grant errors](/quest/m0/harden-client-tls-and-error-contracts.md) - settle HTTPS endpoint validation and `402`/`403` diagnostics before `v0.1.0`

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - cuts and verifies `v0.1.0` once Registry docs and validated examples land
