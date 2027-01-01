# [S] Prune guard meta-tests and switch acceptance_org to TestAccOrg*

## Goal

Remove low-leverage test-of-test scaffolding (the ~280 LOC of `Test*FailClosed`
meta-tests added in `#106`) while keeping all real provider safety guards
(`TestSchemaGuards`, `contractGaps`, `TestLiveCoverage`, and
`acceptanceEndpoint`), and eliminate the hardcoded `acceptance_org` test regex
in `.github/workflows/test.yml` using an enforced `TestAccOrg*` naming
convention.

Non-goals: removing `TestSchemaGuards`, `TestContractValidators` /
`contractGaps`, `TestLiveCoverage`, `TestLiveEndpoint`, or
`TestLiveEndpointCallers`; changing provider runtime behavior or HCL schemas.

## Plan

Decided 2027-01-01 (`quest-plan`, maintainer):

- ✅ Prune the three `Test*FailClosed` meta-tests (`TestSchemaGuardsFailClosed`,
  `TestContractGapsFailClosed`, `TestLiveCoverageFailsClosed`, ~280 LOC) while
  keeping `TestSchemaGuards`, `contractGaps`, `TestLiveCoverage` (which
  mechanically enforces `preCheck` and per-resource acceptance coverage after
  `#108` removed those prose rules from `AGENTS.md`), and `acceptanceEndpoint`.
  Switch `acceptance_org` in `.github/workflows/test.yml` from a hardcoded
  test-name list to `-run '^TestAccOrg'`, paired with a runtime `TestAccOrg`
  prefix assertion in the org-scoped test helper. (Rejected: deleting
  `TestLiveCoverage` without replacing its `preCheck` and resource-coverage
  gates, or keeping the ~280 LOC of meta-tests and hardcoded CI regex.)

Implementation:

- **Prune `Test*FailClosed` meta-tests:**
  - `internal/provider/schema_guards_test.go`: remove
    `TestSchemaGuardsFailClosed` and its synthetic helpers (`requireFailure`,
    `guardProvider`, `guardResource`, `guardDataSource`, `guardValidator`,
    `guardModifier`), keeping `TestSchemaGuards` and its real protocol checks
    intact.
  - `internal/provider/contract_gaps_test.go`: remove
    `TestContractGapsFailClosed`, keeping `contractExemptions`, `contractGaps`,
    `contractLeaves`, and `contractEnums`.
  - `internal/provider/live_guards_test.go`: remove `TestLiveCoverageFailsClosed`,
    keeping `TestLiveCoverage` (and its helpers), `TestLiveEndpoint`,
    `TestLiveEndpointCallers`, `fakeEnv`, and `fatalRecorder`.
- **Switch `acceptance_org` to `TestAccOrg*` with runtime enforcement:**
  - Rename `TestAccProjectToken` in `internal/provider/resources_test.go` to
    `TestAccOrgProjectToken` (it requires the org-scoped `acceptance-org` token
    with `write:orgs/<org_id>/tokens` and `KIXEL_ACC_ORG_TOKENS=1`, matching
    `TestAccOrgToken`, `TestAccOrgDataSource`, and `TestAccOrgBillingSettings`).
  - Add a shared org-acceptance gate helper (called by `TestAccOrgProjectToken`,
    `TestAccOrgToken`, `TestAccOrgDataSource`, and `TestAccOrgBillingSettings`)
    that asserts `strings.HasPrefix(t.Name(), "TestAccOrg")` before checking
    its `KIXEL_ACC_ORG_*` opt-in env var, so any misnamed org-gated test fails
    loudly during local or CI runs rather than being silently skipped by
    `acceptance_org`.
  - Update `.github/workflows/test.yml` (`acceptance_org` job) to run
    `go test -v -timeout 15m -run '^TestAccOrg' ./internal/provider/` instead
    of `-run '^TestAcc(OrgBillingSettings|ProjectToken|OrgToken|OrgDataSource)$'`.
  - Update `README.md` where `TestAccProjectToken` and the opt-in `-run`
    command are documented to match `TestAccOrgProjectToken` and
    `^TestAccOrg(ProjectToken|Token|DataSource)$`.

Verification: `just ci` passes on Terraform and OpenTofu, `just acc -list .`
lists all `TestAcc*` functions with every org/token acceptance test under
`^TestAccOrg`, and post-merge `Tests` passes both `acceptance` and
`acceptance_org` on `main`.

## Related

- [/quest/m1/gate-ci-acceptance-on-code-changes.md](/quest/m1/gate-ci-acceptance-on-code-changes.md) - also edits `.github/workflows/test.yml` and `README.md`
