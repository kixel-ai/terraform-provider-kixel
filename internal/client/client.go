// Package client is a minimal MoQ Pro /v1 client: bearer auth, an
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
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DefaultEndpoint is production; staging is https://api.moq.wtf/v1.
const DefaultEndpoint = "https://api.moq.pro/v1"

const maxResponseBytes = 16 << 20

var idempotencyKey = regexp.MustCompile("^[!-~]{1,255}$")

type Client struct {
	endpoint  string
	token     string
	userAgent string
	http      *http.Client
	maxPages  uint

	// Six attempts let ten concurrent probes drain two at a time. Accept
	// Retry-After windows up to 30 seconds, subject to the caller's context.
	attempts int
	baseWait time.Duration
	maxWait  time.Duration
}

func New(endpoint, token, userAgent string) (*Client, error) {
	if err := ValidateEndpoint(endpoint); err != nil {
		return nil, err
	}
	if err := ValidateToken(token); err != nil {
		return nil, err
	}
	return &Client{
		endpoint:  strings.TrimRight(endpoint, "/"),
		token:     token,
		userAgent: userAgent,
		http: &http.Client{
			Timeout: 60 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		attempts: 6,
		baseWait: 200 * time.Millisecond,
		maxWait:  30 * time.Second,
	}, nil
}

// ValidateEndpoint checks the URL shape accepted by the /v1 API.
func ValidateEndpoint(endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return errors.New("the endpoint must be an HTTP or HTTPS URL with a host")
	}
	// Empty query and fragment delimiters also swallow an appended path.
	if u.User != nil || strings.ContainsAny(endpoint, "?#") {
		return errors.New("the endpoint must not include userinfo, a query string, or a fragment")
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return errors.New("the endpoint has an invalid port")
		}
	}
	if !strings.HasSuffix(strings.TrimRight(u.EscapedPath(), "/"), "/v1") {
		return fmt.Errorf("the endpoint must end in /v1, for example %s", DefaultEndpoint)
	}
	return nil
}

// ValidateToken checks that a token can be sent in an HTTP header.
func ValidateToken(token string) error {
	if token == "" {
		return errors.New("an account API token is required")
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

// NewIdempotencyKey returns a fresh key for one logical create or rotation.
// Reuse it with identical bytes for every attempt of that operation.
func NewIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = crand.Read(b)
	return "terraform-" + hex.EncodeToString(b)
}

// Request is one API call. Path is relative to the endpoint, such as
// "/projects". Body is JSON encoded when non-nil; Out is decoded when non-nil.
type Request struct {
	Method         string
	Path           string
	Query          url.Values
	Body           any
	IdempotencyKey string
	Safe           bool // Opt in for repeatable updates and reads. Creates need an Idempotency-Key.
	Out            any
}

func (c *Client) Do(ctx context.Context, r Request) error {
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
		if err == nil {
			if res.StatusCode >= 300 && res.StatusCode < 400 {
				_ = res.Body.Close()
				return redirectError(res, c.token)
			}
			data, err = io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
			_ = res.Body.Close()
			if len(data) > maxResponseBytes {
				return fmt.Errorf("%s %s: response body exceeds 16 MiB", r.Method, r.Path)
			}
			floor = retryAfter(res.Header)
		}

		switch {
		case err != nil:
			// A dropped response can follow a committed write. Reuse exactly
			// the same body and key, and respect any headers already received.
			if ctx.Err() != nil || !safe || last || floor > c.maxWait {
				return err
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
				apiErr.Code = "unknown"
				apiErr.Message = truncateDiagnostic(scrubToken(strings.TrimSpace(string(data)), c.token), 512)
			} else {
				apiErr.Message = scrubToken(apiErr.Message, c.token)
			}
			if last || floor > c.maxWait || !retryable(r.Method, apiErr.Status, apiErr.Code, safe) {
				apiErr.hint = apiErr.remediation(c.token)
				return apiErr
			}
		}
		if err := c.wait(ctx, attempt, floor); err != nil {
			return err
		}
	}
}

