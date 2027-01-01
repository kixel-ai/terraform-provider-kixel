package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
	"unicode/utf8"
)

// server answers each request with the next status, recording what it saw.
type server struct {
	statuses []int
	codes    []string
	headers  []http.Header
	methods  []string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	i := len(s.headers)
	s.headers = append(s.headers, r.Header.Clone())
	s.methods = append(s.methods, r.Method)
	status := s.statuses[min(i, len(s.statuses)-1)]
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status >= 400 {
		code := "internal_error"
		if i < len(s.codes) && s.codes[i] != "" {
			code = s.codes[i]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": "refused"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "p1"})
}

func testClient(t *testing.T, s http.Handler) *Client {
	t.Helper()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	c, err := New(ts.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	c.baseWait = 0
	return c
}

func TestKeysWebhooksHTTPFailures(t *testing.T) {
	c := testClient(t, &server{
		statuses: []int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable, http.StatusOK},
		codes:    []string{"not_found", "invalid_state", "unavailable"},
	})
	const path = "/projects/p1/keys/k1"
	if err := c.do(t.Context(), request{Method: http.MethodGet, Path: path}); !IsNotFound(err) {
		t.Fatalf("404 error = %v", err)
	}
	if err := c.do(t.Context(), request{Method: http.MethodDelete, Path: path}); !HasCode(err, "invalid_state") {
		t.Fatalf("409 error = %v", err)
	}
	var out map[string]string
	if err := c.do(t.Context(), request{Method: http.MethodGet, Path: path, Safe: true, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if out["id"] != "p1" {
		t.Fatalf("retry response: %#v", out)
	}
}

func TestOperationEncoding(t *testing.T) {
	var got []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.RequestURI)
		_, _ = io.WriteString(w, `{}`)
	}))
	if err := c.DeleteKey(t.Context(), "a/b?c", "d#e f%2F"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRuleRecordings(t.Context(), "p", "r&rule=x", nil); err != nil {
		t.Fatal(err)
	}
	org := "a&b"
	if _, err := c.ListProjects(t.Context(), ListProjectsQuery{Org: &org}); err != nil {
		t.Fatal(err)
	}
	want := []string{"/v1/projects/a%2Fb%3Fc/keys/d%23e%20f%252F", "/v1/projects/p/recordings?rule=r%26rule%3Dx", "/v1/projects?limit=200&org=a%26b"}
	if !slices.Equal(got, want) {
		t.Fatalf("requested %q, want %q", got, want)
	}
	// These would address the parent collection or project after normalization.
	for _, id := range []string{"", ".", ".."} {
		if err := c.DeleteKey(t.Context(), "p", id); err == nil || !strings.Contains(err.Error(), "invalid path segment") {
			t.Errorf("id %q: %v", id, err)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("an invalid ID reached the server: %q", got)
	}
}

func TestRetries(t *testing.T) {
	cases := []struct {
		name     string
		req      request
		statuses []int
		codes    []string
		attempts int
		ok       bool
	}{
		{"get retries a 503", request{Method: http.MethodGet}, []int{503, 200}, nil, 2, true},
		{"get gives up after the budget", request{Method: http.MethodGet}, []int{503}, nil, 6, false},
		{"404 is permanent", request{Method: http.MethodGet}, []int{404}, nil, 1, false},
		{"501 is permanent", request{Method: http.MethodGet}, []int{501}, nil, 1, false},
		{"repeatable patch retries an ambiguous 503", request{Method: http.MethodPatch, Safe: true}, []int{503, 200}, nil, 2, true},
		{"unsafe patch does not retry an ambiguous 503", request{Method: http.MethodPatch, Body: map[string]any{}}, []int{503, 200}, nil, 1, false},
		{"unkeyed PUT does not retry", request{Method: http.MethodPut}, []int{503, 200}, []string{"unavailable"}, 1, false},
		{"keyed PUT retries", request{Method: http.MethodPut, IdempotencyKey: "k"}, []int{503, 201}, nil, 2, true},
		{"repeatable PUT retries", request{Method: http.MethodPut, Safe: true}, []int{503, 200}, nil, 2, true},
		{"read-like POST retries", request{Method: http.MethodPost, Safe: true}, []int{503, 200}, nil, 2, true},
		{"retired conflict code is permanent", request{Method: http.MethodPost, IdempotencyKey: "k"}, []int{409}, []string{"idempotency_in_progress"}, 1, false},
		{"patch retries unavailable", request{Method: http.MethodPatch, Body: map[string]any{}}, []int{503, 200}, []string{"unavailable"}, 2, true},
		{"patch retries a 429", request{Method: http.MethodPatch, Body: map[string]any{}}, []int{429, 200}, nil, 2, true},
		{"keyed create retries a 503", request{Method: http.MethodPost, Body: map[string]any{}, IdempotencyKey: "k"}, []int{503, 201}, nil, 2, true},
		{"unkeyed post does not retry a 503", request{Method: http.MethodPost}, []int{503, 200}, nil, 1, false},
		{"keyed create retries 425 in flight", request{Method: http.MethodPost, IdempotencyKey: "k"}, []int{425, 201}, nil, 2, true},
		{"keyed create retries held", request{Method: http.MethodPost, IdempotencyKey: "k"}, []int{409, 201}, []string{"held"}, 2, true},
		{"other 409 is permanent", request{Method: http.MethodPost, IdempotencyKey: "k"}, []int{409, 201}, []string{"already_exists"}, 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{statuses: tc.statuses, codes: tc.codes}
			c := testClient(t, s)
			tc.req.Path = "/projects"
			err := c.do(t.Context(), tc.req)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok %v", err, tc.ok)
			}
			if len(s.headers) != tc.attempts {
				t.Fatalf("attempts = %d, want %d", len(s.headers), tc.attempts)
			}
		})
	}
}

