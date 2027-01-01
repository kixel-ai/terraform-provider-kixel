package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func FuzzClientGuards(f *testing.F) {
	const date = "Wed, 01 Jan 2200 00:00:00 GMT"
	for _, seed := range []struct {
		endpoint, token, header, billing, message string
		limit                                     uint16
	}{
		{DefaultEndpoint, "kixel_test", "30", "https://kixel.ai/billing?token=kixel_test", "denied kixel_test", 512},
		{"http://127.0.0.1:8080/v1/", "kixel_a", date, "http://localhost:1/x", "é€𝄞", 5},
		{"http://[::1]/v1", "moqpro_x", "9223372037", "https://user:p@kixel.ai/", "\xff\xfe\x80\x80\x80\x80", 4},
		{"http://api.kixel.ai/v1", "a b", "-1", "javascript:alert(1)", "", 3},
		{"https://api.kixel.ai\n/v1", "a\x7f", "18446744073709551616", "https://kixel.ai/a\u0080b", "kixel_kixel_test", 8},
		{DefaultEndpoint, "kixel_b", "", "javascript:alert(1)", "", 3},
		{DefaultEndpoint, "kixel_c", "", "https://kixel.ai/a\u0080b", "", 3},
		{DefaultEndpoint, "kixel_d", "", "https://kixel.ai:99999/", "", 3},
		{DefaultEndpoint, "kixel_secret", "9223372037", "/%zz", "kixel_se\x00cret", 512},
		{DefaultEndpoint, "kixel_secret", "", "https://kixel.ai/kixel%5Fse%00cret", "kixel_se\u200b\ncret" + strings.Repeat("é", 300), 512},
		{DefaultEndpoint, "kixel_secret", "", "", "kixel_se\xcfcret", 512},
		{DefaultEndpoint, "/r", "", "", "", 512},
		{"https://api.kixel.ai/v1?", "", "Mon, 01 Jan 0001 00:00:00 GMT", "https://kixel.ai:99999/", "x", 100},
	} {
		f.Add(seed.endpoint, seed.token, seed.header, seed.billing, seed.message, seed.limit)
	}
	f.Fuzz(func(t *testing.T, endpoint, token, header, billing, message string, rawLimit uint16) {
		if ValidateEndpoint(endpoint) == nil {
			checkEndpoint(t, endpoint)
		}

		tokenOK := ValidateToken(token) == nil
		if want := token != "" && !strings.ContainsFunc(token, spaceOrControl); tokenOK != want {
			t.Fatalf("ValidateToken(%q) accepted = %t, want %t", token, tokenOK, want)
		}

		if d, tooLong := retryAfter(http.Header{"Retry-After": {header}}); d < 0 || tooLong && d != 0 {
			t.Fatalf("retryAfter(%q) = %s, %t", header, d, tooLong)
		}

		limit := max(int(rawLimit), len("…"))
		got := truncateDiagnostic(message, limit)
		if len(got) > limit || !utf8.ValidString(got) {
			t.Fatalf("truncateDiagnostic(%q, %d) = %q", message, limit, got)
		}
		if utf8.ValidString(message) {
			prefix, cut := strings.CutSuffix(got, "…")
			if len(message) <= limit && got != message || len(message) > limit && (!cut || !strings.HasPrefix(message, prefix) || limit-len(got) >= utf8.UTFMax) {
				t.Fatalf("truncateDiagnostic(%q, %d) = %q", message, limit, got)
			}
		}

		// A token built from the placeholder's own characters could reappear
		// when it is inserted. Real tokens are visible ASCII after "kixel_".
		if !tokenOK || strings.ContainsAny(token, "[]") || strings.Contains("REDACTED", token) || strings.ContainsFunc(token, func(r rune) bool { return r > unicode.MaxASCII }) {
			return
		}
		for _, embedded := range []string{message, message + token, token + message, token + token} {
			if out := truncateDiagnostic(scrubToken(embedded, token), limit); strings.Contains(out, token) {
				t.Fatalf("token %q leaked in %q", token, out)
			}
		}
		split := token[:len(token)/2] + "\x00" + token[len(token)/2:]
		for _, raw := range []string{message, message + token, token + message, message + split, split + message} {
			checkErrors(t, raw, token)
		}
		for _, raw := range []string{billing, billing + token, "https://kixel.ai/?t=" + token} {
			if out := sanitizeBillingURL(raw, token); out != "" {
				checkBillingURL(t, raw, out, token)
			}
		}
	})
}

