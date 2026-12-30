# Quests

## Goal

Ship a lean, misuse-proof, mechanically verified `v0.1.0` Terraform and
OpenTofu registry release of `kixel-ai/kixel` on the frozen `/v1` contract and
rapidly expand to full zero-dashboard org-to-project topology backed by
OpenAPI-compiled wire bindings, fuzz/property/lifecycle proofs, schema-derived
agent docs, and green live staging acceptance on both CLIs.

## Plan

- `m0`: Finish and publish the mechanically verified `v0.1.0` registry release
  on the frozen `/v1` contract—pruning the unused `eval-hcl` harness and
  deriving OpenAPI route coverage from `tools/wire`, removing retiring
  `kixel_bucket` and HLS recording rules (`#77`, flattening `retention_days`),
  aligning `kixel_signing_key` with pre-freeze `/v1` (`custody`, `scope`,
  `jwk`, `enabled` via `moq-dev/moq.pro#8003`), and cutting the signed `v0.1.0`
  release once staging acceptance turns green.
- `m1`: Expand toward `VISION.md`'s full zero-dashboard topology (decoupled
  from `v0.1.0` publish)—add least-privilege API token resources
  (`kixel_project_token`, `kixel_org_token`, `data.kixel_org`) once
  `moq-dev/moq.pro#7997` deploys, and switch `kixel_auth_endpoint` to atomic
  `POST`/`PATCH` once merged `moq-dev/moq.pro#8035` deploys. Media/AI transform
  resources (`transcode`, `transcribe`, `dubbing`, `voice`, `container`) follow
  once `/v1/projects/{pid}/transforms` (planned in `moq-dev/moq.pro#8046`)
  ships.
