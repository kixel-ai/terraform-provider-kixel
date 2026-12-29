# [S] Fail closed on recording-rule replacement, signing-key mode switches, and prefix/name drift

## Goal

Eliminate silent state corruption, accidental recording wipes, and apply-time
normalization crashes before `v0.1.0` by enforcing fail-closed validation and
plan-time guards on `kixel_signing_key`, `kixel_recording_rule`, and
`kixel_project`.

## Plan

Decided 2026-12-28 (afk, `/quest-afk`):

- ✅ Keep `kixel_signing_key` as one resource with flat `algorithm` and
  `public_key` attributes and enforce mode-switch and post-import cryptographic
  matching in `ModifyPlan` — preserves the minimal quickstart HCL aligned with
  `VISION.md` while eliminating silent state corruption when switching
  `algorithm` to `public_key` or adopting a mismatched JWK after import
  (alternatives: splitting into `kixel_signing_key` and `kixel_public_key`
  resources, or nesting `generate`/`external` blocks which adds HCL ceremony
  and collides with Terraform's `import` keyword).
- ✅ Fail closed in `kixel_recording_rule` `ModifyPlan` whenever
  `force_destroy` changes (or is unknown) alongside any planned replacement
  (`prefix` or `project_id`), rather than relying on prose warnings — prevents
  silent production recording deletion when setting `force_destroy = false` in
  the same edit as a replacement (since Terraform's `Delete` runs with prior
  state's `force_destroy = true`) and prevents mid-apply `409` surprises on
  `false -> true` (alternatives: prose-only warnings, or silently ignoring
  `force_destroy` during replacement).
- ✅ Validate only inputs that `/v1` normalizes and Terraform would reject
  after apply. Reject outer slashes on `kixel_recording_rule.prefix` and
  explicit empty or untrimmed values for `kixel_project.name`.

✅ [Maintainer decision](https://github.com/kixel-ai/terraform-provider-kixel/pull/60#issuecomment-8173310263)
— Keep `kixel_project.name` `Optional+Computed` with `UseStateForUnknown()`.
A static `"Project"` default would rename imported or dashboard-renamed
projects when `name` is omitted. Requiring a name would break
`resource "kixel_project" "app" {}`.

Implementation:

- **`kixel_signing_key` mode-switch and post-import JWK matching (`internal/provider/signing_key_resource.go`, `internal/provider/validators.go`):**
  - Implement `resource.ResourceWithModifyPlan` on `signingKeyResource` and
    tighten `jsonEquivalentPlanModifier`:
    - When prior state exists (`!req.State.Raw.IsNull()`), `state.PublicKey` is
      null, and `plan.PublicKey` is non-null:
      - If `!state.PrivateKey.IsNull()` or
        `state.KeyType.ValueString() == "symmetric"`, append
        `path.Root("public_key")` to `resp.RequiresReplace` so switching a
        generated or symmetric key to `public_key` always replaces instead of
        silently no-oping in `Update`.
      - Otherwise (post-import adoption of an asymmetric key when
        `state.PublicJWK` is known and non-null): parse both `plan.PublicKey`
        and `state.PublicJWK` and verify cryptographic JWK equivalence—matching
        `kty`, `alg` (when present in `plan.PublicKey`), key-type-specific
        public parameters (`crv`/`x`/`y` for `EC`, `crv`/`x` for `OKP`,
        `n`/`e` for `RSA`, or all configured fields for any future `kty`), and
        the public key material and algorithm only. Ignore caller or
        server metadata such as `kid`, `scope`, `key_ops`, and `use`, because
        the API may canonicalize or synthesize those fields. Ignore JSON key
        order, whitespace, and base64url encoding. Adopt in place only when equivalent; append
        `path.Root("public_key")` to `resp.RequiresReplace` on any mismatch,
        missing `state.PublicJWK`, or unknown `plan.PublicKey`.
  - In `signingKeyResource.Create`, if a generated key
    (`plan.PublicKey.IsNull()`) returns an empty `key.PrivateKey`, issue a
    compensating `DELETE` for the returned key ID before adding the error. If
    cleanup fails, include that failure and the ID in the diagnostic rather
    than leaving an unusable key untracked.
  - Add defense-in-depth in `signingKeyResource.Update` so a non-equivalent
    `public_key` change can never silently succeed without an API call.
  - Fix the `TestKeysWebhooksPostImport` fixture in
    `internal/provider/keys_webhooks_test.go` (whose mock `publicKey` omitted
    `"x":"x"`, masking the mismatch bug) and add offline Terraform CLI tests
    for: `algorithm -> public_key` replacement, post-import matching
    `public_key` zero-delete adoption (JSON and base64url), post-import
    mismatched `public_key` replacement, and empty `privateKey` failure on
    generated key create.
- **`kixel_recording_rule` `force_destroy` replacement guard and `prefix` drift-trap validator (`internal/provider/recording_rule_resource.go`):**
  - Restore the outer-slash drift-trap validator on `prefix` using
    `stringvalidator.RegexMatches(regexp.MustCompile("^$|^[^/](?:.*[^/])?$"), "must be empty or have no leading or trailing '/' (unlike kixel_bucket.prefix)")`
    (no length or policy validator; `/v1` owns policy).
  - Implement `resource.ResourceWithModifyPlan` on `recordingRuleResource`
    (detecting planned replacement directly from the immutable attributes
    `!plan.Prefix.Equal(state.Prefix) || !plan.ProjectID.Equal(state.ProjectID)`
    rather than `resp.RequiresReplace`, because `terraform-plugin-framework`
    passes an empty `resp.RequiresReplace` into `ModifyPlan` and merges
    attribute-level replacements only afterwards):
    - Read `prefix`, `project_id`, and `force_destroy` individually with
      `req.Plan.GetAttribute` and `req.State.GetAttribute`, using `types.Object`
      for `archive` and `hls` if the model needs to inspect them. Do not decode
      the whole model in `ModifyPlan`, because unknown object values must remain
      valid during planning.
    - When `!req.State.Raw.IsNull() && !req.Plan.Raw.IsNull()`,
      `!plan.Prefix.Equal(state.Prefix) || !plan.ProjectID.Equal(state.ProjectID)`,
      and (`plan.ForceDestroy.IsUnknown()` or
      `!plan.ForceDestroy.Equal(state.ForceDestroy)`): emit an attribute error
      at `path.Root("force_destroy")` explaining that Terraform destroys the
      prior instance using state's `force_destroy` value (explicitly warning
      that recordings would be deleted when `state.ForceDestroy` is `true`) and
      instructing the caller to apply `force_destroy` alone first before
      changing `prefix` or `project_id`.
    - When all server fields—`project_id`, `prefix`, `archive`, `hls`,
      `transcribe`, and `enabled`—equal state and only `force_destroy` changed,
      restore `plan.UpdatedAt = state.UpdatedAt` so local-only toggles do not
      plan spurious `(known after apply)` diffs.
  - Update `force_destroy`'s `MarkdownDescription` to state that changing
    `force_destroy` in the same apply as a `prefix` or `project_id` replacement
    is refused at plan time. Keep the existing warning that replacement via
    other Terraform mechanisms still uses the prior state's value.
  - Add offline tests in `internal/provider/recording_rule_resource_test.go`
    and `internal/provider/mock_test.go` for `prefix` slash rejection
    (`"live/"`, `"/live"`, `"/"`), plan-time errors on both `true -> false` and
    `false -> true` `force_destroy` changes alongside `prefix` replacement, and
    stable `updated_at` on `force_destroy`-only updates.
- **`kixel_project.name` validation (`internal/provider/project_resource.go`)**
  - Add `stringvalidator.LengthAtLeast(1)` alongside the existing
    `trimmedStringValidator`. An explicit `name = ""` would otherwise be
    rewritten to `"Project"` by `/v1` on create, leaving Terraform with an
    inconsistent result. Keep the API in charge of naming new projects when
    `name` is omitted.
  - In `internal/provider/mock_test.go`, verify that empty and whitespace-only
    names fail before apply, an empty resource block accepts the API-assigned
    name, and omitting or removing `name` after import or a dashboard rename
    yields an empty plan and no rename request.
- Regenerate `docs/` with `just docs`.

Verification: `just ci` passes with zero `docs/` or `examples/` drift, and the
new offline Terraform CLI and protocol validation tests cover every guard above.

## Related

- [Harden rotation version/overlap guards, origin stability, and auth-endpoint create safety](/quest/m0/harden-rotation-and-auth-create-guards.md) - companion pre-`v0.1.0` anti-misuse guards for secret rotation and auth endpoints
- [Require HTTPS for non-loopback endpoints and surface billingUrl and grant errors](/quest/m0/harden-client-tls-and-error-contracts.md) - companion pre-`v0.1.0` client TLS and error-contract hardening
- [Publish v0.1.0 to the Terraform and OpenTofu registries](/quest/m0/publish-v0-1-0.md) - requires these guards before tagging
