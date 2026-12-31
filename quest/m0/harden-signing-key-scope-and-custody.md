# [S] Harden signing key scope, custody, and JWK handling

## Goal

Make `kixel_signing_key` handle semantically equivalent `scope` edits without
destructive replacement, guard `public_key` adoption against scope drift, trim
base64url JWK inputs for wire submission, and reject duplicate JSON keys in
`parsePublicJWK`, backed by fuzz and property proofs.

Non-goals: changing the `/v1` signing-key wire contract or exposing private key
material for `custody = "api"` keys.

## Plan

Decided 2026-12-31 (`quest-plan`, orchestrator):

- ✅ Replace plain `objectplanmodifier.RequiresReplace()` on `scope` with a
  semantic-equality replacement plan modifier (`signingKeyScopeRequiresReplace`,
  matching `rfc3339RequiresReplace` and `jsonEquivalentPlanModifier`). Because
  `keyState` already preserves non-canonical configured scopes on read via
  `signingKeyScopeEqual`, plain `RequiresReplace()` causes a cleanup edit from
  `["live", "live/cam"]` to canonical `["live"]` to destroy and recreate a live
  signing key and invalidate active media tokens. (Rejected: keeping read-only
  suppression with destructive replacement on equivalent HCL edits.)
- ✅ Reject duplicate JSON object keys in `parsePublicJWK` by walking the
  top-level object tokens with `json.NewDecoder`. Go's `json.Unmarshal` into
  `map[string]any` silently takes the last key, creating a parser-differential
  risk on crafted inputs such as `{"kty":"oct","kty":"EC",...}`. (Rejected:
  relying on `json.Unmarshal` last-key-wins behavior.)

Implementation:

- **Semantic `scope` plan modifier (`internal/provider/signing_key_resource.go`):**
  - Implement a `planmodifier.Object` (`signingKeyScopeRequiresReplace`) that
    returns early on create/destroy/equal values, requires replacement whenever
    `req.PlanValue`, `req.StateValue`, either nested `publish`/`subscribe` set,
    or any element inside either set is unknown (so unknown planned scopes are
    never misread as empty `[]` or whole-project `""`), preserves
    `req.StateValue` when `signingKeyScopeEqual(req.StateValue, req.PlanValue)`
    is true, and sets `resp.RequiresReplace = true` otherwise.
- **JWK `scope` decoding and adoption (`internal/provider/signing_key_resource.go`, `internal/provider/validators.go`):**
  - In `keyState`, treat a JWK `scope` object with no `publish`/`put` and no
    `subscribe`/`get` entries (such as a `root`-only JWK scope object) as
    unscoped (`signingKeyScopeNull()`) instead of coercing `null` to
    `{publish = [], subscribe = []}`. Keep decoding `scope` into state only
    when `!m.Custody.IsNull()`, so imported asymmetric keys remain adoptable in
    place via `public_key` (which conflicts with a configured `scope`).
  - In `canAdopt` / `equivalentPublicJWK`, compare the canonicalized scope
    inside `public_key` against the canonicalized scope inside `state.PublicJWK`
    so adopting a scoped key with a missing or mismatched `public_key` scope
    requires replacement instead of silently diverging from the server's
    `public_jwk`, while a matching scoped `public_key` still adopts in place.
- **Create hardening and JWK parsing (`internal/provider/signing_key_resource.go`, `internal/provider/validators.go`):**
  - Trim surrounding whitespace (`strings.TrimSpace`) on `ImportInput.Jwk` when
    calling `ImportKey` so base64url JWK files loaded via `file("public.jwk")`
    with a trailing newline match `parsePublicJWK`'s trimming and work cleanly
    on the wire.
  - Reject duplicate top-level JSON object keys in `parsePublicJWK`.
  - Guard `key.ID == ""` on `Create` for all key modes (not only missing
    `private_key` on `custody = "client"`), and check `resp.Diagnostics.HasError()`
    after the intermediate `resp.State.Set` before running the `enabled = false`
    follow-up `PATCH`.
- **Proofs and tests (`internal/provider/validators_fuzz_test.go`, `internal/provider/keys_webhooks_test.go`):**
  - Add `FuzzNormalizeSigningScope` (and property assertions) proving
    idempotence (`norm(norm(x)) == norm(x)`), permutation invariance,
    wildcard stripping, and prefix-coverage minimality for `normalizeSigningScope`
    and `signingKeyScopeEqual`.
  - Extend `FuzzParsePublicJWK` to assert duplicate-key rejection (including
    `{"kty":"oct","kty":"EC",...}`).
  - Add unit tests for equivalent-scope no-op plans, unknown `scope` sets and
    unknown set elements requiring replacement (both `publish` and `subscribe`),
    `root`-only JWK scopes, scoped `public_key` adoption (matching adopts in
    place; missing or mismatched scope replaces), and trailing-newline
    base64url `public_key` imports.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift,
and `just fuzz 15s` passes cleanly.

## Related

- [Strengthen lifecycle simulator, mock fidelity, and generator proofs](/quest/m1/strengthen-sim-and-codegen-proofs.md) - adds `custody = "client"`, `scope`, and `missSecret(simKey)` simulation coverage
- [Harden resource lifecycles, plan modifiers, and input validators](/quest/m0/harden-resource-lifecycle-and-validators.md) - sibling `m0` provider hardening quest
