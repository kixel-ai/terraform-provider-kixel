# [S] Skip live staging acceptance on quest/docs-only pushes

## Goal

Avoid running live staging acceptance and sweep jobs (`acceptance`,
`acceptance_org`, `sweep`, `sweep_org`) in `.github/workflows/test.yml` on
`push` events to `main` that only change `quest/` files or repository prose
(`AGENTS.md`, `VISION.md`, `README.md`), while keeping `release.yml`
fail-closed so a release tag can only publish a commit whose live acceptance
jobs actually ran and succeeded.

Non-goals: skipping the offline `build` job on `main`, skipping live acceptance
on `workflow_dispatch`, or relaxing any check in `just ci`.

## Plan

Decided 2027-01-01 (`quest-plan`, maintainer):

- ✅ Gate live staging acceptance and sweep jobs in `.github/workflows/test.yml`
  on non-quest/non-prose changes so quest-planning and doc-only merges stop
  churning staging, while keeping `build` running on every push and hardening
  `.github/workflows/release.yml` to verify that `acceptance` and
  `acceptance_org` actually succeeded (not `skipped`) before signing a release.
  (Rejected: continuing to run full dual-CLI live staging acceptance on every
  `quest/` or `README.md` merge.)

Implementation:

- **Path-change gate in `.github/workflows/test.yml`:**
  - In `build` (with `fetch-depth: 0` or explicitly fetching `github.event.before`
    when non-zero), add an output `acceptance` (`"true"` or `"false"`):
    - Set `acceptance=true` unconditionally when
      `github.event_name == 'workflow_dispatch'`.
    - On `push`, inspect `git diff --no-renames --name-only "$BEFORE..$SHA"`
      (disabling rename detection so renaming a code file into `quest/` reports
      both the removed source path and the destination path). Fail closed
      (`acceptance=true`) if `$BEFORE` is empty, all-zeros, or not present in
      history, or if `git diff` fails.
    - Set `acceptance=false` only when every changed path matches `^quest/` or
      is one of `AGENTS.md`, `VISION.md`, or `README.md`; otherwise
      `acceptance=true`.
  - Gate both `acceptance` and `acceptance_org` on
    `github.ref == 'refs/heads/main' && needs.build.outputs.acceptance == 'true'`.
    (`sweep` and `sweep_org` already guard on
    `needs.<job>.result != 'skipped'`, so they skip automatically.)
- **Fail-closed release gate in `.github/workflows/release.yml`:**
  - A quest/prose commit that skips acceptance still finishes `Tests` with
    `completed/success`, which could mask an earlier failed acceptance run if
    tagged.
  - Update `Require a main commit with green Tests` in
    `.github/workflows/release.yml` to inspect the jobs of the latest `Tests`
    run for `$GITHUB_SHA` (`gh api repos/$GITHUB_REPOSITORY/actions/runs/$run_id/jobs`)
    and require both `Acceptance:` and `Acceptance org:` matrix jobs to exist
    and conclude `success` (never `skipped`).
  - On mismatch, fail with an actionable message explaining that if the tagged
    commit is still the tip of `main`, the releaser can trigger `Tests` via
    `workflow_dispatch` on `main` (which always runs live acceptance) and rerun
    `verify`; otherwise, because `release.yml` checks runs by the tagged commit
    SHA, move or cut the tag on a commit on `main` whose acceptance jobs passed.
- **Documentation (`README.md`):**
  - Note under Development/Releasing that `quest/`- and prose-only pushes to
    `main` run offline `build` without live staging acceptance, and that before
    tagging a docs/quest commit at the tip of `main` you must run `Tests` via
    `workflow_dispatch` (or tag a commit whose acceptance jobs already passed).

Verification: `just ci` passes locally, workflow YAML syntax and expressions
are validated, and pushing this change (which touches `.github/workflows/`)
triggers full `build`, `acceptance`, `acceptance_org`, `sweep`, and `sweep_org`
on `main`.

## Related

- [/quest/m1/prune-meta-tests-and-fix-org-acc-filter.md](/quest/m1/prune-meta-tests-and-fix-org-acc-filter.md) - also edits `.github/workflows/test.yml` and `README.md`
