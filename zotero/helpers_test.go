package gotero

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

const testKey = "test-secret-key-0123456789"

type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	slept []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slept = append(f.slept, d)
	f.now = f.now.Add(d)
	return nil
}

func (f *fakeClock) Slept() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.slept...)
}

// testEnv is a client wired to an httptest server and a fake clock.
type testEnv struct {
	*Client
	srv   *httptest.Server
	clock *fakeClock
	logs  *bytes.Buffer
}

func newEnv(t *testing.T, h http.Handler, opts ...Option) *testEnv {
	t.Helper()
	return newEnvFor(t, Library{Type: GroupLibrary, ID: "1"}, h, opts...)
}

func newEnvFor(t *testing.T, lib Library, h http.Handler, opts ...Option) *testEnv {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	all := append([]Option{WithBaseURL(srv.URL), WithLogger(logger)}, opts...)
	c, err := New(lib, testKey, all...)
	if err != nil {
		t.Fatal(err)
	}
	clock := newFakeClock()
	c.now, c.sleep = clock.Now, clock.Sleep
	return &testEnv{Client: c, srv: srv, clock: clock, logs: logs}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

// recorder wraps a handler and remembers every request it saw.
type recorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (rc *recorder) wrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rc.mu.Lock()
		rc.reqs = append(rc.reqs, recordedRequest{r.Method, r.URL.Path, r.URL.Query(), r.Header.Clone(), body})
		rc.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		h(w, r)
	}
}

func (rc *recorder) all() []recordedRequest {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return slices.Clone(rc.reqs)
}

func (rc *recorder) count() int { return len(rc.all()) }

// bodyArray decodes a recorded JSON array body into raw elements.
func bodyArray(t *testing.T, r recordedRequest) []map[string]any {
	t.Helper()
	var out []map[string]any
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("request body is not a JSON array of objects: %s", r.Body)
	}
	return out
}

// sum returns the hex md5 of s, the checksum Zotero reports for a file.
func sum(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func newItems(n int) []ItemData {
	items := make([]ItemData, n)
	for i := range items {
		items[i] = ItemData{ItemType: "book", Title: "Book " + strconv.Itoa(i)}
	}
	return items
}

func okWrite(w http.ResponseWriter, n int, version int) {
	resp := map[string]any{"successful": map[string]any{}, "success": map[string]string{}, "unchanged": map[string]string{}, "failed": map[string]any{}}
	for i := range n {
		resp["success"].(map[string]string)[strconv.Itoa(i)] = "KEY" + strconv.Itoa(i)
	}
	w.Header().Set("Last-Modified-Version", strconv.Itoa(version))
	writeJSON(w, 200, resp)
}

func readItem(t *testing.T, key string, version int, collections []string, tags ...string) Item {
	t.Helper()
	data := map[string]any{"key": key, "version": version, "itemType": "book", "collections": collections}
	var tagList []map[string]any
	for _, tg := range tags {
		tagList = append(tagList, map[string]any{"tag": tg})
	}
	data["tags"] = tagList
	b, _ := json.Marshal(map[string]any{"key": key, "version": version, "data": data})
	var it Item
	if err := json.Unmarshal(b, &it); err != nil {
		t.Fatal(err)
	}
	return it
}