// Check every combination against the documented contract, written as sets
// rather than as the implementation's branches.
func TestRetryContract(t *testing.T) {
	always := []string{"429", "409 held"}
	patch := []string{"503 unavailable"}
	never := []int{http.StatusNotImplemented, http.StatusHTTPVersionNotSupported}
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
	for _, method := range methods {
		for status := 400; status < 600; status++ {
			for _, code := range []string{"unknown", "unavailable", "held", "internal_error"} {
				for _, safe := range []bool{false, true} {
					key := strconv.Itoa(status)
					want := slices.Contains(always, key) || slices.Contains(always, key+" "+code)
					want = want || method == http.MethodPatch && slices.Contains(patch, key+" "+code)
					transient := status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooEarly
					want = want || safe && transient && !slices.Contains(never, status)
					if got := retryable(method, status, code, safe); got != want {
						t.Errorf("retryable(%s, %d, %s, safe %t) = %t, want %t", method, status, code, safe, got, want)
					}
				}
			}
		}
	}
}

func TestIdempotencyKeyIsStableAndVisibleASCII(t *testing.T) {
	s := &server{statuses: []int{503, 503, 201}}
	c := testClient(t, s)
	key := newIdempotencyKey()
	if err := c.do(t.Context(), request{Method: http.MethodPost, Path: "/projects", Body: map[string]any{}, IdempotencyKey: key}); err != nil {
		t.Fatal(err)
	}
	for _, h := range s.headers {
		if got := h.Get("Idempotency-Key"); got != key {
			t.Fatalf("Idempotency-Key = %s, want %q", got, key)
		}
	}
}

func TestRetryAfterBeyondBudgetIsReturned(t *testing.T) {
	for _, tc := range []struct {
		header string
		shown  bool
	}{
		{"60", true},
		{"9223372037", false},
		{"18446744073709551616", false},
		{"Fri, 31 Dec 9999 23:59:59 GMT", false},
	} {
		t.Run(tc.header, func(t *testing.T) {
			calls := 0
			c, err := New(DefaultEndpoint, "kixel_test", "test")
			if err != nil {
				t.Fatal(err)
			}
			c.baseWait = 0
			var body io.Reader
			c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {tc.header}}, Body: io.NopCloser(body)}, nil
			})
			body = strings.NewReader(`{"code":"rate_limited","message":"slow down"}`)
			err = c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
			if !HasCode(err, "rate_limited") || calls != 1 || strings.Contains(err.Error(), "retry after") != tc.shown {
				t.Fatalf("err = %v after %d calls, want an immediate refusal", err, calls)
			}
			// The header also counts when the response body is cut short.
			calls, body = 0, iotest.ErrReader(io.ErrUnexpectedEOF)
			err = c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
			if !errors.Is(err, io.ErrUnexpectedEOF) || calls != 1 {
				t.Fatalf("err = %v after %d calls, want an immediate failure", err, calls)
			}
		})
	}
}

