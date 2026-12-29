package provider

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

var privateJWKFields = []string{"d", "k", "p", "q", "dp", "dq", "qi", "oth"}

func FuzzParsePublicJWK(f *testing.F) {
	for _, raw := range []string{
		`{"kty":"EC","crv":"P-256","x":"x","y":"y"}`,
		`{"kty":"oct","k":"secret"}`,
		`{"kty":"EC","\u0064":"secret"}`,
		`{"kty":"oct","kty":"RSA","n":"n","e":"AQAB","oth":[]}`,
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

func FuzzBucketOrigin(f *testing.F) {
	for _, raw := range []string{
		"https://s3.example.com", "https://S3.EXAMPLE.COM:0443/", "https://s3.example.com:9443", "https://bücher.example",
		"http://s3.example.com", "https://user@s3.example.com", "https://s3.example.com//", "https://s3.example.com/key",
		"https://s3.example.com?", "https://s3.example.com#", "https://[::1]:443", "https://[fe80::1%25eth0]/",
		"https://%ff.example", "https://\u00ad", "https://a:b", "https://İ.example", "https://.", "https://:443", "https://s3.example.com:",
	} {
		f.Add(raw, uint16(443), "/path?query#fragment")
	}
	f.Add("https://a.example", uint16(0), "")
	f.Fuzz(func(t *testing.T, raw string, port uint16, suffix string) {
		origin, err := canonicalBucketEndpoint(raw)
		if err != nil {
			if origin != "" || sameBucketOrigin(raw, raw) {
				t.Fatalf("rejected endpoint %q still has an identity", raw)
			}
			return
		}
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || strings.ContainsAny(raw, "?#") {
			t.Fatalf("accepted %q as a bare HTTPS origin", raw)
		}
		if again, err := canonicalBucketEndpoint(origin); err != nil || again != origin {
			t.Fatalf("canonicalizing %q gave %q, then %q, %v", raw, origin, again, err)
		}

		// Spellings of one origin are all equal, so the relation is reflexive,
		// symmetric and transitive within the class.
		class := []string{raw, origin, origin + "/", strings.Replace(origin, "https://", "HTTPS://", 1)}
		if c, err := url.Parse(origin); err != nil {
			t.Fatal(err)
		} else if c.Port() == "" {
			class = append(class, origin+":443", origin+":0443/", origin+":")
		}
		for _, a := range class {
			for _, b := range class {
				if !sameBucketOrigin(a, b) {
					t.Fatalf("%q and %q should be the same origin", a, b)
				}
			}
			// A configured URL with a hidden path survives reads of its origin.
			for _, full := range []string{a, strings.TrimSuffix(a, "/") + "/path?token=hidden"} {
				if got := withheldURL(types.StringValue(full), origin); got.ValueString() != full {
					t.Fatalf("withheldURL(%q, %q) = %s", full, origin, got)
				}
			}
		}

		// Equality across classes must agree with the canonical form, both ways.
		other := (&url.URL{Scheme: "https", Host: strings.TrimSuffix(u.Host, ":"+u.Port())}).String()
		if port != 443 {
			other = strings.TrimSuffix(other, ":") + ":" + types.Int64Value(int64(port)).String()
		}
		if canonical, err := canonicalBucketEndpoint(other); err == nil {
			for _, a := range class {
				if want := canonical == origin; sameBucketOrigin(a, other) != want || sameBucketOrigin(other, a) != want {
					t.Fatalf("%q and %q should be the same origin: %t", a, other, want)
				}
			}
			if got := withheldURL(types.StringValue(other+"/path"), origin); canonical != origin && got.ValueString() != origin {
				t.Fatalf("withheldURL hid the change from %q to %q", other, origin)
			}
		}

		host := strings.TrimPrefix(origin, "https://")
		for _, bad := range []string{
			"http://" + host, "https://user@" + host, "https://user:password@" + host, "https://@" + host,
			origin + "//", origin + "/key", origin + "/%2F", origin + "?", origin + "?a=b", origin + "#", origin + "/#fragment",
			origin + "/x" + suffix, origin + "?" + suffix, origin + "#" + suffix,
		} {
			if got, err := canonicalBucketEndpoint(bad); err == nil {
				t.Fatalf("accepted %q as %q", bad, got)
			}
		}
	})
}