// Send raw through every field and header an untrusted server controls.
func checkErrors(t *testing.T, raw, token string) {
	t.Helper()
	c, err := New(DefaultEndpoint, token, "test")
	if err != nil {
		t.Fatal(err)
	}
	c.attempts = 1
	envelope, err := json.Marshal(map[string]string{"code": raw, "message": raw})
	if err != nil {
		t.Fatal(err)
	}
	for _, res := range []*http.Response{
		{StatusCode: http.StatusBadRequest, Body: io.NopCloser(bytes.NewReader(envelope))},
		{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader(raw))},
		{StatusCode: http.StatusFound, Header: http.Header{"Location": {raw}}, Body: http.NoBody},
		{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://kixel.ai/" + url.PathEscape(raw)}}, Body: http.NoBody},
	} {
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) { return res, nil })
		err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
		apiErr, ok := errors.AsType[*Error](err)
		if !ok {
			t.Fatalf("%d response with %q: %v", res.StatusCode, raw, err)
		}
		if res.StatusCode == http.StatusFound && apiErr.Code != "redirect" {
			t.Fatalf("Location %q: %v", raw, err)
		}
		// Check only what the server supplied, not the client's own words.
		message := strings.TrimPrefix(apiErr.Message, "redirect to ")
		message = strings.TrimSuffix(message, " refused; fix the endpoint")
		for _, field := range []string{apiErr.Code, message} {
			if len(field) > maxDiagnosticBytes || !utf8.ValidString(field) || strings.ContainsFunc(field, unprintable) {
				t.Fatalf("unsafe diagnostic %q from %q", field, raw)
			}
			// Rejoin whatever an unprintable character or space split.
			joined := strings.NewReplacer("\uFFFD", "", " ", "").Replace(field)
			if strings.Contains(joined, token) && !strings.Contains("redirect (missingLocation) (invalidLocation) unknown https://kixel.ai/", token) {
				t.Fatalf("token %q leaked in %q from %q", token, field, raw)
			}
		}
	}
}

func unprintable(r rune) bool { return r != utf8.RuneError && !unicode.IsPrint(r) }

func spaceOrControl(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

// Assert what the client relies on: appending an API path to an accepted
// endpoint reaches that path on the same host, without exposing credentials.
func checkEndpoint(t *testing.T, endpoint string) {
	t.Helper()
	if strings.ContainsFunc(endpoint, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		t.Fatalf("accepted control characters in %q", endpoint)
	}
	base, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(strings.TrimRight(endpoint, "/") + "/projects")
	if err != nil {
		t.Fatalf("accepted %q, but its requests are invalid: %v", endpoint, err)
	}
	if target.Host != base.Host || !strings.HasSuffix(target.EscapedPath(), "/v1/projects") || target.User != nil || target.RawQuery != "" || target.Fragment != "" {
		t.Fatalf("accepted %q, but requests go to %q", endpoint, target)
	}
	checkScheme(t, target)
}

func checkBillingURL(t *testing.T, raw, out, token string) {
	t.Helper()
	u, err := url.Parse(out)
	if err != nil || u.User != nil || len(out) > 512 || strings.ContainsFunc(out, spaceOrControl) {
		t.Fatalf("unsafe billing URL %q from %q: %v", out, raw, err)
	}
	if strings.Contains(out, token) {
		t.Fatalf("token %q leaked in billing URL %q", token, out)
	}
	checkScheme(t, u)
}

func checkScheme(t *testing.T, u *url.URL) {
	t.Helper()
	host := u.Hostname()
	loopback := host == "localhost" || strings.HasPrefix(host, "127.") || strings.HasSuffix(host, "1") && strings.Contains(host, ":")
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback) {
		t.Fatalf("accepted plaintext or unknown scheme in %q", u)
	}
}

func TestListPaginationProperties(t *testing.T) {
	const seed = 1
	rng := rand.New(rand.NewPCG(seed, 0))
	c, err := New(DefaultEndpoint, "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 500 {
		// Split distinct items at random, leaving some pages empty.
		type serverPage struct {
			Items      []int   `json:"items"`
			NextCursor *string `json:"nextCursor"`
		}
		var want []int
		pages := make([]serverPage, 1+rng.IntN(8))
		index := map[string]int{"": 0}
		for p := range pages {
			pages[p].Items = []int{}
			for range rng.IntN(4) {
				pages[p].Items = append(pages[p].Items, len(want))
				want = append(want, len(want))
			}
			if p < len(pages)-1 {
				// Cursors are opaque, so include characters that need escaping.
				pages[p].NextCursor = new(fmt.Sprintf("%d&cursor=é /+%d", p+1, rng.IntN(1000)))
				index[*pages[p].NextCursor] = p + 1
			}
		}

		broken := rng.IntN(len(pages))
		wantErr, wantCalls := "", len(pages)
		switch rng.IntN(3) {
		case 0:
			pages[broken].NextCursor = new("")
			wantErr, wantCalls = "empty nextCursor", broken+1
		case 1:
			// Point back to any cursor already followed. Page zero has none.
			if broken > 0 {
				pages[broken].NextCursor = pages[rng.IntN(broken)].NextCursor
				wantErr, wantCalls = "repeated nextCursor", broken+1
			}
		}

		calls := 0
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			calls++
			p, ok := index[r.URL.Query().Get("cursor")]
			if !ok || calls > len(pages) {
				return &http.Response{StatusCode: http.StatusBadRequest, Body: http.NoBody}, nil
			}
			body, err := json.Marshal(pages[p])
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, err
		})
		got, err := list[int](t.Context(), c, request{Path: "/projects"})
		if wantErr == "" && (err != nil || !slices.Equal(got, want)) || wantErr != "" && (err == nil || !strings.Contains(err.Error(), wantErr) || got != nil) || calls != wantCalls {
			t.Fatalf("seed %d, case %d: got %v, %v in %d calls; want %v, %q in %d calls", seed, i, got, err, calls, want, wantErr, wantCalls)
		}
	}
}
