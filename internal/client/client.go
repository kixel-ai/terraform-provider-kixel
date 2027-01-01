// Package client is a minimal Kixel /v1 client: bearer auth, an
// Idempotency-Key on every create or rotation, and the fleet's retry policy.
package client

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DefaultEndpoint is production. Staging uses https://api.kixel.wtf/v1.
const DefaultEndpoint = "https://api.kixel.ai/v1"

const (
	defaultMaxResponseBytes = 16 << 20
	maxDiagnosticBytes      = 512
)

var idempotencyKey = regexp.MustCompile("^[!-~]{1,255}$")

type Client struct {
	endpoint  string
	token     string
	userAgent string
	http      *http.Client

	// Six attempts let ten concurrent probes drain two at a time. Accept
	// Retry-After windows up to 30 seconds, subject to the caller's context.
	attempts int
	baseWait time.Duration
	maxWait  time.Duration

	maxResponseBytes int64
}

func New(endpoint, token, userAgent string) (*Client, error) {
	if err := ValidateEndpoint(endpoint); err != nil {
		return nil, err
	}
	if err := ValidateToken(token); err != nil {
		return nil, err
	}
	return &Client{
		endpoint:         strings.TrimRight(endpoint, "/"),
		token:            token,
		userAgent:        userAgent,
		http:             &http.Client{Timeout: 60 * time.Second},
		attempts:         6,
		baseWait:         200 * time.Millisecond,
		maxWait:          30 * time.Second,
		maxResponseBytes: defaultMaxResponseBytes,
	}, nil
}

// ValidateEndpoint checks the URL shape accepted by the /v1 API.
func ValidateEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return errors.New("the endpoint must be an HTTP or HTTPS URL with a host")
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return errors.New("remote endpoints must use https://. Use http:// only for localhost or loopback IP addresses")
	}
	// Empty query and fragment delimiters also swallow an appended path.
	if u.User != nil || strings.ContainsAny(endpoint, "?#") {
		return errors.New("the endpoint must not include userinfo, a query string, or a fragment")
	}
	if !validPort(u) {
		return errors.New("the endpoint has an invalid port")
	}
	if !strings.HasSuffix(strings.TrimRight(u.EscapedPath(), "/"), "/v1") {
		return fmt.Errorf("the endpoint must end in /v1, for example %s", DefaultEndpoint)
	}
	return nil
}

func validPort(u *url.URL) bool {
	if u.Port() == "" {
		return true
	}
	_, err := strconv.ParseUint(u.Port(), 10, 16)
	return err == nil
}

// Match the Go HTTP proxy bypass, including the exact spelling of localhost.
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// ValidateToken checks that a token can be sent in an HTTP header.
func ValidateToken(token string) error {
	if token == "" {
		return errors.New("an API token is required")
	}
	for _, r := range token {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("the API token must not contain whitespace or control characters. Use trimspace(file(...)) to remove trailing newlines")
		}
	}
	return nil
}

// Error is the API's refusal envelope.
type Error struct {
	Status     int           `json:"-"`
	Code       string        `json:"code"`
	Message    string        `json:"message"`
	BillingURL string        `json:"billingUrl"`
	RetryAfter time.Duration `json:"-"`
	hint       string
}

func (e *Error) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s: %s", e.Status, e.Code, e.Message)
	if e.RetryAfter > 0 {
		fmt.Fprintf(&b, " (retry after %s)", e.RetryAfter)
	}
	if e.hint != "" {
		fmt.Fprintf(&b, "\n%s", e.hint)
	}
	return b.String()
}

func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func HasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// newIdempotencyKey returns a fresh key for one logical create or rotation.
// do reuses it with identical bytes for every attempt of that operation.
func newIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	return "terraform-" + hex.EncodeToString(b)
}

// request is one API call. Only the generated operations in ops_gen.go build
// one, so callers cannot name a path or body the contract lacks. Path is
// relative to the endpoint, such as "/projects". Body is JSON encoded when
// non-nil; Out is decoded when non-nil.
type request struct {
	Method         string
	Path           string
	Query          url.Values
	Body           any
	IdempotencyKey string
	Safe           bool // Opt in for repeatable updates and reads. Creates need an Idempotency-Key.
	Out            any
}

