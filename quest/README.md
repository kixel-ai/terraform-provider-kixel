# Quests

## Goal

Ship a lean, reliable, misuse-proof `v0.1.0` Terraform and OpenTofu registry
release of `kixel-ai/kixel` synced with the frozen `/v1` API contract and
`kixel.ai` branding, backed by fast offline provider tests, live staging
acceptance tests on both tools, and drift-proof Registry docs.

## Plan

- `m0`: Ship the lean, project-scoped `v0.1.0` first registry release on the
  frozen `/v1` contract—anchored to `api.json` OpenAPI 3.1 codegen, one
  OpenAPI-validated fake `/v1` server, dual Terraform + OpenTofu offline CI
  parity, daily upstream drift alerts, pre-freeze signing-key alignment
  (`custody`, `scope`, `jwk`, `enabled`), green live staging acceptance on both
  CLIs, polished `tfplugindocs` Registry docs + validated examples, and the
  signed `v0.1.0` registry publish.
- `m1`: Post-`v0.1.0` expansion toward `VISION.md`'s zero-dashboard North
  Star—switch `kixel_auth_endpoint` to atomic `POST`/`PATCH` once upstream
  `moq-dev/moq.pro#7938` deploys, and add least-privilege API token resources
  (`kixel_project_token`, `kixel_org_token`, `data.kixel_org`). Media/AI
  pipeline resources (`transcode`, `transcribe`, `dubbing`, `voice`,
  `container`) wait for `moq-dev/moq.pro`'s `quest/m2/pipelines-spike.md` to
  settle the `/v1` route shape before scoping.
