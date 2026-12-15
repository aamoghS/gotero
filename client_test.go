package gotero

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatusMapsToSentinel(t *testing.T) {
	sentinels := []error{
		ErrBadRequest, ErrForbidden, ErrNotFound, ErrConflict, ErrPreconditionFailed,
		ErrRequestTooLarge, ErrPreconditionRequired, ErrTooManyRequests, ErrServiceUnavailable,
	}
	tests := []struct {
		status int
		want   error
	}{
		{400, ErrBadRequest}, {403, ErrForbidden}, {404, ErrNotFound}, {409, ErrConflict},
		{412, ErrPreconditionFailed}, {413, ErrRequestTooLarge}, {428, ErrPreconditionRequired},
		{429, ErrTooManyRequests}, {503, ErrServiceUnavailable}, {500, nil},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "nope", tt.status)
			}), WithMaxRetries(0))
			_, err := env.getJSON(t.Context(), env.path("items"), nil, nil)

			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error %v is not an *APIError", err)
			}
			if apiErr.StatusCode != tt.status || apiErr.Method != "GET" || !strings.HasSuffix(apiErr.URL, "/groups/1/items") || apiErr.Body != "nope" {
				t.Fatalf("unexpected APIError %+v", apiErr)
			}
			for _, s := range sentinels {
				if got, want := errors.Is(err, s), s == tt.want; got != want {
					t.Errorf("errors.Is(err, %v) = %v, want %v", s, got, want)
				}
			}
		})
	}
}

func TestRetryAfterIsHonored(t *testing.T) {
	now := newFakeClock().Now()
	tests := []struct {
		name   string
		header string
		want   time.Duration
	}{
		{"seconds", "2", 2 * time.Second},
		{"http date", now.Add(7 * time.Second).UTC().Format(http.TimeFormat), 7 * time.Second},
		{"missing falls back to exponential", "", time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					if tt.header != "" {
						w.Header().Set("Retry-After", tt.header)
					}
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				writeJSON(w, 200, map[string]int{"ok": 1})
			}))
			var out map[string]int
			if _, err := env.getJSON(t.Context(), env.path("items"), nil, &out); err != nil {
				t.Fatal(err)
			}
			if out["ok"] != 1 || calls.Load() != 2 {
				t.Fatalf("out=%v calls=%d", out, calls.Load())
			}
			if got := env.clock.Slept(); len(got) != 1 || got[0] != tt.want {
				t.Fatalf("slept %v, want [%v]", got, tt.want)
			}
		})
	}
}

func TestRetriesAreBounded(t *testing.T) {
	var calls atomic.Int32
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
	}), WithMaxRetries(2))
	_, err := env.getJSON(t.Context(), env.path("items"), nil, nil)
	if !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("err = %v, want ErrServiceUnavailable", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("server saw %d requests, want 3 (1 + 2 retries)", calls.Load())
	}
}

func TestBackoffHeaderDelaysEveryLaterRequest(t *testing.T) {
	var (
		mu       sync.Mutex
		arrivals []time.Time
		env      *testEnv
	)
	env = newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		arrivals = append(arrivals, env.clock.Now())
		first := len(arrivals) == 1
		mu.Unlock()
		if first {
			w.Header().Set("Backoff", "5")
		}
		writeJSON(w, 200, map[string]int{})
	}))
	start := env.clock.Now()
	if _, err := env.getJSON(t.Context(), env.path("items"), nil, nil); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := env.getJSON(t.Context(), env.path("items"), nil, nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(arrivals) != 9 {
		t.Fatalf("server saw %d requests, want 9", len(arrivals))
	}
	for i, at := range arrivals[1:] {
		if at.Sub(start) < 5*time.Second {
			t.Errorf("request %d reached the server %v after the Backoff response, want >= 5s", i+2, at.Sub(start))
		}
	}
}

