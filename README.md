# Terraform Provider for Kixel

Manage [Kixel](https://kixel.ai) CDN resources with Terraform or OpenTofu using the `/v1` [management API](https://doc.kixel.ai/api).

```hcl
terraform {
  required_providers {
    kixel = {
      source = "kixel-ai/kixel"
    }
  }
}

provider "kixel" {} # Reads KIXEL_TOKEN and defaults to https://api.kixel.ai/v1

resource "kixel_project" "app" {}

resource "kixel_signing_key" "publish" {
  project_id = kixel_project.app.id
  algorithm  = "HS256"
}
```

Not yet published to the Terraform or OpenTofu registries (pre-1.0). See [docs/index.md](docs/index.md) for authentication, behavior, secret rotation, and provider configuration.

## Resources and Data Sources

| Type | Kind | Description |
| --- | --- | --- |
| [`kixel_project`](docs/resources/project.md) | Resource | Project namespace |
| [`kixel_public_access`](docs/resources/public_access.md) | Resource | Anonymous publish/subscribe prefixes (project singleton) |
| [`kixel_session_limits`](docs/resources/session_limits.md) | Resource | Per-token and per-remote live session caps (project singleton) |
| [`kixel_auth_endpoint`](docs/resources/auth_endpoint.md) | Resource | Tokenless session authorization endpoint (project singleton) |
| [`kixel_signing_key`](docs/resources/signing_key.md) | Resource | Media token signing keys (`ES256`, `ES384`, `HS256`, or imported JWK) |
| [`kixel_bucket`](docs/resources/bucket.md) | Resource | Customer S3-compatible bucket for HLS recordings |
| [`kixel_recording_rule`](docs/resources/recording_rule.md) | Resource | Path-prefix recording rules (managed archive or HLS bucket) |
| [`kixel_webhook`](docs/resources/webhook.md) | Resource | Signed event delivery endpoints |
| [`kixel_project`](docs/data-sources/project.md) | Data Source | Read an existing project |

## Local Installation

Build and install the provider binary into `GOBIN` (or `$(go env GOPATH)/bin`) with `just install` before configuring `dev_overrides`:

```sh
just install
```

For a checkout-local plugin directory, build the binary there instead:

```sh
mkdir -p .terraform.d/kixel
go build -o .terraform.d/kixel/terraform-provider-kixel .
```

Then point a Terraform or OpenTofu CLI config (`~/.terraformrc` or `TF_CLI_CONFIG_FILE`) at that directory:

```hcl
provider_installation {
  dev_overrides {
    # Use /path/to/go/bin after `just install`, or the checkout-local directory.
    "kixel-ai/kixel" = "/path/to/go/bin"
    # "kixel-ai/kixel" = "/path/to/repository/.terraform.d/kixel"
  }
  direct {}
}
```

## Development

Requires Go and [just](https://just.systems) (`just check`, `just ci`, `just docs`, `just validate-examples`, and `just acc` require Terraform). When Go or Terraform is missing from `PATH`, `just check` and `just ci` enter the pinned [Nix](https://nixos.org) development shell defined in `flake.nix`.

```sh
just check              # build, vet, race tests, lint
just ci                 # run check, regenerate docs/ and examples/, validate examples, and fail on drift (used by .githooks/pre-push)
just docs               # format examples/ and regenerate docs/ from schemas, templates/, and examples/
just validate-examples  # validate the quickstart and resource/data-source snippets against the built provider
just install            # install the provider binary into GOBIN for dev_overrides
just acc                # run real-API acceptance tests against KIXEL_ENDPOINT (TF_ACC=1)
just sweep              # delete leftover tfacc-* projects from failed acceptance runs
```

Acceptance tests create and destroy real projects named `tfacc-*`. Before running `just acc` or `just sweep`, set `KIXEL_ENDPOINT=https://api.kixel.wtf/v1` and set `KIXEL_TOKEN` to a dedicated staging Organization token with `write:projects`.

On pushes to `main` and manual runs on `main`, [Tests](.github/workflows/test.yml) runs acceptance tests on staging with Terraform and OpenTofu using the `acceptance` environment's `KIXEL_WTF_TOKEN`. Bucket tests use a local HTTP server and need no S3 credentials.

## Releasing

Pushing a `v*` tag triggers [`.github/workflows/release.yml`](.github/workflows/release.yml), which runs GoReleaser to build all target platforms, GPG-sign the checksums using the `release` environment, and publish a GitHub release with `terraform-registry-manifest.json` (Protocol 6.0).

## License

Licensed under either of [Apache License 2.0](LICENSE-APACHE) or [MIT](LICENSE-MIT) at your option.
