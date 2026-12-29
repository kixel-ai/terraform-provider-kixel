# [M] Add kixel_project_token, kixel_org_token, and data.kixel_org resources

## Goal

Eliminate static API-credential click-ops in the Kixel dashboard by managing
least-privilege project API tokens (`kixel_project_token`), organization
CI/automation tokens (`kixel_org_token`), and organization metadata lookups
(`data.kixel_org`) declaratively over the `/v1` token and org endpoints.

Non-goals: managing personal account tokens (`/v1/security/tokens`),
interactive email invitations (`/v1/orgs/{oid}/invites`), org billing settings
(tracked separately in
[org-billing-settings-resource.md](/quest/m1/org-billing-settings-resource.md)),
or media/AI pipeline rules (wait for `moq-dev/moq.pro`'s
`quest/m2/pipelines-spike.md` to settle `/v1` route shapes).

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Decouple this quest from
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) so API token provisioning
  lands as soon as merged
  [moq-dev/moq.pro#7997](https://github.com/moq-dev/moq.pro/pull/7997) deploys
  instead of idling behind `v0.1.0` registry tagging. (Rejected: keeping
  `publish-v0-1-0.md` in `## Required`.)

Decided 2026-12-29 (`quest-plan`, delegated maintainer follow-up):

- ✅ Restore API token management (`kixel_project_token` + `kixel_org_token` +
  `data.kixel_org`) in `m1` right after `v0.1.0` ships rather than leaving `m1`
  empty of `VISION.md`'s North-Star resources. Unlike media/AI rules (actively
  under `moq-dev/moq.pro/quest/m2/pipelines-spike.md`), `pipelines-spike.md`
  explicitly left `/v1/tokens` untouched and
  `quest/m2/api-token-permission-validation.md` freezes fail-closed permission
  validation ahead of `@kixel/api` publish, making token resources settled and
  high-leverage for zero-dashboard `dev`/`staging`/`prod` topologies. (Rejected:
  leaving `m1` without token resources after PR #43 pruned them; planning
  speculative `transcribe`/`transcode` rule resources before `pipelines-spike`
  concludes.)
- ✅ Ship `kixel_project_token`, `kixel_org_token`, and `data.kixel_org`
  together in one `[M]` quest using a shared internal token CRUD/state helper
  rather than duplicating nearly identical `ApiToken`/`CreatedApiToken` logic
  across separate quests. (Rejected: duplicating token logic across two
  separate PRs, or shipping `kixel_org_token` without a way to look up an org.)
- ✅ Omit volatile `lastUsedAt`, member-lifecycle `createdBy`, and
  caller-permission-dependent `Org.founderEmail` from Terraform state, matching
  `VISION.md`'s clean-second-plan rule. (Rejected: exposing volatile read-only
  timestamps or permission-dependent fields that cause spurious refresh diffs.)

Implementation:

- **Wire types (`api/openapi.json`, `internal/client/types_gen.go`):**
  - Generate the OpenAPI `ApiToken`, `CreatedApiToken`,
    `ProjectTokenInput`, `OrgTokenInput`, and `Org` types with
    `tools/wire` and `just sync-spec`.
