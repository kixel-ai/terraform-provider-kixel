# [S] Align kixel_signing_key with pre-freeze /v1 custody, scope, jwk, and enabled contracts

## Goal

Migrate `kixel_signing_key` onto `moq-dev/moq.pro`'s single-stage pre-freeze
signing-key contract (`quest/m2/signing-key-contract-hardening.md`, tracked in
[moq-dev/moq.pro#8003](https://github.com/moq-dev/moq.pro/pull/8003)) before
`v0.1.0` ships:

1. Require explicit `custody` (`"api"` or `"client"`) on generated keys
   (`algorithm`), eliminating private-key leakage into Terraform state for
   API-managed keys (`custody = "api"`) and storing zero server-side private
   key copy for local-signing keys (`custody = "client"`).
2. Add optional immutable `scope` (`publish` and `subscribe` prefix sets,
   auto-rooted at `project_id`) so Terraform can provision least-privilege
   signing keys from `v0.1.0`.
3. Expose computed `can_sign`, read `enabled` directly from `SigningKey.enabled`
   (replacing retired `revokedAt`), send `jwk` on `POST /keys/import`
   (replacing retired `publicKey`), and stop auto-fetching `POST /keys/{id}/private`
   on `Read` for `HS256` keys so `custody = "api"` keeps private key material
   out of Terraform state.

Non-goals: adding `POST /keys/{id}/rotate` (managed Dashboard previews key
only), exposing `disabled_at` (non-essential timestamp; `enabled` captures the
declarative state), or minting media JWTs inside Terraform (owned by CLI/MCP/API
per `VISION.md`).

## Plan

Decided 2026-12-31 (`quest-plan`, maintainer):

- ✅ Track staging (`https://doc.kixel.wtf/api.json`) pre-`v0.1.0` so this quest
  unblocks immediately instead of leaving `Tests` on `main` (alert
  [#89](https://github.com/kixel-ai/terraform-provider-kixel/issues/89)) and
  `OpenAPI Drift: staging` red while production (`doc.kixel.ai`) lags behind
  staging's deployed `moq-dev/moq.pro#8003` cut. Switch `justfile` and
  `.github/workflows/openapi-drift.yml` to track staging atomically in this PR,
  and restore production tracking (`https://doc.kixel.ai/api.json`) in
  [restore-prod-openapi-tracking.md](/quest/m0/restore-prod-openapi-tracking.md)
  before `v0.1.0` is tagged, once production deploys `#8003` and `#8035`.
  (Rejected: staying blocked on production `doc.kixel.ai` while `main`
  acceptance tests fail against staging `api.kixel.wtf`.)

Decided 2026-12-29 (`quest-plan`, delegated maintainer follow-up):

- ✅ Land this migration in `m0` gating `publish-v0-1-0.md` rather than
  shipping `v0.1.0` against the retiring pre-cut `/v1` signing-key contract.
  Upstream `moq-dev/moq.pro` PR #7985 folded the cut into single-stage
  `quest/m2/signing-key-contract-hardening.md` (PR #8003), making
  `KeyInput.custody` required, dropping `ImportInput.publicKey` in favor of
  `jwk`, and dropping `SigningKey.revokedAt` in favor of `enabled`/`disabledAt`
  before `@kixel/api` freezes `/v1`—shipping `v0.1.0` beforehand would break
  `kixel_signing_key` completely and force an immediate breaking `v0.2.0`.
  (Rejected: tagging `v0.1.0` first and shipping a breaking `v0.2.0` days later.)
- ✅ Require explicit `custody` (`"api"` or `"client"`) whenever `algorithm` is
  set (mutually exclusive with `public_key`) rather than silently defaulting
  `custody` to `"api"`. Matches `/v1` `KeyInput` 1:1, avoids surprise `null`
  `private_key` outputs when a caller intends local signing, and keeps `custody`
  `Optional` (non-Computed) with zero conditional-default `ModifyPlan` hacks.
  (Rejected: defaulting `custody = "api"` via `ModifyPlan`, which silently
  returns `private_key = null` to callers expecting generated secrets; nesting
  `generate = { ... }` as a separate block when flat `algorithm` + `custody` +
  `scope` stays compact and consistent with `public_key`.)
- ✅ Stop calling `POST /keys/{id}/private` on `Read` for `HS256` keys so
  `custody = "api"` genuinely keeps all private key material out of Terraform
  state (aligned with `signing-key-contract-hardening.md`). Callers who need a
  locally held private key in Terraform use `algorithm = "ES256"`/`"ES384"`
  with `custody = "client"`. (Rejected: continuing to reveal `HS256` secrets
  into Terraform state on refresh/import, which defeats `custody = "api"`.)

Implementation:

- **Switch pre-`v0.1.0` OpenAPI tracking to staging & regenerate wire types (`justfile`, `.github/workflows/openapi-drift.yml`, `api/openapi.json`, `tools/wire/main.go`, `internal/client/*_gen.go`, `internal/provider/openapi_coverage_test.go`):**
  - Update `justfile` `sync-spec` (`justfile:56`) to default `KIXEL_OPENAPI_URL`
    to `https://doc.kixel.wtf/api.json` while pre-`v0.1.0` (noting in a comment
    that `restore-prod-openapi-tracking.md` restores
    `https://doc.kixel.ai/api.json` before tagging `v0.1.0`; PR #83 already
    removed the obsolete `ApiError.billingUrl` `jq` patch).
  - Update `.github/workflows/openapi-drift.yml` while pre-`v0.1.0` to check
    the single `staging` (`https://doc.kixel.wtf/api.json`) leg with clean
    `api/openapi.json` / `internal/client/*_gen.go` diff checks and full
    `TestOpenAPICoverage` (removing the temporarily incompatible `prod` leg and
    `KIXEL_SKIP_OPENAPI_COVERAGE=1` override until
    `restore-prod-openapi-tracking.md` restores the dual `prod` + `staging`
    matrix before `v0.1.0` is tagged).
  - Run `just sync-spec` against `https://doc.kixel.wtf/api.json` so generated
    wire types/ops include `KeyInput.custody`, `KeyInput.scope`,
    `ImportInput.jwk`, and `SigningKey.enabled`.
  - Remove `"revealPrivateKey"` from `operations` and prune the now-empty
    `readOnlyPosts` slice and its branch in `tools/wire/main.go:33,42,272-280`
    so the client drops `POST /v1/projects/{pid}/keys/{id}/private` cleanly.
  - Update `internal/provider/openapi_coverage_test.go`:
    - Classify `POST /v1/projects/{pid}/keys/{id}/private` in `nonGoalRoutes`
      (audited secret reveal: `custody = "api"` keeps private key material out
      of Terraform state, matching `POST /v1/projects/{pid}/stream-keys/{id}/reveal`).
    - Classify staging's `POST /v1/projects/{pid}/auth/endpoint` and
      `PATCH /v1/projects/{pid}/auth/endpoint` in `plannedRoutes` pointing to
      `/quest/m1/auth-endpoint-post-patch.md`.
    - Replace retired `GET /v1/orgs/{oid}/billing/log/token` with staging's
      `GET /v1/orgs/{oid}/log/token` (`runtimeUsage`), and classify staging's
      new non-goal routes: `GET /v1/orgs/{oid}/savings` (`runtimeUsage`),
      `GET /v1/projects/{pid}/savings` (`runtimeUsage`), and
      `POST /v1/projects/{pid}/webhooks/{id}/deliveries/{deliveryId}/redeliver`
      (`diagnosticCall`).
    - Update the stale `pipelinesSpike` constant (`openapi_coverage_test.go:33`)
      to reference `/v1/projects/{pid}/transforms` (`moq-dev/moq.pro#8046`).
- **Update `kixel_signing_key` schema & CRUD (`internal/provider/signing_key_resource.go`):**
  - Update the resource-level `MarkdownDescription` (`signing_key_resource.go:52`)
    so the replacement warning names `algorithm`, `custody`, `scope`, and
    `public_key`, and notes that `custody = "api"` keeps private key material
    on Kixel while `custody = "client"` returns it once for local signing.
  - `algorithm`: add `stringvalidator.AlsoRequires(path.MatchRoot("custody"))`
    alongside `ExactlyOneOf(path.MatchRoot("public_key"))`.
  - `custody`: `Optional`, String, `RequiresReplace`, validators
    `stringvalidator.AlsoRequires(path.MatchRoot("algorithm"))` and
    `stringvalidator.ConflictsWith(path.MatchRoot("public_key"))` (let `/v1`
    own the enum values per `VISION.md`, documenting `"api"` and `"client"` in
    `MarkdownDescription`).
  - `scope`: `Optional`, `SingleNestedAttribute`,
    `objectplanmodifier.RequiresReplace()`, validator
    `objectvalidator.ConflictsWith(path.MatchRoot("public_key"))`, with
    `publish` and `subscribe` `SetAttribute` of strings (`Optional: true`,
    `Computed: true`, `Default: setdefault.StaticValue(stringSet(nil))`,
    matching `kixel_public_access` so omitting one direction plans `[]` and
    matches `Read` with zero drift). Omit `scope` from `POST /keys` when null
    and let `/v1` reject an empty `scope = {}`.
  - `can_sign`: `Computed`, Bool, `boolplanmodifier.UseStateForUnknown()`.
  - `private_key`: update `MarkdownDescription` (`signing_key_resource.go:87`)
    to state that it is populated only once on creation when
    `custody = "client"`, and is null for `custody = "api"`, `public_key`
    imports, and after `terraform import`.
  - `Create`:
    - When `public_key` is set, send `ImportInput` with `jwk` (not `publicKey`)
      and `label`.
    - When `algorithm` is set, send `KeyInput` with `algorithm`, `custody`,
      `label`, and optional `scope` (`publish`/`subscribe` arrays).
    - Enforce the missing-`private_key` guard (deleting the created key and
      failing loud) **only** when `plan.Custody.ValueString() == "client"`. For
      `custody = "api"` (and `public_key`), `private_key` is intentionally null.
  - `Read` & `keyState`:
    - Set `m.Enabled = types.BoolValue(key.Enabled)` and
      `m.CanSign = types.BoolValue(key.CanSign)`.
    - Delete `signingKeyResource.secret` (`POST /keys/{id}/private`) so `Read`
      never fetches symmetric private material into state.
    - Compute `apiCustody := key.CanSign || key.Managed` (the managed Dashboard
      previews key holds an API-sealed private key even though `/v1` reports
      `canSign: false, managed: true` in `rs/api/src/v1/keys.rs:226`):
      - On import (`m.Custody.IsNull() && m.PublicKey.IsNull()`): if
        `apiCustody`, set `m.Custody = types.StringValue("api")` so importing
        an API-custody key—or the managed Dashboard previews key—converges in
        place with zero replacement (allowing `enabled = false` or `label`
        updates on the managed key instead of attempting a `DELETE` that fails
        with `invalid_state`). When `!apiCustody` (`!key.CanSign && !key.Managed`),
        leave `m.Custody`, `m.PublicKey`, and `m.Scope` all null so verify-only
        and client-custody keys (including scoped ones) adopt cleanly in place
        via `public_key = <matching JWK>` without triggering `scope`
        `RequiresReplace`.
      - When `m.Custody` is already set in state (`!m.Custody.IsNull()`): check
        consistency against `apiCustody` (not bare `key.CanSign`, so refreshing
        an imported managed key never flips `custody` to `"client"`), updating
        `m.Custody` only on a genuine contradiction (`"api"` with `!apiCustody`
        or `"client"` with `apiCustody`) so `RequiresReplace` surfaces drift.
    - Tighten `canAdopt` to require
      `state.Custody.IsNull() && !state.CanSign.ValueBool()` so neither an
      imported API-custody key nor an imported managed key (both of which have
      `state.Custody = "api"`) can be adopted silently as `public_key`.
    - Decode embedded `scope` from `key.PublicKey` JWK into `m.Scope` **only
      when `!m.Custody.IsNull()`** (after resolving `m.Custody` above). Both
      asymmetric and `HS256` keys return a non-null `publicKey` JWK (`HS256`
      is redacted by stripping `"k"` in `rs/api/src/v1/keys.rs`) carrying the
      embedded `scope` claim when scoped; in `moq_auth::Scope`, `scope.root`
      holds `{pid}` separately while `scope.publish`/`put` and
      `scope.subscribe`/`get` already carry project-relative prefixes (so only
      normalize `"**"` to `""` and strip trailing `"/**"` suffixes per
      `rs/common/src/grant.rs`, with no `{pid}/` prefix stripping). Note that
      the managed Dashboard previews key is seeded with
      `scope = { publish = [], subscribe = [""] }`, so decoding `m.Scope` when
      `!m.Custody.IsNull()` reflects its real scope on import and avoids drift.
      When `m.Custody.IsNull()` (`public_key` configured or unadopted
      verify-only/client-custody import) or `publicKey` has no `scope` claim,
      keep `m.Scope` null.
- **Examples, docs, and tests (`examples/`, `README.md`, `templates/index.md.tmpl`, `docs/`, `internal/provider/`):**
  - Update `examples/quickstart/main.tf` (`algorithm = "ES256"`,
    `custody = "client"` since it outputs `private_key` for local signing),
    `README.md` (`algorithm = "ES256"`, `custody = "api"` for the zero-secret
    top snippet), and `examples/resources/kixel_signing_key/resource.tf`
    (demonstrating `custody = "api"` with `scope`, `custody = "client"`, and
    `public_key`).
  - Update `templates/index.md.tmpl`—change the `## Quickstart` lead-in
    (`templates/index.md.tmpl:28`) from `HS256` to `ES256` (`custody = "client"`)
    to match `examples/quickstart/main.tf`, drop the note claiming imported
    symmetric keys auto-refresh `private_key` (`templates/index.md.tmpl:40`),
    note that imported client-custody keys adopt via `public_key` as
    verify-only keys, and update `### Signing keys` (`templates/index.md.tmpl:56`)
    to list `algorithm`, `custody`, `scope`, and `public_key` as replacing the
    key—then regenerate `docs/` via `just docs`.
  - Update the OpenAPI-validated fake `/v1` server, offline tests (testing
    `custody = "api"`, `custody = "client"`, `scope` round-trip and import for
    both asymmetric and redacted `HS256` keys, importing a scoped
    client-custody key and a scoped BYO JWK and adopting both via `public_key`
    with zero replacement, importing the managed Dashboard previews key
    `managed: true, canSign: false, scope: subscribe=[""]` and toggling
    `enabled = false` in place with zero replacement, `jwk` import, `enabled`
    toggle without `revokedAt`, `custody` switch replacement, and `HS256` +
    `custody = "client"` refusal), and `TestAccSigningKey`
    (`internal/provider/resources_test.go`) to cover `custody = "api"`,
    `custody = "client"` with `scope`, and `public_key`.

Verification: `just ci` passes offline (both Terraform and OpenTofu offline
tests, including `TestOpenAPICoverage` against staging `api/openapi.json`),
generated `docs/`, `llms.txt`, and validated `examples/` have zero drift, all
outbound requests/responses conform to the single-stage frozen contract
(sending `custody` and `jwk`, reading `enabled`, and never sending `publicKey`,
reading `revokedAt`, or calling `revealPrivateKey`), and live staging
acceptance (`Tests` on `main` across Terraform and OpenTofu) passes
`TestAccSigningKey`, resolving alert `#89`.

## Closes

- [#89](https://github.com/kixel-ai/terraform-provider-kixel/issues/89) - `[alert] Tests failed on main` (`TestAccSigningKey` fails against staging's deployed `moq-dev/moq.pro#8003` signing-key contract)

## Related

- [Restore production OpenAPI tracking before tagging v0.1.0](/quest/m0/restore-prod-openapi-tracking.md) - restores `doc.kixel.ai` tracking and verifies production compatibility ahead of tagging `v0.1.0`
- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - gated on this quest and production contract restoration so `v0.1.0` ships on the frozen signing-key contract
- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - unblocks once staging `api/openapi.json` lands here
