# [S] Add typed HTTP client helpers, tri-state merge-patch encoding, and structured API error hints

## Goal

Replace untyped `map[string]any` wire payloads, verbose `client.Request{...}`
verb boilerplate, and ad-hoc `errors.As` status/code switches across every
resource and data source with typed generic HTTP verb helpers, compile-time
checked Go `omitzero` request/merge-patch structs in `internal/client/types.go`,
and structured error matching, while deleting dead `client.Find` and
value-copying `Client.WithMaxPages`.

## Plan

Decided 2026-12-26 (W8-P6 structural simplification audit):

- ✅ Encode RFC 7396 merge-patch payloads with two small generic `omitzero`
  wrappers (`Opt[T]` for non-nullable fields and `Patch[T]` for nullable
  fields) using Go 1.26's standard `encoding/json` `omitzero` tag instead of
  keeping `map[string]any` bags (rejected: `map[string]any`, which compiles
  silently on typoed camelCase wire keys that `/v1` refuses with `400`, mixes
  wire field names into every resource file, and cannot prevent invalid
  `{"name": null}` patches at compile time).
- ✅ Expose thin generic verb helpers (`Get`, `Create`, `Patch`, `PutSafe`,
  `PutIdempotent`, `PostSafe`, `Delete`) over `Client.Do` rather than
  replacing `Client.Do` (rejected: hiding `Client.Do`, because callers with
  custom headers/options or transport-level concurrency flags still need a clean
  single request primitive underneath).
- ✅ Delete `client.Find` and collapse `each` directly into `client.List` once
  all resources use single-item `GET`, and remove the value-receiver
  `Client.WithMaxPages` (rejected: keeping dead pagination search code and a
  value-receiver copy method that triggers `go vet` `copylocks` as soon as
  `Client` carries mutex-guarded concurrency state).

Implementation:

- **Tri-state merge-patch & request types (`internal/client/patch.go`,
  `internal/client/types.go`):**
  - Add two zero-dependency generic JSON wrappers leveraging Go 1.24+
    `omitzero` (defining `IsZero() bool` and `MarshalJSON() ([]byte, error)` on
    **value receivers** so `encoding/json` invokes both on struct fields):
    - `Opt[T any]` (2-state: unset -> omitted via `IsZero() bool`, set ->
      marshals `T`, including zero values such as `""`, `false`, `0`, and `[]`;
      normalizes `nil` slices to `[]` via `OptSlice` so empty sets never encode
      as `null`). Non-nullable `/v1` fields (such as `name`, `label`, `enabled`,
      `prefix`, `readable`, `url`, `events`) use `Opt[T]`, making accidental
      `null` patches unrepresentable at compile time.
    - `Patch[T any]` (3-state: unset -> omitted via `IsZero() bool`,
      `PatchNull[T]()` -> JSON `null`, `PatchValue(v)` -> JSON `v`). Nullable
      `/v1` merge-patch fields (such as `retentionDays`, `bucketId`, `token`,
      `remote`, `language`) use `Patch[T]` so clearing a field explicitly emits
      `null` while untouched fields stay absent.
    - Provide `IsSet() bool` on both wrappers so patch structs expose a
      `HasChanges() bool` check before calling `PATCH`.
  - Define typed `*CreateInput`, `*PutInput`, and `*PatchInput` structs in
    `internal/client/types.go` for every `/v1` write endpoint (`Project`,
    `PublicAccess`, `SessionLimits`, `AuthEndpoint`, `Bucket`,
    `BucketCredentials`, `RecordingRule`, `SigningKey`, `SigningKeyImport`,
    `SyncTarget`, `Webhook`) so the entire `/v1` wire contract — both request
    and response shapes — has one compile-time-checked home.
