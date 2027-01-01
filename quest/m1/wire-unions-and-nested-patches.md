# [S] Support tagged oneOf unions and nested merge patches in tools/wire

## Goal

Extend `tools/wire` to compile OpenAPI 3.1 tagged `oneOf` unions (closed request
unions such as `TransformInput` and open response unions with an
`additionalProperties: true` catch-all such as `Transform`) and nested `anyOf`
merge-patch config objects (`TransformPatch.config` / `TransformConfig` using
`Patch[T]` fields for RFC 7396 merge patches) from `api/openapi.json`, without
changing existing generated client code or adding transform routes to
`operations` yet.

Non-goals: adding the transform CRUD operations to `operations` in
`tools/wire/main.go` (done in
[kixel-transform-resource.md](/quest/m1/kixel-transform-resource.md) so
`TestOpenAPICoverage` stays honest until the resource and acceptance tests
land), modifying existing generated types/methods in
`internal/client/*_gen.go`, or implementing `kixel_transform`.

## Plan

Decided 2027-01-01 (`quest-import`, orchestrator):

- ✅ Split `tools/wire` union and nested-patch codegen into this standalone `[S]`
  prerequisite ahead of
  [kixel-transform-resource.md](/quest/m1/kixel-transform-resource.md) and prove
  it against in-memory OpenAPI 3.1 fixtures plus the committed `api/openapi.json`
  transform schemas without adding transform routes to `operations` yet.
  (Rejected: bundling generator rewrites and the full resource in one `[L]` PR,
  or prematurely adding routes to `operations` before the resource exists.)
- ✅ Switch `tools/wire` from `ogen/gen.NewGenerator` IR to
  `github.com/ogen-go/ogen/openapi/parser.Parse` over resolved
  `*jsonschema.Schema` graphs directly. Verified against `api/openapi.json` and
  multi-variant fixtures: `gen.NewGenerator` collapses 1-branch `oneOf`
  (`TransformInput`) into `CreateTransformReq` (dropping the schema name),
  panics with `can't infer fields discriminator` once `Transform` has 2+ known
  kinds plus the open catch-all, and panics with `complex anyOf not implemented`
  once `TransformConfig` has 2+ `anyOf` branches; `openapi/parser.Parse`
  preserves `Ref.Ptr`, `OneOf`, `AnyOf`, `Const`/`ConstSet`, `Enum`,
  `AdditionalProperties`, `Nullable`, and recursive `$ref`s cleanly for 1 or N
  variants while keeping existing generated `internal/client/*_gen.go` output
  unchanged. (Rejected: bolting workarounds onto `gen.NewGenerator` IR that
  break as soon as a second transform kind lands.)
- ✅ Keep `Safe: true` on generated `PATCH` methods (including future
  `UpdateTransform`), because RFC 7396 merge patches and revision-CAS `PATCH`
  are safe to retry on ambiguous failures (retrying after a dropped-commit
  response fails closed with `409 invalid_state` rather than overwriting).
  (Rejected: disabling retries for `PATCH` or adding per-operation exceptions.)

Implementation:

- **Parser migration (`tools/wire/main.go`):**
  - Replace `gen.NewGenerator` with `parser.Parse(spec, parser.Settings{})`
    after `selectOperations(spec)`, keeping the OpenAPI 3.1 version check and
    all existing rules for plain structs, nullable `oneOf: [{$ref}, {type: "null"}]`
    and `type: [T, "null"]`, recursive `$ref`s, untyped/any fields as
    `json.RawMessage` (`SigningKey.PublicKey`), `int32 -> int64`,
    `time.Time -> string`, enums as primitive strings, `Idempotency-Key`
    enforcement on `POST`, and pagination validation.
  - Confirm `go generate ./internal/client` produces zero diff in
    `internal/client/ops_gen.go` and `internal/client/types_gen.go` for the
    existing `operations` allowlist.
