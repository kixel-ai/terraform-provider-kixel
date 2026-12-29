# [S] Switch kixel_auth_endpoint to atomic POST and PATCH

## Goal

Replace `kixel_auth_endpoint`'s upsert `PUT` calls, `Create` `GET` preflight,
and `Update` recreation-recovery workaround with `/v1`'s atomic `POST`
(`201`/`409 already_exists`) and `PATCH` (`200`/`404 not_found`) endpoints so
duplicate-singleton overwrites, `create_before_destroy` self-destruction, and
silent update recreations are impossible at the API boundary.

## Plan

Decided 2026-12-28 (afk, `/quest-afk`):

- ✅ Place this wire migration in `m1` gated on upstream deployment of
  [moq-dev/moq.pro#7938](https://github.com/moq-dev/moq.pro/issues/7938)
  (`POST`/`PATCH` on `/v1/projects/{pid}/auth/endpoint`) rather than blocking
  `v0.1.0` — switching HTTP verbs is a backwards-compatible internal wire
  upgrade with zero HCL schema change, while `m0`'s `GET` preflight protects
  `v0.1.0` immediately (alternatives: blocking `v0.1.0` on upstream deployment,
  or keeping upsert `PUT` plus 30 lines of recreation recovery permanently).

Implementation:

- **`kixel_auth_endpoint` atomic `POST`/`PATCH` (`internal/provider/access_resources.go`):**
  - `Create`: remove the `GET /auth/endpoint` preflight and call
    `POST /v1/projects/{pid}/auth/endpoint` with
    `IdempotencyKey: client.NewIdempotencyKey()`. On `409 already_exists`, emit
    an actionable diagnostic stating the project already has an auth endpoint
    and showing `terraform import kixel_auth_endpoint.<name> <project_id>`
    (mutating nothing on `/v1` and making `create_before_destroy` on the same
    project fail closed before `Delete` runs).
  - `Update`: send an RFC 7396 merge patch (`application/merge-patch+json`) via
    `PATCH /v1/projects/{pid}/auth/endpoint` with `Safe: true` containing only
    changed `url` and/or `timeoutMs` (no `IdempotencyKey`, since `PATCH` never
    mints a secret). Delete the ~30-line recreation-recovery branch and
    `Auth endpoint was recreated` error path; on `404 not_found`, surface a
    clear diagnostic instructing the user to re-run `terraform apply` so
    Terraform refreshes and recreates the endpoint cleanly with a planned
    secret.
- **Tests & docs (`internal/provider/secret_rotation_test.go`, `internal/provider/mock_test.go`, `templates/index.md.tmpl`, `docs/`):**
  - Update offline tests to verify `POST` (with `Idempotency-Key` replay and
    `409 already_exists` fail-closed without mutation) and `PATCH` (minimal
    changed-field body, `Safe: true` retry, and `404 not_found` without silent
    recreation).
  - Update `templates/index.md.tmpl`'s idempotency note (auth endpoint updates
    now use repeatable `PATCH` rather than keyed `PUT` upsert) and regenerate
    `docs/` with `just docs`.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, offline
tests verify `POST`/`PATCH` wire behavior, and staging acceptance (`just acc`)
passes once deployed.

## Waiting

- moq-dev/moq.pro: `POST` and `PATCH` on `/v1/projects/{pid}/auth/endpoint` (tracked in [moq-dev/moq.pro#7938](https://github.com/moq-dev/moq.pro/issues/7938) / `quest/m2/auth-endpoint-post-patch.md`) must be live on `api.kixel.ai` and `api.kixel.wtf` and published in `https://doc.kixel.ai/api.json`. Cleared once `curl -sf https://doc.kixel.ai/api.json | jq -e '.paths["/v1/projects/{pid}/auth/endpoint"] | has("post") and has("patch")'` exits 0.

## Related

- [Harden rotation version/overlap guards, origin stability, and auth-endpoint create safety](/quest/m0/harden-rotation-and-auth-create-guards.md) - ships the `v0.1.0` `GET` preflight guard that atomic `POST` supersedes
- [Anchor internal/client and mock tests to the /v1 OpenAPI 3.1 spec](/quest/m1/openapi-contract-alignment.md) - OpenAPI codegen and validated fake `/v1` server cover the new `POST`/`PATCH` routes

## Required

- [Harden rotation version/overlap guards, origin stability, and auth-endpoint create safety](/quest/m0/harden-rotation-and-auth-create-guards.md) - removes the `GET` preflight that this atomic migration supersedes
