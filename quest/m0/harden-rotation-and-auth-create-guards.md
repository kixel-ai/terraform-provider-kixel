# [S] Harden rotation version/overlap guards, origin stability, and auth-endpoint create safety

## Goal

Eliminate empty-string accidental rotations, silent emergency-rotation no-ops,
spurious `origin`/`updated_at` plan churn, silent null webhook secrets, and
live auth-endpoint overwrites during `Create` before `v0.1.0`.

## Plan

Decided 2026-12-28 (afk, `/quest-afk`):

- ✅ Keep flat `secret_rotation_version` + `secret_rotation_overlap_seconds`
  (matching `kixel_bucket.credentials_version` and Terraform's `*_version`
  conventions) and enforce non-empty version validators plus
  `ModifyPlan` overlap guards — closes the empty-string accidental-rotation
  trap and silent `overlap_seconds = 0` leak-response no-op without breaking
  HCL ergonomics (alternatives: nesting
  `secret_rotation = { version, overlap_seconds }`, which still permits empty
  versions and sticky `0` overlaps while diverging from `credentials_version`).
- ✅ Fail closed on `secret_rotation_overlap_seconds = 0` during `Create` or
  when set/changed to `0` during `Update` without changing
  `secret_rotation_version`, emit a plan warning on non-zero overlap changes
  without a version bump, and keep removing `secret_rotation_overlap_seconds`
  (`null`) a clean warning-free no-op — stops operators from arming a
  zero-overlap landmine on creation or thinking an incident rotation ran when
  zero API calls were sent, while preserving post-incident cleanup and teams
  pre-configuring non-zero standard overlaps (alternatives: erroring on all
  overlap changes without rotation, which blocks disarming `0` after an
  emergency; or warning only on `= 0`, which still lets incident responses
  silently no-op).
- ✅ Add a `GET /auth/endpoint` preflight guard in
  `kixel_auth_endpoint.Create` for `v0.1.0` while deferring atomic
  `POST`/`PATCH` migration to
  [auth-endpoint-post-patch.md](/quest/m1/auth-endpoint-post-patch.md) — stops
  `v0.1.0` `Create` from overwriting a live auth endpoint's URL/timeout before
  failing on an omitted secret, without blocking `v0.1.0` on upstream
  deployment of `moq-dev/moq.pro#7938` (alternatives: leaving `PUT` unguarded
  in `v0.1.0`, or blocking `v0.1.0` on upstream deployment).

Implementation:

- **Non-empty rotation triggers (`internal/provider/secret_rotation.go`, `internal/provider/bucket_resource.go`):**
  - Add `stringvalidator.LengthAtLeast(1)` on `secret_rotation_version` (in
    `addSecretRotation`) and `credentials_version` (on `kixel_bucket`),
    documenting in `MarkdownDescription` to omit the attribute or set `null`
    rather than `""` so empty strings or empty default variables never trigger
    unintended rotations. Do not reject surrounding whitespace because these
    version markers are compared locally and are never normalized by `/v1`.
- **Plan-time `secret_rotation_overlap_seconds` guard (`internal/provider/secret_rotation.go`, `internal/provider/access_resources.go`, `internal/provider/webhook_resource.go`):**
  - Add a shared `modifySecretRotationPlan` helper called from `ModifyPlan` on
    `authEndpointResource` and `webhookResource`:
    - On `Create` (`req.State.Raw.IsNull()`): if
      `secret_rotation_overlap_seconds` is known and equals `0`, add an
      attribute error at `path.Root("secret_rotation_overlap_seconds")`
      explaining that creation has no prior secret and leaving `0` armed causes
      zero-overlap downtime on the next routine rotation.
    - On `Update` (`!req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()`): when
      `secret_rotation_version` is known and equal to prior state (not
      rotating), and `secret_rotation_overlap_seconds` changed to a known
      non-null value:
      - If it equals `0`, add an attribute error at
        `path.Root("secret_rotation_overlap_seconds")` explaining that setting
        `0` alone does not rotate the signing secret and instructing the caller
        to change `secret_rotation_version` in the same apply.
      - Otherwise (non-zero change without a version bump), add an attribute
        warning at `path.Root("secret_rotation_overlap_seconds")` noting that
        no rotation will run until `secret_rotation_version` changes.
    - Clearing `secret_rotation_overlap_seconds` to `null` produces neither
      error nor warning.
