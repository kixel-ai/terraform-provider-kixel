# [S] Add provider protocol-conformance, Null/Unknown, and secret-redaction invariant tests

## Goal

Prevent schema, plan-modifier, `Null`/`Unknown`, `ImportState`, `404`
idempotency, and secret-leakage regressions across every current and future
resource and data source by unifying shared validation/import helpers and
enforcing protocol invariants programmatically in `go test`.

## Plan

Implementation:

- **Shared protocol helpers (`internal/provider/common.go`):**
  - Harden `importParts` and add `importSingleID` so every resource's
    `ImportState` rejects empty segments, extra/missing `/` separators,
    leading/trailing whitespace, and ASCII control characters before any HTTP
    request is built.
  - Delete legacy `replaceIfKnown()` if still present, keeping the shared
    canonical JWK key-material helper and safe diagnostic formatting helpers
    (which never `%q`-format sensitive input values into error messages).
- **Programmatic cross-resource protocol-conformance suite
  (`internal/provider/protocol_test.go`):**
  - Instantiate `provider.New("test")()` and iterate EVERY registered
    `resource.Resource` and `datasource.DataSource` dynamically so newly added
    `m1` resources are automatically gated without manual test registration:
    1. **Secret sensitivity audit:** walk every resource, data-source, and
       provider schema attribute recursively; assert every attribute whose name
       holds credentials (`token`, `secret`, `private_key`, `passphrase`,
       `access_key_id`, `secret_access_key`, `*_wo`, and `url` on
       `kixel_webhook`, `kixel_sync_target`, `kixel_auth_endpoint`) has
       `Sensitive: true` (or `WriteOnly: true`).
    2. **Zero-silent-destroy plan-modifier audit:** for every resource with
       `Optional: true, Computed: true` attributes lacking a static `Default`
       that can trigger `RequiresReplace` (such as `kixel_project.id` and
       `kixel_signing_key.algorithm`), invoke `PlanResourceChange` simulating a
       sibling-attribute update with the optional/computed attribute omitted
       (`null` in config, known in prior state) and assert `RequiresReplace` is
       empty (never silently destroys a generated-ID project or key!).
    3. **`Null`/`Unknown` & destroy fuzzing:** for every resource and data
       source, drive `ValidateConfig` with unknown optional/computed attributes
       (and unknown cross-validated pairs) asserting zero panics and zero false
       validation errors; drive `PlanResourceChange` on create (unknown
       computed inputs), update (unknown optional expressions), and destroy
       (`ProposedNewState.Raw == null`) asserting zero panics and zero
       `Unexpected Planned Resource State on Destroy` errors.
    4. **`ImportState` malformed-ID fuzzing:** for every resource implementing
       `ResourceWithImportState`, drive `ImportState` with `""`, `"/"`,
       `"a/b/c"`, `" pid "`, `"pid/id\n"`, and `"pid/"` asserting clean error
       diagnostics without panics.
    5. **Idempotent `404` `Read` & `Delete` audit:** configure every resource
       against an `httptest` server returning `404 not_found` on every route
       (simulating an out-of-band deleted resource or deleted parent project)
       and assert `Read` removes the resource from state with zero errors and
       `Delete` succeeds with zero errors (including `kixel_recording_rule`
       with `force_destroy = true`, `kixel_public_access`,
       `kixel_session_limits`, and `kixel_auth_endpoint`).
    6. **Zero-leak diagnostic audit:** feed sentinel secret values into
       invalid-config validation, provider configuration errors, and echoing
       HTTP error responses and assert no returned diagnostic summary or detail
       contains the sentinel secret.

Verification: `go test -race -v ./internal/provider/...` and `just ci` pass.

## Required

- [Switch provider defaults and acceptance CI to kixel.ai / kixel.wtf](/quest/m0/v2-contract-sync/kixel-cutover.md) - runs against the full settled `kixel_*` resource and data-source registry
- [Harden HTTP transport, redirect safety, empty-body guards, and concurrent 429 pacing](/quest/m0/client-transport-and-concurrency.md) - provides client-side error redaction and `token` attribute-path routing

## Related

- [Add kixel_stream_key resource for RTMPS and SRT ingest](/quest/m1/stream-key-resource.md) - automatically covered once registered
- [Add kixel_project_token resource for least-privilege app backends](/quest/m1/project-token-resource.md) - automatically covered once registered
- [Add kixel_transcode_rule and kixel_transcribe_rule resources](/quest/m1/transcode-and-transcribe-rules.md) - automatically covered once registered
- [Add zero-downtime secret rotation for webhooks and auth endpoints](/quest/m1/zero-downtime-secret-rotation.md) - automatically covered once registered
- [Add Terraform 1.11+ WriteOnly (*_wo) secret attributes for zero-secret state](/quest/m1/write-only-secrets.md) - automatically covered once registered