- **Tagged `oneOf` unions (request and response):**
  - Recognize non-null object `oneOf` schemas whose known branches are objects
    with a required string tag property fixed by `ConstSet`/`Const` (as in
    `Transform`, `api/openapi.json:4577-4658`: `kind: { const: "transcribe" }`)
    or single-element `Enum` (as in `TransformInput`,
    `api/openapi.json:4713-4753`: `kind: { enum: ["transcribe"] }`), with an
    optional single open catch-all branch (`AdditionalProperties != nil &&
    *AdditionalProperties == true` and an unconstrained required string tag
    field, corresponding to `Transform`'s `not: { enum: ["transcribe"] }`
    branch).
  - Render both 1-branch and multi-branch tagged `oneOf` schemas uniformly
    under the referenced schema name (`Transform`, `TransformInput`), with
    deterministic variant struct names (for example, `TransformTranscribe`,
    `TransformInputTranscribe`).
  - **Response union (`Transform`):**
    - Generate a struct holding the tag field (`Kind string`), one typed
      pointer per known variant (e.g., `Transcribe *TransformTranscribe`), and
      `Unknown json.RawMessage` capturing the raw object when `Kind` falls
      through to the open catch-all (so `Create` cleanup can inspect `"id"` on
      an unknown additive response without guessing fields).
    - `UnmarshalJSON`: decode the tag field first; dispatch known tags into
      their typed variant struct; for any other tag on an open union —
      **including empty `{}` where `Kind == ""`** — leave variant pointers nil
      and return `nil` so `TestOpenAPIOperations`
      (`internal/provider/openapi_test.go:131`) stays green without
      special-casing.
    - `MarshalJSON`: support marshaling for `mockV1` (`jsonReply`) by
      marshaling the single populated variant (guaranteeing its fixed tag
      value), marshaling `Unknown` (or `{"kind": ...}`) for catch-all values,
      marshaling `{}` when zero, and returning an error if more than one
      variant pointer is set.
  - **Request union (`TransformInput`):**
    - Generate a struct holding one typed pointer per known variant (e.g.,
      `Transcribe *TransformInputTranscribe`).
    - `MarshalJSON`: when zero (all variant pointers nil), return `{}`, `nil`
      so `TestOpenAPIOperations`'s zero-value reflection probe
      (`internal/provider/openapi_test.go:121-147`, which checks
      `r.ContentLength > 0` with no marshal error) passes cleanly; when >1
      variant is set, return an error; when 1 variant is set, marshal it with
      its fixed tag value (`"kind": "transcribe"`) enforced on the wire so
      callers cannot omit or mismatch the tag.
- **Nested `anyOf` merge-patch configs (`TransformPatch.config` / `TransformConfig`):**
  - When visiting a `patch`-role struct (`TransformPatch`,
    `api/openapi.json:4782-4816`), propagate the `patch` role into nested
    `anyOf` object schemas (`TransformConfig`, `api/openapi.json:4659-4712`) and
    their branch structs so optional fields inside nested config objects render
    as `Patch[T]` with `json:"...,omitzero"`.
  - Render `TransformConfig` uniformly for 1-branch and multi-branch `anyOf`
    with `MarshalJSON` (zero -> `{}`, single non-nil branch -> marshaled branch,
    >1 branch -> error), so `TransformPatch{Revision: "1"}` omits `config` and
    `TransformPatch{Revision: "1", Config: client.Set(TransformConfig{...})}`
    with `Language: client.SetPtr[string](nil)` marshals
    `{"config":{"language":null},"revision":"1"}` (clearing `language` via
    RFC 7396 merge patch while omitted keys stay untouched). Name `$ref`
    branches in `anyOf` after their referenced schema name, and name inline
    (non-`$ref`) branches deterministically by position (`<UnionName>0`,
    `<UnionName>1`, ... with wrapper fields `Variant0`, `Variant1`, ...); when
    `/v1` adds a second transform kind to `TransformConfig.anyOf`, emit each
    branch as a named `$ref` upstream in `moq-dev/moq.pro` (per `AGENTS.md`) so
    branch names stay semantic rather than positional.
  - Panic on unsupported `oneOf`/`anyOf` shapes (untagged non-null `oneOf`,
    multiple catch-all branches, duplicate tag values, non-object `anyOf`
    branches, or a schema used in both `patch` and non-`patch` roles).
- **Tests (`tools/wire/main_test.go`):**
  - Keep existing `TestRender`, `TestMethod`, and
    `TestRejectUnsupportedContracts` passing (migrated to `parser.Parse`).
  - Add in-memory OpenAPI 3.1 fixture tests covering: 1-branch and 2-branch
    tagged request `oneOf`, 1-known+catch-all and 2-known+catch-all response
    `oneOf`, 1-branch and 2-branch nested `anyOf` merge-patch configs, and
    rejection panics for unsupported unions.
  - Add an end-to-end generator test that parses the committed
    `../../api/openapi.json` (relative to `tools/wire` under `go -C tools test`)
    with `createTransform`, `getTransform`, `updateTransform`, and
    `deleteTransform` selected in memory, compiles and runs generated tests in a
    temp package, and proves:
    - `TransformInput` marshals zero `{}` and populated `transcribe` payloads
      (with `"kind":"transcribe"` enforced).
    - `Transform` unmarshals `transcribe`, unknown additive kinds
      (`{"id":"tr_2","kind":"transcode","extra":1}` with `Kind == "transcode"`,
      `Transcribe == nil`, and `Unknown` populated), and empty `{}` without
      error, and round-trips `MarshalJSON`.
    - `TransformPatch` marshals revision-only `{"revision":"1"}` and nested
      merge patch `{"config":{"language":null},"revision":"1"}`, and generated
      `UpdateTransform` sets `Safe: true`.

Verification: `just ci` passes on Terraform and OpenTofu with zero diff in
`internal/client/*_gen.go`, and `go -C tools test -race ./...` passes.

## Related

- [Add kixel_transform resource](/quest/m1/kixel-transform-resource.md) - consumes the generated union and nested merge-patch bindings
- [#105](https://github.com/kixel-ai/terraform-provider-kixel/issues/105) - tracks adding `kixel_transform` for `/v1/projects/{pid}/transforms`