- **Typed HTTP verb helpers & dead-code removal (`internal/client/client.go`):**
  - Add optional `RequestOption` (`func(*Request)`) support (e.g.,
    `WithQuery(url.Values)`) and generic verb helpers wrapping `c.Do`:
    - `Get[T any](ctx, c, path, opts...) (T, error)`
    - `Create[T any](ctx, c, path, body, opts...) (T, error)` — automatically
      attaches `IdempotencyKey: NewIdempotencyKey()`, making forgotten create
      idempotency keys impossible.
    - `Patch[T any](ctx, c, path, body, opts...) (T, error)` for `PATCH`
      responses that return the updated entity, and
      `PatchNoContent(ctx, c, path, body, opts...) error` when `Out == nil`
      (such as `PATCH /limits` or disable-before-delete).
    - `PutIdempotent[T any](ctx, c, path, body, opts...) (T, error)` —
      automatically attaches `IdempotencyKey: NewIdempotencyKey()` (for
      secret-returning creates like `PUT /auth/endpoint`).
    - `PutSafe[T any](ctx, c, path, body, opts...) (T, error)` and
      `PostSafe[T any](ctx, c, path, body, opts...) (T, error)` — explicitly set
      `Safe: true` for repeatable `PUT` updates and read-like `POST` reveals
      (`/keys/{id}/private`, `/stream-keys/{id}/reveal`).
    - `Delete(ctx, c, path, opts...) error` and
      `DeleteIfExists(ctx, c, path, opts...) error` (treats `404` as `nil`).
  - Extract `decodeAPIError(status int, header http.Header, data []byte, token string) *Error`
    from `Client.Do`'s retry loop so error decoding stays cleanly separated from
    retry scheduling and remains composable with transport/redaction hardening.
  - Add `IsStatus(err error, status int) bool` and `AsError(err error) (*Error, bool)`
    alongside `IsNotFound` and `HasCode` so callers inspect HTTP status and API
    code without repeating `errors.As` boilerplate or matching error strings.
  - Delete dead `client.Find` (all resources now use single-item `GET`),
    collapse `each` directly into `client.List[T]`, and delete the unused
    value-receiver `Client.WithMaxPages` (setting `c.maxPages` directly in
    package-internal pagination tests instead of copying `Client` by value).
- **Adopt typed client helpers across `internal/provider/`:**
  - Replace all `map[string]any` request/patch bodies and verbose
    `r.client.Do(ctx, client.Request{...})` calls across every resource, data
    source, and the acceptance test sweeper (`internal/provider/provider_test.go`)
    with the typed `client.Get`/`Create`/`Patch`/`Put*`/`PostSafe`/`Delete*`
    helpers and typed input structs.
- **Unit tests (`internal/client/client_test.go`):**
  - Test `Opt[T]` and `Patch[T]` JSON serialization across all states (unset
    omitted, zero values `""`/`false`/`0`/`[]` serialized, `PatchNull`
    serialized as explicit `null`, `OptSlice(nil)` serialized as `[]`).
  - Test `Create` and `PutIdempotent` always send a valid `Idempotency-Key`,
    `PutSafe` and `PostSafe` retry transient `503`s, `DeleteIfExists` swallows
    `404` while returning `403`/`409`/`500`, and `IsStatus`/`AsError` work
    through wrapped errors.

Verification: `just ci` passes with zero `map[string]any` wire payloads left in
`internal/provider/` and all unit/mock tests green.

## Required

- [Sync projects and add public access, limits, and auth endpoint](/quest/m0/v2-contract-sync/projects-access-limits.md) - settles `/v1` project, public access, limits, and auth endpoint contracts
- [Sync signing keys, sync targets, and webhooks to v2](/quest/m0/v2-contract-sync/keys-sync-webhooks.md) - switches signing keys and sync targets off `client.Find` onto single-item `GET`
- [Add standalone buckets and sync recording rules, recordings, and usage](/quest/m0/v2-contract-sync/buckets-recordings-usage.md) - switches recording rules off `client.Find` onto single-item `GET` and adds `kixel_bucket`

## Related

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - cuts over endpoints and staging acceptance on top of the settled `/v1` client
- [Collapse repeated resource CRUD plumbing, state mappers, and shared schema helpers](/quest/m0/unify-provider-crud-and-helpers.md) - builds provider-side CRUD and patch-diff helpers on these typed client APIs
- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - inherits typed `Create`, `PostSafe`, `Get`, and `DeleteIfExists` helpers
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - inherits typed `Create`, `Get`, and `DeleteIfExists` helpers
- [Add kixel_transcode_rule and kixel_transcribe_rule resources](/quest/m1/transcode-and-transcribe-rules.md) - inherits `Opt[T]`/`Patch[T]` typed merge-patch structs
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - inherits typed `Create` (`Idempotency-Key`) for `POST .../rotate`
