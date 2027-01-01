package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var privateJWKFields = []string{"d", "k", "p", "q", "dp", "dq", "qi", "oth"}

func FuzzParsePublicJWK(f *testing.F) {
	for _, raw := range []string{
		`{"kty":"EC","crv":"P-256","x":"x","y":"y"}`,
		`{"kty":"oct","k":"secret"}`,
		`{"kty":"EC","\u0064":"secret"}`,
		`{"kty":"oct","kty":"RSA","n":"n","e":"AQAB","oth":[]}`,
		`{"kty":"oct","kty":"EC","crv":"P-256","x":"x","y":"y"}`,
		`{"kty":"EC","x":"x","\u0078":"y"}`,
		`{"kty":"OKP","crv":"Ed25519","x":"x"} {"k":1}`,
		"null", "[]", "{}", "e30", "\x00", `{"kty":1}`,
	} {
		f.Add(raw, "d", " \t\r\n")
		f.Add(base64.RawURLEncoding.EncodeToString([]byte(raw)), "k", "\u00a0")
	}
	f.Fuzz(func(t *testing.T, raw, field, space string) {
		key, err := parsePublicJWK(raw)
		if err != nil {
			if key != nil {
				t.Fatalf("parsePublicJWK(%q) returned a rejected key", raw)
			}
			return
		}
		checkPublicJWK(t, raw, key)

		// Every encoding and surrounding whitespace must yield the same key.
		compact, err := json.Marshal(key)
		if err != nil {
			t.Fatal(err)
		}
		indented, err := json.MarshalIndent(key, "\t", " ")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(space) != "" {
			space = " \r\n\t"
		}
		for _, same := range []string{space + raw + space, string(compact), space + string(indented) + space, base64.RawURLEncoding.EncodeToString(indented)} {
			if got, err := parsePublicJWK(same); err != nil || !reflect.DeepEqual(got, key) {
				t.Fatalf("parsePublicJWK(%q) = %v, %v; want %v", same, got, err, key)
			}
		}

		// Repeating any member must reject the key, whatever its value or spelling.
		for name := range key {
			quoted, err := json.Marshal(name)
			if err != nil {
				t.Fatal(err)
			}
			escaped := `"`
			for _, unit := range utf16.Encode([]rune(name)) {
				escaped += fmt.Sprintf(`\u%04x`, unit)
			}
			for _, again := range []string{string(quoted), escaped + `"`} {
				for _, bad := range []string{"{" + again + `:"oct",` + string(compact[1:]), string(compact[:len(compact)-1]) + "," + again + ":null}"} {
					if _, err := parsePublicJWK(bad); err == nil || !strings.Contains(err.Error(), "repeats") {
						t.Fatalf("parsePublicJWK(%q) = %v, want a repeated parameter", bad, err)
					}
				}
			}
		}

		// Adding private material to any accepted key must reject it.
		if !slices.Contains(privateJWKFields, field) {
			field = privateJWKFields[len(field)%len(privateJWKFields)]
		}
		for name, value := range map[string]any{field: nil, "kty": "oct"} {
			private := maps.Clone(key)
			private[name] = value
			data, err := json.Marshal(private)
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{string(data), base64.RawURLEncoding.EncodeToString(data)} {
				if _, err := parsePublicJWK(bad); err == nil {
					t.Fatalf("accepted private or symmetric key %q", bad)
				}
			}
		}
	})
}

// Decode independently of the parser, matching field names exactly.
func checkPublicJWK(t *testing.T, raw string, key map[string]any) {
	t.Helper()
	data := []byte(strings.TrimSpace(raw))
	if data[0] != '{' {
		var err error
		if data, err = base64.RawURLEncoding.DecodeString(string(data)); err != nil {
			t.Fatalf("accepted %q: %v", raw, err)
		}
	}
	if bytes.Count(data, []byte(`"kty":`)) > 1 && !bytes.ContainsAny(data[1:], "{[\\") {
		t.Fatalf("accepted repeated kty in %q", raw)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatalf("accepted %q: %v", raw, err)
	}
	for _, name := range privateJWKFields {
		if _, ok := fields[name]; ok {
			t.Fatalf("accepted private parameter %q in %q", name, raw)
		}
	}
	var kty string
	if json.Unmarshal(fields["kty"], &kty) != nil || kty == "" || kty == "oct" || key["kty"] != kty {
		t.Fatalf("accepted kty %q in %q", fields["kty"], raw)
	}
}

