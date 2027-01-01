package gotero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aamoghS/gotero/v3/internal/secret"
)

func defaultTransport() http.RoundTripper {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t = t.Clone()
	t.ResponseHeaderTimeout = time.Minute
	return t
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// authTransport adds credentials to requests for the API host only. Because
// the headers are added per round trip on a clone, a redirect to another host
// never inherits them.
type authTransport struct {
	base   http.RoundTripper
	host   string
	scheme string
	key    secret.Secret
	// writesOnly sends the key only with methods other than GET and HEAD.
	writesOnly bool
	userAgent  string
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	if r.Header.Get("User-Agent") == "" {
		r.Header.Set("User-Agent", t.userAgent)
	}
	if r.URL.Host == t.host && r.URL.Scheme == t.scheme {
		r.Header.Set("Zotero-API-Version", apiVersion)
		lw, isLocalWrite := r.Context().Value(localWriteKey{}).(localWriteInfo)
		if isLocalWrite {
			r.Header.Set("Zotero-Server-ID", lw.serverID)
		}
		if t.key.Set() && (!t.writesOnly || !isRead(r.Method)) && !lw.keyless {
			r.Header.Set("Zotero-API-Key", t.key.Reveal())
		}
	}
	return t.base.RoundTrip(r)
}

// throttle holds the earliest time the next API request may start. It is
// shared by every goroutine using one Client.
type throttle struct {
	mu    sync.Mutex
	until time.Time
}

func (t *throttle) remaining(now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.until.Sub(now)
}

func (t *throttle) extend(until time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if until.After(t.until) {
		t.until = until
	}
}

type request struct {
	method string
	path   string
	rawURL string
	query  url.Values
	header http.Header
	body   func() (io.ReadCloser, error)
	length int64
	// noFollow returns a redirect response to the caller instead of following it.
	noFollow bool
	// checkRedirect, when set, can refuse a redirect target before anything is
	// sent to it. The client's own redirect policy still applies after it.
	checkRedirect func(target string) error
	// keyless sends a local-mode write without any local key. Only
	// AuthorizeLocal, which asks for one, sets it.
	keyless bool
	// noRetry returns a 429 or 503 at once instead of retrying it.
	noRetry bool
}

// localWriteKey marks a request context as a local-mode write. authTransport
// adds the server ID, and leaves out the key when keyless, only for requests
// to the API host, so neither follows a redirect elsewhere.
type localWriteKey struct{}

type localWriteInfo struct {
	serverID string
	keyless  bool
}

type meta struct {
	LastModifiedVersion int
	TotalResults        int
	Next                string
}

type response struct {
	meta
	body   io.ReadCloser
	status int
	header http.Header
	limit  int64 // largest body readBody accepts
}

func bytesBody(b []byte) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }
}

func (c *Client) path(parts ...string) string {
	var sb strings.Builder
	sb.WriteString(c.lib.prefix())
	for _, p := range parts {
		sb.WriteByte('/')
		sb.WriteString(url.PathEscape(p))
	}
	return sb.String()
}

// checkKeys rejects a key that cannot name one object in a request path: an
// empty key, or "." or "..", which URL dot-segment removal turns into the
// parent resource. Every method that puts a caller-supplied key in a path
// calls it before sending anything.
func checkKeys(keys ...string) error {
	for _, k := range keys {
		if k == "" || k == "." || k == ".." {
			return fmt.Errorf("zotero: invalid key %q", k)
		}
	}
	return nil
}

func (c *Client) checkWritable() error {
	if c.local && !c.localKey.Set() {
		return ErrReadOnly
	}
	return nil
}

func isRead(method string) bool { return method == http.MethodGet || method == http.MethodHead }

