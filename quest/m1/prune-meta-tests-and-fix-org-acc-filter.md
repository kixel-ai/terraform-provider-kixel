# [S] Prune guard meta-tests and switch acceptance_org to TestAccOrg*

## Goal

Remove low-leverage test-of-test scaffolding (`Test*FailClosed` meta-tests and
the AST-based `TestLiveCoverage` walker added in `#106`) while preserving the
real provider guards (`TestSchemaGuards`, `contractGaps`, and
`acceptanceEndpoint`), and eliminate the hardcoded `acceptance_org` test regex
in `.github/workflows/test.yml` using a `TestAccOrg*` naming convention.

Non-goals: removing `TestSchemaGuards`, `TestContractValidators` /
`contractGaps`, `TestLiveEndpoint`, or `TestLiveEndpointCallers`; changing
provider runtime behavior or HCL schemas.

## Plan

Decided 2027-01-01 (`quest-plan`, maintainer):

- ✅ Prune the ~250 LOC of `Test*FailClosed` meta-tests, drop the 145-LOC
  `go/parser`+`go/types` `TestLiveCoverage` AST walker, and switch
  `acceptance_org` in `.github/workflows/test.yml` from a hardcoded test-name
  list to `-run '^TestAccOrg'` so new org-scoped acceptance tests cannot be
  silently skipped in CI. Keep `TestSchemaGuards`, `contractGaps`, and
  `acceptanceEndpoint` (`TestLiveEndpoint` + `TestLiveEndpointCallers`).
  (Rejected: keeping all `#106` meta-tests and AST walker as-is, or leaving the
  hardcoded `acceptance_org` regex unchanged.)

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
- **Remove AST `TestLiveCoverage` walker while keeping prod-endpoint tests:**
  - `internal/provider/live_guards_test.go`: remove `TestLiveCoverage`,
    `resourceBlock`, `acceptanceFailures`, `isTest`, `noImports`, and
    `TestLiveCoverageFailsClosed` (and unused AST/types imports). Keep
    `TestLiveEndpoint`, `TestLiveEndpointCallers`, `fakeEnv`, and
    `fatalRecorder`.
- **Switch `acceptance_org` to `TestAccOrg*`:**
  - Rename `TestAccProjectToken` in `internal/provider/resources_test.go` to
    `TestAccOrgProjectToken` (it requires the org-scoped `acceptance-org` token
    with `write:orgs/<org_id>/tokens` and `KIXEL_ACC_ORG_TOKENS=1`, matching
    `TestAccOrgToken`, `TestAccOrgDataSource`, and `TestAccOrgBillingSettings`).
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
