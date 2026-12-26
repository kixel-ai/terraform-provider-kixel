# [S] Add Terraform 1.11+ WriteOnly (*_wo) secret attributes for zero-secret state

## Goal

Offer additive, optional Terraform 1.11+ and OpenTofu 1.11+ `WriteOnly: true`
(`*_wo` + `*_wo_version`) attributes for all write-only secret inputs so
security-sensitive users can pass ephemeral S3 credentials and credentialed
URLs without ever persisting plaintext secrets in `terraform.tfstate` or plan
files, while keeping existing `Sensitive: true` attributes intact for `< 1.11`
compatibility.

## Plan

Context:

- `Sensitive: true` masks values in CLI output but still writes plaintext
  secrets to `terraform.tfstate`.
- PR #19 kept `Sensitive: true` as the primary pre-1.0 path so practitioners on
  Terraform/OpenTofu `< 1.11` are not forced into version-bump boilerplate,
  explicitly noting additive `*_wo` attributes remain possible.
- CI already tests on Terraform `1.17.*` and OpenTofu `1.13.*`, and the
  provider already depends on `terraform-plugin-framework v1.19.0` which
  supports `WriteOnly: true` natively.

Implementation:

- **Additive `*_wo` + `*_wo_version` attributes:**
  - **`kixel_bucket` (`internal/provider/bucket_resource.go`):**
    - Make `access_key_id` and `secret_access_key` `Optional` (instead of
      `Required`) and add optional `access_key_id_wo` (`WriteOnly: true`,
      `Sensitive: true`), `secret_access_key_wo` (`WriteOnly: true`,
      `Sensitive: true`), and `credentials_wo_version` (`Optional`, `String` —
      changing it triggers in-place `PUT /v1/projects/{pid}/buckets/{id}/credentials`
      with `Safe: true`, matching `secret_rotation_version`'s idiom so strings
      like `"v2"` or `time_rotating` outputs work).
    - Enforce via validators / `ValidateConfig` (with `IsUnknown()` guards):
      either both (`access_key_id`, `secret_access_key`) OR all three
      (`access_key_id_wo`, `secret_access_key_wo`, `credentials_wo_version`)
      must be set, and they conflict with each other.
  - **`kixel_webhook`, `kixel_sync_target`, and `kixel_auth_endpoint`:**
    - Make `url` `Optional` (instead of `Required`) and add optional `url_wo`
      (`WriteOnly: true`, `Sensitive: true`, same HTTPS public-host validator)
      and `url_wo_version` (`Optional`, `String` — changing it sends `url` in
      `PATCH` / `PUT`).
    - Enforce `ExactlyOneOf(url, url_wo)`, `ConflictsWith(url, url_wo_version)`,
      and `AlsoRequires(url_wo, url_wo_version)` with `IsUnknown()` guards.
- **Strict Terraform Plugin Framework `WriteOnly` protocol hygiene:**
  - In `Create` and `Update`, always read `*_wo` values from **`req.Config`**
    (never `req.Plan`, because the framework runs `NullifyWriteOnlyAttributes`
    during `PlanResourceChange` and nullifies `*_wo` in `Plan` and `State`).
  - Always keep `*_wo` fields null in every struct passed to `resp.State.Set` —
    **especially on partial-failure `Create`/`Update` state saves**, because
    `fwserver.CreateResource` skips `NullifyWriteOnlyAttributes` when returning
    an error diagnostic alongside partial state!
  - On partial failure in `kixel_bucket.Update` (`PATCH` succeeds, `PUT
    .../credentials` fails), persist the refreshed bucket metadata while
    keeping prior `state.CredentialsWoVersion` so the next `apply` retries
    credential rotation instead of silently reporting no changes.
  - On `Read` of `kixel_webhook`, `kixel_sync_target`, and `kixel_auth_endpoint`
    when using `url_wo` (`state.URL.IsNull() && !state.URLWoVersion.IsNull()`):
    preserve `state.URL = null` and `state.URLWoVersion`, while refreshing
    `origin` so out-of-band origin changes remain visible in `origin`.
  - On `ImportState`, `*_wo` and `*_wo_version` remain null; configuring
    `*_wo` + `*_wo_version` on the first apply after import updates in place
    without replacement.
- **Tests, examples, and docs:**
  - Add offline `httptest` provider tests (`terraform-plugin-testing` with
    `statecheck` / raw state JSON inspection) for all 4 resources proving:
    - Plaintext `access_key_id_wo`, `secret_access_key_wo`, and `url_wo` NEVER
      appear in saved Terraform state JSON — including on partial-failure
      `Create`/`Update` errors.
    - Bumping `credentials_wo_version` / `url_wo_version` triggers the expected
      in-place `PUT`/`PATCH` with the new config secret, while unchanged
      versions make no credential API calls.
    - Switching between `url` and `url_wo` (or `access_key_id` and `*_wo`) works
      in place without replacement; setting both or omitting `*_wo_version`
      fails `validate`.
  - Add ephemeral-secret usage notes to `examples/` and `templates/guides/` if
    present, and run `just docs`.

Verification: `just ci` passes with offline mock tests verifying zero secret
plaintext in state JSON across all 4 resources.

## Waiting

- Maintainer: PR #19 chose `Sensitive: true` as the primary pre-1.0 path while noting additive `*_wo` attributes remain possible. Should additive Terraform/OpenTofu 1.11+ `WriteOnly` (`*_wo` + `*_wo_version`) attributes ship in `m1` ahead of first publish, or wait until a post-1.0 minor release?
  - Ship additive `*_wo` attributes in `m1` ahead of first publish (Recommended) - zero breaking change or `< 1.11` breakage, lets security-sensitive users wire ephemeral Vault/Secrets Manager credentials with zero plaintext in `terraform.tfstate` from day one
  - Defer `*_wo` attributes until post-1.0 - smaller initial schema surface; users store S3 keys and credentialed URLs as `Sensitive: true` in state until a post-1.0 minor release adds `*_wo`

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - builds on the settled `kixel_bucket`, `kixel_webhook`, `kixel_sync_target`, and `kixel_auth_endpoint` resources

## Related

- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - shares the `*_version` in-place trigger pattern on `kixel_webhook` and `kixel_auth_endpoint`
- [Ship cold-start LLM docs, generated llms.txt, and validated examples](/quest/m1/llm-docs-and-examples.md) - documents `*_wo` zero-secret-state usage in `llms.txt` and guides
- [Add provider protocol-conformance, Null/Unknown, and secret-redaction invariant tests](/quest/m1/protocol-conformance-suite.md) - verifies `WriteOnly` sensitivity and zero-leak invariants