func TestAPIKeyOnlyGoesToAPIHost(t *testing.T) {
	var elsewhereKey, elsewhereVersion atomic.Value
	elsewhereKey.Store("")
	elsewhereVersion.Store("")
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhereKey.Store(r.Header.Get("Zotero-API-Key"))
		elsewhereVersion.Store(r.Header.Get("Zotero-API-Version"))
		_, _ = w.Write([]byte("blob"))
	}))
	defer elsewhere.Close()

	var apiKey, apiVersion string
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiKey, apiVersion = r.Header.Get("Zotero-API-Key"), r.Header.Get("Zotero-API-Version")
		http.Redirect(w, r, elsewhere.URL+"/blob", http.StatusFound)
	}))

	resp, err := env.do(t.Context(), request{method: "GET", path: "/start"})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := resp.readBody()
	if string(body) != "blob" {
		t.Fatalf("redirect was not followed, body %q", body)
	}
	if apiKey != testKey || apiVersion != "3" {
		t.Fatalf("API host got key %q version %q", apiKey, apiVersion)
	}
	if got := elsewhereKey.Load(); got != "" {
		t.Fatalf("redirect host received the API key %q", got)
	}
	if got := elsewhereVersion.Load(); got != "" {
		t.Fatalf("redirect host received the API version header %q", got)
	}
}

func TestKeyNeverAppearsInLogsOrErrors(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied", http.StatusForbidden)
	}), WithMaxRetries(0))
	_, err := env.getJSON(t.Context(), env.path("items"), nil, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), testKey) || strings.Contains(env.logs.String(), testKey) {
		t.Fatal("API key leaked into an error or a log line")
	}
	if env.logs.Len() == 0 {
		t.Fatal("expected debug logs to be written")
	}
}

type countingTransport struct {
	base  http.RoundTripper
	calls atomic.Int32
}

func (c *countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return c.base.RoundTrip(r)
}

func TestInjectedHTTPClientIsUsed(t *testing.T) {
	ct := &countingTransport{base: http.DefaultTransport}
	var sawKey string
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey = r.Header.Get("Zotero-API-Key")
		writeJSON(w, 200, map[string]int{})
	}), WithHTTPClient(&http.Client{Transport: ct}))
	if _, err := env.getJSON(t.Context(), env.path("items"), nil, nil); err != nil {
		t.Fatal(err)
	}
	if ct.calls.Load() != 1 {
		t.Fatalf("injected transport used %d times, want 1", ct.calls.Load())
	}
	if sawKey != testKey {
		t.Fatal("auth was not applied on top of the injected client")
	}
}

func TestNewValidatesLibraryAndBaseURL(t *testing.T) {
	tests := []struct {
		name string
		lib  Library
		opts []Option
	}{
		{"unknown type", Library{Type: "team", ID: "1"}, nil},
		{"empty id", Library{Type: UserLibrary}, nil},
		{"bad base url", Library{Type: UserLibrary, ID: "1"}, []Option{WithBaseURL("ftp://x")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.lib, "k", tt.opts...); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestLocalModeUsesUserZeroWithoutKey(t *testing.T) {
	var path, key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key = r.URL.Path, r.Header.Get("Zotero-API-Key")
		writeJSON(w, 200, []int{})
	}))
	defer srv.Close()
	c, err := New(Library{Type: UserLibrary, ID: "12345"}, testKey, WithLocal(), WithBaseURL(srv.URL+"/api"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.getJSON(t.Context(), c.path("items"), nil, nil); err != nil {
		t.Fatal(err)
	}
	if path != "/api/users/0/items" {
		t.Fatalf("path %q, want /api/users/0/items", path)
	}
	if key != "" {
		t.Fatal("local mode must not send an API key")
	}
}

func TestLocalModeTargetsTheIPv4LoopbackLiteral(t *testing.T) {
	c, err := New(Library{Type: UserLibrary, ID: "1"}, "", WithLocal())
	if err != nil {
		t.Fatal(err)
	}
	if c.base != "http://127.0.0.1:23119/api" {
		t.Fatalf("local base URL %q; localhost can resolve to ::1 first, where another process may listen", c.base)
	}
}

func TestKeyInfoNeverLeaksAnotherKeyInErrors(t *testing.T) {
	const other = "OTHER-SECRET-KEY-abcdef"

	dead := newEnv(t, http.NotFoundHandler(), WithMaxRetries(0))
	dead.srv.Close()
	_, err := dead.KeyInfo(t.Context(), other)
	if err == nil {
		t.Fatal("want a transport error")
	}
	if strings.Contains(err.Error(), other) {
		t.Fatalf("transport error leaks the key: %v", err)
	}

	garbled := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not json</html>"))
	}))
	_, err = garbled.KeyInfo(t.Context(), other)
	if err == nil {
		t.Fatal("want a decode error")
	}
	if strings.Contains(err.Error(), other) || strings.Contains(garbled.logs.String(), other) {
		t.Fatalf("decode error or log leaks the key: %v", err)
	}
}

