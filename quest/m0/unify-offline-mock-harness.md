# [S] Consolidate offline HTTP mock servers into one strict /v1 contract test harness

## Goal

Collapse the separate ad-hoc `httptest.NewServer` handlers created across the
parallel `v2-contract-sync` PRs (and repeated test-server setup in
`internal/client/client_test.go`) into one reusable stateful in-memory `/v1`
mock server and provider test harness that centrally enforces `/v1`'s strict
wire rules (`DisallowUnknownFields`, query-parameter allowlists, `Content-Type`,
and `Idempotency-Key` replay) alongside declarative fault injection.

## Plan

Decided 2026-12-26 (W8-P6 structural simplification audit):

- ✅ Enforce `/v1` wire strictness centrally in the shared mock server's
  request decoding middleware (`json.Decoder.DisallowUnknownFields()`,
  per-route query-parameter allowlists, `application/merge-patch+json` on
  `PATCH`, `application/json` on `POST`/`PUT`, `Authorization: Bearer` header,
  and `Idempotency-Key` replay on creates) rather than relying on individual
  tests to assert headers and JSON keys manually (rejected: per-test ad-hoc
  mock handlers, which drift from `/v1`'s `400` unknown-field refusal and
  duplicate in-memory CRUD maps and fault counters across every test file).
- ✅ Keep the mock harness strictly in `*_test.go` with Go's standard
  `net/http/httptest` and `http.ServeMux` Go 1.22+ method/path pattern routing
  (`"POST /v1/projects/{pid}/..."`) rather than pulling a mocking library
  (rejected: third-party HTTP mocking frameworks, which add dependencies and
  obscure exact HTTP wire behavior).

Implementation:

- **Unified stateful `/v1` mock server (`internal/provider/mock_test.go`):**
  - Implement a single `mockAPI` struct backed by a mutex-guarded in-memory
    store covering every settled `/v1` resource and data-source route
    (`projects`, `public-access`, `limits`, `auth/endpoint`, `buckets` +
    `credentials`, `recording/rules`, `recordings`, `usage`, `keys` + `import`
    + `private`, `sync/targets`, `webhooks`), registered via standard
    `http.ServeMux` `"METHOD /v1/..."` patterns.
  - Centralize strict `/v1` wire-contract middleware applied to every route:
    - Verify `Authorization: Bearer <token>` matches the test token.
    - Verify `Content-Type` (`application/merge-patch+json` for `PATCH`,
      `application/json` for `POST`/`PUT` with a body).
    - Decode JSON request bodies with `dec.DisallowUnknownFields()` and reject
      trailing tokens, returning `/v1`-shaped `400 invalid_request` envelopes on
      any unknown JSON field.
    - Check query parameters against each route's exact allowlist (e.g.,
      `?rule=`, `?limit=`, `?cursor=` on `/recordings`; `?granularity=`,
      `?from=`, `?to=`, `?meter=`, `?tier=`, `?limit=`, `?cursor=` on `/usage`),
      returning `400` on unknown query keys such as `?rule_id=`.
    - Implement an `Idempotency-Key` replay table for `POST` creates and keyed
      `PUT`s, returning the cached status/body on identical key replay (and
      `409` on key reuse with a different payload).
  - Add declarative fault injection and request-recording helpers:
    - `api.failNext(method, pathPattern, status, code, message, headers...)`
      and `api.failAt(callIndex, ...)` for cleanly testing `404`, `409`,
      `429 Retry-After`, `501`, `503`, and mid-body drops without custom
      atomic-counter switches in each test.
    - `api.requests(method, pathPrefix)` / `api.assertCallCount(t, ...)` for
      asserting zero `DELETE`/`POST` calls on updates, skipped no-op `PATCH`es,
      and exact query parameters.
  - Add reusable Terraform provider test helpers:
    - `newMockTest(t)` starting `httptest.NewServer` + `t.Cleanup(ts.Close)`
      and returning `(api, providerConfig)` so every test writes only the
      resource HCL under test instead of repeating `provider "kixel" { ... }`
      blocks and `ProtoV6ProviderFactories` setup.
    - Shared `importProjectID(resourceName)` alongside `importID(resourceName)`
      for singleton project-scoped resources.
- **Migrate all offline provider tests onto the single harness:**
  - Consolidate the mock handlers introduced across `projects-access-limits`,
    `keys-sync-webhooks`, and `buckets-recordings-usage` tests onto `mockAPI`,
    deleting duplicate per-file mock servers and JSON/error writer helpers.
- **Deduplicate `internal/client/client_test.go` test-server setup:**
  - Consolidate the repeated inline `httptest.NewServer` + `t.Cleanup` +
    `New(ts.URL+"/v1", ...)` blocks in `client_test.go` onto `testClient` (or a
    small `newTestClient(t, token, handler)` helper that preserves realistic
    backoff when requested vs zero `baseWait`).

Verification: `just ci` passes with every offline provider test and client test
running cleanly under `go test -race ./...`.

## Required

- [Sync projects and add public access, limits, and auth endpoint](/quest/m0/v2-contract-sync/projects-access-limits.md) - introduces the initial offline provider tests for projects, public access, limits, and auth endpoints
- [Sync signing keys, sync targets, and webhooks to v2](/quest/m0/v2-contract-sync/keys-sync-webhooks.md) - introduces offline provider tests for signing keys, sync targets, and webhooks
- [Add standalone buckets and sync recording rules, recordings, and usage](/quest/m0/v2-contract-sync/buckets-recordings-usage.md) - introduces offline provider tests for buckets, recording rules, recordings, and usage

## Related

- [Collapse repeated resource CRUD plumbing, state mappers, and shared schema helpers](/quest/m0/unify-provider-crud-and-helpers.md) - runs cleanly in parallel; tests verify refactored resources against strict `/v1` wire decoding
- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - adds `/stream-keys` routes to the shared `mockAPI`
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - adds `/tokens` routes to the shared `mockAPI`
- [Add kixel_transcode_rule and kixel_transcribe_rule resources](/quest/m1/transcode-and-transcribe-rules.md) - adds `/transcode/rules` and `/transcribe/rules` routes to the shared `mockAPI`
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - adds `/rotate` routes and idempotency-replay checks to the shared `mockAPI`