// localServerID returns the Zotero-Server-ID of the desktop app behind the
// local API, which Zotero 10 requires on every write. It is read from
// GET /api/ and cached until a write fails with 412; a failure is not cached.
func (c *Client) localServerID(ctx context.Context) (string, error) {
	if id := c.cachedServerID(); id != "" {
		return id, nil
	}
	select {
	case c.serverIDSem <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-c.serverIDSem }()
	if id := c.cachedServerID(); id != "" {
		return id, nil
	}
	resp, err := c.do(ctx, request{method: http.MethodGet, path: "/", noRetry: true})
	if err != nil {
		return "", fmt.Errorf("zotero: read local server ID: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.body, errorBodyLimit))
	resp.body.Close()
	id := resp.header.Get("Zotero-Server-ID")
	if id == "" {
		return "", errors.New("zotero: local API sent no Zotero-Server-ID; writes need Zotero 10 or later")
	}
	c.serverIDMu.Lock()
	c.serverID = id
	c.serverIDMu.Unlock()
	return id, nil
}

func (c *Client) cachedServerID() string {
	c.serverIDMu.Lock()
	defer c.serverIDMu.Unlock()
	return c.serverID
}

// forgetServerID drops id from the cache, so the next write looks it up
// again. A 412 on a local write can mean Zotero now has another server ID.
func (c *Client) forgetServerID(id string) {
	c.serverIDMu.Lock()
	defer c.serverIDMu.Unlock()
	if c.serverID == id {
		c.serverID = ""
	}
}

// do sends r, waiting out any server backoff first and retrying 429 and 503
// responses. A non-2xx final status becomes an *APIError. On success the
// caller owns and must close response.body.
func (c *Client) do(ctx context.Context, r request) (*response, error) {
	localWrite := c.local && !isRead(r.method)
	if localWrite && !r.keyless && !c.localKey.Set() {
		return nil, ErrReadOnly
	}
	target := r.rawURL
	if target == "" {
		target = c.base + r.path
		if len(r.query) > 0 {
			target += "?" + r.query.Encode()
		}
	}
	shown := redactKeyPath(target)
	u, err := url.Parse(target)
	if err != nil {
		return nil, redactError(fmt.Errorf("zotero: %w", err))
	}
	api := u.Host == c.host && u.Scheme == c.scheme
	var serverID string
	if localWrite && api {
		if serverID, err = c.localServerID(ctx); err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, localWriteKey{}, localWriteInfo{serverID: serverID, keyless: r.keyless})
	}

	for attempt := 0; ; attempt++ {
		if api {
			if err := c.waitBackoff(ctx); err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, r.method, target, nil)
		if err != nil {
			return nil, redactError(fmt.Errorf("zotero: %w", err))
		}
		if r.header != nil {
			req.Header = r.header.Clone()
		}
		if r.body != nil {
			if req.Body, err = r.body(); err != nil {
				return nil, err
			}
			req.GetBody = r.body
			req.ContentLength = r.length
		}

		hc := c.hc
		if r.noFollow {
			cp := *hc
			cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			hc = &cp
		}
		if r.checkRedirect != nil {
			cp := *hc
			next := cp.CheckRedirect
			cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
				if err := r.checkRedirect(req.URL.String()); err != nil {
					return err
				}
				if next != nil {
					return next(req, via)
				}
				// Setting CheckRedirect replaces the default limit of net/http.
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				return nil
			}
			hc = &cp
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, redactError(err)
		}
		c.log.Debug("zotero request", "method", r.method, "url", shown, "status", resp.StatusCode, "attempt", attempt+1)
		if api {
			if d, ok := parseWait(resp.Header.Get("Backoff")); ok && d > 0 {
				c.thr.extend(c.now().Add(d))
			}
		}

		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if api && retryable && !r.noRetry && attempt < c.maxRetries {
			wait := retryAfter(resp.Header, c.now(), attempt)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, errorBodyLimit))
			resp.Body.Close()
			c.thr.extend(c.now().Add(wait))
			c.log.Warn("zotero rate limited, retrying", "method", r.method, "url", shown, "status", resp.StatusCode, "wait", wait, "attempt", attempt+1)
			continue
		}
		if redirect := r.noFollow && resp.StatusCode/100 == 3; !redirect && (resp.StatusCode < 200 || resp.StatusCode > 299) {
			defer resp.Body.Close()
			b, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
			if serverID != "" && resp.StatusCode == http.StatusPreconditionFailed {
				c.forgetServerID(serverID)
			}
			return nil, &APIError{StatusCode: resp.StatusCode, Method: r.method, URL: shown, Body: strings.TrimSpace(string(b))}
		}
		return &response{meta: parseMeta(resp.Header, u), body: resp.Body, status: resp.StatusCode, header: resp.Header, limit: c.maxBody}, nil
	}
}