func TestErrorWithoutEnvelope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("blocked by proxy"))
	}))
	t.Cleanup(ts.Close)
	c, err := New(ts.URL+"/v1", "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	err = c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
	if err == nil || !strings.Contains(err.Error(), "403 unknown: blocked by proxy\nCheck the token") {
		t.Fatalf("err = %v", err)
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusPermanentRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var targetCalls atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetCalls.Add(1)
				if r.Method != http.MethodPost {
					t.Errorf("redirect target method = %s, want POST", r.Method)
				}
				if got := r.Header.Get("Authorization"); got != "" {
					t.Errorf("redirect target Authorization = %q, want empty", got)
				}
			}))
			t.Cleanup(target.Close)

			var originMethod, originAuthorization string
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originMethod = r.Method
				originAuthorization = r.Header.Get("Authorization")
				location, err := url.Parse(target.URL + "/landing/kixel_secret?token=kixel_secret#fragment")
				if err != nil {
					t.Fatal(err)
				}
				location.User = url.UserPassword("redirect-user", "redirect-password")
				w.Header().Set("Location", location.String())
				w.WriteHeader(status)
			}))
			t.Cleanup(origin.Close)

			c, err := New(origin.URL+"/v1", "kixel_secret", "test")
			if err != nil {
				t.Fatal(err)
			}
			err = c.do(t.Context(), request{Method: http.MethodPost, Path: "/projects", Body: map[string]string{"name": "test"}})
			if err == nil || !strings.Contains(err.Error(), "fix the endpoint") {
				t.Fatalf("err = %v, want a redirect refusal", err)
			}
			if originMethod != http.MethodPost || originAuthorization != "Bearer kixel_secret" {
				t.Fatalf("origin saw method %q and Authorization %q", originMethod, originAuthorization)
			}
			if targetCalls.Load() != 0 {
				t.Fatalf("redirect target received %d requests", targetCalls.Load())
			}
			for _, leaked := range []string{"redirect-user:redirect-password", "?token=", "#fragment", "kixel_secret"} {
				if strings.Contains(err.Error(), leaked) {
					t.Errorf("redirect error leaks %q: %v", leaked, err)
				}
			}
			if !strings.Contains(err.Error(), target.URL+"/landing") {
				t.Errorf("redirect error = %v, want redacted Location", err)
			}
		})
	}
}

func TestRedirectLocations(t *testing.T) {
	for _, tc := range []struct{ name, location, want string }{
		{"missing", "", "redirect to (missing Location) refused"},
		{"unparseable", "https://user:hunter2@example.test/%zz?kixel_test", "redirect to (invalid Location) refused"},
		{"opaque", "https:user:hunter2@example.test/kixel_test", "redirect to (invalid Location) refused"},
		{"relative", "/login", "redirect to https://api.kixel.ai/login refused"},
		{"escaped token", "https://example.test/kixel%5Ftest", "https://example.test/[REDACTED] refused"},
		{"split token", "https://example.test/kixel_%00te%C2%80st", "https://example.test/[REDACTED] refused"},
		{"oversized", "https://example.test/" + strings.Repeat("a", 1<<20), "aaa… refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(DefaultEndpoint, "kixel_test", "test")
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {tc.location}}, Body: http.NoBody}, nil
			})
			err = c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
			if !HasCode(err, "redirect") || !strings.Contains(err.Error(), tc.want) || calls != 1 {
				t.Fatalf("err = %v after %d calls, want %q", err, calls, tc.want)
			}
			if len(err.Error()) > 600 || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "kixel_test") {
				t.Fatalf("unsafe redirect error: %v", err)
			}
		})
	}
}

