# [S] Add kixel_project_token resource for least-privilege app backends

## Goal

Let DevOps engineers provision and rotate least-privilege project-scoped API
tokens (`POST`/`GET`/`DELETE /v1/projects/{pid}/tokens`) directly in Terraform
and OpenTofu so application backends (e.g. media-token minters granted only
`write: ["keys/*/token"]`) never require manual dashboard clicks or org-wide
credentials.

## Plan

Decided 2026-12-26 (maintainer, `/quest-review` and W8-P7 prune):

- ✅ Keep scope to `kixel_project_token` only for now (rejected: adding
  `kixel_org_token` or combining org and project tokens into one resource):
  project tokens hang directly off `kixel_project.x.id` with project-relative
  grants, solving the primary backend-credential handoff without needing org-ID
  discovery.
- ✅ Validate `expires_at` as canonical UTC RFC 3339 ending in `Z`
  (`time.Parse(time.RFC3339Nano, s)` with `t.UTC().Format(time.RFC3339Nano) == s`,
  matching `/v1`'s UTC response format for both whole-second and fractional
  timestamps) instead of adding `terraform-plugin-framework-timetypes` or
  custom `basetypes.StringType` boilerplate (rejected: extra external
  dependency or custom type ceremony for non-UTC offsets). Examples must use a
  fixed UTC literal or stable `time_rotating`/`time_offset` output (never
  `timestamp()`, which plans unknown and replaces the token on every apply).
- ✅ Keep client-side `ValidateConfig` on `read`/`write` to basic sanity checks
  (at least one grant, max 64 patterns, non-empty without leading/trailing `/`)
  and let `/v1` enforce detailed segment syntax (rejected: duplicating
  `rs/model/src/auth.rs`'s full pattern parser client-side).

Verified against `moq-dev/moq.pro` `rs/api-schema/src/v1/tokens.rs`,
`rs/api/src/v1/tokens.rs`, and `rs/api/src/auth/token.rs`:

- **Client types (`internal/client/types.go`):**
  - Add `TokenPermissions` (`read`, `write` string slices, `omitempty` when
    empty), `ApiToken` (`id`, `org`, `name`, `kind`, `project`, `permissions`,
    `audience`, `expiresAt`, `lastUsedAt`, `createdAt`, `createdBy`), and
    `CreatedApiToken` (embedded `ApiToken` plus `secret`).
- **New `kixel_project_token` resource (`internal/provider/project_token_resource.go`,
  registered in `provider.go`):**
  - Attributes:
    - `project_id` (`Required`, `RequiresReplace`, non-empty/no-slash
      validator).
    - `id` (`Computed`, `UseStateForUnknown`).
    - `name` (`Required`, `RequiresReplace`, trimmed-string validator 1–100
      chars so server-side trimming never causes inconsistent-apply diffs).
    - `read` (`Optional`, `Computed`, `Default: []`, `Set of String`,
      `RequiresReplace` — project-relative path patterns such as `recordings`,
      `usage`, or `*`).
    - `write` (`Optional`, `Computed`, `Default: []`, `Set of String`,
      `RequiresReplace` — project-relative path patterns such as
      `keys/*/token`, `webhooks`, or `*`).
    - `expires_at` (`Optional`, `RequiresReplace`, canonical UTC RFC 3339
      validator — `time.Parse(time.RFC3339Nano, s)` with
      `t.UTC().Format(time.RFC3339Nano) == s` — so configured values match
      `/v1`'s UTC response byte-for-byte for both whole-second and canonical
      fractional timestamps without inconsistent-apply diffs or an external
      `timetypes` dependency; must not be in the past or later than the calling
      API token's own expiry).
    - `secret` (`Computed`, `Sensitive`, `UseStateForUnknown` — `kixel_...`
      token returned only at creation; null after `terraform import`).
    - `created_at` (`Computed`, `UseStateForUnknown`), `created_by` (`Computed`,
      `UseStateForUnknown`). Omit `last_used_at` from the resource schema
      because live backend traffic mutates it on every request, causing
      perpetual refresh drift in CI plans.
  - `ValidateConfig` (guarding `IsUnknown()` on `read`, `write`, and their
    elements so unknown variables/expressions never fail `validate` or `plan`):
    - Require at least one pattern across `read` and `write`.
    - Enforce max 64 patterns per list and non-empty patterns without
      leading/trailing `/` (leave fine-grained segment grammar to `/v1`).
  - CRUD & Import:
    - `Create`: `POST /v1/projects/{pid}/tokens` with `IdempotencyKey:
      client.NewIdempotencyKey()`. Surface an actionable diagnostic on `403
      forbidden` explaining the required parent-token grants (`write:projects`
      plus `write:orgs/*/tokens` on an Organization token, or `write:projects`
      plus `write:security/tokens` on an Owner Account token; project tokens
      cannot mint tokens, and `expires_at` cannot exceed the parent token's
      expiry). Surface an actionable `400` diagnostic when `expires_at` is in
      the past (telling the user to advance or remove `expires_at` before
      re-minting an expired token). Note that replaying an `Idempotency-Key`
      after the token was revoked or expired returns `404`.
    - `Read`: `GET /v1/projects/{pid}/tokens/{id}`; remove from state on `404`
      (which the API returns once a token is revoked or expired; note that if
      `expires_at` is now in the past, the user must advance or remove
      `expires_at` before the next apply can mint a replacement). Preserve
      `state.Secret`.
    - `Update`: unreachable because every configurable attribute is
      `RequiresReplace` (no `PATCH` endpoint exists).
    - `Delete`: `DELETE /v1/projects/{pid}/tokens/{id}` (ignore `404`).
    - `ImportState`: `project_id/id` via `importParts`, setting `secret` to
      null.
  - Document zero-downtime backend token rotation using two overlapping
    `kixel_project_token` resources (add the new token, roll application
    backends over to it, then remove the old token in a subsequent apply —
    single-resource `create_before_destroy` revokes the old token in the same
    apply before consumers finish rolling).
- **Tests, examples, docs:**
  - Add offline `httptest` provider tests covering create, read (preserving
    `secret` and removing on `404` expiry/revocation), import (`secret = null`),
    `RequiresReplace`, UTC RFC 3339 `expires_at` validation, `ValidateConfig`
    (empty grants, leading/trailing slash, unknown expressions),
    past-`expires_at` `400` diagnostic, and `403` delegation guidance.
  - Add `examples/resources/kixel_project_token/{resource.tf,import.sh}`
    showing a least-privilege media-token minter (`write = ["keys/*/token"]`)
    plus two-resource overlap rotation, and run `just docs`.

Verification: `just ci` passes with offline mock tests and validated examples
covering `kixel_project_token`.

## Waiting

- kixel-ai/terraform-provider-kixel: publish and dogfood `v0.1.0` before expanding `m1` (`VISION.md`). Check: `gh release view v0.1.0 --repo kixel-ai/terraform-provider-kixel` exits 0.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - builds on the renamed `kixel_*` provider, `mock_test.go` harness, and `kixel.ai` defaults

## Related

- [Polish Registry docs and validate examples for v0.1.0](/quest/m0/registry-docs-and-examples.md) - establishes Registry doc and example validation standards for `kixel_project_token`
