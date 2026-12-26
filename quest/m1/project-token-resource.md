# [S] Add kixel_project_token resource for least-privilege app backends

## Goal

Let DevOps engineers provision and rotate least-privilege project-scoped API
tokens (`POST`/`GET`/`DELETE /v1/projects/{pid}/tokens`) directly in Terraform
and OpenTofu so application backends (e.g. media-token minters granted only
`write: ["keys/*/token"]`) never require manual dashboard clicks or org-wide
credentials.

## Plan

Decided 2026-12-26 (maintainer, `/quest-review`):

- ✅ Keep scope to `kixel_project_token` only for now (rejected: adding
  `kixel_org_token` or combining org and project tokens into one resource):
  project tokens hang directly off `kixel_project.x.id` with project-relative
  grants, solving the primary backend-credential handoff without needing org-ID
  discovery.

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
    - `expires_at` (`Optional`, `RequiresReplace`, RFC 3339 validator with
      instant-based semantic equality — e.g. `timetypes.RFC3339Type` — so
      non-UTC offsets like `+02:00` keep the configured string in state even
      though `/v1` returns UTC `Z`, preventing inconsistent-apply errors and
      spurious credential replacement; must not be in the past or later than
      the calling API token's own expiry).
    - `secret` (`Computed`, `Sensitive`, `UseStateForUnknown` — `kixel_...`
      token returned only at creation; null after `terraform import`).
    - `created_at` (`Computed`, `UseStateForUnknown`), `created_by` (`Computed`,
      `UseStateForUnknown`), `last_used_at` (`Computed`).
  - `ValidateConfig` (guarding `IsUnknown()` on `read`, `write`, and their
    elements so unknown variable/expression lists never fail `validate` or
    `plan`):
    - Require at least one pattern across `read` and `write`.
    - Validate each pattern against `ProjectPermissions` (`rs/model/src/auth.rs`:
      max 64 patterns per list, max 16 segments, segment length 1–128, URL
      unreserved characters or standalone `*`, no empty/`. `/`..` segments, no
      leading/trailing `/`).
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
    `RequiresReplace`, non-UTC RFC 3339 `expires_at` semantic equality against
    a UTC API response, `ValidateConfig` (empty grants, invalid segment/leading
    slash), past-`expires_at` `400` diagnostic, and `403` delegation guidance.
  - Add `examples/resources/kixel_project_token/{resource.tf,import.sh}`
    showing a least-privilege media-token minter (`write = ["keys/*/token"]`)
    plus two-resource overlap rotation, update the least-privilege token and
    rotation Registry guides in `templates/guides/` if present, and run `just
    docs`.

Verification: `just ci` passes with offline mock tests and example schema
checks covering `kixel_project_token`.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - builds on the renamed `kixel_*` provider, `mock_test.go` harness, and `kixel.ai` defaults

## Related

- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - includes `kixel_project_token` in `llms.txt` and least-privilege token guides
