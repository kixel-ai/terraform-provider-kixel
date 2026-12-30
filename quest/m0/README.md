# m0: Mechanically verified `v0.1.0` on frozen `/v1` and registry publish

## Goal

Finish the pre-`v0.1.0` pruning and frozen-`/v1` alignment—pruning `eval-hcl`
and deriving OpenAPI route coverage from `tools/wire`, removing retiring
`kixel_bucket` and HLS recording rules (`#77`), aligning `kixel_signing_key`
with pre-freeze `/v1` (`custody`, `scope`, `jwk`, `enabled`), and shipping the
signed `v0.1.0` Terraform and OpenTofu registry release.
