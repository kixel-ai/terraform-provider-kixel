# [S] Add zero-downtime secret rotation for webhooks and auth endpoints

## Goal

Enable in-place, dual-signed zero-downtime signing secret rotation for
`kixel_webhook` (`POST /v1/projects/{pid}/webhooks/{id}/rotate`) and
`kixel_auth_endpoint` (`POST /v1/projects/{pid}/auth/endpoint/rotate`) with
configurable `overlapSeconds` and idempotent retries, eliminating the
`kixel_auth_endpoint` singleton replacement outage and `create_before_destroy`
self-destruction trap.

## Plan

Decided 2026-12-26 (maintainer, `/quest-review`):

- ✅ Trigger dual-signed secret rotation via inline `secret_rotation_version` +
  `secret_rotation_overlap_seconds` attributes on `kixel_webhook` and
  `kixel_auth_endpoint` (rejected: separate rotation resources, which force
  callers to re-point secret outputs and leave `kixel_webhook.x.secret` stale).

Verified against `moq-dev/moq.pro` `rs/api/src/v1/webhooks.rs` (`rotate_project`)
and `rs/api/src/v1/access.rs` (`rotate_endpoint`):

- **Why replacement fails today:**
  - `kixel_auth_endpoint` manages a per-project singleton
    (`PUT`/`DELETE /v1/projects/{pid}/auth/endpoint`). Replacing it via
    `terraform apply -replace` deletes the live endpoint before recreating it
    (immediate auth outage with zero dual-signing overlap). Worse, pairing
    `-replace` with `lifecycle { create_before_destroy = true }` calls `PUT` on
    the existing singleton (which returns `secret: null`, failing `Create`) or
    would subsequently run `DELETE` against the live singleton!
  - Replacing `kixel_webhook` destroys its delivery history, provides zero
    dual-signed overlap on the same endpoint ID, and fails with `409
    limit_reached` when the project already holds 10 webhooks.
- **Client types (`internal/client/types.go`):**
  - Add `RotateSecretInput` (`overlapSeconds *int64`) and `RotatedSecret`
    (`secret`, `previousSecretExpiresAt`).
- **Implementation:**
  - Add optional `secret_rotation_version` (`String`, changing it triggers
    in-place `POST .../rotate`, never `RequiresReplace`) and
    `secret_rotation_overlap_seconds` (`Int64`, `0..=604800`, default `86400`,
    only sent when rotating) to both `kixel_webhook` and `kixel_auth_endpoint`.
  - Replace `stringplanmodifier.UseStateForUnknown()` on `secret` and
    `previous_secret_expires_at` with a custom `planmodifier.String` that
    returns early on create (`req.State.Raw.IsNull()`) and destroy
    (`req.Plan.Raw.IsNull()`), preserves prior state whenever
    `secret_rotation_version` is known-unchanged or removed (null), and marks
    both attributes `(known after apply)` whenever the planned
    `secret_rotation_version` is **`Unknown`** (e.g., driven by
    `time_rotating.x.rfc3339`) or non-null and different from prior state, so
    downstream secret-manager resources plan an update on rotation without
    spurious updates or unknown-value errors when `secret_rotation_version` is
    removed from config.
  - In `Read`, coalesce `secret_rotation_overlap_seconds` from `null` → `86400`
    (matching its schema default, since `/v1` does not store overlap settings)
    so `terraform import` never plans a spurious `null -> 86400` diff or fails
    `ImportStateVerify`.
  - In `Update`:
    - If non-rotation fields changed, run `PATCH /webhooks/{id}` or
      `PUT /auth/endpoint` (`Safe: true`) first and save the updated state
      **keeping the prior `secret_rotation_version`, `secret`, and
      `previous_secret_expires_at`** before calling `POST .../rotate`, so a
      partial failure never loses the first update or marks an uncompleted
      rotation as done.
    - When `plan.SecretRotationVersion` is non-null and differs from
      `state.SecretRotationVersion`, call `POST .../rotate` with
      `IdempotencyKey: client.NewIdempotencyKey()` and `{"overlapSeconds": ...}`
      so a transient network drop replays the same replacement `secret` instead
      of double-rotating and invalidating it.
    - Store `plan.SecretRotationVersion`, `RotatedSecret.Secret`, and
      `RotatedSecret.PreviousSecretExpiresAt` in state (if
      `plan.SecretRotationVersion` was removed / set to null and no API call
      ran, store null without calling `/rotate` and preserve all computed
      fields from `state` — `origin`, `secret`, `previous_secret_expires_at`,
      and `updated_at` — so no field is left `Unknown`).
  - Document in `kixel_auth_endpoint` that the resource is a per-project
    singleton — never use `create_before_destroy` replacement on it; bump
    `secret_rotation_version` to rotate with dual-signed Standard Webhooks
    overlap (or `secret_rotation_overlap_seconds = 0` for immediate cutover
    after a leak).
- **Tests, examples, docs:**
  - Add offline `httptest` provider tests for both `kixel_webhook` and
    `kixel_auth_endpoint` covering: ordinary updates preserving `secret` with
    zero `/rotate` calls, post-import `secret_rotation_overlap_seconds = 86400`
    fidelity with zero spurious diff, `Unknown` `secret_rotation_version` (e.g.
    `time_rotating`) marking `secret` and `previous_secret_expires_at` unknown,
    removing `secret_rotation_version` from config without calling `/rotate` or
    erroring on unknown computed fields, bumping `secret_rotation_version`
    calling `POST .../rotate` with `Idempotency-Key` and `overlapSeconds` and
    updating `secret` + `previous_secret_expires_at` in place, mid-body retry
    replaying the rotated secret, `overlapSeconds = 0` returning
    `previousSecretExpiresAt: null`, combined field+rotation update persisting
    partial state with the old `secret_rotation_version`/`secret` on rotate
    failure and asserting the next plan still triggers `/rotate`, and invalid
    `secret_rotation_overlap_seconds` (`< 0` or `> 604800`) failing `validate`.
  - Update `examples/`, update the rotation Registry guide in
    `templates/guides/` if present, and regenerate `docs/` via `just docs`.

Verification: `just ci` passes with offline mock tests covering zero-downtime
rotation on both resources.

## Required

- [Sync projects and add public access, limits, and auth endpoint](/quest/m0/v2-contract-sync/projects-access-limits.md) - adds `kixel_auth_endpoint`
- [Sync signing keys, sync targets, and webhooks to v2](/quest/m0/v2-contract-sync/keys-sync-webhooks.md) - syncs `kixel_webhook` to `/v1`

## Related

- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - documents zero-downtime secret rotation in Registry guides and `llms.txt`
