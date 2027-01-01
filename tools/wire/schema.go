package main

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/ogen-go/ogen/jsonschema"
)

// role is how the client uses a schema, which decides how absence is encoded.
type role int

const (
	response role = iota
	request
	patch
)

// model holds the Go declaration of every object schema reached so far, by name.
type model map[string]*declaration

type declaration struct {
	schema *jsonschema.Schema
	role   role
	source string
}

// source renders the imports and every declaration.
func (m model) source() string {
	var b strings.Builder
	imports := "import \"encoding/json\"\n"
	for _, name := range slices.Sorted(maps.Keys(m)) {
		if isUnion(m[name].schema) {
			imports = "import (\n\"encoding/json\"\n\"errors\"\n)\n"
		}
		b.WriteString(m[name].source)
	}
	return imports + b.String()
}

func isUnion(s *jsonschema.Schema) bool { return len(s.OneOf)+len(s.AnyOf) > 0 }

// goType returns a schema's Go type and whether it allows null. It declares
// every object it reaches, naming an inline one name.
//
// Integers use the framework's width, and timestamps and JWKs keep their bytes.
// Wire enums stay strings so new server values reach resource diagnostics.
func (m model) goType(s *jsonschema.Schema, name string, kind role) (typ string, null bool) {
	if s == nil {
		return "json.RawMessage", false
	}
	if ref := refName(s); ref != "" {
		name = ref
	}
	if len(s.OneOf) == 2 {
		if i := slices.IndexFunc(s.OneOf, func(b *jsonschema.Schema) bool { return b.Type == jsonschema.Null }); i >= 0 {
			typ, _ = m.goType(s.OneOf[1-i], name, kind)
			return typ, true
		}
	}
	if s.Type == jsonschema.Object || isUnion(s) || len(s.AllOf) > 0 {
		m.declare(s, name, kind)
		return name, s.Nullable
	}
	switch s.Type {
	case jsonschema.Empty:
		return "json.RawMessage", s.Nullable
	case jsonschema.String:
		return "string", s.Nullable
	case jsonschema.Boolean:
		return "bool", s.Nullable
	case jsonschema.Integer:
		if s.Format == "int32" || s.Format == "int64" {
			return "int64", s.Nullable
		}
	case jsonschema.Number:
		if s.Format == "" || s.Format == "double" {
			return "float64", s.Nullable
		}
	case jsonschema.Array:
		if len(s.Items) > 0 {
			break
		}
		item, null := m.goType(s.Item, name+"Item", kind)
		if null {
			panic(name + ": nullable array items are not supported")
		}
		return "[]" + item, s.Nullable
	}
	panic(fmt.Sprintf("%s: unsupported type %q with format %q", name, s.Type, s.Format))
}

// declare records the Go declaration of an object or union schema.
func (m model) declare(s *jsonschema.Schema, name string, kind role) {
	if prior, ok := m[name]; ok {
		if prior.schema != s && (s.Ref.IsZero() || prior.schema.Ref != s.Ref) {
			panic(name + ": two schemas share this name")
		}
		// A merge patch encodes absence and null differently from any other body.
		if prior.role != kind && (prior.role == patch || kind == patch) {
			panic(name + ": used both as a merge patch and elsewhere")
		}
		return
	}
	// Record the name before its members, which can refer back to it.
	d := &declaration{schema: s, role: kind}
	m[name] = d
	switch {
	case len(s.OneOf) > 0:
		d.source = m.oneOf(s, name, kind)
	case len(s.AnyOf) > 0:
		d.source = m.anyOf(s, name, kind)
	default:
		d.source = m.object(s, name, kind)
	}
}

// object renders a struct with one rule per kind of member:
//   - an optional merge-patch member is a Patch, which can be absent or null
//   - any other optional or nullable member is a pointer, or a nil slice
//   - requests omit an unset optional member; responses keep an explicit null
//     where the contract allows one
func (m model) object(s *jsonschema.Schema, name string, kind role) string {
	var fields []field
	for _, p := range properties(s, name) {
		f := field{name: goName(p.Name), tag: p.Name}
		typ, null := m.goType(p.Schema, name+f.name, kind)
		switch {
		case kind == patch && !p.Required:
			typ = "Patch[" + typ + "]"
			f.tag += ",omitzero"
		case !p.Required || null:
			if !strings.HasPrefix(typ, "[]") && typ != "json.RawMessage" {
				typ = "*" + typ
			}
			if !p.Required && (kind == request || !null) {
				f.tag += ",omitzero"
			}
		}
		f.typ = typ
		fields = append(fields, f)
	}
	return structType(name, fields)
}

