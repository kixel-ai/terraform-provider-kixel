# [S] Add kixel_stream_key resource

## Goal

Eliminate dashboard click-ops for static RTMPS and SRT ingest credentials by
managing project stream keys (`kixel_stream_key`) declaratively over
`/v1/projects/{pid}/stream-keys`, with zero-downtime replacement and strictly
read-only `Read` refreshes.

Non-goals: calling audited `POST /v1/projects/{pid}/stream-keys/{id}/reveal` on
`Read` (requires `write` role and logs an audit event on every plan/refresh),
or minting short-lived media-token-scoped stream keys from Terraform.

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Ship `kixel_stream_key` in `m1` immediately without waiting for
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) or post-`v0.1.0` demand
  validation, matching the updated `VISION.md` zero-dashboard North Star.
  (Rejected: deferring live `/v1/projects/{pid}/stream-keys` endpoints until
  after `v0.1.0` dogfooding.)
- ✅ Capture `secret` (RTMPS `mks_...`) and `passphrase` (SRT passphrase) once
  on `POST` and keep `Read` strictly on `GET /v1/projects/{pid}/stream-keys/{id}`
  (never calling `POST .../reveal`), matching `kixel_signing_key`,
  `kixel_webhook`, and `kixel_project_token` so `terraform plan` stays
  read-only and audit-clean. (Rejected: auto-revealing secrets on `Read`.)
- ✅ Share a canonical RFC 3339 semantic-equality custom type and plan modifier
  (`internal/provider/rfc3339.go`) with
  [api-token-resources.md](/quest/m1/api-token-resources.md) (create if absent,
  reuse if already landed). (Rejected: duplicating timestamp normalization per
  resource or triggering spurious replacement on `+00:00` vs `Z`.)

Implementation:

- **Wire types / ops (`tools/wire/main.go`, `internal/client/*_gen.go`):**
  - Generate `StreamKey`, `StreamKeyInput`, and `RevealedStreamKey` (plus typed
    `createStreamKey`, `getStreamKey`, `deleteStreamKey` ops if
    [typed-openapi-client-and-cleanup.md](/quest/m0/typed-openapi-client-and-cleanup.md)
    has landed) from `api/openapi.json`.
- **Resource (`internal/provider/stream_key_resource.go`, `internal/provider/rfc3339.go`, `internal/provider/provider.go`):**
  - `/v1` stream keys expose `POST` (with `Idempotency-Key`), `GET`, and
    `DELETE` (no `PATCH`), and allow up to 4 keys per path, so every input
    carries `RequiresReplace()` and `lifecycle { create_before_destroy = true }`
    rotates ingest keys with zero downtime.
  - Attributes:
    - `project_id`: Required, String, `RequiresReplace`, `projectIDValidator`.
    - `path`: Required, String, `RequiresReplace`,
      `trimmedStringValidator{name: "stream key path"}`,
      `stringvalidator.LengthAtLeast(1)`.
    - `label`: Optional, Computed, Default `""`, `RequiresReplace`,
      `trimmedStringValidator{name: "label"}`.
    - `expires_at`: Optional, String, `RequiresReplace`, using the canonical
      RFC 3339 semantic-equality type + plan modifier (`time.Parse(time.RFC3339Nano, ...)`)
      so equivalent UTC spellings do not trigger replacement.
    - Computed (`UseStateForUnknown`): `id` (`mk_...`, SRT `streamid`),
      `secret` (`Sensitive: true`, RTMPS key `mks_...`; `null` after import),
      `passphrase` (`Sensitive: true`, SRT passphrase; `null` after import),
      `created_at`. Omit `signingKeyId` (always `null` for API-token-created
      keys).
  - `Create`: send `POST /v1/projects/{pid}/stream-keys` with
    `Idempotency-Key`. If the response omits `secret` or `passphrase`, attempt
    `DELETE` when `id` is present and fail loud with actionable cleanup details
    (matching `webhookResource.Create`).
  - `Read`: `GET /v1/projects/{pid}/stream-keys/{id}`; treat `404` (deleted or
    expired) as `RemoveResource`; preserve `secret` and `passphrase` from state.
  - `Delete`: `DELETE /v1/projects/{pid}/stream-keys/{id}`, treating `404` as
    success.
  - `ImportState`: `<project_id>/<stream_key_id>`, leaving `secret` and
    `passphrase` `null`.
  - Register in `internal/provider/provider.go`.
- **Tests, examples, and docs:**
  - Add `/v1/projects/{pid}/stream-keys*` routes to `mockV1` (OpenAPI 3.1
    validated), plus offline tests for create, RFC 3339 semantic equality,
    import (`secret`/`passphrase` null, never calling `/reveal`), `404` expiry
    drift, missing-secret cleanup, and replacement.
  - Add live staging `TestAccStreamKey` in `internal/provider/resources_test.go`
    (create, `ImportStateVerify` ignoring `secret`/`passphrase`, replace on
    `label`/`path` change, destroy).
  - Add `examples/resources/kixel_stream_key/{resource.tf,import.sh}`, update
    `README.md`, `templates/index.md.tmpl` (documenting `create_before_destroy`
    rotation), and OpenAPI coverage maps if present, then run `just docs`.

Verification: `just ci` passes on Terraform and OpenTofu with zero drift, and
live staging `TestAccStreamKey` passes.

## Related

- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - shares canonical RFC 3339 `expires_at` semantic-equality helper
- [Add kixel_org_billing_settings resource](/quest/m1/org-billing-settings-resource.md) - sibling `m1` zero-dashboard resource
