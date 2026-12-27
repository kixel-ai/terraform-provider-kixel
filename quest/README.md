# Quests

## Goal

Ship a reliable, misuse-proof first `v0.1.0` Terraform and OpenTofu registry
release of `kixel-ai/kixel` synced with the settled `/v1` API contract and
`kixel.ai` branding, backed by fast offline provider tests, live staging
acceptance tests, and drift-proof Registry docs.

## Plan

- `m0`: Ship the lean, project-scoped `v0.1.0` first registry release—the `/v1`
  contract sync (with offline mock tests), HTTP client response safety,
  pre-1.0 schema/dead-code cleanup (including dropping observational
  `usage`/`recordings` data sources), `kixel.ai` cutover, and polished
  `tfplugindocs` Registry docs + `terraform validate`d examples.
- `m1`: Post-`v0.1.0` expansion once `v0.1.0` is published and dogfooded and
  each `/v1` surface settles—`api.json`-generated client wire types,
  least-privilege project API tokens, settled media/AI rules (transcode,
  transcribe, dubbing, voice AI, on-demand ceilings), and org-level RBAC/CI
  tokens. (Zero-downtime webhook/auth-endpoint secret rotation has already
  landed; stream keys are deferred until post-`v0.1.0` demand proves them.)
