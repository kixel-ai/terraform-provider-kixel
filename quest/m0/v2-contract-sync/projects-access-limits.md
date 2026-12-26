# [M] Sync projects and add public access, limits, and auth endpoint

## Goal

Sync `kixel_project` and `data.kixel_project` to the settled `/v1/projects`
contract, add standalone `kixel_public_access`, `kixel_session_limits`, and
`kixel_auth_endpoint` resources, fix `kixel_project` post-write state-corruption
and merge-patch bugs, and add an offline `httptest` provider test suite.

## Plan

Advances [#8](https://github.com/moq-dev/terraform-provider-moq/issues/8)
(closed by [kixel-cutover.md](/quest/m0/v2-contract-sync/kixel-cutover.md)).
Decided 2026-12-25 (`quest-plan`, maintainer delegated decisions):

- ✅ Model `/v1/projects/{pid}/public-access` (`kixel_public_access`) and
  `/v1/projects/{pid}/limits` (`kixel_session_limits`) as dedicated resources
  rather than nested attributes on `kixel_project` (rejected: multi-endpoint
  `kixel_project` CRUD, which causes partial-failure state drift and prevents
  project-scoped tokens from managing public access or limits without
  org-level `write:projects`).
- ✅ Drop `/v1/projects/{pid}/spend-cap` completely from `kixel_project` and
  `data.kixel_project` (spend caps are retired in `/v1`).
- ✅ Drop `Public.V` / `Public.V1()` glob conversion and remove `omitempty`
  from `PublicAccess.{Publish,Subscribe}` so empty sets serialize as `[]`
  rather than omitting the key.

Decided 2026-12-26 (maintainer, `/quest-review`):

- ✅ Make `kixel_project.org` `Computed` (read-only) with `UseStateForUnknown`
  because `/v1` API tokens are pinned to one org and `POST /v1/projects`
  rejects any other org ID or org slug with `403`; multi-org stacks use
  provider aliases (rejected: keeping `org` `Optional` + `RequiresReplace` and
  surfacing `403` on mismatch).

Implementation:

- **`internal/client/types.go`:**
  - Replace `Project` with `{id, name, org, role, createdAt}`; remove
    `SpendCap` and `Public.V` / `V1()`.
  - Add `PublicAccess` (`publish`, `subscribe`, non-`omitempty` slices),
    `SessionLimits` (`token`, `remote` nullable `*int64`), and `AuthEndpoint`
    (`origin`, `timeoutMs`, `previousSecretExpiresAt`, `secret`).
- **`internal/provider/project_resource.go` & `data_sources.go`:**
  - Update `kixel_project` to `id` (`Optional`, `Computed`,
    `PlanModifiers: [stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()]` —
    `UseStateForUnknown()` **must** run first so updating `name` on a
    generated-ID project with `id` omitted never turns `id` unknown and
    silently destroys and recreates the entire project; 4–32 lowercase
    alphanumeric/inner-hyphen, validator rejecting generated-pid shape
    `p[0-9a-hjkmnp-tv-z]{12}` and reserved slugs), `name` (`Optional`,
    `Computed`, `UseStateForUnknown`, no schema default so importing a named
    project and omitting `name` never plans a rename to `"Project"`; 1–100
    trimmed non-blank chars validator so server-side `trim()` and
    blank-to-`"Project"` fallback never trigger inconsistent-apply crashes;
    mutable via `PATCH /v1/projects/{pid}` with `{name}`, never sending
    `{"name": null}` which `/v1` rejects with `400`), `org` (`Computed`,
    `UseStateForUnknown` — read-only because API tokens are pinned to one org
    and `POST /v1/projects` rejects any other org or an org slug with `403`;
    multi-org stacks use separate provider aliases), `role` (`Computed`), and
    `created_at` (`Computed`). Drop `public`, `domain_access`, `domain_role`,
    `domain`, and `spend_cap_micros`.
  - Remove the retired v1 `limit_reached` / `hello@kixel.us` project-cap
    diagnostic (`rs/api/src/v1/projects.rs` enforces no project cap). In
    `Delete`, turn `403 forbidden` ("this needs the owner role") into an
    actionable diagnostic explaining that `DELETE /v1/projects/{pid}` requires
    an `Owner` role (use an Organization token from **Organization → API
    tokens**, which acts as `Owner`, rather than a `write`-role Account token),
    and surface banned-project `409 invalid_state` clearly.
  - Validate `ImportState` rejects empty IDs, `/` segments, leading/trailing
    whitespace, and ASCII control characters across all 4 resources.
  - Fix `Create`/`Update` post-write `read()` handling: never call
    `resp.State.Set` with `Unknown` or null `ID` when `read()` errors or gets
    `404`.
  - Update `data.kixel_project` to drop `GET /spend-cap` and expose
    `id`, `name`, `org`, `role`, `created_at` with `id` non-empty and no `/`
    validator.
- **New resources registered in `internal/provider/provider.go`:**
  - `kixel_public_access` (`GET`/`PUT /v1/projects/{pid}/public-access` with
    `Safe: true`, `Read` removes from state on `404`, `Delete` clears with
    `PUT {publish:[], subscribe:[]}` ignoring `404` when the parent project is
    already gone, import by `project_id`, `publish`/`subscribe` sets max 20
    canonical prefixes each; validate each prefix has no leading/trailing `/`,
    ≤ 256 UTF-16 code units, and no legacy wildcards so server canonicalization
    never causes inconsistent-apply crashes).
  - `kixel_session_limits` (`GET`/`PATCH /v1/projects/{pid}/limits`, `Read`
    removes from state on `404`, `Delete` resets `{token:null, remote:null}`
    ignoring `404`, import by `project_id`, `token`/`remote` optional `Int64`
    in `1..1_000_000`).
  - `kixel_auth_endpoint` (`GET`/`PUT`/`DELETE /v1/projects/{pid}/auth/endpoint`,
    import by `project_id`, `url` **`Sensitive: true`** with HTTPS public-host
    validator without IP, userinfo, fragment, or leading/trailing whitespace —
    the API seals `auth_endpoint_url` because its path or query may carry a
    credential — optional `timeout_ms` in `100..10_000`, `origin` and
    `previous_secret_expires_at` computed, `secret` `Computed` + `Sensitive`.
    `Create` sends `PUT` with `IdempotencyKey: client.NewIdempotencyKey()` so a
    retry after a mid-body drop replays the one-time `secret`, and fails if the
    response omits `secret`; `Update` sends `PUT` with `Safe: true` and
    preserves `state.Secret`; `Read` removes resource on `404` or
    `origin == null` with normalized origin drift handling; `Delete` ignores
    `404`). Document that `kixel_auth_endpoint` is a per-project singleton so
    users must never use `create_before_destroy` replacement on it.
- **Offline tests (`internal/provider/mock_test.go`):**
  - Build a reusable `httptest.NewServer` + `terraform-plugin-testing` harness
    testing `kixel_project` (including updating `name` when `id` is omitted and
    asserting in-place `PATCH` with zero `DELETE`/`POST`!), `data.kixel_project`,
    `kixel_public_access` (including clearing `publish` while keeping
    `subscribe`), `kixel_session_limits`, and `kixel_auth_endpoint` (including
    `url` sensitivity) across CRUD, import, validation errors, `404` on both
    `Read` and `Delete`, `409`, `503`, and post-write read failure.
  - Update `TestAccProject` in `internal/provider/resources_test.go`, update
    affected `examples/`, and regenerate `docs/`.

Verification: `just ci` passes with offline mock tests exercising all 4
resources and `data.kixel_project`.