// call decodes the response into out. A nil out discards it.
func call[T any](ctx context.Context, c *Client, r request, out *T) error {
	if out != nil {
		r.Out = out
	}
	return c.do(ctx, r)
}

func (c *Client) do(ctx context.Context, r request) error {
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = json.Marshal(r.Body); err != nil {
			return err
		}
	}
	if r.IdempotencyKey != "" && !idempotencyKey.MatchString(r.IdempotencyKey) {
		return errors.New("invalid Idempotency-Key: must be 1-255 visible ASCII characters")
	}
	// Escaping leaves these segments alone, and a server or proxy that
	// normalizes them would apply the call to the parent resource.
	for _, segment := range strings.Split(r.Path, "/")[1:] {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("%s %s: invalid path segment %q", r.Method, r.Path, segment)
		}
	}
	target := c.endpoint + r.Path
	if len(r.Query) > 0 {
		target += "?" + r.Query.Encode()
	}

	// Only a request that is safe to repeat retries an ambiguous failure: a
	// non-idempotent PATCH or POST might have taken effect before it surfaced.
	safe := r.Safe || r.Method == http.MethodGet || r.Method == http.MethodDelete || r.IdempotencyKey != ""

	for attempt := 1; ; attempt++ {
		last := attempt >= c.attempts
		res, err := c.send(ctx, r, target, body)
		var data []byte
		var floor time.Duration
		var tooLong bool
		if refused, ok := errors.AsType[*Error](err); ok {
			return refused
		}
		if err == nil {
			data, err = io.ReadAll(io.LimitReader(res.Body, c.maxResponseBytes+1))
			_ = res.Body.Close()
			if int64(len(data)) > c.maxResponseBytes {
				return fmt.Errorf("%s %s: response body exceeds 16 MiB", r.Method, r.Path)
			}
			floor, tooLong = retryAfter(res.Header)
			tooLong = tooLong || floor > c.maxWait
		}

		switch {
		case err != nil:
			// A dropped response can follow a committed write. Reuse exactly
			// the same body and key, and respect any headers already received.
			if ctx.Err() != nil || !safe || last || tooLong {
				return transportError{err, sanitizeDiagnostic(err.Error(), c.token)}
			}
		case res.StatusCode < 300:
			if r.Out == nil {
				return nil
			}
			if len(data) == 0 {
				return fmt.Errorf("%s %s: unexpected empty response body", r.Method, r.Path)
			}
			if err := json.Unmarshal(data, r.Out); err != nil {
				return fmt.Errorf("%s %s: decoding response: %w", r.Method, r.Path, err)
			}
			return nil
		default:
			apiErr := &Error{Status: res.StatusCode, RetryAfter: floor}
			if json.Unmarshal(data, apiErr) != nil || apiErr.Code == "" {
				apiErr.BillingURL = ""
				apiErr.Code = "unknown"
				apiErr.Message = sanitizeDiagnostic(strings.TrimSpace(string(data)), c.token)
			} else {
				apiErr.Code = sanitizeDiagnostic(apiErr.Code, c.token)
				apiErr.Message = sanitizeDiagnostic(apiErr.Message, c.token)
				apiErr.BillingURL = sanitizeBillingURL(apiErr.BillingURL, c.token)
			}
			if last || tooLong || !retryable(r.Method, apiErr.Status, apiErr.Code, safe) {
				apiErr.hint = apiErr.remediation()
				return apiErr
			}
		}
		if err := c.wait(ctx, attempt, floor); err != nil {
			return err
		}
	}
}

// transportError sanitizes the text of a net/http error, which can quote a
// malformed response, while keeping its chain.
type transportError struct {
	cause error
	text  string
}

func (e transportError) Error() string { return e.text }
func (e transportError) Unwrap() error { return e.cause }

