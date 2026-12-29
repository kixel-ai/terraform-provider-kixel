# [S] Require HTTPS for non-loopback endpoints and surface billingUrl and grant errors

## Goal

Prevent accidental plaintext transmission of `KIXEL_TOKEN` to remote `http://`
endpoints and make `402`/`403`/`409` diagnostics preserve API error details
while naming the exact browser billing URL or missing grant per `VISION.md`.

## Plan

Decided 2026-12-28 (afk, `/quest-afk`):

- ✅ Restrict `http://` in `client.ValidateEndpoint` strictly to exact
  lowercase `localhost` or a loopback IP literal (`127.0.0.1`, `::1`, or any
  `netip.Addr.IsLoopback()`) and require `https://` for all other hosts
  with no opt-out, as confirmed by the maintainer on PR #60 —
  fails closed at `terraform validate`/`Configure` before a typo like
  `http://api.kixel.ai/v1` (or a proxy-routed `LOCALHOST` / `localhost.`)
  transmits `Authorization: Bearer kixel_...` in cleartext on the wire
  (alternatives: allowing any `http://` URL and relying on redirect refusal
  after the token was already sent, allowing case-insensitive/`localhost.`
  hosts that Go's `httpproxy` routes through `HTTP_PROXY`, or adding an
  `allow_insecure_http` toggle which invites insecure configs).
- ✅ Decode `billingUrl` on `client.Error` and preserve `API error: %s` on all
  resource-level `403`/`409` diagnostics — aligns directly with `VISION.md`
  ("Payment cards stay in the browser", "errors naming the exact grant or fix")
  and stops misdiagnosing missing `write:projects` grants on Organization
  tokens as Account-token role errors (alternatives: keeping hardcoded resource
  messages that discard `err.Error()`, or ignoring `billingUrl`).

Implementation:

- **HTTPS enforcement for non-loopback endpoints (`internal/client/client.go`):**
  - In `ValidateEndpoint`, accept `u.Scheme == "http"` only when
    `isLoopbackHost(u.Hostname())` is true: exact lowercase `"localhost"` or
    `netip.ParseAddr(host)` where `addr.IsLoopback()` (matching Go's
    `httpproxy.useProxy` bypass rules so `HTTP_PROXY` cannot intercept
    `http://LOCALHOST/...` or `http://localhost./...` with a plaintext Bearer
    token); otherwise reject `http://` with a clear error explaining that
    remote endpoints must use `https://` and `http://` is permitted only for
    `localhost` or loopback IP addresses.
  - Update `internal/client/client_test.go` and
    `internal/provider/config_test.go` to verify remote `http://` URLs
    (`http://api.kixel.ai/v1`, `http://example.test/v1`) and non-canonical
    localhost forms (`http://LOCALHOST:8080/v1`, `http://localhost.:8080/v1`)
    fail while loopback `http://` URLs (`localhost`, `127.0.0.1`, `[::1]`) and
    `https://` URLs pass.
- **`402 payment_required` `billingUrl` decoding & remediation (`internal/client/client.go`):**
  - Add `BillingURL string` (`json:"billingUrl"`) to `client.Error`, matching
    `/v1`'s `ApiError` schema.
  - Scrub `c.token` from `apiErr.BillingURL` and accept it only when it is
    within 512 bytes, contains no whitespace or control characters, and parses
    as an `https` URL (or loopback `http` URL) with a host and no userinfo
    (`u.User == nil`), discarding malformed values safely.
  - In `Error.remediation()`, handle `http.StatusPaymentRequired`: when
    `e.BillingURL != ""`, return
    `fmt.Sprintf("Add or update a payment method at %s and retry.", e.BillingURL)`;
    otherwise return
    `"Add or update a payment method in the Kixel dashboard and retry."`.
- **Preserve API error details and name exact grants (`internal/provider/project_resource.go`, `internal/provider/signing_key_resource.go`, `internal/provider/recording_rule_resource.go`):**
  - In `projectResource.Delete`: include `API error: %s` on both `forbidden`
    and `invalid_state`, and update the `forbidden` diagnostic to name both
    requirements—the `Owner` role (such as an Organization token) and the
    `write:projects` grant—rather than discarding `err` and assuming a
    write-role Account token.
  - In `signingKeyResource.Delete`: include `API error: %s` on `invalid_state`
    instead of discarding `err.Error()`.
  - In `recordingRuleResource.Delete`: when `force_destroy = true` disables the
    rule via `PATCH` and a subsequent `DELETE /recordings?rule=...` returns
    `403 forbidden`, emit a targeted diagnostic stating that the rule was
    disabled before recording deletion failed and that a Project token requires
    both `write:recording` and `write:recordings` (or use an Organization
    token), while preserving `API error: %s`.
- **Tests (`internal/client/client_test.go`, `internal/provider/config_test.go`, `internal/provider/mock_test.go`, `internal/provider/recording_rule_resource_test.go`):**
  - Add tests for remote vs loopback `http://` endpoints, `402 payment_required`
    with valid/malformed/absent `billingUrl` and token scrubbing, preserved API
    error text on project and signing-key delete, and `force_destroy` `403`
    diagnostics on `DELETE /recordings`.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and all
new client and provider tests pass.

## Related

- [Fail closed on recording-rule replacement, signing-key mode switches, and prefix/name drift](/quest/m0/fail-closed-plan-and-drift-guards.md) - companion pre-`v0.1.0` fail-closed plan guards
- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - requires these guards before tagging
