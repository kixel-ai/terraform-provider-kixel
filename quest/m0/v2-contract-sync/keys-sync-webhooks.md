# [M] Sync signing keys, sync targets, and webhooks to v2

## Goal

Sync `kixel_signing_key`, `kixel_sync_target`, and `kixel_webhook` to the settled
`/v1` contract, switch their reads to single-item `GET`s, fix all post-import,
destructive-replace, validation, and silent-drift bugs, and add offline
`httptest` provider tests.

## Plan

Advances [#8](https://github.com/kixel-ai/terraform-provider-kixel/issues/8)
(closed by [kixel-cutover.md](/quest/m0/v2-contract-sync/kixel-cutover.md)).
Decided 2026-12-25 (`quest-plan`, maintainer delegated decisions):

- ✅ Keep standard `Sensitive: true` + normalized origin drift detection for
  `kixel_sync_target.url` and `kixel_webhook.url` rather than requiring Terraform
  1.11+ `WriteOnly: true` + `*_version` attributes pre-1.0 (rejected: forcing
  version-bump boilerplate and dropping Terraform/OpenTofu < 1.11 support;
  additive `*_wo` attributes remain possible post-1.0).
- ✅ Make `kixel_signing_key.label` mutable in place via `PATCH /v1/projects/{pid}/keys/{id}`
  instead of forcing destructive key replacement (rejected: keeping
  `RequiresReplace()` on `label`, which invalidates active tokens on a label
  edit).

Implementation:

- **`internal/provider/signing_key_resource.go` & `internal/client/types.go`:**
  - Narrow `algorithm` `OneOf` to `ES256`, `ES384`, `HS256`; drop `publish`
    and `subscribe` create inputs (`createKey` rejects unknown fields).
  - Decode `Key.PublicKey` as `json.RawMessage` (NOT `string`: `SigningKey.publicKey`
    is a JSON object on the wire, whereas `ImportInput.publicKey` is a JSON
    string) and `Key.Label` as non-null `string` (`Default: ""`, matching `/v1`).
    Expose the server's returned public JWK as a separate `Computed`
    `public_jwk` string attribute (populated for both generated and imported
    keys), while keeping user-supplied `public_key` preserved from config/state
    and never overwritten with the API's mutated JWK (which adds a server-minted
    `kid` and canonicalizes fields — overwriting `public_key` would cause an
    infinite `RequiresReplace` loop on imported keys that omit `kid`).
  - Switch `Read` from `client.Find` to `GET /v1/projects/{pid}/keys/{id}`;
    remove from state on `404` on either the key read or the symmetric private
    key fetch.
  - Switch `Update` to `PATCH /v1/projects/{pid}/keys/{id}` sending only
    changed `label` and/or `enabled`; skip the API call when neither changed
    (fixing the post-import `409 invalid_state` bug on `public_key` keys).
  - Switch `Delete` to direct `DELETE /v1/projects/{pid}/keys/{id}` (no prior
    disable call needed, eliminating the disable-then-fail-delete partial
    failure). Surface a clear diagnostic on `409 invalid_state` if someone
    imports and tries to delete the project's managed Dashboard previews key.
  - Read `privateKey` directly from `POST /v1/projects/{pid}/keys` on create
    (v2 returns it for both `HS256` and asymmetric keys, eliminating the extra
    create-time fetch); for post-import `Read` of symmetric keys, call
    `POST /v1/projects/{pid}/keys/{id}/private` with `Safe: true` so transient
    `503`/connection drops retry cleanly, and map response fields `revokedAt`,
    `canSign`, `managed`, `publicKey` (`public_jwk`).
  - Validate `public_key` parses as JWK JSON (or base64url JWK), rejects all
    private/symmetric secret parameters (`d`, `k`, `p`, `q`, `dp`, `dq`, `qi`,
    `oth`) and `kty: "oct"` (keeping non-sensitive `public_key` strictly for
    asymmetric public keys so secrets never print in plan output), and uses
    JSON semantic equality so formatting changes never replace the key.
    Validate `label` (trimmed, max 100 chars, `Default: ""` so server-side
    `trim()` never causes inconsistent-apply diffs) and `project_id` non-empty
    without `/`. Warn in `enabled`'s description that disabling a signing key
    permanently deletes all stream keys created by its media tokens, even if
    re-enabled later.
- **`internal/provider/sync_target_resource.go` & `internal/client/types.go`:**
  - Update schema to `project_id`, `id`, `url` (required, sensitive, trimmed
    HTTPS public-host validator rejecting own relays and checking Cloudflare
    draft + token path so server-side `trim()` never causes inconsistent-apply
    diffs), `prefix` (optional/computed canonical string, default `""`,
    rejecting leading/trailing `/` so server-side `trim_matches('/')` never
    causes inconsistent-apply diffs), `label` (optional/computed trimmed string,
    default `""`, max 100 chars), `enabled` (optional/computed bool, default
    `true`), `origin`, `created_at`, `updated_at`. Drop `kind`,
    `publish_prefixes`, `expectedUpdatedAt`, `publish_configured`, and
    `publish_origin`.
  - Switch `Read` from `client.Find` to `GET /v1/projects/{pid}/sync/targets/{id}`
    and detect out-of-band `url` drift by comparing normalized origin against
    `target.Origin` (including stripping default `:443`).
- **`internal/provider/webhook_resource.go` & `internal/client/types.go`:**
  - Update schema to `project_id`, `id`, `url` (required, sensitive, HTTPS
    public-host validator rejecting IP literals, userinfo, fragment, and
    untrimmed whitespace), `events` (`OneOf` the 6 `/v1` events:
    `broadcast.started`, `broadcast.ended`, `recording.started`,
    `recording.ready`, `recording.failed`, `recording.deleted`), `enabled`
    (sent directly in `POST /webhooks`, removing the 2-call create-then-disable
    flow), `origin`, `previous_secret_expires_at`, `secret` (`null` when empty,
    never `""`). Drop `prefix` and `format`.
  - Read `h.Origin` (the API never returns `url` on read/update) and fix
    `withheld()` in `Read` to normalize default `:443` ports before comparing
    origins so refreshes preserve the known URL when the origin matches. In
    `Update`, drop the legacy `!withheld(...)` guard on `url`: whenever
    `!plan.URL.Equal(state.URL)` (including the first apply after import when
    state holds only the withheld origin), always send `url` in `PATCH
    /v1/projects/{pid}/webhooks/{id}` (still skipping `PATCH` when
    `len(patch) == 0`, e.g., when nothing changed).
- **Tests, examples, docs:**
  - Add offline `httptest` provider tests covering CRUD, import, post-import
    apply (including a path-only `url` change on the same origin sending
    `PATCH` with `url`), `:443` origin handling, out-of-band origin drift, JWK
    private-key rejection & formatting stability, invalid events/URLs, and
    `404`/`409`/`503`.
  - Update `TestAccSigningKey`, `TestAccSyncTarget`, `TestAccWebhook`,
    affected `examples/`, and regenerate `docs/`.

Verification: `just ci` passes with offline mock tests covering all 3
resources.