func FuzzNormalizeSigningScope(f *testing.F) {
	f.Add("live\nlive/cam\nlively", "live/cam/1", uint64(1))
	f.Add("**\nlive/**", "anything", uint64(2))
	f.Add("a/**/**\n/**\n*/**", "a/b", uint64(3))
	f.Add("b\na-b\na/b\na", "", uint64(4))
	f.Add("/a\na/\na//b", "/a/b", uint64(5))
	f.Fuzz(func(t *testing.T, lines, probe string, seed uint64) {
		var in []string
		if lines != "" {
			in = strings.Split(lines, "\n")
		}
		if len(in) > 20 { // The API's limit per direction.
			in = in[:20]
		}
		// The independent definition: a path is granted by itself or by a parent.
		grants := func(prefixes []string, path string) bool {
			for {
				if slices.Contains(prefixes, path) {
					return true
				}
				if path == "" {
					return false
				}
				path = path[:max(strings.LastIndex(path, "/"), 0)]
			}
		}
		norm := normalizeSigningScope(in)
		if again := normalizeSigningScope(norm); !slices.Equal(again, norm) {
			t.Fatalf("normalizing %q again gave %q", norm, again)
		}

		rng := rand.New(rand.NewPCG(seed, 0))
		shuffled := slices.Concat(in, in)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := normalizeSigningScope(shuffled); !slices.Equal(got, norm) {
			t.Fatalf("%q normalized to %q, but %q to %q", in, norm, shuffled, got)
		}

		// Spelling each plain prefix as its subtree pattern changes nothing.
		var plain, patterns []string
		for _, prefix := range in {
			if !strings.Contains(prefix, "*") {
				plain = append(plain, prefix)
				pattern := prefix + "/**"
				if prefix == "" {
					pattern = "**"
				}
				patterns = append(patterns, pattern)
			}
		}
		if got, want := normalizeSigningScope(patterns), normalizeSigningScope(plain); !slices.Equal(got, want) {
			t.Fatalf("patterns %q normalized to %q, want %q", patterns, got, want)
		}

		// The result is minimal and grants exactly what the input did.
		for i, prefix := range norm {
			if grants(slices.Delete(slices.Clone(norm), i, i+1), prefix) {
				t.Fatalf("%q in %q is redundant", prefix, norm)
			}
		}
		minimal := normalizeSigningScope(plain)
		for _, path := range append(slices.Clone(plain), probe) {
			if grants(plain, path) != grants(minimal, path) {
				t.Fatalf("%q and %q disagree on %q", plain, minimal, path)
			}
		}

		// Object equality follows, and keeps the directions apart.
		scope := signingKeyScopeValue(in, nil)
		if !signingKeyScopeEqual(scope, signingKeyScopeValue(shuffled, nil)) || !signingKeyScopeEqual(signingKeyScopeValue(norm, nil), scope) {
			t.Fatalf("scope %q differs from its respelling", in)
		}
		if signingKeyScopeEqual(scope, signingKeyScopeValue(nil, in)) != (len(in) == 0) {
			t.Fatalf("publish and subscribe of %q compare equal", in)
		}
		wider := signingKeyScopeValue(append(slices.Clone(plain), probe), nil)
		if !strings.Contains(probe, "*") && signingKeyScopeEqual(signingKeyScopeValue(plain, nil), wider) != grants(plain, probe) {
			t.Fatalf("adding %q to %q compares wrong", probe, plain)
		}
	})
}

