# [S] Harden HTTP transport, redirect safety, empty-body guards, and concurrent 429 pacing

## Goal

Eliminate connection-pool starvation and stale keep-alive EOFs under
Terraform's default `-parallelism=10`, refuse silent 3xx redirects and empty
2xx decode bodies that corrupt state with zeroed structs, prevent lockstep
`429 Retry-After` thundering herds and BYOB probe `IN_FLIGHT = 2` thrashing,
and scrub bearer tokens and credentialed URLs from all client and provider
error diagnostics.

## Plan

Decided 2026-12-26 (W8-P5 resilience & protocol audit):

- ✅ Refuse all 3xx redirects with `CheckRedirect: ErrUseLastResponse` instead
  of following redirects (rejected: Go's default redirect follower, which turns
  `301`/`302` `POST /projects` into `GET /projects`, drops the JSON body,
  strips or misroutes `Authorization`, and lets `json.Unmarshal` silently
  succeed with a zeroed `Project{ID: ""}`).
- ✅ Add a client-side per-project probe semaphore (`IN_FLIGHT = 2`, matching
  `moq-dev/moq.pro` `rs/api/src/v1/probes.rs`) and positive jitter above
  `Retry-After` floors rather than only increasing retry counts (rejected:
  higher retry counts alone, because `max(delay, floor)` strips jitter whenever
  `Retry-After` dominates and wakes all 10 Terraform goroutines in lockstep).
- ✅ Scope the shared client `429` cooldown gate strictly to non-probe `429`
  responses (rejected: global cooldown on every `429`, which would let one
  project's slow BYOB bucket probe stall unrelated projects).

Implementation:

- **Tuned `http.Transport` & timeouts (`internal/client/client.go`):**
  - Replace the default nil `Transport` (whose `MaxIdleConnsPerHost = 2`
    starves 8 of 10 parallel Terraform workers and whose `IdleConnTimeout =
    90s` outlives `moq-api`'s 10 s keep-alive and AWS ALB's 60 s idle timeout,
    causing mid-flight stale-socket `EOF` on non-idempotent `PATCH`es) with a
    cloned `http.DefaultTransport` configured with `MaxIdleConns: 64`,
    `MaxIdleConnsPerHost: 32`, `IdleConnTimeout: 30 * time.Second`,
    `DialContext` timeout `10 * time.Second`, `TLSHandshakeTimeout: 10 *
    time.Second`, and `ResponseHeaderTimeout: 30 * time.Second`, while keeping
    per-attempt `http.Client.Timeout: 60 * time.Second`.
- **Redirect refusal & empty-body decode guard (`internal/client/client.go`):**
  - Set `CheckRedirect: func(*http.Request, []*http.Request) error { return
    http.ErrUseLastResponse }` on `Client.http`. Treat any `3xx` response as an
    immediate permanent error naming the redacted `Location` header (no
    userinfo/query secrets) and advising the caller to fix `endpoint`.
  - When `res.StatusCode < 300 && r.Out != nil && len(data) == 0`, return an
    explicit error (`unexpected empty response body`) instead of returning
    `nil` with a zeroed output struct (`ID == ""`, `Secret == ""`).
- **Narrowed retryable errors (`internal/client/client.go`):**
  - Narrow `retryable()`'s `status >= 500` catch-all to transient server
    statuses (`500`, `502`, `503`, `504`) so permanent `5xx` codes such as
    `507` or `511` fail immediately.
  - Before retrying a transport error from `c.send()`, fail immediately on
    permanent client-side errors (`x509.UnknownAuthorityError`,
    `x509.CertificateInvalidError`, `x509.HostnameError`, unsupported URL
    scheme) instead of sleeping through all 6 backoff attempts.
- **Anti-thundering-herd `Retry-After` jitter, probe concurrency gate, and
  shared `429` cooldown (`internal/client/client.go`):**
  - Fix `Client.wait()` so when `floor > 0` (`Retry-After`), positive jitter is
    added *above* `floor` (e.g., `floor + rand.N(min(floor/4+1, 500ms))`,
    respecting `ctx.Done()`) rather than `max(jitteredBackoff, floor)` collapsing
    every concurrent goroutine onto the exact same millisecond.
  - Add an optional `ProbeProject string` field on `client.Request` backed by a
    per-project semaphore of capacity `2` (`rs/api/src/v1/probes.rs`
    `IN_FLIGHT = 2`, acquired with `ctx.Done()` cancellation) so parallel
    `kixel_bucket` creates, updates, and credential rotations under
    `-parallelism=10` serialize cleanly client-side instead of thrashing `429`.
    Wire `ProbeProject: pid` on `kixel_bucket` probe calls if `kixel_bucket`
    has already landed (otherwise `buckets-recordings-usage.md` wires it).
  - Add a mutex-guarded `cooldownUntil time.Time` on `Client`, updated only
    when a non-probe request (`r.ProbeProject == ""`) receives `429` with
    `Retry-After <= c.maxWait`. Before sending a non-probe request, if
    `time.Now() < cooldownUntil`, wait until `cooldownUntil` plus small
    positive jitter (cancellable via `ctx`) so sibling goroutines during a
    large `terraform refresh` pause cleanly instead of hammering `/v1`'s
    `300 req/10s` burst budget.
- **Secret redaction & attribute-path routing (`internal/client/client.go`,
  `internal/provider/provider.go`):**
  - Truncate raw non-JSON error snippets in `Client.Do` (e.g. 512 bytes with an
    ellipsis) so a 16 MiB proxy/WAF HTML error page never floods Terraform
    diagnostics.
  - Scrub `c.token` (if non-empty) from any non-JSON response snippet or
    returned transport error string, and in `client.New` use `u.Redacted()` (or
    omit the raw string when it contains userinfo or a `kixel_`/`moqpro_` token
    prefix) so mispasted credentials never print to stdout or CI logs.
  - Fix `provider.Configure` (`internal/provider/provider.go`) so token errors
    from `client.New` attach to `path.Root("token")` instead of always
    attaching to `path.Root("endpoint")`.
- **Unit tests (`internal/client/client_test.go`, `internal/provider/`):**
  - Test `301`/`302`/`308` redirect refusal (asserting `POST` is never
    converted to `GET` and `Authorization` is never sent to the redirect host).
  - Test empty `200`/`204` body with `r.Out != nil` returns an explicit error.
  - Test permanent TLS/scheme errors fail on attempt 1, and `507`/`511` do not
    retry while `500`/`502`/`503`/`504` retry on safe requests.
  - Test `wait()` spreads wakeups above `floor` (`Retry-After`) rather than
    returning exact `floor`.
  - Test 10 concurrent `ProbeProject: "p1"` calls against a mock server
    enforcing `IN_FLIGHT = 2` (asserting max observed concurrency <= 2, zero
    `429`s, and independent concurrency for `"p2"`).
  - Test shared non-probe `429` cooldown pauses sibling goroutines and honors
    `ctx` cancellation.
  - Test secret redaction: echoing-body `500` containing `c.token`, oversized
    HTML error body truncation, userinfo in `endpoint`, and `path.Root("token")`
    routing on malformed tokens.

Verification: `go test -race -v ./internal/client/... ./internal/provider/...`
and `just ci` pass.

## Required

- [Harden HTTP client retries, Retry-After, and pagination](/quest/m0/client-resilience.md) - establishes `Request.Safe`, `RetryAfter` parsing, and the 6-attempt retry budget

## Related

- [Add standalone buckets and sync recording rules, recordings, and usage](/quest/m0/v2-contract-sync/buckets-recordings-usage.md) - sets `ProbeProject` on `kixel_bucket` probe calls
