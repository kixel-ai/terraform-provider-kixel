# [M] Collapse repeated resource CRUD plumbing, state mappers, and shared schema helpers

## Goal

Eliminate repeated `Configure`/`Metadata`/`ImportState`/`Read`/`Delete`
control flow, schema attribute/validator declarations, withheld-URL origin drift
logic, skip-`PATCH` computed-field workarounds, and duplicated provider config
resolution across `internal/provider/` using small composable generic helpers
and embedded base types, without introducing an opaque CRUD framework.

## Plan

Decided 2026-12-26 (W8-P6 structural simplification audit):

- ✅ Compose small, orthogonal helpers (embedded `resourceBase`/`dataSourceBase`
  plus focused generic functions for `Read`, `Delete`, `ImportState`, diffing,
  and schema attributes) instead of a monolithic generic `CRUDResource[M, ...]`
  abstraction (rejected: monolithic CRUD wrapper with lifecycle hooks, which
  fights multi-step resources like `kixel_bucket` credential rotation,
  `kixel_recording_rule` `force_destroy`, and `kixel_signing_key` create-disabled
  state checkpoints).
- ✅ Solve "skip-`PATCH` leaves `updated_at`/computed fields `Unknown`" at the
  plan layer with one reusable `preserveUnlessChanged(paths...)` plan modifier
  rather than ad-hoc state-copying branches inside every resource's `Update`
  method (rejected: hand-copying computed attributes in each resource's `Update`,
  which still shows misleading `(known after apply)` diffs in `terraform plan`
  when only client-side fields like `force_destroy` change).

Implementation:

- **Embedded base types & CRUD/import helpers (`internal/provider/crud.go`):**
  - Add `resourceBase` and `dataSourceBase` structs holding
    `client *client.Client` and `typeSuffix string`, implementing `Configure`
    and `Metadata` once for every resource and data source.
  - Add composable generic helpers eliminating repeated state-get/set, `404`
    removal, and delete-idempotency boilerplate:
    - `readResource[M, A any](ctx, c, req, resp, noun, pathFn, applyFn)` for
      standard single-`GET` resources (`State.Get` -> `client.Get[A]` ->
      `404` removes from state -> `apply(&state, &api)` -> `State.Set`), plus
      lower-level `fetchOrRemove[A any](ctx, c, path, &resp.State, &resp.Diagnostics, noun)`
      for resources with follow-up calls (such as `kixel_signing_key` symmetric
      key reveal or `kixel_auth_endpoint` null-origin removal).
    - `deleteResource[M any](ctx, c, req, resp, noun, pathFn, hints...)` using
      `client.DeleteIfExists` + structured API error hints so `404` delete
      idempotency is guaranteed everywhere by default.
    - `importSingleAttr(ctx, req, resp, attrName)` and
      `importProjectResource(ctx, req, resp, clearAttrs...)` validating non-empty
      segments without stray `/`, surrounding whitespace, or ASCII control
      characters and optionally nulling write-only/creation-only secret
      attributes (`private_key`, `secret`, `passphrase`).
    - `immutableUpdate(resp, noun)` for replace-only resources (reused by `m1`
      `kixel_stream_key` and `kixel_project_token`).
    - `readDataSource[M any](ctx, req, resp, loadFn)` collapsing repeated
      `Config.Get` / `State.Set` plumbing across `data.kixel_project`,
      `data.kixel_recordings`, and `data.kixel_usage`.
  - Add a structured diagnostic helper `addAPIError(diags, summary, err, hints...)`
    matching `apiHint{Status, Code, Summary, Detail}` rules via
    `client.AsError` so resource-specific `403`/`409`/`501` remediation stays
    declarative and concise instead of nested `if`/`switch` blocks.
- **State-mapping & typed patch-diff helpers (`internal/provider/common.go`):**
  - Add missing symmetric state converters alongside `optionalString`,
    `stringSet`, and `setStrings`: `optionalInt64(*int64) types.Int64`,
    `nonEmptyString(string) types.String` (maps `""` to `types.StringNull()` for
    secrets and optional timestamps), `stringList`/`listStrings`, and
    `mapSlice[In, Out any]([]In, func(In) Out) []Out` (for `data.kixel_usage`
    and `data.kixel_recordings`).
  - Delete dead `objectAsOptions` once `kixel_project.public` and
    `kixel_recording_rule.bucket` are removed.
  - Add small typed diff helpers (`diffOptString`, `diffOptBool`,
    `diffOptStringSet`, `diffPatchString`, `diffPatchInt64`) that compare
    `plan` vs `state` and populate `client.Opt[T]` / `client.Patch[T]` fields
    uniformly across every resource's `Update` method.