func sanitizeBillingURL(raw, token string) string {
	if raw == "" || len(raw) > 512 {
		return ""
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ""
		}
	}
	raw = scrubToken(raw, token)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.Hostname() == "" || u.User != nil || !validPort(u) {
		return ""
	}
	if u.Scheme == "https" || (u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return raw
	}
	return ""
}

// refuseRedirects fails every 3xx before http.Client sees it. The client would
// otherwise quote an unparseable Location, credentials included, in its error.
type refuseRedirects struct {
	base  http.RoundTripper
	token string
}

func (t refuseRedirects) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	res, err := base.RoundTrip(req)
	if err != nil || res.StatusCode < 300 || res.StatusCode >= 400 {
		return res, err
	}
	_ = res.Body.Close()
	res.Request = req // Resolves a relative Location.
	return nil, redirectError(res, t.token)
}

func redirectError(res *http.Response, token string) error {
	location := "(missing Location)"
	if res.Header.Get("Location") != "" {
		location = "(invalid Location)"
		// An opaque URL has no host, and could hide userinfo.
		if u, err := res.Location(); err == nil && u.Host != "" {
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			location = u.String()
			// Decode first, so that URL escaping does not disguise the token.
			if decoded, err := url.PathUnescape(location); err == nil {
				location = decoded
			}
			location = sanitizeDiagnostic(location, token)
		}
	}
	return &Error{
		Status:  res.StatusCode,
		Code:    "redirect",
		Message: fmt.Sprintf("redirect to %s refused; fix the endpoint", location),
	}
}

func scrubToken(message, token string) string {
	if token == "" {
		return message
	}
	return strings.ReplaceAll(message, token, "[REDACTED]")
}

// sanitizeDiagnostic makes untrusted text safe to print: one line of printable
// UTF-8, at most maxDiagnosticBytes long, with every copy of the token redacted
// even when unprintable characters, combining marks or spaces split it.
func sanitizeDiagnostic(message, token string) string {
	var b strings.Builder
	// Anything past the limit is cut, so a huge body costs no more to scan.
	for len(message) > 0 && b.Len() <= maxDiagnosticBytes {
		if n := splitTokenLen(message, token); n > 0 {
			b.WriteString("[REDACTED]")
			message = message[n:]
			continue
		}
		r, size := utf8.DecodeRuneInString(message)
		switch {
		case unicode.IsSpace(r):
			r = ' '
		case !unicode.IsPrint(r):
			r = utf8.RuneError
		}
		b.WriteRune(r)
		message = message[size:]
	}
	return truncateDiagnostic(b.String(), maxDiagnosticBytes)
}

// splitTokenLen returns how many bytes of message spell the token, ignoring
// characters that splitsToken accepts inside it, or 0 if message does not start
// with the token.
func splitTokenLen(message, token string) int {
	rest := message
	for i, want := range token {
		for {
			r, size := utf8.DecodeRuneInString(rest)
			if size == 0 {
				return 0
			}
			if r != want && i > 0 && splitsToken(r) {
				rest = rest[size:]
				continue
			}
			if r != want {
				return 0
			}
			rest = rest[size:]
			break
		}
	}
	return len(message) - len(rest)
}

// Invalid UTF-8 decodes to U+FFFD, and some marks, such as U+FE0F, are
// invisible. Unicode classes both as printable.
func splitsToken(r rune) bool {
	return r == utf8.RuneError || unicode.IsMark(r) || unicode.IsSpace(r) || !unicode.IsPrint(r)
}

func truncateDiagnostic(message string, limit int) string {
	// A proxy can answer in any encoding. Diagnostics must be valid UTF-8.
	message = strings.ToValidUTF8(message, "\uFFFD")
	if len(message) <= limit {
		return message
	}
	const suffix = "…"
	cut := limit - len(suffix)
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut] + suffix
}

func (c *Client) send(ctx context.Context, r request, target string, body []byte) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", r.IdempotencyKey)
	}
	client := *c.http
	client.Transport = refuseRedirects{base: client.Transport, token: c.token}
	return client.Do(req)
}

