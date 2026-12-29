# [S] Add kixel_org_billing_settings resource

## Goal

Eliminate organization billing-contact click-ops by managing
`/v1/orgs/{oid}/billing/settings` declaratively via
`kixel_org_billing_settings`, with zero volatile state.

Non-goals: managing payment methods or Stripe portal sessions (stay in the
browser per `VISION.md`), exposing derived `billingRecipient` in Terraform
state (changes whenever org owners change when `billingContact` is `null`),
or creating/deleting organizations (`POST /v1/orgs` requires an Account token).

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Ship `kixel_org_billing_settings` as an independent `[S]` quest in `m1`,
  decoupled from [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md) so it runs
  immediately against live `/v1/orgs/{oid}/billing/settings`. (Rejected:
  bundling it with `api-token-resources.md` or waiting for `v0.1.0`.)
- ✅ Omit computed `billingRecipient` from resource state so a resource with
  `billing_contact = null` (first-owner fallback) never drifts when org
  ownership changes, matching `VISION.md`'s no-volatile-state rule. (Rejected:
  exposing `billing_recipient` as a computed attribute.)

Implementation:

- **Wire types / ops (`tools/wire/main.go`, `internal/client/*_gen.go`):**
  - Generate `BillingSettings` and `BillingSettingsPatch` (plus typed
    `getOrgBillingSettings` and `updateOrgBillingSettings` ops if
    [typed-openapi-client-and-cleanup.md](/quest/m0/typed-openapi-client-and-cleanup.md)
    has landed) from `api/openapi.json`.
- **Resource (`internal/provider/org_billing_settings_resource.go`, `internal/provider/validators.go`, `internal/provider/provider.go`):**
  - Per-org singleton on `/v1/orgs/{oid}/billing/settings` (`x-role: owner`),
    mirroring `kixel_session_limits`:
    - `org_id`: Required, String, `RequiresReplace`, non-empty without `/`
      (shared `orgIDValidator` reusable by
      [api-token-resources.md](/quest/m1/api-token-resources.md)).
    - `billing_contact`: Optional, String,
      `trimmedStringValidator{name: "billing contact"}` and
      `stringvalidator.LengthAtLeast(1)`. Omit or set to `null` to route
      invoices to the org's first owner; let `/v1` own email validation.
  - `Create` / `Update`: send `PATCH /v1/orgs/{oid}/billing/settings`
    (`Safe: true`) with `BillingSettingsPatch{BillingContact: client.SetPtr(...)}`
    when changed (or `GET` on no-op update).
  - `Read`: `GET /v1/orgs/{oid}/billing/settings` (`404` -> `RemoveResource`).
  - `Delete`: reset `billingContact` to `null` via `PATCH {"billingContact": null}`
    (`Safe: true`), treating `404` as success.
  - `ImportState`: `<org_id>`.
  - On `403 forbidden`, emit actionable remediation naming the `owner` role /
    org billing grant (Organization token or Owner-role token).
  - Register in `internal/provider/provider.go`.
- **Tests, examples, and docs:**
  - Add `/v1/orgs/{oid}/billing/settings` to `mockV1` (OpenAPI 3.1 validated)
    and offline tests covering create, update, clear to `null`, import, `404`
    drift, `403` diagnostics, and destroy reset.
  - Add opt-in live staging `TestAccOrgBillingSettings` gated behind
    `KIXEL_ACC_ORG_BILLING=1` (capturing and restoring the staging org's prior
    `billingContact` in `t.Cleanup`) so default `Tests` on `main` does not
    mutate a shared staging org's Stripe contact or require extra org-billing
    grants on `KIXEL_WTF_TOKEN`.
  - Add `examples/resources/kixel_org_billing_settings/{resource.tf,import.sh}`,
    update `README.md` resource table and OpenAPI coverage maps if present,
    then run `just docs`.

Verification: `just ci` passes on Terraform and OpenTofu with zero drift, and
opt-in staging acceptance
(`KIXEL_ACC_ORG_BILLING=1 just acc -run '^TestAccOrgBillingSettings$'`) passes
and restores the prior billing contact.

## Related

- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - shares `orgIDValidator` and org-level scope
- [Add kixel_stream_key resource](/quest/m1/stream-key-resource.md) - sibling `m1` zero-dashboard resource