// properties lists an object's members, merging an allOf of objects in order.
func properties(s *jsonschema.Schema, name string) []jsonschema.Property {
	if isUnion(s) || s.Type != jsonschema.Object && len(s.AllOf) == 0 {
		panic(name + ": expected an object")
	}
	if s.AdditionalProperties != nil && *s.AdditionalProperties || len(s.PatternProperties) > 0 {
		panic(name + ": additional properties are not supported")
	}
	var all []jsonschema.Property
	required := slices.Clone(s.Required)
	for _, part := range s.AllOf {
		if part.Nullable {
			panic(name + ": a nullable allOf branch is not supported")
		}
		all = append(all, properties(part, name)...)
		required = append(required, part.Required...)
	}
	all = append(all, s.Properties...)
	seen := map[string]bool{}
	for i, p := range all {
		if seen[p.Name] {
			panic(name + ": allOf repeats the member " + p.Name)
		}
		seen[p.Name] = true
		all[i].Required = p.Required || slices.Contains(required, p.Name)
	}
	return all
}

type field struct{ name, typ, tag string }

func structType(name string, fields []field) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\ntype %s struct {\n", name)
	seen := map[string]bool{}
	for _, f := range fields {
		if seen[f.name] {
			panic(name + ": two members are named " + f.name)
		}
		seen[f.name] = true
		fmt.Fprintf(&b, "%s %s", f.name, f.typ)
		if f.tag != "" {
			fmt.Fprintf(&b, " `json:%q`", f.tag)
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// variant is one alternative of a union: a pointer field of the wrapper struct.
type variant struct{ field, typ, value string }

// oneOf renders a union of objects told apart by the constant value of one
// required string member. An open union also has a catch-all branch, which
// keeps the raw object of a kind added after this contract.
func (m model) oneOf(s *jsonschema.Schema, name string, kind role) string {
	if kind == patch {
		panic(name + ": oneOf in a merge patch is not supported")
	}
	bare(s, name)
	var known []*jsonschema.Schema
	var open *jsonschema.Schema
	for _, b := range s.OneOf {
		switch {
		case b.Type != jsonschema.Object || b.Nullable:
			panic(name + ": a oneOf branch is not an object")
		case b.AdditionalProperties == nil || !*b.AdditionalProperties || b.Item != nil:
			known = append(known, b)
		case open != nil:
			panic(name + ": oneOf has two catch-all branches")
		default:
			open = b
		}
	}
	tag := tagName(known, open, name)

	var variants []variant
	values := map[string]bool{}
	for _, b := range known {
		value := tags(b, name)[tag]
		if values[value] {
			panic(fmt.Sprintf("%s: two branches have the %s %q", name, tag, value))
		}
		values[value] = true
		v := variant{field: goName(value), value: value}
		v.typ, _ = m.goType(b, name+v.field, kind)
		variants = append(variants, v)
	}
	var fields []field
	if open != nil {
		fields = append(fields, field{name: goName(tag), typ: "string"})
	}
	for _, v := range variants {
		fields = append(fields, field{name: v.field, typ: "*" + v.typ})
	}
	if open != nil {
		fields = append(fields, field{name: "Unknown", typ: "json.RawMessage"})
	}

	var b strings.Builder
	b.WriteString(structType(name, fields))
	fmt.Fprintf(&b, "\nfunc (u %s) MarshalJSON() ([]byte, error) {\nvar set []any\n", name)
	for _, v := range variants {
		// The outer tag shadows the variant's own, so they cannot disagree.
		fmt.Fprintf(&b, "if u.%[1]s != nil {\nset = append(set, struct {\nTag string `json:%[2]q`\n*%[3]s\n}{%[4]q, u.%[1]s})\n}\n", v.field, tag, v.typ, v.value)
	}
	if open != nil {
		b.WriteString("if u.Unknown != nil {\nset = append(set, u.Unknown)\n}\n")
		fmt.Fprintf(&b, "if len(set) == 0 && u.%[1]s != \"\" {\nset = append(set, map[string]string{%[2]q: u.%[1]s})\n}\n", goName(tag), tag)
	}
	endMarshal(&b, name)

	fmt.Fprintf(&b, "\nfunc (u *%s) UnmarshalJSON(data []byte) error {\nvar tag struct {\nValue string `json:%q`\n}\n", name, tag)
	b.WriteString("if err := json.Unmarshal(data, &tag); err != nil {\nreturn err\n}\n")
	if open != nil {
		fmt.Fprintf(&b, "*u = %s{%s: tag.Value}\n", name, goName(tag))
	} else {
		fmt.Fprintf(&b, "*u = %s{}\n", name)
	}
	b.WriteString("switch tag.Value {\n")
	for _, v := range variants {
		fmt.Fprintf(&b, "case %q:\nreturn json.Unmarshal(data, &u.%s)\n", v.value, v.field)
	}
	b.WriteString("}\n")
	if open != nil {
		b.WriteString("u.Unknown = append(json.RawMessage{}, data...)\nreturn nil\n}\n")
	} else {
		fmt.Fprintf(&b, "return errors.New(%q + tag.Value)\n}\n", name+": unknown "+tag+" ")
	}
	return b.String()
}

// tagName returns the one member that tells a union's known branches apart.
func tagName(known []*jsonschema.Schema, open *jsonschema.Schema, name string) string {
	if len(known) == 0 {
		panic(name + ": oneOf has no tagged branch")
	}
	var shared []string
	for tag := range tags(known[0], name) {
		if !slices.ContainsFunc(known, func(b *jsonschema.Schema) bool { _, ok := tags(b, name)[tag]; return !ok }) {
			shared = append(shared, tag)
		}
	}
	if len(shared) != 1 {
		panic(fmt.Sprintf("%s: oneOf needs exactly one member with a constant string in every branch, got %q", name, slices.Sorted(slices.Values(shared))))
	}
	if open != nil && !slices.ContainsFunc(open.Properties, func(p jsonschema.Property) bool {
		s := p.Schema
		return p.Name == shared[0] && p.Required && s.Type == jsonschema.String && !s.Nullable && !s.ConstSet && len(s.Enum) == 0
	}) {
		panic(name + ": the catch-all branch needs an unconstrained " + shared[0])
	}
	return shared[0]
}

// tags returns a branch's required members whose value is one constant string.
func tags(s *jsonschema.Schema, name string) map[string]string {
	out := map[string]string{}
	for _, p := range properties(s, name) {
		if !p.Required || p.Schema.Type != jsonschema.String || p.Schema.Nullable {
			continue
		}
		value := p.Schema.Const
		if !p.Schema.ConstSet && len(p.Schema.Enum) == 1 {
			value = p.Schema.Enum[0]
		}
		if value, ok := value.(string); ok {
			out[p.Name] = value
		}
	}
	return out
}

// anyOf renders a merge patch over one of several objects. Nothing tells the
// branches apart on the wire, so only an encoder is possible.
func (m model) anyOf(s *jsonschema.Schema, name string, kind role) string {
	if kind != patch {
		panic(name + ": anyOf outside a merge patch is not supported")
	}
	bare(s, name)
	var fields []field
	for i, b := range s.AnyOf {
		if b.Type != jsonschema.Object || b.Nullable {
			panic(name + ": an anyOf branch is not an object")
		}
		f := field{name: refName(b)}
		if f.name == "" {
			f.name = fmt.Sprintf("Variant%d", i)
		}
		typ, _ := m.goType(b, fmt.Sprintf("%s%d", name, i), kind)
		f.typ = "*" + typ
		fields = append(fields, f)
	}
	var b strings.Builder
	b.WriteString(structType(name, fields))
	fmt.Fprintf(&b, "\nfunc (u %s) MarshalJSON() ([]byte, error) {\nvar set []any\n", name)
	for _, f := range fields {
		fmt.Fprintf(&b, "if u.%[1]s != nil {\nset = append(set, u.%[1]s)\n}\n", f.name)
	}
	endMarshal(&b, name)
	return b.String()
}

// bare rejects a union with its own members, which every branch would inherit.
func bare(s *jsonschema.Schema, name string) {
	if len(s.Properties)+len(s.Required)+len(s.PatternProperties) > 0 || s.AdditionalProperties != nil {
		panic(name + ": a union with its own members is not supported")
	}
}

// endMarshal ends a MarshalJSON that collected a union's populated variants.
func endMarshal(b *strings.Builder, name string) {
	b.WriteString("switch len(set) {\ncase 0:\nreturn []byte(\"{}\"), nil\ncase 1:\nreturn json.Marshal(set[0])\n}\n")
	fmt.Fprintf(b, "return nil, errors.New(%q)\n}\n", name+": more than one variant is set")
}

// refName returns the name of a referenced schema, or "" for an inline one.
func refName(s *jsonschema.Schema) string {
	return s.Ref.Ptr[strings.LastIndex(s.Ref.Ptr, "/")+1:]
}

var (
	word       = regexp.MustCompile(`[A-Za-z0-9]+`)
	initialism = regexp.MustCompile(`Id([A-Z]|$)`)
)

// goName returns the exported Go name of a wire name. Only a whole "url" is an
// initialism, and "Id" is one wherever it ends a word.
func goName(s string) string {
	var name string
	for _, w := range word.FindAllString(s, -1) {
		if w == "url" {
			w = "URL"
		}
		name += upper(w)
	}
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		panic(fmt.Sprintf("no Go name for %q", s))
	}
	return initialism.ReplaceAllString(name, "ID$1")
}