func redirectError(res *http.Response, token string) error {
	location := "(missing Location)"
	if raw := res.Header.Get("Location"); raw != "" {
		if u, err := res.Location(); err == nil {
			u.User = nil
			u.RawQuery = ""
			u.Fragment = ""
			location = scrubToken(u.String(), token)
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

func truncateDiagnostic(message string, limit int) string {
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

func (c *Client) send(ctx context.Context, r Request, target string, body []byte) (*http.Response, error) {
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
		if r.Method == http.MethodPatch {
			req.Header.Set("Content-Type", "application/merge-patch+json")
		} else {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if r.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", r.IdempotencyKey)
	}
	return c.http.Do(req)
}

func (e *Error) remediation(token string) string {
	switch e.Status {
	case http.StatusUnauthorized:
		if strings.HasPrefix(token, "moqpro_") {
			return "Replace the legacy moqpro_ token with a kixel_ Organization or Project token."
		}
	case http.StatusForbidden:
		return "Check the token's organization, project access and grants for this operation."
	case http.StatusConflict:
		switch e.Code {
		case "held":
			if e.RetryAfter == 0 {
				return "Wait for the current holder to finish before retrying."
			}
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
		if method == http.MethodPatch {
			return code == "unavailable"
		}
		return safe
	case http.StatusRequestTimeout, http.StatusTooEarly:
		return safe
	case http.StatusNotImplemented, http.StatusHTTPVersionNotSupported:
		return false
	default:
		return safe && status >= 500
	}
}

func retryAfter(h http.Header) time.Duration {
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	// RFC 9110 delay-seconds is a decimal integer. Check the duration
	// range before converting, without float rounding at the boundary.
	if secs, err := strconv.ParseUint(raw, 10, 64); err == nil {
		if secs > math.MaxInt64/uint64(time.Second) {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	when, err := http.ParseTime(raw)
	now := time.Now()
	if err != nil || when.After(now.Add(math.MaxInt64)) {
		return 0
	}
	return max(0, when.Sub(now))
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

// WithMaxPages returns a copy that fails List and Find if they need more
// than n pages. Zero leaves the page count unrestricted.
func (c Client) WithMaxPages(n uint) *Client {
	c.maxPages = n
	return &c
}

// List reads every page of a paginated collection.
func List[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	var all []T
	err := each(ctx, c, path, query, func(item T) bool {
		all = append(all, item)
		return false
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

// Find pages through a collection until match accepts an item. Use a resource
// specific single-item GET when the API publishes one.
func Find[T any](ctx context.Context, c *Client, path string, match func(T) bool) (*T, error) {
	var found *T
	err := each(ctx, c, path, nil, func(item T) bool {
		if match(item) {
			found = &item
		}
		return found != nil
	})
	return found, err
}

// each calls visit for every item, in order, until it returns true.
func each[T any](ctx context.Context, c *Client, path string, query url.Values, visit func(T) bool) error {
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	if _, ok := q["limit"]; !ok {
		q.Set("limit", "200")
	}
	seen := map[string]struct{}{}
	if cursor := q.Get("cursor"); cursor != "" {
		seen[cursor] = struct{}{}
	}
	for pages := uint(0); ; pages++ {
		if c.maxPages > 0 && pages >= c.maxPages {
			return fmt.Errorf("%s: pagination exceeded maximum of %d pages", path, c.maxPages)
		}
		var p page[T]
		if err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Query: q, Out: &p}); err != nil {
			return err
		}
		for _, item := range p.Items {
			if visit(item) {
				return nil
			}
		}
		if p.NextCursor == nil {
			return nil
		}
		cursor := *p.NextCursor
		if cursor == "" {
			return errors.New("pagination returned an empty nextCursor")
		}
		if _, ok := seen[cursor]; ok {
			return errors.New("pagination repeated nextCursor")
		}
		seen[cursor] = struct{}{}
		q.Set("cursor", cursor)
	}
}

func Escape(segment string) string {
	return url.PathEscape(segment)
}
