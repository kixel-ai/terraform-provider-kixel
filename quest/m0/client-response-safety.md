# [XS] Refuse 3xx redirects, empty 2xx decode bodies, and raw/leaky client errors

## Goal

Fix four verified response-handling bugs in `internal/client/client.go`: refuse
silent 3xx redirects, fail loudly on empty 2xx response bodies when decoding
into a struct, truncate and token-scrub raw non-JSON error diagnostics, and
allowlist retryable 5xx statuses.

## Plan

Decided 2026-12-26 (W8-P7 adversarial prune of W8-P5):

- ✅ Refuse all 3xx redirects with `CheckRedirect: http.ErrUseLastResponse`
  instead of following redirects (rejected: Go's default redirect follower,
  which turns `301`/`302` `POST` into `GET`, drops the request body, and can
  strip or misroute `Authorization` while decoding a zeroed struct).
- ✅ Keep `Client` simple and stateless rather than adding enterprise
  retry/backoff machinery (rejected: custom `http.Transport` pool/ALB
  micro-tuning, client-side per-project `ProbeProject` `IN_FLIGHT = 2`
  semaphores, global `429` cooldown mutexes, and custom `Retry-After` jitter
  math; `Client` already uses 6 retries with equal-jittered backoff and
  `Retry-After`, and `ValidateEndpoint` userinfo redaction plus
  `path.Root("token")` routing are already fixed on `main`).

Implementation:

- **Redirect refusal (`internal/client/client.go`):**
  - Set `CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }`
    on `Client.http`.
  - Treat any `3xx` response as an immediate permanent error (never retried)
    naming the redacted `Location` (scheme, host, and path only — no userinfo,
    query, or fragment) and advising the caller to fix `endpoint`.
- **Empty 2xx body guard (`internal/client/client.go`):**
  - When `res.StatusCode < 300 && r.Out != nil && len(data) == 0`, return an
    explicit error (`unexpected empty response body`) instead of returning
    `nil` with a zeroed output struct (`ID == ""`, `Secret == ""`).
- **Non-JSON error truncation and token scrubbing (`internal/client/client.go`):**
  - Truncate raw non-JSON `apiErr.Message` snippets to 512 bytes (UTF-8-safe,
    with an ellipsis) so a proxy or WAF HTML error page never dumps up to
    16 MiB into Terraform diagnostics.
  - Scrub `c.token` (when non-empty, replacing with `[REDACTED]`) from raw
    non-JSON error snippets and returned transport errors so an echoing proxy
    or transport error never leaks the bearer token.
- **Transient 5xx allowlist (`internal/client/client.go`):**
  - Replace `retryable()`'s `status >= 500` catch-all (and `501`/`505`
    blocklist) with an explicit transient allowlist (`500`, `502`, `504`, plus
    the existing `503` rule) so permanent `5xx` statuses like `507` or `511`
    fail immediately.
- **Unit tests (`internal/client/client_test.go`):**
  - Test `301`/`302`/`308` redirect refusal (asserting `POST` is never turned
    into `GET`, `Authorization` is not sent to the redirect target, and
    `Location` query/userinfo are omitted from the error).
  - Test empty `200`/`204` body with `r.Out != nil` returns an error (while
    `r.Out == nil` still succeeds).
  - Test oversized non-JSON error body truncation and `c.token` scrubbing on
    both echoing HTTP `500` bodies and transport errors.
  - Test `507`/`511` fail on attempt 1 while `500`/`502`/`503`/`504` still
    retry on safe requests.

Verification: `just ci` passes with `go test -race -v ./internal/client/...`.
