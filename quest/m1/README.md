# m1: Post-v0.1.0 OpenAPI contract alignment

## Goal

Anchor the provider's `/v1` wire types and offline tests to `/v1`'s published
OpenAPI specification (`api.json`) after `v0.1.0` ships so upstream API changes
cannot drift silently. Any further resource additions (`kixel_project_token`,
compute rules, etc.) wait for real `v0.1.0` usage and frozen `/v1` endpoints.