- **Unified withheld-URL / canonical-origin helper (`internal/provider/url.go`):**
  - Extract one canonical origin parser `canonicalOrigin(rawURL string) (string, bool)`
    normalizing scheme/host casing and stripping default `:443`, plus
    `preserveWithheldURL(known types.String, apiOrigin string) types.String`
    used identically by `kixel_webhook`, `kixel_sync_target`, and
    `kixel_auth_endpoint` (and reusing `canonicalOrigin` for
    `kixel_bucket.endpoint`), eliminating duplicated `withheld()` logic and
    `:443`/origin-drift discrepancies.
- **Shared schema attribute constructors, validators, and plan modifiers
  (`internal/provider/schema.go`):**
  - Extract reusable attribute constructors for recurring fields across all
    resources and data sources: `projectIDAttr()`, `computedIDAttr(desc)`,
    `createdAtAttr()`, `updatedAtAttr(watchPaths...)`, `enabledAttr(desc)`,
    `labelAttr(desc)`, and `broadcastPrefixAttr(desc, requiresReplace)`.
  - Consolidate shared validators in one place: `projectIDValidator()`
    (non-empty, no `/`, no whitespace/control chars), `trimmedStringValidator(min, max)`,
    `broadcastPrefixValidator()` (canonical path prefix without leading/trailing
    `/` or wildcards), `publicHTTPSURLValidator()` (HTTPS public host, no IP
    literal, userinfo, fragment, or surrounding whitespace), and
    `rfc3339Validator()`.
  - Add one reusable `preserveUnlessChanged(watchPaths ...path.Path) planmodifier.String`
    (returning early on create and destroy, leaving `Unknown` if any watched
    API-backed attribute changed or is `Unknown`, otherwise copying
    `req.StateValue`). Attach it to `updated_at`, `kixel_bucket.credentials_updated_at`,
    and `kixel_signing_key.revoked_at` so client-side-only changes (such as
    `force_destroy`, credential-only vs metadata-only bucket updates, or `label`
    updates) neither plan misleading `(known after apply)` diffs nor leave
    computed fields `Unknown` when `PATCH` is skipped.
- **Deduplicate provider config resolution (`internal/provider/provider.go`):**
  - Collapse the duplicated `defaults()` + `ValidateEndpoint` + `ValidateToken`
    checks shared between `kixelProvider.ValidateConfig` and
    `kixelProvider.Configure` into one `resolveConfig(ctx, getter, requireToken, &resp.Diagnostics)`
    helper that consistently routes endpoint errors to `path.Root("endpoint")`
    and token errors to `path.Root("token")`.
- **Refactor all existing resources and data sources onto the shared helpers:**
  - Migrate `kixel_project`, `kixel_public_access`, `kixel_session_limits`,
    `kixel_auth_endpoint`, `kixel_bucket`, `kixel_recording_rule`,
    `kixel_signing_key`, `kixel_sync_target`, `kixel_webhook`,
    `data.kixel_project`, `data.kixel_recordings`, and `data.kixel_usage` with
    zero unintentional schema or doc drift (`just docs` clean).
- **Unit tests (`internal/provider/`):**
  - Add focused unit tests for `canonicalOrigin` / `preserveWithheldURL` (exact
    match, `:443` default port, uppercase host, port mismatch drift, imported
    null URL), `preserveUnlessChanged` (create, destroy, watched-attr changed,
    watched-attr unknown, unwatched-attr changed), `importSingleAttr` /
    `importProjectResource` (malformed IDs), and `addAPIError` hint precedence.

Verification: `just ci` passes with all existing unit and offline mock provider
tests green and zero doc drift.

## Required

- [Add typed HTTP client helpers, tri-state merge-patch encoding, and structured API error hints](/quest/m0/typed-client-and-merge-patch.md) - provides typed `client.Get`/`Create`/`Patch`/`DeleteIfExists`, `Opt[T]`/`Patch[T]`, and `client.AsError` so every resource is refactored in one pass

## Related

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - runs staging acceptance across the refactored resources
- [Consolidate offline HTTP mock servers into one strict /v1 contract test harness](/quest/m0/unify-offline-mock-harness.md) - pairs with this refactor to simplify test scaffolding
- [Simplify pre-1.0 resource schemas, semantic-equality types, and dual-state quirks](/quest/m1/simplify-schema-surface.md) - builds custom semantic-equality string types on top of these shared schema helpers
- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - reuses `resourceBase`, `readResource`, `deleteResource`, `importProjectResource`, and `immutableUpdate`
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - reuses `resourceBase`, `readResource`, `deleteResource`, `importProjectResource`, and `immutableUpdate`
- [Add kixel_transcode_rule and kixel_transcribe_rule resources](/quest/m1/transcode-and-transcribe-rules.md) - reuses `resourceBase`, `broadcastPrefixAttr`, `enabledAttr`, `updatedAtAttr`, and `addAPIError`
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - reuses `preserveUnlessChanged` pattern and shared URL/CRUD helpers
