# [S] Run org and token acceptance tests in an isolated CI staging org

## Goal

Restore automated Terraform and OpenTofu live staging acceptance coverage in
GitHub Actions for org-scoped and token-minting resources
(`kixel_org_billing_settings`, `kixel_project_token`, `kixel_org_token`,
`data.kixel_org`, and future `m1` org/RBAC resources) by running them in a
dedicated `acceptance-org` job/environment backed by an isolated throwaway
CI-only staging org on `https://api.kixel.wtf/v1`, while keeping the default
`acceptance` environment's `KIXEL_WTF_TOKEN` strictly least-privilege
(`write:projects`).

Non-goals: expanding `KIXEL_WTF_TOKEN`'s permissions in the default
`acceptance` environment, changing production credentials, or running live
org-billing mutations during local developer `just acc` runs without explicit
opt-in flags (`KIXEL_ACC_ORG_BILLING=1`, `KIXEL_ACC_ORG_TOKENS=1`).

## Plan

Decided 2026-12-31 (`quest-plan`, maintainer):

- ✅ Provision a dedicated isolated CI-only staging org with a separate
  `acceptance-org` GitHub Actions job/environment holding org/token scopes
  (`write:projects`, `write:orgs/<test_org_id>/billing`,
  `write:orgs/<test_org_id>/tokens`), keeping default `KIXEL_WTF_TOKEN` at
  `write:projects` while restoring mechanical CI acceptance coverage for
  `kixel_org_billing_settings` and token-minting resources (`kixel_project_token`,
  `kixel_org_token`, `data.kixel_org`). (Rejected: keeping org and
  token-minting acceptance tests opt-in with manual one-time maintainer
  verification, which stalled PR #87 and erodes live CI coverage across `m1`.)

Implementation:

- **Dedicated `acceptance-org` CI job (`.github/workflows/test.yml`):**
  - Keep the existing `acceptance` job (`environment: acceptance`,
    `KIXEL_WTF_TOKEN` with `write:projects`) and its `sweep` job unchanged so
    project-scoped acceptance stays fast, parallel, and least-privilege.
  - Add an `acceptance-org` job gated on `needs: build` and
    `if: github.ref == 'refs/heads/main'` using `environment: acceptance-org`
    and `KIXEL_TOKEN: ${{ secrets.KIXEL_WTF_ORG_TOKEN }}`,
    `KIXEL_ENDPOINT: https://api.kixel.wtf/v1`, `TF_ACC: "1"`,
    `KIXEL_ACC_ORG_BILLING: "1"`, and `KIXEL_ACC_ORG_TOKENS: "1"`.
  - **Serialize CLI runs against the singleton org:** `TestAccOrgBillingSettings`
    mutates the org's singleton `billing_contact`
    (`internal/provider/org_billing_settings_resource_test.go:160-214`), so
    concurrent Terraform and OpenTofu runs against the same staging org would
    race each other. Run the `terraform 1.17.*` and `tofu 1.13.*` matrix legs
    with `max-parallel: 1` (or sequentially in one job), relying on
    `test.yml`'s existing `concurrency.queue: max` to prevent overlapping runs.
  - Run only the org/token-scoped acceptance suite in `acceptance-org`
    (`-run '^TestAcc(OrgBillingSettings|ProjectToken|OrgToken|OrgDataSource)$'`),
    so it exercises `TestAccOrgBillingSettings` immediately and automatically
    picks up `TestAccProjectToken`, `TestAccOrgToken`, and
    `TestAccOrgDataSource` once
    [api-token-resources.md](/quest/m1/api-token-resources.md) (PR #87) lands.
  - Add an `always()` cleanup step (or `sweep-org` job using
    `environment: acceptance-org` and `KIXEL_WTF_ORG_TOKEN`) running
    `go test -v ./internal/provider/ -sweep=wtf -sweep-run=kixel_project` so
    any `tfacc-*` projects created by `TestAccProjectToken` in the isolated org
    are swept even on failure.
- **Align rules and docs (`AGENTS.md`, `VISION.md`, `README.md`):**
  - Update `AGENTS.md`, `VISION.md`, and `README.md` to state that CI live
    staging acceptance covers project-scoped resources under least-privilege
    `KIXEL_WTF_TOKEN` (`acceptance` environment) and org/token-scoped resources
    under the isolated CI-only staging org (`acceptance-org` environment),
    while local `just acc` keeps `KIXEL_ACC_ORG_BILLING=1` and
    `KIXEL_ACC_ORG_TOKENS=1` opt-in so developers do not mutate their own org
    by accident.

Verification: `just ci` passes locally, `.github/workflows/test.yml` passes
lint/validation, and `Tests` on `main` passes `build`, `acceptance`
(`terraform` + `tofu`), `acceptance-org` (`terraform` + `tofu`, running
`TestAccOrgBillingSettings` and—when landed—`TestAccProjectToken`,
`TestAccOrgToken`, and `TestAccOrgDataSource`), and both sweeps.

## Waiting

- Maintainer (action): Create a dedicated throwaway CI-only staging organization on `https://api.kixel.wtf`, mint an Owner-role organization token scoped strictly to that isolated org with `write:projects`, `write:orgs/<test_org_id>/billing`, and `write:orgs/<test_org_id>/tokens`, create the `acceptance-org` GitHub Actions environment restricted to `main`, and save the token as `KIXEL_WTF_ORG_TOKEN`. Verify: `gh secret list --env acceptance-org` lists `KIXEL_WTF_ORG_TOKEN`, and `GET /v1/orgs/<test_org_id>/billing/settings` succeeds with it on `https://api.kixel.wtf/v1` while the default `acceptance` environment's `KIXEL_WTF_TOKEN` remains unchanged (`write:projects` only).

## Related

- [Add kixel_project_token, kixel_org_token, and data.kixel_org resources](/quest/m1/api-token-resources.md) - token-minting resources whose live acceptance tests run in `acceptance-org`