func TestEmptySuccessBodyRequiresOutput(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNoContent} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			}))
			var out map[string]string
			err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects", Out: &out})
			if err == nil || !strings.Contains(err.Error(), "unexpected empty response body") {
				t.Fatalf("err = %v, want empty response body error", err)
			}
			if err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"}); err != nil {
				t.Fatalf("request without output failed: %v", err)
			}
		})
	}
}

func TestErrorDiagnosticsScrubAndTruncateToken(t *testing.T) {
	const token = "kixel_secret"
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "raw body", body: strings.Repeat("A", 508) + token + strings.Repeat("B", 100), want: ""},
		{name: "json without code", body: `{"message":"echo kixel_secret"}`, want: `[REDACTED]`},
		{name: "json envelope", body: `{"code":"internal_error","message":"echo kixel_secret"}`, want: `[REDACTED]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, tc.body)
			}))
			c.token = token
			c.attempts = 1
			err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
			var apiErr *Error
			if !errors.As(err, &apiErr) {
				t.Fatalf("err = %v, want API error", err)
			}
			if strings.Contains(apiErr.Message, token) || (tc.want != "" && !strings.Contains(apiErr.Message, tc.want)) {
				t.Fatalf("diagnostic = %q, want scrubbed token", apiErr.Message)
			}
			if tc.name == "raw body" {
				want := strings.Repeat("A", 508) + "[…"
				if len(apiErr.Message) > 512 || apiErr.Message != want || !utf8.ValidString(apiErr.Message) {
					t.Fatalf("raw diagnostic = %q, want <=512 UTF-8 bytes with redacted prefix and ellipsis", apiErr.Message)
				}
			}
		})
	}
}

func TestErrorEnvelopeIsSanitized(t *testing.T) {
	const token = "kixel_secret"
	huge := strings.Repeat("é", 2<<20)
	for _, tc := range []struct{ name, raw, want string }{
		{"token", "a " + token + " b", "a [REDACTED] b"},
		{"split by NUL", "kixel_se\x00cret", "[REDACTED]"},
		{"split by newlines and zero-width space", "kixel_\r\nsec\u200bret", "[REDACTED]"},
		{"split by an invisible mark", "kixel_se\ufe0fcret", "[REDACTED]"},
		{"control characters", "a\x1b[31m\nb", "a\uFFFD[31m b"},
		{"oversized", huge, huge[:508] + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			envelope, err := json.Marshal(map[string]string{"code": tc.raw, "message": tc.raw})
			if err != nil {
				t.Fatal(err)
			}
			for body, wantCode := range map[string]string{string(envelope): tc.want, tc.raw: "unknown"} {
				c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, body)
				}))
				c.token = token
				var apiErr *Error
				if err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"}); !errors.As(err, &apiErr) {
					t.Fatalf("err = %v, want API error", err)
				}
				if apiErr.Code != wantCode || apiErr.Message != tc.want {
					t.Errorf("code = %q, message = %q, want %q, %q", apiErr.Code, apiErr.Message, wantCode, tc.want)
				}
			}
		})
	}
}

// net/http quotes a malformed header line in its error.
func TestTransportErrorIsSanitized(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nbad %s\r\n\r\n", r.Header.Get("Authorization"))
		_ = conn.Close()
	}))
	c.attempts = 1
	err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
	if err == nil || !strings.Contains(err.Error(), "bad Bearer [REDACTED]") || strings.Contains(err.Error(), "kixel_test") {
		t.Fatalf("err = %v, want a redacted transport error", err)
	}
	if _, ok := errors.AsType[*url.Error](err); !ok {
		t.Fatalf("err = %#v, want the *url.Error kept in its chain", err)
	}
}

func TestEndpointMustIncludeVersion(t *testing.T) {
	if _, err := New("https://api.kixel.ai", "kixel_test", "test"); err == nil || !strings.Contains(err.Error(), "https://api.kixel.ai/v1") {
		t.Fatalf("expected a versioned Kixel endpoint hint, got %v", err)
	}
}

func TestNewRejectsEndpointComponentsAndTokenWhitespace(t *testing.T) {
	for _, endpoint := range []string{
		"https://user:pass@example.test/v1",
		"https://example.test/v1?region=one",
		"https://example.test/v1#fragment",
		"https://example.test/v1?",
		"https://example.test/v1#",
		"https://:443/v1",
		"https://example.test:65536/v1",
	} {
		if _, err := New(endpoint, "kixel_test", "test"); err == nil {
			t.Fatalf("accepted invalid endpoint %q", endpoint)
		}
	}
	for _, token := range []string{"kixel_test\n", "kixel test", "kixel\x00test", "kixel\u00a0test", "kixel\x7ftest"} {
		if _, err := New("https://example.test/v1", token, "test"); err == nil {
			t.Fatalf("accepted invalid token %q", token)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type result struct {
			floor   time.Duration
			tooLong bool
		}
		for raw, want := range map[string]result{
			" 12 ":                          {12 * time.Second, false},
			"9223372036":                    {9223372036 * time.Second, false},
			"9223372037":                    {0, true},
			"18446744073709551616":          {0, true},
			"Fri, 31 Dec 9999 23:59:59 GMT": {0, true},
			"":                              {}, "NaN": {}, "+Inf": {}, "-Inf": {}, "-1": {}, "+1": {}, "1e100": {}, "1.5": {},
			"18446744073709551616x": {},
			time.Now().UTC().Add(30 * time.Second).Format(http.TimeFormat): {30 * time.Second, false},
			time.Now().UTC().Add(-time.Second).Format(http.TimeFormat):     {},
		} {
			floor, tooLong := retryAfter(http.Header{"Retry-After": {raw}})
			if got := (result{floor, tooLong}); got != want {
				t.Errorf("Retry-After %q = %v, want %v", raw, got, want)
			}
		}
	})
}

func TestIdempotencyKeyBoundaries(t *testing.T) {
	s := &server{statuses: []int{201}}
	c := testClient(t, s)
	for _, key := range []string{"a b", "a\nb", "a\x7f", "é", strings.Repeat("a", 256)} {
		err := c.do(t.Context(), request{Method: http.MethodPost, IdempotencyKey: key})
		if err == nil || !strings.Contains(err.Error(), "Idempotency-Key") {
			t.Errorf("key %q: %v", key, err)
		}
	}
	key := "!" + strings.Repeat("~", 254)
	if err := c.do(t.Context(), request{Method: http.MethodPost, IdempotencyKey: key}); err != nil {
		t.Fatal(err)
	}
	if len(s.headers) != 1 || s.headers[0].Get("Idempotency-Key") != key {
		t.Fatal("expected only the valid, unquoted 255-byte key to reach the server")
	}
}

func TestFinalRetryAfterIsIncludedInError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		method string
		key    string
	}{
		{name: "rate limited", status: http.StatusTooManyRequests, code: "rate_limited", method: http.MethodGet},
		{name: "held", status: http.StatusConflict, code: "held", method: http.MethodPost, key: "create-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, `{"code":%q,"message":"slow down"}`, tc.code)
			}))
			t.Cleanup(ts.Close)
			c, err := New(ts.URL+"/v1", "kixel_test", "test")
			if err != nil {
				t.Fatal(err)
			}
			c.attempts = 1
			err = c.do(t.Context(), request{Method: tc.method, Path: "/projects", IdempotencyKey: tc.key})
			if err == nil || !strings.Contains(err.Error(), "retry after 2s") {
				t.Fatalf("err = %v, want Retry-After", err)
			}
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.RetryAfter != 2*time.Second {
				t.Fatalf("error = %#v, want RetryAfter 2s", apiErr)
			}
		})
	}
}

// Run the real retry loop against a virtual clock. No network or wall
// time is needed to check exact Retry-After floors and cancellation.
type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestParallelProbeDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := New(DefaultEndpoint, "kixel_test", "test")
		if err != nil {
			t.Fatal(err)
		}
		// Both probe slots start busy, then two free up per second.
		c.baseWait = 0
		start := time.Now()
		var waves [6]atomic.Int32
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
			wave := time.Since(start) / time.Second
			if wave >= 6 {
				return nil, fmt.Errorf("unexpected probe after %s", time.Since(start))
			}
			if waves[wave].Add(1) <= 2 && wave > 0 {
				return &http.Response{StatusCode: 201, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"1"}}, Body: http.NoBody}, nil
		})
		var probes sync.WaitGroup
		for range 10 {
			probes.Go(func() {
				if err := c.do(t.Context(), request{Method: http.MethodPost, Path: "/projects/p/webhooks", IdempotencyKey: newIdempotencyKey()}); err != nil {
					t.Error(err)
				}
			})
		}
		probes.Wait()
		for i, want := range []int32{10, 10, 8, 6, 4, 2} {
			if got := waves[i].Load(); got != want {
				t.Errorf("wave %d: %d probes, want %d", i, got, want)
			}
		}
	})
}

func TestHeldWaitAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := New(DefaultEndpoint, "kixel_test", "test")
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
			calls++
			if calls == 2 {
				return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: 409, Header: http.Header{"Retry-After": {"30"}},
				Body: io.NopCloser(strings.NewReader(`{"code":"held","message":"busy"}`))}, nil
		})
		req := request{Method: http.MethodPost, IdempotencyKey: "k"}
		start := time.Now()
		if err := c.do(t.Context(), req); err != nil || time.Since(start) != 30*time.Second {
			t.Fatalf("held after %s: %v", time.Since(start), err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := c.do(ctx, req); !errors.Is(err, context.DeadlineExceeded) || calls != 3 {
			t.Fatalf("calls = %d, err = %v", calls, err)
		}
	})
}

func TestMidBodyEOF(t *testing.T) {
	for _, tc := range []struct {
		method, key, body string
		attempts          int32
	}{
		{http.MethodPost, "create-1", `{"name":"test"}`, 2},
		{http.MethodGet, "", "", 2},
		{http.MethodPut, "", `{"name":"test"}`, 1},
	} {
		t.Run(tc.method, func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != tc.body || r.Header.Get("Idempotency-Key") != tc.key {
					t.Errorf("unexpected request body %q, key %q, error %v", data, r.Header.Get("Idempotency-Key"), err)
				}
				if calls.Add(1) == 1 {
					w.Header().Set("Content-Length", "20")
					_, _ = io.WriteString(w, `{"id":`)
					return
				}
				_, _ = io.WriteString(w, `{"id":"ok"}`)
			}))
			var out map[string]string
			req := request{Method: tc.method, Path: "/projects", IdempotencyKey: tc.key, Out: &out}
			if tc.body != "" {
				req.Body = map[string]string{"name": "test"}
			}
			err := c.do(t.Context(), req)
			if tc.attempts == 1 {
				if !errors.Is(err, io.ErrUnexpectedEOF) {
					t.Fatalf("want unexpected EOF, got %v", err)
				}
			} else if err != nil || out["id"] != "ok" {
				t.Fatalf("err = %v, out = %v", err, out)
			}
			if calls.Load() != tc.attempts {
				t.Fatalf("calls = %d, want %d", calls.Load(), tc.attempts)
			}
		})
	}
}

func TestOversizedResponseRejected(t *testing.T) {
	c, err := New(DefaultEndpoint, "kixel_test", "test")
	if err != nil {
		t.Fatal(err)
	}
	if c.maxResponseBytes != 16<<20 {
		t.Fatalf("default response limit = %d, want 16 MiB", c.maxResponseBytes)
	}
	c.maxResponseBytes = 256
	body := strings.Repeat("x", int(c.maxResponseBytes))
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	req := request{Method: http.MethodGet, Path: "/projects"}
	if err := c.do(t.Context(), req); err != nil {
		t.Fatalf("at limit: %v", err)
	}
	body += "x"
	if err := c.do(t.Context(), req); err == nil || !strings.Contains(err.Error(), "response body exceeds") {
		t.Fatalf("err = %v, want oversized body error", err)
	}
}

func TestPagination(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cursors []string
		wantErr string
	}{
		{"empty cursor", []string{""}, "empty nextCursor"},
		{"cycle", []string{"a", "b", "a"}, "repeated nextCursor"},
		{"initial cursor", []string{"start"}, "repeated nextCursor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := int(calls.Add(1)) - 1
				if i >= len(tc.cursors) {
					http.Error(w, "unexpected extra page", http.StatusBadRequest)
					return
				}
				cursor := "start"
				if i > 0 {
					cursor = tc.cursors[i-1]
				}
				q := r.URL.Query()
				if q.Get("limit") != "10000" || q.Get("cursor") != cursor || q.Get("period") != "hour" {
					t.Errorf("unexpected query %s", r.URL.RawQuery)
				}
				_, _ = fmt.Fprintf(w, `{"items":[1],"nextCursor":%q}`, tc.cursors[i])
			}))
			query := url.Values{"limit": {"10000"}, "cursor": {"start"}, "period": {"hour"}}
			got, err := list[int](t.Context(), c, request{Method: http.MethodGet, Path: "/projects/p/usage", Query: query})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != nil || int(calls.Load()) != len(tc.cursors) || query.Get("cursor") != "start" {
				t.Fatalf("items = %v, err = %v, calls = %d, query = %v", got, err, calls.Load(), query)
			}
		})
	}
}

func TestPaginationCollectsPages(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "200" {
			t.Errorf("query: %s", r.URL.RawQuery)
		}
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"items":[1],"nextCursor":"next"}`)
			return
		}
		_, _ = io.WriteString(w, `{"items":[2],"nextCursor":null}`)
	}))
	got, err := list[int](t.Context(), c, request{Method: http.MethodGet, Path: "/projects"})
	if err != nil || len(got) != 2 || got[0] != 1 || got[1] != 2 || calls.Load() != 2 {
		t.Fatalf("items = %v, err = %v, calls = %d", got, err, calls.Load())
	}
}

