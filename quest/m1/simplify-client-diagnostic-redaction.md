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
  - Rewrite `sanitizeDiagnostic(message, token string) string` to:
    1. Bound work on huge error bodies without slicing a literal token in half
       at the cutoff (e.g. if `len(message) > maxDiagnosticBytes+len(token)`,
       slice to `maxDiagnosticBytes + len(token)` before `scrubToken` — keeping
       UTF-8 safe via `strings.ToValidUTF8` or rune scanning — so a 16 MiB
       response body still scans only O(`maxDiagnosticBytes + len(token)`)
       bytes and a literal token straddling byte 512 is still fully redacted).
    2. Call `scrubToken` to replace literal occurrences of `token` with
       `[REDACTED]`.
    3. Map whitespace runes (`unicode.IsSpace`) to `' '` and non-printable
       runes (`!unicode.IsPrint`) to `utf8.RuneError`, then truncate with
       `truncateDiagnostic(..., maxDiagnosticBytes)`.
  - Keep `refuseRedirects`, `redirectError` (including `url.PathUnescape`
    before `sanitizeDiagnostic`), `transportError`, `sanitizeBillingURL`,
    `retryable`, and `retryAfter` unchanged.
- **Tests (`internal/client/client_test.go`, `internal/client/client_fuzz_test.go`):**
  - Remove the split-token test cases (`split by NUL`, `split by newlines and
    zero-width space`, `split by an invisible mark`, `split token` redirect
    case) and the split-token injection/rejoin check in `FuzzClientGuards`.
  - Keep and verify tests for literal token redaction (including a token
    straddling the `maxDiagnosticBytes` boundary), URL-escaped `Location`
    redaction, unparseable `Location` refusal, huge multi-MB bodies, single-line
    printable UTF-8 diagnostics, `Retry-After` overflow, and `TestRetryContract`.

Verification: `just ci` and `just fuzz 15s` pass cleanly on Terraform and
OpenTofu.
