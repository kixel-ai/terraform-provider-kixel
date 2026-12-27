# Quests

## Goal

Ship a lean, reliable, misuse-proof `v0.1.0` Terraform and OpenTofu registry
release of `kixel-ai/kixel` synced with the frozen `/v1` API contract and
`kixel.ai` branding, covering static declarative infrastructure verified on
live staging with both Terraform and OpenTofu.

## Plan

- `m0`: Finish the `/v1` contract sync (`kixel_bucket` and
  `kixel_recording_rule`), simplify pre-1.0 schemas, drop non-IaC data sources
  (`data.kixel_usage`, `data.kixel_recordings`) and dead code, cut over to
  `kixel.ai` / `kixel.wtf` with green staging acceptance CI, and publish
  `v0.1.0` to the Terraform and OpenTofu registries.
- `m1`: Post-`v0.1.0` contract safety—anchor `internal/client/` and provider
  tests to `/v1`'s published OpenAPI spec (`api.json`) so future API edits
  cannot drift silently. Further resources wait for real `v0.1.0` usage and
  frozen `/v1` endpoints.
