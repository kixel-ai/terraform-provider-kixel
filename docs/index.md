---
page_title: "Kixel Provider"
description: |-
  Manage Kixel CDN projects, API tokens, public access, session limits, auth endpoints, signing keys, stream keys, customer buckets, recording rules, webhooks, and organization billing settings.
---

# Kixel Provider

Manage [Kixel](https://kixel.ai) CDN resources through its `/v1` [management API](https://doc.kixel.ai/api): projects, API tokens, public access, session limits, auth endpoints, signing keys, stream keys, customer buckets, recording rules, webhooks, and organization billing settings. Works with Terraform and OpenTofu.

## Authentication

Export an API token (`kixel_...`) as `KIXEL_TOKEN`, or set the `token` attribute:

- An **Organization token** (**Organization → API tokens** in [Kixel](https://kixel.ai/project)) outlives individual members and has the `Owner` role needed to delete projects. Grant `write:projects` for project management. Creating project tokens also requires `write:orgs/<org_id>/tokens`. Creating organization tokens requires that token grant and the permissions you delegate. Managing `kixel_org_billing_settings` requires `write:orgs/<org_id>/billing`.
- **Project token** (**Settings → API tokens** inside a project): scoped to one existing project. Cannot create or delete `kixel_project` resources or manage `kixel_org_billing_settings`. Using `force_destroy = true` on `kixel_recording_rule` requires both `write:recording` and `write:recordings` (otherwise the rule is disabled before recording deletion fails with `403`).

[Personal Account tokens](https://kixel.ai/settings/tokens) tie CI to one member's access. They cannot delete projects unless the member has the `owner` role. See [API tokens](https://doc.kixel.ai/tokens#api-tokens) for permissions.

The provider defaults to `https://api.kixel.ai/v1`. For staging, set `KIXEL_ENDPOINT` (or `endpoint`) to `https://api.kixel.wtf/v1` and use a staging token.

## Example Usage

```terraform
terraform {
  required_providers {
    kixel = {
      source  = "kixel-ai/kixel"
      version = "~> 0.1.0"
    }
  }
}

# Reads KIXEL_TOKEN and defaults to https://api.kixel.ai/v1.
# For staging, set KIXEL_ENDPOINT=https://api.kixel.wtf/v1 and use a staging token.
provider "kixel" {}
```

## Quickstart

Create a project and an `HS256` signing key to mint publish and watch media tokens:

```terraform
terraform {
  required_providers {
    kixel = {
      source  = "kixel-ai/kixel"
      version = "~> 0.1.0"
    }
  }
}

provider "kixel" {}

resource "kixel_project" "app" {}

resource "kixel_signing_key" "publish" {
  project_id = kixel_project.app.id
  algorithm  = "HS256"
  label      = "Quickstart"
}

output "project_id" {
  value = kixel_project.app.id
}

output "key_id" {
  value = kixel_signing_key.publish.id
}

output "private_key" {
  value     = kixel_signing_key.publish.private_key
  sensitive = true
}
```

Use `project_id`, `key_id`, and `private_key` to mint media tokens and broadcast; see the [Kixel quickstart](https://doc.kixel.ai/quickstart).

## Behavior

- **Idempotency.** Creates for `kixel_project`, `kixel_project_token`, `kixel_org_token`, `kixel_auth_endpoint`, `kixel_signing_key`, `kixel_stream_key`, `kixel_bucket`, `kixel_recording_rule`, and `kixel_webhook`, as well as auth endpoint updates and endpoint secret rotations, send an `Idempotency-Key` reused across retries within one request's retry loop (`kixel_public_access`, `kixel_session_limits`, and `kixel_org_billing_settings` use unkeyed `PUT`/`PATCH`). A new `terraform apply` generates a fresh key, so if a rotation commits after every response is lost, re-applying can rotate again and shorten the prior overlap window.
- **Retries:** Transient failures (`429`, `409 held`, `503 unavailable`, and timeouts or `5xx` responses on requests safe to repeat) retry up to 6 attempts with capped exponential backoff up to 30 seconds, honoring `Retry-After`. HTTP redirects and permanent errors fail immediately.
- **Imports and withheld values:** The API returns only the origin of webhook and auth endpoint URLs. After `terraform import`, the next apply writes the configured URLs back to state. Bucket credentials are write-only. Omit `credentials_version` on import to keep the existing credentials. Endpoint signing secrets (`kixel_webhook`, `kixel_auth_endpoint`) and imported asymmetric signing key `private_key` values remain `null` until rotated or replaced; imported symmetric (`HS256`) signing keys automatically refresh `private_key`. An imported `kixel_stream_key` keeps `secret` and `passphrase` `null` until replaced, because refreshes never call the audited reveal endpoint.

## Secret Rotation

### API tokens

Every argument change replaces a `kixel_project_token` or `kixel_org_token`. Use `lifecycle { create_before_destroy = true }` so dependent resources can switch to the new `token` before Terraform revokes the old one. For callers outside Terraform, add a second resource, switch callers, then remove the first resource in a later apply. Revocation takes effect immediately.

The API returns the secret only on creation. Terraform marks `token` sensitive but stores it in state, so restrict access to the state and its backups. Imported tokens keep `token = null` until replacement. After revocation or expiration, refresh removes the token from state. Set a future `expires_at` before recreating an expired token. A new token cannot outlive the token used to create it.

### Webhooks and auth endpoints

On an existing `kixel_webhook` or `kixel_auth_endpoint`, set or change `secret_rotation_version` and apply. The endpoint keeps its identity and Terraform updates its sensitive `secret` in place. Setting a version at creation establishes the initial value; after import, `secret` stays `null` until rotation.

During the overlap window, requests carry Standard Webhooks signatures from both secrets. Deploy the new secret to your receiver before `previous_secret_expires_at`. The API defaults to 24 hours (`86400` seconds). Changing only `secret_rotation_overlap_seconds` to a positive value produces a plan warning because the change applies to the next rotation.

For immediate cutover after a leak, set `secret_rotation_overlap_seconds = 0` and change `secret_rotation_version` in the same apply. Terraform rejects zero on creation and changes to zero without a version change. Remove the overlap setting after cutover to restore the default for future rotations. Removing the overlap or the version leaves the current secret in place.

The API retains one previous secret. Deploy the current secret before changing `secret_rotation_version` again, or the older overlap can end sooner than expected. Replacing an endpoint loses webhook delivery history and can interrupt authentication.

Before creating `kixel_auth_endpoint`, the provider checks for a live endpoint and stops if one exists. Import it with `terraform import kixel_auth_endpoint.<name> <project_id>`. The check and write are separate requests, so avoid concurrent changes. Never use `create_before_destroy` on this per-project singleton because replacement can delete the live endpoint.

### Signing keys

Changing `algorithm` or `public_key` on `kixel_signing_key` replaces the key and immediately invalidates tokens it signed. To rotate without downtime, keep two `kixel_signing_key` resources overlapping. Add the new key, move token signers to it, wait for existing tokens to expire, then remove the old key in a second apply. Never use a single-resource `create_before_destroy` rotation.

### Stream keys

Every `kixel_stream_key` argument replaces the key. Set `lifecycle { create_before_destroy = true }` so the new key exists before the old one is deleted. Deleting a key disconnects encoders still using it. To move encoders first, add a second `kixel_stream_key` for the same `path`, switch them to its `secret` or `passphrase`, then remove the old resource in a later apply. A path holds up to four keys, so both approaches need one free slot.

To rotate a single resource without other changes, run `terraform apply -replace=kixel_stream_key.<name>`. When a key with `expires_at` expires, the API eventually deletes it and the next plan recreates it. Set a future `expires_at` first because the API refuses a past one.

### Bucket credentials

The write-only `access_key_id` and `secret_access_key` arguments on `kixel_bucket` require Terraform >= 1.11 or OpenTofu >= 1.11. Supply them through ephemeral variables to keep the inputs out of saved plans and state.

Creation records the optional `credentials_version` in state. To rotate credentials in place, supply the new pair and set or change this non-secret version. The provider sends the credential update with an in-place `PUT`. Changing only the keys or removing the version leaves the current credentials in place. If a rotation loses its HTTP response, apply the new credential pair again before revoking the old pair.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `endpoint` (String) API base URL including `/v1`. Use HTTPS. HTTP is allowed only for exact lowercase `localhost` or a loopback IP address. Defaults to the `KIXEL_ENDPOINT` environment variable, then `https://api.kixel.ai/v1`.
- `token` (String, Sensitive) API token (`kixel_...`). Defaults to `KIXEL_TOKEN`. For CI, use an Organization token (**Organization → API tokens** in [Kixel](https://kixel.ai/project)). It outlives individual members and has the `owner` role required to delete projects. Use a Project token (**Settings → API tokens** inside a project) for one existing project without creating or deleting projects. [Personal Account tokens](https://kixel.ai/settings/tokens) depend on one member's access and cannot delete projects without the `owner` role.