func TestValidateEndpointHTTPOnlyLoopback(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		ok       bool
	}{
		{"http://localhost/v1", true},
		{"http://127.0.0.1:8080/v1", true},
		{"http://127.12.34.56/v1", true},
		{"http://192.0.2.1/v1", false},
		{"http://[::1]:8080/v1", true},
		{"http://api.kixel.ai/v1", false},
		{"http://example.test/v1", false},
		{"http://LOCALHOST:8080/v1", false},
		{"http://localhost.:8080/v1", false},
		{"https://api.kixel.ai/v1", true},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			if err := ValidateEndpoint(tc.endpoint); (err == nil) != tc.ok {
				t.Fatalf("ValidateEndpoint(%q) = %v, want ok %t", tc.endpoint, err, tc.ok)
			}
		})
	}
}

func TestPaymentRequiredBillingURL(t *testing.T) {
	const prefix = "https://kixel.ai/"
	limit := prefix + strings.Repeat("a", 512-len(prefix))
	for _, tc := range []struct {
		name, billing, wantURL string
	}{
		{"https", "https://kixel.ai/billing?org=demo#card", "https://kixel.ai/billing?org=demo#card"},
		{"token", "https://kixel.ai/billing?token=kixel_test", "https://kixel.ai/billing?token=[REDACTED]"},
		{"loopback", "http://localhost:8080/billing", "http://localhost:8080/billing"},
		{"limit", limit, limit},
		{"too long", limit + "a", ""},
		{"whitespace", prefix + "one\u00a0two", ""},
		{"control", prefix + "one\u0080two", ""},
		{"missing host", "https:///billing", ""},
		{"userinfo", "https://user:pass@kixel.ai/", ""},
		{"invalid port", "https://kixel.ai:65536/", ""},
		{"malformed", prefix + "%zz", ""},
		{"remote HTTP", "http://kixel.ai/billing", ""},
		{"noncanonical loopback", "http://LOCALHOST/billing", ""},
		{"unsafe scheme", "javascript:alert(1)", ""},
		{"absent", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusPaymentRequired)
				body := map[string]string{"code": "payment_required", "message": "payment needed"}
				if tc.billing != "" {
					body["billingUrl"] = tc.billing
				}
				_ = json.NewEncoder(w).Encode(body)
			}))
			err := c.do(t.Context(), request{Method: http.MethodGet, Path: "/projects"})
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.BillingURL != tc.wantURL {
				t.Fatalf("error = %#v, want billing URL %q", err, tc.wantURL)
			}
			want := "402 payment_required: payment needed\nAdd or update a payment method "
			if tc.wantURL == "" {
				want += "in the Kixel dashboard and retry."
			} else {
				want += "at " + tc.wantURL + " and retry."
			}
			if err.Error() != want {
				t.Errorf("error = %q, want %q", err, want)
			}
		})
	}
}
