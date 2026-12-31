# [S] Harden HTTP client retry policy, Retry-After handling, and diagnostic redaction

## Goal

Fix the inconsistent `503` retry policy on repeatable `PATCH` requests, fail
closed when a valid `Retry-After` header overflows `time.Duration`, and close
token-redaction and size-truncation gaps on JSON error envelopes and redirect
diagnostics in `internal/client`, backed by exhaustive property and fuzz tests.

Non-goals: changing generated method signatures in `internal/client/*_gen.go`
or altering retry budgets (`attempts = 6`, `maxWait = 30s`).

## Plan

Decided 2026-12-31 (`quest-plan`, orchestrator):

- ✅ Honor `safe` for `503 Service Unavailable` on `PATCH` (`safe || (method == http.MethodPatch && code == "unavailable")`). Every generated `PATCH` in `ops_gen.go` is an idempotent RFC 7396 merge patch marked `Safe: true` and already retries `500`/`502`/`504`/`408`/`425`/EOF; failing immediately on proxy/LB `503` responses with `code == "unknown"` was a leftover from before `Safe: true` was added to merge patches. (Rejected: leaving `503` inconsistent with `500`/`502`/`504` on safe merge patches.)
- ✅ Fail fast on valid RFC 9110 `Retry-After` delays or HTTP-dates that
  overflow `time.Duration` instead of returning `0` and retrying 6 times
  immediately. Separate "budget exceeded" from malformed headers (which still
  return `0` and fall back to normal backoff) without formatting `math.MaxInt64`
  as a fake duration in `Error.Error()`. (Rejected: silently clamping valid
  multi-century delays to `0`.)

Implementation:

- **Retry policy and `Retry-After` (`internal/client/client.go`):**
  - Update `retryable()`'s `http.StatusServiceUnavailable` branch to return
    `safe || (method == http.MethodPatch && code == "unavailable")`.
  - Update `retryAfter(h http.Header)` to return `(floor time.Duration, tooLong bool)`
    (or equivalent) so valid numeric `delay-seconds` exceeding
    `math.MaxInt64/uint64(time.Second)` and valid HTTP-dates beyond
    `now.Add(math.MaxInt64)` set `tooLong = true` (with `floor = 0`), causing
    `c.do` to skip retries (`last || tooLong || floor > c.maxWait`) instead of
    retrying immediately. Keep invalid headers returning `(0, false)`.
- **Error-envelope and redirect redaction/truncation (`internal/client/client.go`):**
  - In `c.do`'s JSON error-envelope branch (`json.Unmarshal(data, apiErr) == nil && apiErr.Code != ""`),
    sanitize control characters by replacing them (e.g. with `\uFFFD`, never
    deleting them) *before* calling `scrubToken`, then apply `truncateDiagnostic`
    to both `apiErr.Code` and `apiErr.Message` so an untrusted proxy or server
    echoing the bearer token in `code` (including split by a control character
    such as `kixel_se\u0000cret`) or sending a multi-MiB JSON `message` cannot
    leak credentials or blow up Terraform diagnostics.
  - In `redirectError`, distinguish missing `Location` (`"(missing Location)"`)
    from unparseable non-empty `Location` (`"(invalid Location)"`), sanitize
    control characters by replacement before `scrubToken`, and apply
    `truncateDiagnostic` to the sanitized location.
- **Exhaustive property and fuzz proofs (`internal/client/client_test.go`, `internal/client/client_fuzz_test.go`):**
  - Add a matrix property test over all combinations of
    `(method, status, code, safe)` asserting the full retry contract.
  - Update `TestRetryAfter` and add client tests covering overflowing valid
    `Retry-After` headers (1 attempt, immediate refusal), JSON error envelopes
    echoing the token in `code` or exceeding diagnostic truncation bounds, and
    malformed/oversized redirect `Location` headers.
  - Extend `FuzzClientGuards` to assert token scrubbing (including a seed with
    a control-character-split token) and length/UTF-8 bounds across JSON error
    envelopes (including `code`) and `redirectError`.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift,
and `just fuzz 15s` passes cleanly.

## Related

- [Harden resource lifecycles, plan modifiers, and input validators](/quest/m0/harden-resource-lifecycle-and-validators.md) - sibling `m0` hardening quest
