package gotero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LibraryType selects between a personal and a group library.
type LibraryType string

const (
	UserLibrary  LibraryType = "user"
	GroupLibrary LibraryType = "group"
)

// Library identifies one Zotero library. ID is the numeric user or group ID.
type Library struct {
	Type LibraryType
	ID   string
}

func (l Library) prefix() string {
	kind := "users"
	if l.Type == GroupLibrary {
		kind = "groups"
	}
	return "/" + kind + "/" + url.PathEscape(l.ID)
}

const (
	defaultBaseURL     = "https://api.zotero.org"
	localBaseURL       = "http://127.0.0.1:23119/api"
	apiVersion         = "3"
	defaultUserAgent   = "gotero/3"
	defaultMaxRetries  = 3
	defaultConcurrency = 4
	maxDefaultWait     = 30 * time.Second
	maxServerWait      = time.Hour
	errorBodyLimit     = 4096
	maxBodyBytes       = 64 << 20
)

// Client talks to one Zotero library. It is safe for concurrent use.
type Client struct {
	lib      Library
	base     string
	host     string
	scheme   string
	apiKey   secret
	hc       *http.Client
	local    bool
	localKey secret
	// serverIDSem lets one goroutine at a time look up the local server ID,
	// without blocking past a waiter's context. serverIDMu guards serverID.
	serverIDSem chan struct{}
	serverIDMu  sync.Mutex
	serverID    string
	maxRetries  int
	concurrency int
	maxBody     int64
	log         *slog.Logger
	thr         throttle
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
}

type config struct {
	hc          *http.Client
	baseURL     string
	local       bool
	localKey    string
	maxRetries  int
	concurrency int
	userAgent   string
	log         *slog.Logger
}

// Option customises a Client.
type Option func(*config)

// WithHTTPClient makes the Client use hc. Its Transport is wrapped, so the
// API key is only ever attached to requests for the API host.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) {
		if hc != nil {
			c.hc = hc
		}
	}
}

// WithBaseURL overrides the API root, for proxies and tests.
func WithBaseURL(u string) Option { return func(c *config) { c.baseURL = u } }

// WithLocal targets the Zotero desktop local API. It always uses user ID 0
// for the user library and never sends the apiKey given to New, so a
// zotero.org key cannot reach whatever listens on the local port. Without
// WithLocalKey the library is read-only and writes fail with ErrReadOnly.
func WithLocal() Option { return func(c *config) { c.local = true } }

// WithLocalKey targets the Zotero desktop local API, like WithLocal, and
// enables writes, which Zotero 10 and later accept. key is a local API key
// from AuthorizeLocal; zotero.org keys do not work locally. It is sent on
// writes only, as reads need none. The client cannot tell Zotero from another
// program listening on 127.0.0.1:23119 while Zotero is closed, so the key
// reaches whatever holds that port.
func WithLocalKey(key string) Option {
	return func(c *config) { c.local, c.localKey = true, key }
}

// WithMaxRetries bounds how often a 429 or 503 response is retried.
func WithMaxRetries(n int) Option { return func(c *config) { c.maxRetries = max(n, 0) } }

// WithConcurrency sets how many page requests List.All keeps in flight and how
// many files UploadAttachments sends at once. The default is 4; 1 disables
// parallelism.
func WithConcurrency(n int) Option { return func(c *config) { c.concurrency = max(n, 1) } }

// WithUserAgent sets the User-Agent header.
func WithUserAgent(ua string) Option { return func(c *config) { c.userAgent = ua } }

// WithLogger sends client diagnostics to l. The default discards them.
func WithLogger(l *slog.Logger) Option {
	return func(c *config) {
		if l != nil {
			c.log = l
		}
	}
}

// New builds a Client for lib. apiKey may be empty for public libraries and
// for local mode.
func New(lib Library, apiKey string, opts ...Option) (*Client, error) {
	cfg := config{maxRetries: defaultMaxRetries, concurrency: defaultConcurrency, userAgent: defaultUserAgent, log: slog.New(slog.DiscardHandler)}
	for _, o := range opts {
		o(&cfg)
	}
	switch lib.Type {
	case UserLibrary:
		if cfg.local {
			lib.ID = "0"
		}
	case GroupLibrary:
	default:
		return nil, fmt.Errorf("zotero: unknown library type %q", lib.Type)
	}
	if lib.ID == "" {
		return nil, fmt.Errorf("zotero: %s library ID is empty", lib.Type)
	}
	if err := checkKeys(lib.ID); err != nil {
		return nil, fmt.Errorf("zotero: %s library ID is invalid", lib.Type)
	}

	root := cfg.baseURL
	switch {
	case root != "":
	case cfg.local:
		root = localBaseURL
	default:
		root = defaultBaseURL
	}
	u, err := url.Parse(root)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("zotero: invalid base URL %q", root)
	}
	u.RawQuery, u.Fragment = "", ""
	base := strings.TrimRight(u.String(), "/")

	hc := cfg.hc
	if hc == nil {
		hc = &http.Client{Transport: defaultTransport()}
	}
	wrapped := *hc
	next := hc.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	key := newSecret(apiKey)
	if cfg.local {
		key = newSecret(cfg.localKey)
	}
	wrapped.Transport = &authTransport{base: next, host: u.Host, scheme: u.Scheme, key: key, writesOnly: cfg.local, userAgent: cfg.userAgent}

	return &Client{
		lib: lib, base: base, host: u.Host, scheme: u.Scheme, apiKey: newSecret(apiKey), hc: &wrapped,
		local: cfg.local, localKey: newSecret(cfg.localKey), serverIDSem: make(chan struct{}, 1), maxRetries: cfg.maxRetries, concurrency: cfg.concurrency, maxBody: maxBodyBytes, log: cfg.log, now: time.Now, sleep: sleepContext,
	}, nil
}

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
	key    secret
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
		if t.key.set() && (!t.writesOnly || !isRead(r.Method)) && !lw.keyless {
			r.Header.Set("Zotero-API-Key", t.key.reveal())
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
	if c.local && !c.localKey.set() {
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
	if localWrite && !r.keyless && !c.localKey.set() {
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
