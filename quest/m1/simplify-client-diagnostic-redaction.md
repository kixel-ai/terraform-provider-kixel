# [S] Simplify client diagnostic token redaction

## Goal

Remove the ~55-line Unicode combining-mark / split-token redaction scanner
(`splitTokenLen` and `splitsToken` in `internal/client/client.go`, added in
`#102`) in favor of bounded literal `scrubToken` + single-line printable UTF-8
normalization and `512`-byte truncation, while keeping all high-value `#102`
hardening (`refuseRedirects`, `transportError`, `Retry-After` overflow handling,
and `503` retries on repeatable `PATCH`).

Non-goals: changing retry policy, redirect refusal, `Retry-After` parsing,
`sanitizeBillingURL`, response size limits, or public API / HCL schemas.

## Plan

Decided 2027-01-01 (`quest-plan`, maintainer):

- ✅ Simplify `sanitizeDiagnostic` in `internal/client/client.go` by deleting
  `splitTokenLen` and `splitsToken` and keeping literal `scrubToken`,
  single-line printable normalization, `maxDiagnosticBytes` truncation, and
  URL-unescaped literal scrubbing in `redirectError`. (Defending against a
  hostile server splitting a bearer token it already received with `U+FE0F`
  combining marks does not match the threat model; literal scrubbing covers
  real proxy/server error echoes with far less code.) (Rejected: keeping the
  Unicode split-token scanner.)

Implementation:

- **`internal/client/client.go`:**
  - Delete `splitTokenLen` and `splitsToken`.
  - Keep the existing output-bounded loop in `sanitizeDiagnostic(message, token string) string` (`for len(message) > 0 && b.Len() <= maxDiagnosticBytes`) and replace `if n := splitTokenLen(message, token); n > 0` with `if token != "" && strings.HasPrefix(message, token)` (writing `"[REDACTED]"` and advancing `message = message[len(token):]`). Never pre-slice `message` before redaction: earlier redactions shrink longer tokens to the 10-byte `"[REDACTED]"`, which would pull an unredacted partial token from a pre-slice boundary inside the 512-byte output window.
  - Keep whitespace (`unicode.IsSpace` → `' '`), non-printable (`!unicode.IsPrint` → `utf8.RuneError`), and `truncateDiagnostic(b.String(), maxDiagnosticBytes)` unchanged.
  - Keep `refuseRedirects`, `redirectError` (including `url.PathUnescape`
    before `sanitizeDiagnostic`), `transportError`, `sanitizeBillingURL`,
    `retryable`, and `retryAfter` unchanged.
- **Tests (`internal/client/client_test.go`, `internal/client/client_fuzz_test.go`):**
  - Remove the split-token test cases (`split by NUL`, `split by newlines and
    zero-width space`, `split by an invisible mark`, `split token` redirect
    case) and the split-token injection/rejoin check in `FuzzClientGuards`.
  - Keep and verify tests for literal token redaction—including a message with
    repeated long tokens before byte 512 plus another copy straddling byte 512
    (proving earlier redactions cannot pull an unredacted fragment into the
    output)—URL-escaped `Location` redaction, unparseable `Location` refusal,
    huge multi-MB bodies, single-line printable UTF-8 diagnostics, `Retry-After`
    overflow, and `TestRetryContract`.

Verification: `just ci` and `just fuzz 15s` pass cleanly on Terraform and
OpenTofu.