func (c *Client) waitBackoff(ctx context.Context) error {
	for {
		d := c.thr.remaining(c.now())
		if d <= 0 {
			return nil
		}
		if err := c.sleep(ctx, d); err != nil {
			return err
		}
	}
}

func retryAfter(h http.Header, now time.Time, attempt int) time.Duration {
	if v := h.Get("Retry-After"); v != "" {
		if d, ok := parseWait(v); ok {
			return d
		}
		if t, err := http.ParseTime(v); err == nil {
			return min(max(t.Sub(now), 0), maxServerWait)
		}
	}
	return min(time.Second<<min(attempt, 10), maxDefaultWait)
}

// parseWait reads a header that holds a number of seconds. Negative and
// non-finite values are rejected, and the rest is clamped to maxServerWait so
// a server cannot stall the client indefinitely.
func parseWait(v string) (time.Duration, bool) {
	secs, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 {
		return 0, false
	}
	return time.Duration(min(secs, maxServerWait.Seconds()) * float64(time.Second)), true
}

func parseMeta(h http.Header, from *url.URL) meta {
	m := meta{TotalResults: -1}
	if v, err := strconv.Atoi(h.Get("Last-Modified-Version")); err == nil {
		m.LastModifiedVersion = v
	}
	if v, err := strconv.Atoi(h.Get("Total-Results")); err == nil {
		m.TotalResults = v
	}
	if next := parseLinks(strings.Join(h.Values("Link"), ","))["next"]; next != "" {
		if ref, err := from.Parse(next); err == nil {
			m.Next = ref.String()
		}
	}
	return m
}

// readBody reads and closes the response body. A body larger than the client's
// limit is an error, so a hostile server cannot exhaust memory.
func (r *response) readBody() ([]byte, error) {
	defer r.body.Close()
	b, err := io.ReadAll(io.LimitReader(r.body, r.limit+1))
	if err == nil && int64(len(b)) > r.limit {
		return nil, fmt.Errorf("zotero: response body is larger than %d bytes", r.limit)
	}
	return b, err
}

// doJSON sends r and decodes a JSON response into out. A nil out discards
// the body.
func (c *Client) doJSON(ctx context.Context, r request, out any) (meta, error) {
	resp, err := c.do(ctx, r)
	if err != nil {
		return meta{}, err
	}
	b, err := resp.readBody()
	if err != nil {
		return meta{}, err
	}
	if out != nil && len(b) > 0 {
		if err := json.Unmarshal(b, out); err != nil {
			return meta{}, fmt.Errorf("zotero: decode %s %s: %w", r.method, redactKeyPath(r.path), err)
		}
	}
	return resp.meta, nil
}

func (c *Client) getJSON(ctx context.Context, path string, q url.Values, out any) (meta, error) {
	return c.doJSON(ctx, request{method: http.MethodGet, path: path, query: q}, out)
}

var (
	linkRE = regexp.MustCompile(`<([^>]*)>([^<]*)`)
	relRE  = regexp.MustCompile(`rel="?([^";,\s]+)"?`)
)

// parseLinks maps rel values to URLs from a Link header.
func parseLinks(header string) map[string]string {
	out := map[string]string{}
	for _, m := range linkRE.FindAllStringSubmatch(header, -1) {
		if r := relRE.FindStringSubmatch(m[2]); r != nil {
			out[r[1]] = m[1]
		}
	}
	return out
}

var keyPathRE = regexp.MustCompile(`/keys/([^/?#]+)`)

// redactKeyPath hides an API key that appears in a /keys/{key} path so it
// never reaches logs or error messages.
func redactKeyPath(u string) string {
	return keyPathRE.ReplaceAllStringFunc(u, func(m string) string {
		if m == "/keys/current" {
			return m
		}
		return "/keys/REDACTED"
	})
}

// redactError hides an API key in the URL of a *url.Error, which the standard
// library fills in for transport and request-building failures.
func redactError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		ue.URL = redactKeyPath(ue.URL)
	}
	return err
}
