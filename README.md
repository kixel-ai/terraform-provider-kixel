# Terraform Provider for Kixel

Manage [Kixel](https://kixel.ai) CDN resources with Terraform or OpenTofu using the `/v1` [management API](https://doc.kixel.ai/api).

```hcl
terraform {
  required_providers {
    kixel = {
      source  = "kixel-ai/kixel"
      version = "~> 0.1.0"
    }
  }
}

provider "kixel" {} # Reads KIXEL_TOKEN and defaults to https://api.kixel.ai/v1

resource "kixel_project" "app" {}

resource "kixel_signing_key" "publish" {
  project_id = kixel_project.app.id
  algorithm  = "ES256"
  custody    = "api"
}
```

Published on the [Terraform Registry](https://registry.terraform.io/providers/kixel-ai/kixel/latest); the OpenTofu Registry listing is [pending](https://github.com/opentofu/registry/pull/7697). While the provider is `0.x`, only minor releases can break schemas, so pin `~> 0.1.0`. See [docs/index.md](docs/index.md) for authentication, behavior, secret rotation, and provider configuration. Agents can read the whole schema in [llms.txt](llms.txt).

## Resources and Data Sources

| Type | Kind | Description |
| --- | --- | --- |
| [`kixel_project`](docs/resources/project.md) | Resource | Project namespace |
| [`kixel_public_access`](docs/resources/public_access.md) | Resource | Anonymous publish/subscribe prefixes (project singleton) |
| [`kixel_session_limits`](docs/resources/session_limits.md) | Resource | Per-token and per-remote live session caps (project singleton) |
| [`kixel_auth_endpoint`](docs/resources/auth_endpoint.md) | Resource | Tokenless session authorization endpoint (project singleton) |
| [`kixel_signing_key`](docs/resources/signing_key.md) | Resource | Media token signing keys (`ES256`, `ES384`, `HS256`, or imported JWK) |
| [`kixel_stream_key`](docs/resources/stream_key.md) | Resource | RTMPS and SRT ingest credentials for one broadcast path |
| [`kixel_project_token`](docs/resources/project_token.md) | Resource | Least-privilege API token for one project |
| [`kixel_org_token`](docs/resources/org_token.md) | Resource | Organization API token for CI and automation |
| [`kixel_recording_rule`](docs/resources/recording_rule.md) | Resource | Path-prefix recording rules (managed archive) |
| [`kixel_transform`](docs/resources/transform.md) | Resource | Live captions for broadcasts matching a path prefix |
| [`kixel_webhook`](docs/resources/webhook.md) | Resource | Signed event delivery endpoints |
| [`kixel_org_billing_settings`](docs/resources/org_billing_settings.md) | Resource | Invoice and receipt contact (organization singleton) |
| [`kixel_project`](docs/data-sources/project.md) | Data Source | Read an existing project |
| [`kixel_org`](docs/data-sources/org.md) | Data Source | Read organization metadata |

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

Install Go and [just](https://just.systems). Offline checks and example validation require both Terraform and OpenTofu. When a tool a `just` recipe needs (`go`, `terraform`, `tofu`, or `jq`) is missing from `PATH`, the recipe enters the pinned [Nix](https://nixos.org) development shell defined in `flake.nix` automatically. Documentation generation uses Terraform.

```sh
just check              # build, vet, race tests, lint and validate examples on both CLIs
just ci                 # run check and fail on client, docs, llms.txt or example drift (used by .githooks/pre-push)
just fuzz 15s           # fuzz every parser and client guard at once for the given time
just sync-spec          # fetch the OpenAPI snapshot with curl and jq, then regenerate client types
just docs               # format examples/ and regenerate docs/ and llms.txt from schemas, templates/, and examples/
just validate-examples  # validate the quickstart and resource/data-source snippets against the built provider
just install            # install the provider binary into GOBIN for dev_overrides
just acc                # run real-API acceptance tests against KIXEL_ENDPOINT (TF_ACC=1)
just sweep              # delete leftover tfacc-* projects from failed acceptance runs
```

The offline tests validate the fake API against [api/openapi.json](api/openapi.json). `TestOpenAPICoverage` fails until every `/v1` operation is classified as implemented, planned, deferred, or a non-goal. `TestLifecycleSimulation` drives every resource through random changes, drift, and faults from a fixed seed. Set `KIXEL_SIM_SEED` to replay a failure or explore other sequences. Run `go generate ./internal/client` after editing the generator. To refresh from staging or a local export, set `KIXEL_OPENAPI_URL` to an HTTPS or `file://` URL before running `just sync-spec`. Review and commit the snapshot and generated types together. [OpenAPI Drift](.github/workflows/openapi-drift.yml) runs daily. It fails if production has drifted from the snapshot, and runs `just check` against both the production and staging specs, skipping route coverage for staging.

Acceptance tests create and destroy real projects named `tfacc-*`. Before running `just acc` or `just sweep`, set `KIXEL_ENDPOINT=https://api.kixel.wtf/v1` and set `KIXEL_TOKEN` to a dedicated staging Organization token with `write:projects`. Both refuse to run without an explicit `KIXEL_ENDPOINT`, and refuse `api.kixel.ai` unless `KIXEL_ACC_ALLOW_PROD=1`. The API also requires `write:orgs/<org_id>/tokens` to mint a project token in `TestAccProjectToken`.

Use `KIXEL_ACC_ORG_TOKENS=1 just acc -run '^TestAcc(ProjectToken|OrgToken|OrgDataSource)$'` to verify project and organization token rotation and organization metadata. Use an Owner-role Organization token with `write:orgs/<org_id>/tokens` and `write:projects`, plus access to the organization. The test tokens expire within the 15-minute test budget even if the run is interrupted.

`TestAccOrgBillingSettings` changes the token's own organization, so it is opt-in locally. Run it with `KIXEL_ACC_ORG_BILLING=1 just acc -run '^TestAccOrgBillingSettings$'` and a token that also has `write:orgs/<org_id>/billing`. It restores the previous billing contact when it finishes.

On pushes to `main` and manual runs on `main`, [Tests](.github/workflows/test.yml) runs project-scoped acceptance tests on staging with Terraform and OpenTofu using the least-privilege `acceptance` environment's `KIXEL_WTF_TOKEN`. The `acceptance-org` environment runs org- and token-scoped acceptance tests against an isolated CI-only staging organization with `KIXEL_WTF_ORG_TOKEN`, then sweeps it separately.

## Releasing

Until `1.0`, bump the minor version if any schema break has landed since the last tag, and the patch version otherwise.

Pushing a `v*` tag triggers [`.github/workflows/release.yml`](.github/workflows/release.yml), which first requires the tagged commit to be on `main` with a green Tests run, then runs `just ci` and an unsigned GoReleaser snapshot. If Tests is still running, rerun the failed job once it passes. Only then does it run GoReleaser to build all target platforms, GPG-sign the checksums using the `release` environment, and publish a GitHub release with `terraform-registry-manifest.json` (Protocol 6.0).

## License

Licensed under either of [Apache License 2.0](LICENSE-APACHE) or [MIT](LICENSE-MIT) at your option.
