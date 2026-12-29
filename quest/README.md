# Quests

## Goal

Ship a lean, misuse-proof, mechanically verified `v0.1.0` Terraform and
OpenTofu registry release of `kixel-ai/kixel` on the frozen `/v1` contract and
rapidly expand to full zero-dashboard org-to-project topology backed by
OpenAPI-compiled wire bindings, fuzz/property/lifecycle proofs, schema-derived
agent docs, and green live staging acceptance on both CLIs.

## Plan

- `m0`: Ship the mechanically verified `v0.1.0` registry release on the frozen
  `/v1` contract—adding fuzz/property/lifecycle fault-simulation proofs and
  applied-example tests, compile-time typed OpenAPI wire bindings (pruning the
  `moqpro_` legacy shim), live `TestAccBucket`/HLS/auth-rotation acceptance +
  gated `release.yml` + dual-env `openapi-drift.yml`, schema-generated
  `llms.txt` + OpenAPI static-route coverage + cold-start HCL evals, pre-freeze
  signing-key alignment (`custody`, `scope`, `jwk`, `enabled`), and the signed
  `v0.1.0` registry publish.
- `m1`: Expand immediately toward `VISION.md`'s full zero-dashboard topology
  (decoupled from `v0.1.0` publish)—add `kixel_stream_key`,
  `kixel_org_billing_settings`, least-privilege API token resources
  (`kixel_project_token`, `kixel_org_token`, `data.kixel_org`), and atomic
  `POST`/`PATCH` writes on `kixel_auth_endpoint` once `moq-dev/moq.pro#7938`
  deploys. Media/AI pipeline resources (`transcode`, `transcribe`, `dubbing`,
  `voice`, `container`) co-evolve once `moq-dev/moq.pro`'s
  `quest/m2/pipelines-spike.md` settles the `/v1` route shape.
