# Quests

## Goal

Ship a lean, reliable, misuse-proof `v0.1.0` Terraform and OpenTofu registry
release of `kixel-ai/kixel` synced with the frozen `/v1` API contract and
`kixel.ai` branding, backed by fast offline provider tests, live staging
acceptance tests on both tools, and drift-proof Registry docs.

## Plan

- `m0`: Ship the lean, project-scoped `v0.1.0` first registry release—the `/v1`
  contract sync (with offline mock tests), HTTP client response safety,
  pre-1.0 schema/dead-code cleanup (including write-only bucket credentials,
  simplified `archive`/`hls` recording rules, drift-trap-only validators,
  fail-closed plan/rotation guards, and HTTPS + actionable error contracts),
  `kixel.ai` cutover, polished `tfplugindocs` Registry docs +
  `terraform validate`d examples, and the `v0.1.0` registry publish.
- `m1`: Post-`v0.1.0` contract safety—switch `kixel_auth_endpoint` to atomic
  `POST`/`PATCH` once upstream `/v1` ships it, and anchor `internal/client/`
  wire and merge-patch types plus one unified offline fake `/v1` server to
  `/v1`'s published OpenAPI 3.1 specification (`api.json`) so upstream API
  changes cannot drift silently. Further resources (`kixel_project_token`,
  settled media/AI rules, org RBAC/CI tokens) wait for real `v0.1.0`
  dogfooding and frozen `/v1` contracts.
