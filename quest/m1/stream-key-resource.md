# [S] Add kixel_stream_key resource for RTMPS and SRT ingest

## Goal

Let DevOps engineers declaratively provision and rotate stored RTMPS and SRT
encoder stream keys (`POST`/`GET`/`DELETE /v1/projects/{pid}/stream-keys` and
`POST .../reveal`) in Terraform and OpenTofu, with clean `terraform import`
secret recovery and documented two-resource zero-downtime rotation.

## Plan

Verified against `moq-dev/moq.pro` `rs/api-schema/src/v1/stream_keys.rs` and
`rs/api/src/v1/stream_keys.rs`:

- **Client types (`internal/client/types.go`):**
  - Add `StreamKey` (`id`, `path`, `label`, `signingKeyId`, `expiresAt`,
    `createdAt`) and `RevealedStreamKey` (embedded `StreamKey` plus `secret`
    and `passphrase`).
- **New `kixel_stream_key` resource (`internal/provider/stream_key_resource.go`,
  registered in `provider.go`):**
  - Attributes:
    - `project_id` (`Required`, `RequiresReplace`, non-empty/no-slash
      validator).
    - `id` (`Computed`, `UseStateForUnknown` — public `mk_<pid>_<random>` SRT
      `streamid`).
    - `path` (`Required`, `RequiresReplace` — exact broadcast path relative to
      the project, 1–1024 bytes, canonical validator rejecting leading/trailing
      `/` and invalid prefix segments so server-side `trim_matches('/')` never
      causes `Provider produced inconsistent result after apply`).
    - `label` (`Optional`, `Computed`, `Default: ""`, `RequiresReplace`,
      trimmed-string validator max 100 chars so server-side `trim()` never
      causes inconsistent-apply diffs).
    - `expires_at` (`Optional`, `RequiresReplace`, RFC 3339 validator with
      instant-based semantic equality — e.g. `timetypes.RFC3339Type` — so
      non-UTC offsets like `+02:00` keep the configured string in state even
      though `/v1` returns UTC `Z`, preventing inconsistent-apply errors and
      spurious credential replacement; API rejects timestamps at or before
      `now` with `400`).
    - `signing_key_id` (`Computed`, `UseStateForUnknown` — always `null` for
      API-token-created keys; populated if importing a media-token-created key).
    - `created_at` (`Computed`, `UseStateForUnknown`).
    - `secret` (`Computed`, `Sensitive`, `UseStateForUnknown` — RTMPS stream
      key `mks_<pid>_<random>`).
    - `passphrase` (`Computed`, `Sensitive`, `UseStateForUnknown` — SRT
      passphrase).
  - CRUD & Import:
    - `Create`: `POST /v1/projects/{pid}/stream-keys` with `IdempotencyKey:
      client.NewIdempotencyKey()`; map `id`, `secret`, `passphrase`, and
      metadata directly from the `201 RevealedStreamKey` response. Surface
      actionable diagnostics on `409 limit_reached` (10,000 keys/project or 4
      keys/path; expired keys count until cleanup) and `400` past `expires_at`.
    - `Read`: `GET /v1/projects/{pid}/stream-keys/{id}`; remove from state on
      `404` (including after expiry cleanup). Only when `state.Secret.IsNull()`
      or `state.Passphrase.IsNull()` (as after `terraform import`), call
      `POST /v1/projects/{pid}/stream-keys/{id}/reveal` with `Safe: true` so
      normal refreshes do not emit spurious `stream_key.revealed` audit events
      or require `write:stream-keys`; remove from state if `reveal` returns
      `404`.
    - `Update`: unreachable because every configurable attribute is
      `RequiresReplace` (no `PATCH` endpoint exists).
    - `Delete`: `DELETE /v1/projects/{pid}/stream-keys/{id}` (ignore `404`).
    - `ImportState`: `project_id/id` via `importParts`, setting `secret` and
      `passphrase` to null so the subsequent `Read` reveals them cleanly.
  - Document that `DELETE` immediately disconnects active encoders on that key
    (so single-resource `create_before_destroy` replacement still drops active
    encoders during the same apply) and that a path holds up to 4 keys, so
    zero-downtime rotation uses two overlapping `kixel_stream_key` resources
    (add the new key, switch encoders over, then remove the old key in a
    subsequent apply).
- **Tests, examples, docs:**
  - Add offline `httptest` provider tests covering create, read (asserting
    `/reveal` is NOT called on ordinary refresh), import (asserting `/reveal`
    IS called once to hydrate `secret`/`passphrase`), `404` removal on
    expiration/deletion, `RequiresReplace` on `path`/`label`/`expires_at`,
    non-UTC RFC 3339 `expires_at` semantic equality against a UTC API response,
    canonical `path` and trimmed `label` validation, and `409 limit_reached`.
  - Add `TestAccStreamKey` to `internal/provider/resources_test.go`.
  - Add `examples/resources/kixel_stream_key/{resource.tf,import.sh}` showing
    RTMPS (`rtmps://cdn.kixel.ai:1935/live/${kixel_stream_key.encoder.secret}`)
    and SRT (`srt://cdn.kixel.ai:877?streamid=${kixel_stream_key.encoder.id}&passphrase=${kixel_stream_key.encoder.passphrase}`)
    composition plus two-resource overlap rotation, update the ingest and
    rotation Registry guides in `templates/guides/` if present, and run `just
    docs`.

Verification: `just ci` passes with offline mock tests and example schema
checks covering `kixel_stream_key`.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - builds on the renamed `kixel_*` provider, `mock_test.go` harness, and `kixel.ai` defaults

## Related

- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - includes `kixel_stream_key` in `llms.txt` and validated Registry guides