func FuzzEquivalentPublicJWK(f *testing.F) {
	f.Add(uint8(0), "ES256", "P-256", "x", "y", "k1", "other")
	f.Add(uint8(1), "EdDSA", "Ed25519", "x", "", "k2", "")
	f.Add(uint8(2), "RS256", "", "n", "AQAB", "", "n2")
	f.Add(uint8(3), "FUTURE", "param", "x", "y", "k3", "z")
	f.Fuzz(func(t *testing.T, kind uint8, alg, crv, a, b, kid, other string) {
		for _, s := range []*string{&alg, &crv, &a, &b, &other} {
			// The JSON round trip replaces invalid UTF-8, so normalize it first.
			if *s = strings.ToValidUTF8(*s, "?"); *s == "" {
				*s = "default"
			}
		}
		material := []map[string]any{
			{"kty": "EC", "crv": crv, "x": a, "y": b},
			{"kty": "OKP", "crv": crv, "x": a},
			{"kty": "RSA", "n": a, "e": b},
			{"kty": "FUTURE", "param": crv, "value": a},
		}[kind%4]
		encode := func(key map[string]any, extra map[string]any) string {
			merged := map[string]any{}
			maps.Copy(merged, key)
			maps.Copy(merged, extra)
			data, err := json.Marshal(merged)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		// Emit members in descending order, unlike json.Marshal.
		reorder := func(raw string) string {
			key, err := parsePublicJWK(raw)
			if err != nil {
				t.Fatal(err)
			}
			names := slices.Sorted(maps.Keys(key))
			slices.Reverse(names)
			var out []string
			for _, name := range names {
				member := encode(nil, map[string]any{name: key[name]})
				out = append(out, member[1:len(member)-1])
			}
			return "{ " + strings.Join(out, " ,\n") + " }"
		}
		symmetric := func(left, right string, want bool) {
			t.Helper()
			if equivalentPublicJWK(left, right) != want || equivalentPublicJWK(right, left) != want {
				t.Fatalf("equivalence of %s and %s is not %t in both directions", left, right, want)
			}
		}

		withAlg := map[string]any{"alg": alg}
		metadata := map[string]any{"kid": kid, "use": "sig", "key_ops": []string{"verify"}}
		for _, algorithm := range []map[string]any{nil, withAlg} {
			key := encode(material, algorithm)
			serverMetadata := maps.Clone(metadata)
			maps.Copy(serverMetadata, algorithm)
			server := encode(material, serverMetadata)
			symmetric(key, key, true)
			symmetric(key, reorder(server), true)
			symmetric(base64.RawURLEncoding.EncodeToString([]byte(key)), server, true)

			// Changing any one member of the key material is a different key.
			for name, value := range material {
				if name != "kty" && value != other {
					symmetric(key, encode(material, map[string]any{name: other}), false)
				}
			}
			if other != "oct" && other != material["kty"] {
				symmetric(key, encode(material, map[string]any{"kty": other}), false)
			}
		}

		// The server may supply an omitted alg, but must confirm a configured one.
		omitted, specified := encode(material, nil), encode(material, withAlg)
		if !equivalentPublicJWK(omitted, specified) || equivalentPublicJWK(specified, omitted) {
			t.Fatalf("alg must be optional only in the configured key: %s", specified)
		}
		if other != alg {
			symmetric(specified, encode(material, map[string]any{"alg": other}), false)
		}
	})
}

// An accepted part must stay its own segment when path.Clean normalizes the
// request path, the way a server or proxy would.
func FuzzImportParts(f *testing.F) {
	for _, id := range []string{"", "p", ".", "..", "...", "p/k", "./k", "../k", "p/.", "p/..", "p/", "/k", "//", "p/k/x", "p/.k", "p/%2e%2e"} {
		f.Add(id)
	}
	f.Fuzz(func(t *testing.T, id string) {
		for _, names := range [][]string{{"project_id"}, {"project_id", "id"}} {
			raw := strings.Split(id, "/")
			want := len(raw) == len(names)
			for _, part := range raw {
				want = want && path.Clean("/scope/"+part) == "/scope/"+part
			}
			parts, err := importParts(id, names...)
			if (err == nil) != want {
				t.Fatalf("importParts(%q, %v) = %q, %v; want accepted = %t", id, names, parts, err, want)
			}
			if err != nil {
				if parts != nil {
					t.Fatalf("importParts(%q) returned rejected parts %q", id, parts)
				}
			} else if strings.Join(parts, "/") != id {
				t.Fatalf("importParts(%q) = %q does not round trip", id, parts)
			}
			if len(names) == 1 && singlePathSegment(id) != want {
				t.Fatalf("singlePathSegment(%q) disagrees with importParts", id)
			}
		}
	})
}

func FuzzCanonicalEmail(f *testing.F) {
	for _, seed := range [][2]string{{"ops", "example.com"}, {"Ops", "example.com"}, {"ops", "EXAMPLE.com"}, {"bücher", "example.com"}, {"ops", "bücher.example"}, {"a@bücher", "example.com"}, {"", ""}, {"ß", "ß"}} {
		f.Add(seed[0], seed[1])
	}
	validate := func(value types.String) int {
		var resp validator.StringResponse
		canonicalEmailValidator{}.ValidateString(context.Background(), validator.StringRequest{ConfigValue: value}, &resp)
		return resp.Diagnostics.ErrorsCount()
	}
	f.Fuzz(func(t *testing.T, local, domain string) {
		if !utf8.ValidString(local) || !utf8.ValidString(domain) {
			t.Skip("Terraform strings are valid UTF-8")
		}
		if validate(types.StringNull()) != 0 || validate(types.StringUnknown()) != 0 {
			t.Fatal("rejected a null or unknown address")
		}
		domain = strings.ReplaceAll(domain, "@", "")
		local = strings.ToLower(local)
		ascii := len(domain) == utf8.RuneCountInString(domain)
		lower := strings.ToLower(domain)

		// Only the part after the last @ is a domain. The API judges the rest.
		want := 0
		if domain != lower {
			want++
		}
		if !ascii {
			want++
		}
		if got := validate(types.StringValue(local + "@" + domain)); got != want {
			t.Fatalf("%q@%q gave %d errors, want %d", local, domain, got, want)
		}
		if got := validate(types.StringValue(strings.ReplaceAll(local, "@", "") + lower)); got != 0 {
			t.Fatalf("%q%q has no domain but gave %d errors", local, lower, got)
		}
	})
}

func FuzzOriginAndWithheldURL(f *testing.F) {
	hosts := []struct{ raw, canonical string }{
		{"HOOKS.Example", "hooks.example"},
		{"BÜCHER.example", "xn--bcher-kva.example"},
		{"[FE80::1%25eth0]", "[fe80::1%25eth0]"},
	}
	for i := range hosts {
		f.Add(uint8(i), true, uint32(443), "token")
		f.Add(uint8(i), false, uint32(443), "query")
		f.Add(uint8(i), true, uint32(9443), "custom")
		f.Add(uint8(i), true, uint32(65536), "invalid")
	}
	f.Fuzz(func(t *testing.T, index uint8, https bool, port uint32, secret string) {
		host := hosts[int(index)%len(hosts)]
		scheme := "http://"
		if https {
			scheme = "https://"
		}
		digits := strconv.FormatUint(uint64(port), 10)
		raw := scheme + host.raw + ":0" + digits
		full := types.StringValue(raw + "/hook?key=" + url.QueryEscape(secret))
		u, err := url.Parse(full.ValueString())
		if err != nil {
			t.Fatal(err)
		}
		origin, err := normalizeOrigin(u)
		if port > 65535 {
			if err == nil || withheldURL(full, raw).ValueString() != raw {
				t.Fatalf("accepted invalid port in %q", raw)
			}
			return
		}
		want := scheme + host.canonical
		if !https || port != 443 {
			want += ":" + digits
		}
		if err != nil || origin != want {
			t.Fatalf("normalizeOrigin(%q) = %q, %v, want %q", raw, origin, err, want)
		}
		canonical, err := url.Parse(origin)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := normalizeOrigin(canonical); err != nil || again != origin {
			t.Fatalf("normalizing %q again gave %q, %v", origin, again, err)
		}
		for _, read := range []string{origin, raw} {
			if got := withheldURL(full, read); !got.Equal(full) {
				t.Fatalf("lost configured URL reading %q", read)
			}
		}
		for _, read := range []string{scheme + "other.example", origin + "/other", origin + "?changed", origin + "#changed"} {
			if got := withheldURL(full, read); got.ValueString() != read {
				t.Fatalf("hid drift from %q to %q", raw, read)
			}
		}
	})
}
