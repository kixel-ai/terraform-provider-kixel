# [S] Make tools/wire oneOf union marshaling and unmarshaling fail closed

## Goal

Tighten generated tagged `oneOf` `MarshalJSON` and `UnmarshalJSON` methods in
`tools/wire/schema.go` (and regenerate `internal/client/types_gen.go`) so
missing discriminator tags, JSON `null`, empty zero-value union structs, and
conflicting open-union `Kind`/variant/`Unknown` fields fail closed instead of
silently encoding `{}` or ignoring mismatches.

Non-goals: changing `anyOf` merge-patch encoding (`{}` remains a valid empty
merge patch), changing HCL schemas, or changing `/v1` wire formats.

## Plan

Decided 2027-01-01 (`quest-plan`, maintainer):

- ✅ Add a standalone `[S]` `m1` quest to make `tools/wire` `oneOf` unions fail
  closed across `Transform`, `TransformInput`, and fixture unions (`unions.yaml`).
  (`quest/m1/kixel-transform-resource.md` already landed in `#113`, so this
  tightens the live generated `internal/client/types_gen.go` bindings directly.)
  (Rejected: leaving fail-open `{}`/`null` handling in place, or deferring to
  a future transform kind.)

Implementation:

- **Open and closed `oneOf` `UnmarshalJSON` (`tools/wire/schema.go`):**
  - Decode the discriminator into a pointer (`var tag struct { Value *string }`)
    instead of a bare `string`, and reject `tag.Value == nil || *tag.Value == ""`
    with a clear error (e.g. `<Name>: missing <tag>`).
  - This guarantees both open unions (`Transform`) and closed unions
    (`TransformInput`) reject `{}`, `null`, `{"kind": null}`, and `{"kind": ""}`,
    matching the OpenAPI catch-all contract (`required: ["kind"]` in
    `api/openapi.json` and `tagName` in `tools/wire/schema.go`).
- **Tagged `oneOf` `MarshalJSON` (`tools/wire/schema.go`):**
  - Stop sharing `case 0: return []byte("{}"), nil` between `oneOf` and `anyOf`.
    Keep `case 0: return []byte("{}"), nil` only for `anyOf` merge patches
    (`TransformConfig{}`), and make `oneOf` return an error (`<Name>: no variant
    is set`) when no variant (and, for open unions, no `Kind`/`Unknown`) is set.
  - For open unions, fail closed on conflicting fields instead of silently
    picking one:
    - If a known variant pointer (e.g. `u.Transcribe != nil`) is set and
      `u.Kind != ""` does not equal that variant's tag (`"transcribe"`), return
      an error.
    - If `u.Unknown != nil`, validate its JSON object contains a non-empty
      string discriminator tag that does not match any known variant, and if
      `u.Kind != ""` is also set, require `u.Kind` to equal that tag (preserving
      `UnmarshalJSON` → `MarshalJSON` round-trips for unknown variants).
    - If only `u.Kind != ""` is set (no known variant and `u.Unknown == nil`),
      reject known variant tags (which must use the typed pointer) and keep
      encoding `{"<tag>": u.<Tag>}` for synthetic unknown tags.
- **Regenerate and update tests:**
  - Run `go generate ./internal/client` so `internal/client/types_gen.go` picks
    up the tightened `Transform` and `TransformInput` methods.
  - Update `tools/wire/testdata/unions_test.go` (replace the old `{}` zero-value
    and empty-object open-unmarshal assertions with fail-closed assertions, and
    add cases for `null`, `{"kind":null}`, `{"kind":""}`, `Kind`/variant
    mismatch, `Kind`/`Unknown` mismatch, known tag smuggled in `Unknown`, and
    valid unknown-variant round-trips).
  - Check `internal/provider/transform_resource_test.go` and
    `internal/provider/mock_test.go` to confirm all existing transform tests
    pass cleanly with the stricter union codec.

Verification: `just ci` passes on Terraform and OpenTofu with zero generated
drift, including `go -C tools test -race -count=1 ./...` (`TestGeneratedUnions`
and `TestOpenAPIOperations`).