func TestAPIKeyIsHiddenFromFormattingAndLogging(t *testing.T) {
	c, err := New(Library{Type: UserLibrary, ID: "1"}, testKey)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("client", "key", c.apiKey, "client", c)

	outputs := []string{buf.String(), fmt.Sprint(c.apiKey), fmt.Sprintf("%s|%q|%x|%#v", c.apiKey, c.apiKey, c.apiKey, c.apiKey)}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		outputs = append(outputs, fmt.Sprintf(verb, c), fmt.Sprintf(verb, c.hc.Transport))
	}
	for _, s := range outputs {
		if strings.Contains(s, testKey) {
			t.Fatalf("API key printed: %s", s)
		}
	}
	if got := c.apiKey.reveal(); got != testKey {
		t.Fatalf("reveal() = %q", got)
	}
}

func TestRetryAfterIsClampedAndRejectsNonsense(t *testing.T) {
	farFuture := newFakeClock().Now().AddDate(10, 0, 0).UTC().Format(http.TimeFormat)
	tests := []struct {
		header string
		want   time.Duration
	}{
		{"1e12", time.Hour},
		{"3153600000", time.Hour},
		{farFuture, time.Hour},
		{"Inf", time.Second},
		{"NaN", time.Second},
		{"-5", time.Second},
		{"1e999", time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			var calls atomic.Int32
			env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", tt.header)
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				writeJSON(w, 200, map[string]int{})
			}))
			if _, err := env.getJSON(t.Context(), env.path("items"), nil, nil); err != nil {
				t.Fatal(err)
			}
			if got := env.clock.Slept(); len(got) != 1 || got[0] != tt.want {
				t.Fatalf("slept %v, want [%v]", got, tt.want)
			}
		})
	}
}

func TestBackoffHeaderIsClampedAndRejectsNonsense(t *testing.T) {
	tests := []struct {
		header string
		want   []time.Duration
	}{
		{"1e12", []time.Duration{time.Hour}},
		{"7200", []time.Duration{time.Hour}},
		{"2", []time.Duration{2 * time.Second}},
		{"Inf", nil},
		{"NaN", nil},
		{"-4", nil},
		{"0", nil},
	}
	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Backoff", tt.header)
				writeJSON(w, 200, map[string]int{})
			}))
			for range 2 {
				if _, err := env.getJSON(t.Context(), env.path("items"), nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if got := env.clock.Slept(); !slices.Equal(got, tt.want) {
				t.Fatalf("slept %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOversizedJSONBodiesAreRefused(t *testing.T) {
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`["` + strings.Repeat("x", 200) + `"]`))
	}))
	env.maxBody = 100

	var out []string
	if _, err := env.getJSON(t.Context(), env.path("items"), nil, &out); err == nil || !strings.Contains(err.Error(), "larger than 100 bytes") {
		t.Fatalf("getJSON err = %v, want a size error", err)
	}
	if _, err := newList[string](env.Client, env.path("items"), nil).Page(t.Context()); err == nil || !strings.Contains(err.Error(), "larger than 100 bytes") {
		t.Fatalf("Page err = %v, want a size error", err)
	}

	env.maxBody = 1000
	if _, err := env.getJSON(t.Context(), env.path("items"), nil, &out); err != nil || len(out) != 1 {
		t.Fatalf("a body under the limit failed: %v %v", out, err)
	}
}
