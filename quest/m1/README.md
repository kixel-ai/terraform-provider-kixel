# m1: Post-`v0.1.0` expansion (OpenAPI client, tokens, media/AI rules, orgs)

## Goal

Expand `kixel-ai/kixel` after `v0.1.0` is published and dogfooded and each
upstream `/v1` surface settles: `api.json`-generated client wire types,
least-privilege project API tokens (`kixel_project_token`), settled live
media/AI compute rules (transcode, transcribe, dubbing, voice AI, on-demand
ceilings), and org-level RBAC/CI tokens. (Dual-signed zero-downtime secret
rotation already landed; stream keys are deferred until post-`v0.1.0`
static-encoder demand proves them.)
