Terraform and OpenTofu provider (`kixel-ai/kixel`, Plugin Framework Protocol 6) for the Kixel `/v1` management API.

# Principles

- **OpenAPI 3.1 is wire truth; co-evolve `/v1`:** Never hand-edit `api/openapi.json` or `internal/client/*_gen.go` (`just sync-spec`). Until `1.0`, keep patch releases backwards-compatible and break HCL schemas only in `0.x` minor bumps, without HCL aliases or compat shims but with a state upgrader when saved state would stop loading; fix missing `/v1` verbs, fields, or ergonomics upstream in `moq-dev/moq.pro` instead of adding provider workarounds.
- **Validate drift traps only; fail closed:** Let `/v1` own policy limits and extensible enums. Put client-side validators only on normalization/drift traps and destructive-misuse `ModifyPlan` guards; never expose volatile or caller-dependent state.
- **Least-privilege CI acceptance:** Keep default CI project acceptance at `write:projects`; org- and token-scoped acceptance stays isolated in CI and opt-in locally (see `README.md`).

# Workflow

- Iterate with `just check` (full offline dual-CLI verification); `git push` runs `just ci` via `.githooks/pre-push` (avoid running `just ci` right before pushing). Add and run `just fuzz` / property tests when editing parsers, normalizers, or client guards.
- Regenerate docs and `llms.txt` with `just docs`; update `templates/index.md.tmpl` when auth, behavior, or rotation semantics change.

Quests: before any work, run `quest context` and follow it, or read https://github.com/kixel-ai/quest/blob/main/docs/context.md where `quest` is not installed, unless this session already holds its rules.