- **Stable `origin` and `updated_at` (`internal/provider/access_resources.go`, `internal/provider/webhook_resource.go`, `internal/provider/bucket_resource.go`):**
  - Add a small `useStateUnlessURLChanged` plan modifier on
    `kixel_auth_endpoint.origin` and `kixel_webhook.origin` (preserving
    `req.StateValue` whenever `url` is known and equals prior state) so
    non-URL edits (`enabled`, `events`, `timeout_ms`, secret rotations) never
    cascade `(known after apply)` diffs to downstream resources.
  - In `bucketResource.ModifyPlan`, preserve `updated_at` from state whenever
    all immutable and patched fields (`project_id`, `endpoint` after
    `canonicalOriginPlanModifier`, `bucket`, `region`, `prefix`, `readable`)
    equal state and `credentials_version` is known and not requesting a
    rotation (covering removal of `credentials_version` to `null`, where
    `Update` makes zero API calls; compare attribute values directly rather
    than `resp.RequiresReplace`, which is empty during `ModifyPlan`).
- **Fail-closed `kixel_auth_endpoint.Create` preflight & `kixel_webhook.Create` one-time secret check (`internal/provider/access_resources.go`, `internal/provider/webhook_resource.go`):**
  - In `authEndpointResource.Create`, call `GET /auth/endpoint` (`Safe: true`)
    before `PUT`; if `existing.Origin != nil`, fail closed before mutating with
    a diagnostic naming the existing origin and instructing the caller to run
    `terraform import kixel_auth_endpoint.<name> <project_id>` instead of
    overwriting the live endpoint.
  - In `webhookResource.Create`, if
    `hook.Secret == nil || *hook.Secret == ""`, issue a compensating `DELETE`
    for the returned webhook ID before adding the error, refusing to leave an
    unusable live webhook untracked. If cleanup fails, include that failure and
    the ID in the diagnostic for manual recovery. Apply the same cleanup-first
    rule to the generated signing-key create check in the companion quest.
- **Tests & docs (`internal/provider/secret_rotation_test.go`, `internal/provider/bucket_resource_test.go`, `internal/provider/keys_webhooks_test.go`, `internal/provider/mock_test.go`, `docs/`):**
  - Update the mock webhook create response in
    `internal/provider/keys_webhooks_test.go` to return a non-empty `secret`,
    and update `TestAuthEndpointRecreatedDuringUpdateRetry` in
    `internal/provider/secret_rotation_test.go` so `GET /auth/endpoint` returns
    `origin: null` before the initial `PUT`.
  - Add tests covering: empty/whitespace `secret_rotation_version` and
    `credentials_version` rejection; `overlap_seconds = 0` error on create and
    on update without a version bump; warning on non-zero overlap-only update;
    clean `overlap_seconds = null` removal; stable known `origin` on non-URL
    webhook/auth updates and known `updated_at` on `credentials_version`
    removal; `kixel_auth_endpoint.Create` refusing an already-existing endpoint
    without issuing `PUT`; and `kixel_webhook.Create` failing loud when
    `secret` is omitted.
  - Update `templates/index.md.tmpl` and the `kixel_auth_endpoint` resource
    description for the overlap-only plan error and create preflight, then
    regenerate `docs/` with `just docs`.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and all
new offline Terraform CLI and protocol validation tests pass.

## Related

- [Switch kixel_auth_endpoint to atomic POST and PATCH](/quest/m1/auth-endpoint-post-patch.md) - supersedes the `GET` preflight and `PUT` recreation recovery once upstream `POST`/`PATCH` deploys
- [Fail closed on recording-rule replacement, signing-key mode switches, and prefix/name drift](/quest/m0/fail-closed-plan-and-drift-guards.md) - companion pre-`v0.1.0` fail-closed plan guards
- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - requires these guards before tagging