- **Shared token resource core (`internal/provider/token_resources.go`):**
  - `/v1` tokens expose `GET`, `POST` (with `Idempotency-Key`), and `DELETE`
    (no `PATCH`), so every configurable attribute carries `RequiresReplace()`.
    Because each token has a unique ID (not a singleton), `lifecycle { create_before_destroy = true }`
    rotates tokens with zero downtime—document this pattern in schema
    descriptions and `templates/index.md.tmpl`.
  - **`kixel_project_token`** (`/v1/projects/{pid}/tokens` and `/v1/projects/{pid}/tokens/{id}`):
    - `project_id`: Required, String, `RequiresReplace`, `projectIDValidator`.
    - `name`: Required, String, `RequiresReplace`, validators
      `trimmedStringValidator{name: "token name"}` and
      `stringvalidator.LengthAtLeast(1)`.
    - `read`: Optional, Computed, Set of String, `Default: []`, `RequiresReplace`
      (project-relative path patterns such as `recordings`, `keys`).
    - `write`: Optional, Computed, Set of String, `Default: []`, `RequiresReplace`
      (project-relative path patterns such as `keys/*/token`, `webhooks`). Let
      `/v1`'s route-table validator (`moq-dev/moq.pro#7997`) own
      permission reachability, non-empty checks, and typo rejection per
      `VISION.md`.
    - `expires_at`: Optional, String, `RequiresReplace` using the shared
      canonical RFC 3339 semantic-equality type + plan modifier
      (`internal/provider/rfc3339.go`, reusing `time.Parse(time.RFC3339Nano, ...)`;
      create if absent or reuse from
      [stream-key-resource.md](/quest/m1/stream-key-resource.md)) so equivalent
      UTC offsets or trailing fractional zeros (`+00:00` vs `Z`, `.000Z`) do
      not trigger spurious replacement against PostgreSQL's canonical UTC
      serialization.
    - Computed (`UseStateForUnknown`): `id`, `org`, `token` (`Sensitive: true`,
      one-time `kixel_...` secret returned only on `POST`; null after import),
      `created_at`.
    - `Create`: send `POST` with `Idempotency-Key`. If the response omits
      `secret`, attempt `DELETE` when `id` is present and fail loud with
      actionable recovery details (matching `webhookResource.Create`).
    - `Read`: treat `404` (revoked or expired token) as `RemoveResource`; ignore
      volatile `lastUsedAt` and `createdBy`.
    - `Delete`: `DELETE` treating `404` as success.
    - `ImportState`: `<project_id>/<token_id>`, leaving `token = null`.
  - **`kixel_org_token`** (`/v1/orgs/{oid}/tokens` and `/v1/orgs/{oid}/tokens/{id}`):
    - Same shared helper as `kixel_project_token`, scoped by `org_id`
      (Required, String, `RequiresReplace`, non-empty without `/`) with
      `/v1`-relative `read`/`write` patterns (e.g., `projects`,
      `orgs/<org_id>/tokens`) and `ImportState` by `<org_id>/<token_id>`.
    - **Drift-trap validator on `kixel_org_token` `read`/`write`:** reject
      patterns starting with `orgs/*` (e.g. `orgs/*/tokens`), because `/v1`'s
      `Permissions::bind_org` (`rs/model/src/auth.rs`) rewrites `orgs/*/...` to
      `orgs/<org_id>/...` on save, which would otherwise trigger an infinite
      `RequiresReplace` loop on refresh. Direct users in the error message to
      use `orgs/${org_id}/...` explicitly.
  - **`data.kixel_org`** (`GET /v1/orgs/{oid}` in `internal/provider/data_sources.go`):
    - Required `id` (non-empty without `/`); computed `slug`, `name`, `kind`,
      `role`, `created_at` (omitting `founderEmail`).
  - Register all three in `internal/provider/provider.go`.
- **Tests, examples, and docs:**
  - Extend the single OpenAPI 3.1-validated fake `/v1` server (`mock_test.go`)
    with `/v1/projects/{pid}/tokens*`, `/v1/orgs/{oid}/tokens*`, and
    `/v1/orgs/{oid}` routes (including `bind_org` enforcement and
    missing-secret `Create` cleanup tests, RFC 3339 `expires_at` semantic
    equality tests, and `404` expired-token drift tests).
  - Add live staging acceptance tests in `internal/provider/resources_test.go`
    for `kixel_project_token` (`TestAccProjectToken`, using delegated
    permissions within the staging token's `write:projects` grant—for example
    `read = ["keys"]` and `write = ["webhooks"]`—verifying create,
    `ImportStateVerify` ignoring `token`, replace, and destroy). Keep
    `kixel_org_token` and `data.kixel_org` covered in the OpenAPI-validated
    offline suite, and gate live `TestAccOrgToken` / `TestAccOrgDataSource`
    behind `KIXEL_ACC_ORG_TOKENS=1` so `Tests` on `main` does not fail with
    `403` when `KIXEL_WTF_TOKEN` is least-privilege `write:projects`.
  - Add `examples/resources/kixel_project_token/`,
    `examples/resources/kixel_org_token/`, and `examples/data-sources/kixel_org/`,
    update `README.md` resource table and `templates/index.md.tmpl` token
    rotation guidance (`create_before_destroy`), and regenerate `docs/` with
    `just docs`.

Verification: `just ci` passes offline (including OpenAPI-validated tests on
Terraform and OpenTofu, `tools/validate-examples.sh`, and zero `docs/` drift),
`Tests` on `main` passes staging acceptance (`TestAccProjectToken`) on
Terraform and OpenTofu, and a one-time live staging verification run
(`KIXEL_ACC_ORG_TOKENS=1 just acc -run '^TestAcc(OrgToken|OrgDataSource)$'`)
against `https://api.kixel.wtf/v1` with a staging Owner-role token holding
`write:orgs/<org_id>/tokens` passes `TestAccOrgToken` and `TestAccOrgDataSource`.

## Waiting

- moq-dev/moq.pro: [moq-dev/moq.pro#7997](https://github.com/moq-dev/moq.pro/pull/7997) (merged; rejects unknown, empty, and unreachable API token permissions at creation) must be deployed to both `api.kixel.wtf` (staging) and `api.kixel.ai` (production) so `/v1` enforces non-empty and reachable token permissions server-side. Verify: confirm `#7997` is deployed to staging and production, and a live `POST /v1/projects/{pid}/tokens` with `{"name":"probe","permissions":{"read":[],"write":[]}}` fails with `400 invalid_request`.

## Related

- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - sibling `m1` improvement
- [Add kixel_stream_key resource](/quest/m1/stream-key-resource.md) - shares canonical RFC 3339 `expires_at` semantic-equality helper
- [Add kixel_org_billing_settings resource](/quest/m1/org-billing-settings-resource.md) - shares `orgIDValidator` and org-level scope
- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - decoupled release milestone
