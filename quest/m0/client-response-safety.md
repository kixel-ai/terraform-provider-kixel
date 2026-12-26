# [XS] Refuse 3xx redirects, empty 2xx decode bodies, and raw/leaky client errors

## Goal

Fix three verified response-handling bugs in `internal/client/client.go`: refuse
silent 3xx redirects, fail loudly on empty 2xx response bodies when decoding
into a struct, and scrub/truncate error diagnostics so proxies cannot dump
16 MiB HTML pages or echo bearer tokens.

## Plan

Decided 2026-12-26 (W8-P7 adversarial prune of W8-P5):

- ✅ Refuse every 3xx redirect unconditionally via
  `CheckRedirect: http.ErrUseLastResponse` instead of following same-origin or
  `307`/`308` redirects (rejected: Go's default redirect follower, which turns
  `301`/`302` `POST` into `GET`, drops the request body, and can strip or
  misroute `Authorization`, as well as partial same-origin/307/308 followers —
  `/v1` endpoints should never redirect, so misconfigured `endpoint` values
  should fail loud immediately).
- ✅ Keep `retryable()`'s existing `status >= 500` catch-all (excluding `501`
  and `505`) rather than switching to a `500`/`502`/`503`/`504` allowlist
  (rejected: narrow 5xx allowlist, which stops retrying Cloudflare `520`–`524`
  transient origin errors and drifts from `templates/index.md.tmpl`).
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
    on `Client.http`. (An unparsable `Location` header that Go rejects before
    invoking `CheckRedirect` is out of scope.)
  - Treat any `3xx` response as an immediate permanent error (never retried)
    naming the redacted `Location` (scheme, host, and path only — no userinfo,
    query, or fragment) and advising the caller to fix `endpoint`.
- **Empty 2xx body guard (`internal/client/client.go`):**
  - When `res.StatusCode < 300 && r.Out != nil && len(data) == 0`, return an
    explicit error (`unexpected empty response body`) instead of returning
    `nil` with a zeroed output struct (`ID == ""`, `Secret == ""`).
- **Token scrubbing and raw error truncation (`internal/client/client.go`):**
  - Scrub `c.token` (when non-empty, replacing with `[REDACTED]`) across every
    `apiErr.Message` — both parsed JSON error envelopes and the raw-body
    fallback path (including valid JSON missing `code`) — **before** truncating,
    so a token crossing the 512-byte boundary never partially leaks.
  - Truncate raw-body fallback `apiErr.Message` snippets to 512 bytes
    (UTF-8-safe, with an ellipsis) so a proxy or WAF HTML error page never
    dumps up to 16 MiB into Terraform diagnostics.
  - Leave returned Go transport errors unwrapped/untouched so `errors.Is`
    chains (`io.ErrUnexpectedEOF`, `context.Canceled`) stay intact.
- **Unit tests (`internal/client/client_test.go`):**
  - Test `301`/`302`/`308` redirect refusal (asserting `POST` is never turned
    into `GET`, `Authorization` is not sent to the redirect target, and
    `Location` query/userinfo are omitted from the error).
  - Test empty `200`/`204` body with `r.Out != nil` returns an error (while
    `r.Out == nil` still succeeds).
  - Test token scrubbing and truncation across an echoing raw HTML `500`
    (including a token spanning byte 512), a JSON error body without `code`
    containing `c.token`, and a JSON error envelope whose `message` echoes
    `c.token`.

Verification: `just ci` passes with `go test -race -v ./internal/client/...`.
