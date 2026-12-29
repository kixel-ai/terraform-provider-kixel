# m1: Post-`v0.1.0` OpenAPI wire alignment

## Goal

Switch `kixel_auth_endpoint` to atomic `POST`/`PATCH` once upstream `/v1` ships
those routes. Anchor `internal/client/` wire types and offline mock tests to `/v1`'s
published OpenAPI specification (`api.json`) after `v0.1.0` is published and
dogfooded so upstream API changes cannot drift silently. Further resources
(`kixel_project_token`, settled media/AI compute rules, org RBAC/CI tokens)
wait for real `v0.1.0` usage and frozen `/v1` contracts.
