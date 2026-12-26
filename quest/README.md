# Quests

## Goal

Ship a reliable, misuse-proof first Terraform and OpenTofu registry release of
`kixel-ai/kixel` synced with the settled `/v1` API contract and `kixel.ai`
branding, backed by fast offline provider tests and drift-proof docs.

## Plan

- `m0`: The `/v1` contract sync (with offline mock tests), HTTP client response
  safety, pre-1.0 schema/dead-code cleanup, and the `kixel.ai` cutover.
- `m1`: Stream keys, project API tokens, dual-signed zero-downtime secret
  rotation, transcode/transcribe rules, schema-generated `llms.txt`, and
  validated Registry docs and examples ahead of first publish.
