# [XS] Restore production OpenAPI tracking before tagging v0.1.0

## Goal

Switch `justfile`, `.github/workflows/openapi-drift.yml`, `api/openapi.json`,
and `internal/client/*_gen.go` back from staging (`https://doc.kixel.wtf/api.json`)
to production (`https://doc.kixel.ai/api.json`, with the staging compatibility
leg restored) as soon as `moq-dev/moq.pro` deploys `#7984`, `#8003`, and
`#8035` to production, proving mechanically before `v0.1.0` is tagged that the
provider builds and passes `just ci` against the exact published production
`/v1` contract.

Non-goals: cutting or tagging `v0.1.0` (owned by
[publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md)), or changing HCL schemas.

## Plan

Decided 2026-12-31 (`quest-plan`, maintainer + PR #90 review round 1):

- ✅ Split restoring production OpenAPI tracking (`doc.kixel.ai`) into a
  dedicated pre-tag prerequisite gating
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) rather than restoring
  production tracking post-publish. This guarantees `v0.1.0` is never tagged
  from a staging-only snapshot containing fields or routes production lacks.
  (Rejected: restoring `doc.kixel.ai` after tagging `v0.1.0`.)

Implementation:

- **Restore production OpenAPI defaults (`justfile`, `.github/workflows/openapi-drift.yml`):**
  - Change `justfile` `sync-spec` (`justfile:56`) default `KIXEL_OPENAPI_URL`
    back from `https://doc.kixel.wtf/api.json` to `https://doc.kixel.ai/api.json`
    and drop the temporary pre-`v0.1.0` staging comment.
  - Restore `.github/workflows/openapi-drift.yml` to the dual `prod`
    (`https://doc.kixel.ai/api.json`) + `staging`
    (`https://doc.kixel.wtf/api.json`) matrix, asserting clean git status on
    `api/openapi.json` and `internal/client/*_gen.go` for `prod` and setting
    `KIXEL_SKIP_OPENAPI_COVERAGE=1` on `staging`.
  - Update the `OpenAPI Drift` sentence under `## Development` in `README.md`
    so it matches the restored dual production + staging workflow.
- **Sync and verify against production (`api/openapi.json`, `internal/client/*_gen.go`, `internal/provider/openapi_coverage_test.go`):**
  - Run `just sync-spec` against `https://doc.kixel.ai/api.json`.
  - Reconcile any remaining staging-only non-goal routes in
    `internal/provider/openapi_coverage_test.go` so `TestOpenAPICoverage` passes
    strictly against production's committed `api/openapi.json`.
  - Confirm zero client/provider compile or behavioral regressions against
    production's schema (if any staging-only feature had been wired into the
    client ahead of production, fix or gate it before tagging `v0.1.0`).

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift
on `api/openapi.json`, `internal/client/*_gen.go`, `docs/`, `llms.txt`, and
`examples/`; `TestOpenAPICoverage` passes against production `api/openapi.json`;
and `Tests` on `main` passes both `Acceptance: terraform` and
`Acceptance: tofu`.

## Waiting

- moq-dev/moq.pro: [moq-dev/moq.pro#7984](https://github.com/moq-dev/moq.pro/pull/7984) (merged, deployed to staging `api.kixel.wtf`, and cut for `live-v2` in [moq-dev/moq.pro#8039](https://github.com/moq-dev/moq.pro/pull/8039); fixes [#7970](https://github.com/moq-dev/moq.pro/issues/7970) Postgres-canonical microsecond timestamps and `jsonb` `publicKey` order on `POST` responses), single-stage `/v1` signing-key contract hardening (`quest/m2/signing-key-contract-hardening.md` / [moq-dev/moq.pro#8003](https://github.com/moq-dev/moq.pro/pull/8003), merged and deployed to staging `api.kixel.wtf`), and atomic auth-endpoint `POST`/`PATCH` ([moq-dev/moq.pro#8035](https://github.com/moq-dev/moq.pro/pull/8035), merged before `#8003` and deployed to staging `api.kixel.wtf`) must be deployed to production `api.kixel.ai` and published in `https://doc.kixel.ai/api.json`. Note: [moq-dev/moq.pro#8046](https://github.com/moq-dev/moq.pro/pull/8046) settled `pipelines-spike.md` by keeping `/v1/projects/{pid}/recording/rules` unchanged (closing [#78](https://github.com/kixel-ai/terraform-provider-kixel/issues/78)), and [moq-dev/moq.pro#8031](https://github.com/moq-dev/moq.pro/pull/8031) retired BYOB buckets (making the bucket half of [moq-dev/moq.pro#8020](https://github.com/moq-dev/moq.pro/issues/8020) moot). Verify: (1) `curl -sf https://doc.kixel.ai/api.json | jq -e '(.components.schemas.KeyInput.required | index("custody") != null) and (.components.schemas.SigningKey.properties | has("enabled") and (has("revokedAt") | not)) and (.components.schemas.ImportInput.properties | has("jwk") and (has("publicKey") | not)) and (.paths["/v1/projects/{pid}/auth/endpoint"] | has("post") and has("patch"))'` exits 0; and (2) verify `#7984`, `#8003`, and `#8035` are deployed to production `https://api.kixel.ai/v1` (confirming `moq-dev/moq.pro`'s production `live-v2` deploy includes those merge commits, or probing live against `https://api.kixel.ai/v1`: a `POST /v1/projects` + `GET /v1/projects/{pid}` returns identical `createdAt`, AND a `POST /v1/projects/{pid}/keys` with `custody: "api"` returns `enabled` without `revokedAt` while omitting `custody` fails with `400`).

## Related

- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest so `v0.1.0` tags a production-verified snapshot
- [Auto-enter Nix dev shell in remaining justfile recipes and sync README drift note](/quest/m0/auto-nix-justfile-and-readme-sync.md) - aligns the `OpenAPI Drift` note in `README.md` with the temporary staging-only drift workflow until this quest restores production tracking
