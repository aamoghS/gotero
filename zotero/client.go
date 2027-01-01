package zotero

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aamoghS/gotero/v3/internal/retry"
	"github.com/aamoghS/gotero/v3/internal/secret"
)

// LibraryType selects between a personal and a group library.
type LibraryType string

const (
	// UserLibrary is a personal library, addressed by the numeric user ID.
	UserLibrary LibraryType = "user"
	// GroupLibrary is a group library, addressed by the numeric group ID.
	GroupLibrary LibraryType = "group"
)

// Library identifies one Zotero library. ID is the numeric user or group ID.
type Library struct {
	Type LibraryType
	ID   string
}

func (l Library) prefix() string {
	return "/" + string(l.Type) + "s/" + url.PathEscape(l.ID)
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
	apiKey   secret.Secret
	hc       *http.Client
	local    bool
	localKey secret.Secret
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

	root := defaultBaseURL
	if cfg.local {
		root = localBaseURL
	}
	root = cmp.Or(cfg.baseURL, root)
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
	key := secret.NewSecret(apiKey)
	if cfg.local {
		key = secret.NewSecret(cfg.localKey)
	}
	wrapped.Transport = &authTransport{base: next, host: u.Host, scheme: u.Scheme, key: key, writesOnly: cfg.local, userAgent: cfg.userAgent}

	return &Client{
		lib: lib, base: base, host: u.Host, scheme: u.Scheme, apiKey: secret.NewSecret(apiKey), hc: &wrapped,
		local: cfg.local, localKey: secret.NewSecret(cfg.localKey), serverIDSem: make(chan struct{}, 1), maxRetries: cfg.maxRetries, concurrency: cfg.concurrency, maxBody: maxBodyBytes, log: cfg.log, now: time.Now, sleep: retry.Sleep,
	}, nil
}
