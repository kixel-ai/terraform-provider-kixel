# Quests

## Goal

Ship a lean, misuse-proof, mechanically verified `v0.1.0` Terraform and
OpenTofu registry release of `kixel-ai/kixel` on the frozen `/v1` contract and
rapidly expand to full zero-dashboard org-to-project topology backed by
OpenAPI-compiled wire bindings, fuzz/property/lifecycle proofs, schema-derived
agent docs, and green live staging acceptance on both CLIs.

## Plan

- `m0`: Harden the provider lifecycle, client, validators, and developer/agent
  tooling, restore production OpenAPI tracking (`doc.kixel.ai`) once production
  deploys the pre-freeze `/v1` contract, and publish the signed `v0.1.0`
  Terraform and OpenTofu registry release.
- `m1`: Deepen mechanical proofs (lifecycle simulation, mock fidelity, wire
  codegen, and `llmsgen`) and expand toward `VISION.md`'s full zero-dashboard
  org-to-project topology, including standing media/AI transforms as `/v1`
  ships them.
