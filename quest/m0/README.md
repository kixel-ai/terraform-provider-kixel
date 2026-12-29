# m0: Mechanically verified `v0.1.0` on frozen `/v1` and registry publish

## Goal

Bring the `v0.1.0` provider onto the frozen `/v1` contract with compile-time
typed OpenAPI wire bindings, fuzz/property/lifecycle fault proofs, schema-derived
`llms.txt` + OpenAPI route coverage + cold-start HCL evals, complete live
staging acceptance on Terraform and OpenTofu, gated `release.yml` publishing,
pre-freeze signing-key alignment (`custody`, `scope`, `jwk`, `enabled`), and
the signed `v0.1.0` registry release.
