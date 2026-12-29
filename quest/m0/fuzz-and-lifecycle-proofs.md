# [M] Add fuzz, property, lifecycle simulation, and applied-example proofs

## Goal

Prove parser/normalizer safety, HTTP client resilience, and Terraform resource
lifecycle/rotation invariants mechanically instead of relying solely on
hand-picked example tests:

1. Fuzz and property-test every canonicalizer, JWK/origin parser, and HTTP
   client safety guard (`parsePublicJWK`, `equivalentPublicJWK`,
   `canonicalBucketEndpoint`, `normalizeOrigin`, `withheldURL`,
   `ValidateEndpoint`, `ValidateToken`, `retryAfter`, `sanitizeBillingURL`,
   `scrubToken`, `truncateDiagnostic`, `client.List`).
2. Add a deterministic, seeded randomized Terraform lifecycle and
   fault-injection simulator against the OpenAPI 3.1-validated `mockV1`
   proving clean second `plan`, zero-downtime secret rotation under partial
   failures, import/adopt idempotence, and fail-closed invariants across every
   managed resource.
3. Upgrade offline example verification to apply `examples/quickstart/main.tf`
   and resource/data-source examples against `mockV1` and assert an empty
   second `plan` on both Terraform and OpenTofu.

Non-goals: running unbounded `-fuzztime` loops inside `just ci` (CI runs seed
corpora and deterministic seeded simulations; deep fuzz runs stay opt-in via
`go test -fuzz=...`), or replacing live staging acceptance (`TestAcc*`).

## Plan

Decided 2026-12-29 (`quest-plan`, maintainer):

- ✅ Place this verification suite in `m0` so agents can execute it immediately
  in parallel with upstream `/v1` waits, without adding it to
  [publish-v0-1-0.md](/quest/m0/publish-v0-1-0.md)'s `## Required` gate.
  (Rejected: deferring mechanical verification to `m1`, or blocking `v0.1.0`
  publish on the entire simulation suite.)
- ✅ Upgrade example testing beyond `terraform validate` to real offline
  `apply` -> empty second `plan` -> `destroy` against `mockV1` on both
  Terraform and OpenTofu, proving `VISION.md`'s clean-second-plan guarantee
  for every published example. (Rejected: leaving `tools/validate-examples.sh`
  at syntax-only `validate`.)

Implementation:

- **Parser/normalizer fuzzers and property tests
  (`internal/provider/validators_fuzz_test.go`, `internal/client/client_fuzz_test.go`):**
  - `FuzzParsePublicJWK` and `FuzzEquivalentPublicJWK`: assert `parsePublicJWK`
    never accepts `kty == "oct"` or any private parameter (`d`, `k`, `p`, `q`,
    `dp`, `dq`, `qi`, `oth`) across raw JSON, arbitrary whitespace, and
    base64url inputs; assert `equivalentPublicJWK` is reflexive on complete
    valid public JWKs, symmetric when both sides specify the same `alg` (or
    both omit it) under key reordering and server metadata additions (`kid`,
    `use`, `key_ops`), and preserves its intentional asymmetry when the
    configured key omits `alg` while the server key supplies it
    (`internal/provider/validators.go`).
  - `FuzzBucketOrigin`: assert `canonicalBucketEndpoint` is idempotent
    (`f(f(x)) == f(x)`), `sameBucketOrigin` satisfies reflexivity, symmetry,
    and transitivity on generated origin equivalence classes, and any URL with
    `http://`, userinfo, path, query, or fragment is rejected.
  - `FuzzClientGuards`: fuzz `ValidateEndpoint`, `ValidateToken`, `retryAfter`,
    `sanitizeBillingURL`, `scrubToken`, and `truncateDiagnostic`—assert no
    panics, valid UTF-8 after truncation, zero verbatim token leakage, and
    non-loopback `http://` or control-character rejection.
  - `TestListPaginationProperties`: randomized page splits, empty pages,
    repeated cursors, and empty cursors always either reconstruct the exact
    flattened slice or fail loud without looping.
- **Seeded Terraform lifecycle & fault simulator
  (`internal/provider/lifecycle_sim_test.go`):**
  - Build a deterministic PRNG-driven state-machine harness (default fixed
    seed, overrideable via `KIXEL_SIM_SEED`, printing the seed on failure)
    exercising sequences of `Create`, `Refresh`, `Update`, in-place secret /
    credential rotation, `ImportState`, drift/out-of-band delete, and `Destroy`
    across `kixel_project`, `kixel_public_access`, `kixel_session_limits`,
    `kixel_auth_endpoint`, `kixel_signing_key`, `kixel_stream_key`, `kixel_bucket`,
    `kixel_recording_rule`, and `kixel_webhook` against `mockV1`.
  - Inject transient and partial faults (mid-body EOF, `409 held`,
    `503 unavailable`, failed rotation after metadata `PATCH`, missing create
    secret) and assert:
    1. Every converged step produces an empty follow-up `plan`.
    2. In-place secret/credential rotations never plan `RequiresReplace`, and
       failed rotations preserve successful metadata edits plus prior rotation
       version.
    3. Secrets and bearer tokens never leak into error diagnostics.
    4. Every wire exchange passes `mockV1`'s OpenAPI 3.1 validation.
- **Applied-example verification (`internal/provider/examples_test.go`):**
  - Load `examples/quickstart/main.tf` and the combined resource/data-source
    snippets from `examples/` (rewiring provider `endpoint` to `mockV1` and
    supplying ephemeral vars for `kixel_bucket` credentials and `public.jwk`),
    run `Apply` -> `PlanOnly` (`ExpectEmptyPlan`) -> `Destroy` via
    `unitParallelTest` so `just check` runs them on both Terraform and
    OpenTofu.

Verification: `just ci` passes on both Terraform and OpenTofu with zero drift,
and `go test -fuzz='^Fuzz' -fuzztime=15s ./internal/client ./internal/provider`
completes cleanly across every added fuzzer.

## Related

- [Compile-time typed OpenAPI wire client and legacy cleanup](/quest/m0/typed-openapi-client-and-cleanup.md) - sibling `m0` verification/pruning quest
- [Add schema-generated llms.txt, OpenAPI route coverage gate, and cold-start HCL eval](/quest/m0/agent-hcl-eval-and-coverage.md) - extends clean-second-plan proofs to cold-start agent HCL
