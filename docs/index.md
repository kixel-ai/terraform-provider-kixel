---
page_title: "Kixel Provider"
description: |-
  Manage Kixel CDN projects, public access, session limits, auth endpoints, signing keys, customer buckets, recording rules, and webhooks.
---

# Kixel Provider

Manage [Kixel](https://kixel.ai) CDN resources through its `/v1` [management API](https://doc.kixel.ai/api): projects, public access, session limits, auth endpoints, signing keys, customer buckets, recording rules, and webhooks. Works with Terraform and OpenTofu.

## Authentication

Export an API token (`kixel_...`) as `KIXEL_TOKEN`, or set the `token` attribute:

- **Organization token** (**Organization → API tokens** in [Kixel](https://kixel.ai/project)): recommended for Terraform and CI. Its `Owner` role is required to destroy `kixel_project`; `write:projects` permits creating and managing projects and their sub-resources. It outlives individual members.
- **Project token** (**Settings → API tokens** inside a project): scoped to one existing project. Cannot create or delete `kixel_project` resources. Using `force_destroy = true` on `kixel_recording_rule` requires both `write:recording` and `write:recordings` (otherwise the rule is disabled before recording deletion fails with `403`).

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

- **Idempotency:** Creates for `kixel_project`, `kixel_auth_endpoint`, `kixel_signing_key`, `kixel_bucket`, `kixel_recording_rule`, and `kixel_webhook`, as well as auth endpoint updates and endpoint secret rotations, send an `Idempotency-Key` reused across retries within one request's retry loop (`kixel_public_access` and `kixel_session_limits` use unkeyed `PUT`/`PATCH`). A new `terraform apply` generates a fresh key, so if a rotation commits after every response is lost, re-applying can rotate again and shorten the prior overlap window.
- **Retries:** Transient failures (`429`, `409 held`, `503 unavailable`, and timeouts or `5xx` responses on requests safe to repeat) retry up to 6 attempts with capped exponential backoff up to 30 seconds, honoring `Retry-After`. HTTP redirects and permanent errors fail immediately.
- **Imports and withheld values:** The API returns only the origin of webhook and auth endpoint URLs. After `terraform import`, the next apply writes the configured URLs back to state. Bucket credentials are write-only. Omit `credentials_version` on import to keep the existing credentials. Endpoint signing secrets (`kixel_webhook`, `kixel_auth_endpoint`) and imported asymmetric signing key `private_key` values remain `null` until rotated or replaced; imported symmetric (`HS256`) signing keys automatically refresh `private_key`.

## Secret Rotation

### Webhooks and auth endpoints

On an existing `kixel_webhook` or `kixel_auth_endpoint`, set or change `secret_rotation_version` and apply. The endpoint keeps its identity and Terraform updates its sensitive `secret` in place. Setting a version at creation establishes the initial value; after import, `secret` stays `null` until rotation.

During the overlap window, requests carry Standard Webhooks signatures from both secrets. Deploy the new secret to your receiver before `previous_secret_expires_at`. The API defaults to 24 hours (`86400` seconds). Set `secret_rotation_overlap_seconds` to choose another window, or `0` with a version change for immediate cutover after a leak. A zero overlap on create or without a version change is refused at plan time. Removing `secret_rotation_version` leaves the current secret in place. A non-zero overlap-only edit warns that no rotation will run until the version changes.

The API retains one previous secret. Deploy the current secret before changing `secret_rotation_version` again, or the older overlap can end sooner than expected. Avoid replacing endpoints to rotate secrets: replacement loses webhook delivery history and can interrupt authentication. The provider refuses auth-endpoint creation when a live endpoint already exists and recommends import. Never use `create_before_destroy` on `kixel_auth_endpoint` because the per-project singleton replacement can delete the live endpoint.

### Signing keys

Changing `algorithm` or `public_key` on `kixel_signing_key` replaces the key and immediately invalidates tokens it signed. To rotate without downtime, keep two `kixel_signing_key` resources overlapping. Add the new key, move token signers to it, wait for existing tokens to expire, then remove the old key in a second apply. Never use a single-resource `create_before_destroy` rotation.

### Bucket credentials

The write-only `access_key_id` and `secret_access_key` arguments on `kixel_bucket` require Terraform >= 1.11 or OpenTofu >= 1.11. Supply them through ephemeral variables to keep the inputs out of saved plans and state.

Creation records the optional `credentials_version` in state. To rotate credentials in place, supply the new pair and set or change this non-secret version. The provider sends the credential update with an in-place `PUT`. Changing only the keys or removing the version leaves the current credentials in place. If a rotation loses its HTTP response, apply the new credential pair again before revoking the old pair.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `endpoint` (String) API base URL including `/v1`. Defaults to the `KIXEL_ENDPOINT` environment variable, then `https://api.kixel.ai/v1`.
- `token` (String, Sensitive) API token (`kixel_...`). Defaults to `KIXEL_TOKEN`. For CI, use an Organization token (**Organization → API tokens** in [Kixel](https://kixel.ai/project)). It outlives individual members and has the `owner` role required to delete projects. Use a Project token (**Settings → API tokens** inside a project) for one existing project without creating or deleting projects. [Personal Account tokens](https://kixel.ai/settings/tokens) depend on one member's access and cannot delete projects without the `owner` role.
