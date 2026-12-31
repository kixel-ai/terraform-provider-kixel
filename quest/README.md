# Quests

## Goal

Ship a lean, misuse-proof, mechanically verified `v0.1.0` Terraform and
OpenTofu registry release of `kixel-ai/kixel` on the frozen `/v1` contract and
rapidly expand to full zero-dashboard org-to-project topology backed by
OpenAPI-compiled wire bindings, fuzz/property/lifecycle proofs, schema-derived
agent docs, and green live staging acceptance on both CLIs.

## Plan

- `m0`: Finish and publish the mechanically verified `v0.1.0` registry release
  on the frozen `/v1` contract by aligning `kixel_signing_key` with pre-freeze
  `/v1` (`custody`, `scope`, `jwk`, `enabled` via `moq-dev/moq.pro#8003`,
  tracking staging `doc.kixel.wtf` pre-release), restoring production OpenAPI
  tracking (`doc.kixel.ai`) once production deploys `#7984`, `#8003`, and
  `#8035`, and cutting the signed release once staging acceptance turns green.
- `m1`: Expand toward `VISION.md`'s full zero-dashboard topology (decoupled
  from `v0.1.0` publish)—add least-privilege API token resources
  (`kixel_project_token`, `kixel_org_token`, `data.kixel_org`) once
  `moq-dev/moq.pro#7997` deploys, run org and token acceptance tests in an
  isolated CI staging org, switch `kixel_auth_endpoint` to atomic
  `POST`/`PATCH` (`moq-dev/moq.pro#8035`), and expose `name`/`description` on
  `kixel_recording_rule`. Media/AI transform resources (`transcode`,
  `transcribe`, `dubbing`, `voice`, `container`) follow once
  `/v1/projects/{pid}/transforms` (planned in `moq-dev/moq.pro#8046`) ships.