func (e *Error) remediation() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return "Check that the provider's token or KIXEL_TOKEN is a valid kixel_... token for the configured endpoint."
	case http.StatusPaymentRequired:
		if e.BillingURL != "" {
			return fmt.Sprintf("Add or update a payment method at %s and retry.", e.BillingURL)
		}
		return "Add or update a payment method in the Kixel dashboard and retry."
	case http.StatusForbidden:
		return "Check the token's organization, project access and grants for this operation."
	case http.StatusConflict:
		switch e.Code {
		case "held":
			if e.RetryAfter == 0 {
				return "Wait for the current holder to finish before retrying."
			}
		case "invalid_state":
			// A state refresh cannot lift a ban or remove a managed key.
			// The resource supplies the operation-specific guidance.
			return ""
		case "already_exists":
			return "Import the existing resource or choose a different name."
		case "limit_reached":
			return "Check the resource limit and free capacity before retrying."
		default:
			return "Run terraform plan to refresh state and resolve the conflict before retrying."
		}
	case http.StatusNotImplemented:
		return "Check whether the configured endpoint supports this feature for the resource."
	}
	return ""
}

// Explicit refusals can be retried even on writes. Only repeatable requests
// may retry timeouts and ambiguous server errors.
func retryable(method string, status int, code string, safe bool) bool {
	switch status {
	case http.StatusTooManyRequests:
		return true
	case http.StatusConflict:
		return code == "held"
	case http.StatusServiceUnavailable:
		return safe || (method == http.MethodPatch && code == "unavailable")
	case http.StatusRequestTimeout, http.StatusTooEarly:
		return safe
	case http.StatusNotImplemented, http.StatusHTTPVersionNotSupported:
		return false
	default:
		return safe && status >= 500
	}
}

// retryAfter parses Retry-After. A malformed header counts as absent, while
// tooLong reports a valid delay that time.Duration cannot hold.
func retryAfter(h http.Header) (floor time.Duration, tooLong bool) {
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0, false
	}
	// RFC 9110 delay-seconds is a decimal integer of any length. Check the
	// duration range before converting, without float rounding at the boundary.
	if strings.Trim(raw, "0123456789") == "" {
		secs, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || secs > math.MaxInt64/uint64(time.Second) {
			return 0, true
		}
		return time.Duration(secs) * time.Second, false
	}
	when, err := http.ParseTime(raw)
	if err != nil {
		return 0, false
	}
	now := time.Now()
	if when.After(now.Add(math.MaxInt64)) {
		return 0, true
	}
	return max(0, when.Sub(now)), false
}

// wait sleeps an exponential, equal-jittered backoff of at least floor.
func (c *Client) wait(ctx context.Context, attempt int, floor time.Duration) error {
	delay := min(c.maxWait, c.baseWait<<(attempt-1))
	delay = delay/2 + rand.N(delay/2+1)
	delay = max(delay, floor)
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// list reads every page of a paginated collection.
func list[T any](ctx context.Context, c *Client, r request) ([]T, error) {
	var all []T
	q := url.Values{}
	for k, v := range r.Query {
		q[k] = v
	}
	if _, ok := q["limit"]; !ok {
		q.Set("limit", "200")
	}
	seen := map[string]struct{}{}
	if cursor := q.Get("cursor"); cursor != "" {
		seen[cursor] = struct{}{}
	}
	for {
		var p page[T]
		r.Query, r.Out = q, &p
		if err := c.do(ctx, r); err != nil {
			return nil, err
		}
		all = append(all, p.Items...)
		if p.NextCursor == nil {
			return all, nil
		}
		cursor := *p.NextCursor
		if cursor == "" {
			return nil, errors.New("pagination returned an empty nextCursor")
		}
		if _, ok := seen[cursor]; ok {
			return nil, errors.New("pagination repeated nextCursor")
		}
		seen[cursor] = struct{}{}
		q.Set("cursor", cursor)
	}
}
