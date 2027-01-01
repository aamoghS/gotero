package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aamoghS/gotero/v3/internal/papers"
)

// nowhere refuses connections, so that a test that forgets a fake fails.
const nowhere = "http://127.0.0.1:1"

// TestMain keeps every test away from the real config directory, browser,
// terminal and network.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gotero-test-config")
	if err != nil {
		panic(err)
	}
	userConfigDir = func() (string, error) { return dir, nil }
	openBrowser = func(string) error { return nil }
	stdin = strings.NewReader("")
	interactive = func() bool { return false }
	hideInput = func() (func(), bool) { return func() {}, false }
	zoteroWeb, zoteroAPI = nowhere, nowhere
	papers.ORCIDURL, papers.DOIURL = nowhere, nowhere
	oauthClientKey, oauthClientSecret = "", ""
	for _, name := range []string{"ZOTERO_USER_ID", "ZOTERO_GROUP_ID", "ZOTERO_API_KEY", "ZOTERO_LOCAL_KEY", "ZOTERO_OAUTH_CLIENT_KEY", "ZOTERO_OAUTH_CLIENT_SECRET"} {
		os.Unsetenv(name)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// set replaces *v for the length of the test.
func set[T any](t *testing.T, v *T, value T) {
	t.Helper()
	old := *v
	*v = value
	t.Cleanup(func() { *v = old })
}

// useConfig gives the test its own config directory and returns the file path.
func useConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	set(t, &userConfigDir, func() (string, error) { return dir, nil })
	return filepath.Join(dir, "gotero", "config.json")
}

func writeConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// readConfig returns the saved settings, empty when there is no file.
func readConfig(t *testing.T, path string) settings {
	t.Helper()
	var s settings
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return s
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("%v in %s", err, b)
	}
	return s
}

// terminal makes the test an interactive session typing input.
func terminal(t *testing.T, input string) {
	t.Helper()
	set(t, &interactive, func() bool { return true })
	set[io.Reader](t, &stdin, strings.NewReader(input))
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(t.Context(), args, &out, &errb)
	return code, out.String(), errb.String()
}

type seen struct {
	method, path, query, key string
	body                     []byte
}

// fakeZoteroWeb stands in for api.zotero.org and, under /api, for Zotero
// desktop.
type fakeZoteroWeb struct {
	url          string
	keys         map[string]string // API key to user ID
	displayName  string
	publications []any
	top          []any // the library's top-level items
	remember     bool
	authorizing  func() // run while the user answers Zotero's dialog
	deleteStatus int
	writeStatus  int
	readStatus   int // non-zero answers every item listing with this status

	accessAsked atomic.Int32 // requests for an OAuth access token
	anonymous   bool         // the access answer names no user

	mu      sync.Mutex
	reqs    []seen
	written []map[string]any
}

const savedKey = "SavedKey0123456789abcdef"

func serveZotero(t *testing.T) *fakeZoteroWeb {
	t.Helper()
	z := &fakeZoteroWeb{keys: map[string]string{savedKey: "42"}, displayName: "Jane Q. Doe", remember: true}
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	z.url = srv.URL
	set(t, &zoteroWeb, srv.URL)
	set(t, &zoteroAPI, srv.URL)
	set(t, &zoteroLocal, srv.URL+"/api")
	return z
}

func (z *fakeZoteroWeb) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	z.mu.Lock()
	defer z.mu.Unlock()
	z.reqs = append(z.reqs, seen{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Zotero-API-Key"), body})
	path, local := strings.CutPrefix(r.URL.Path, "/api")
	if local {
		w.Header().Set("Zotero-Server-ID", "SERVER01")
	}
	list := func(items []any) {
		w.Header().Set("Total-Results", strconv.Itoa(len(items)))
		jsonReply(w, append([]any{}, items...))
	}
	switch {
	case path == "/keys/current":
		id, ok := z.keys[r.Header.Get("Zotero-API-Key")]
		switch {
		case r.Method == http.MethodDelete && z.deleteStatus != 0:
			w.WriteHeader(z.deleteStatus)
		case !ok:
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodDelete:
			delete(z.keys, r.Header.Get("Zotero-API-Key"))
			w.WriteHeader(http.StatusNoContent)
		default:
			n, _ := strconv.Atoi(id)
			jsonReply(w, map[string]any{"key": r.Header.Get("Zotero-API-Key"), "userID": n, "username": "jane", "displayName": z.displayName,
				"access": map[string]any{"user": map[string]any{"library": true, "write": true}}})
		}
	case path == "/" && local:
	case path == "/local/authorize":
		if z.authorizing != nil {
			z.authorizing()
		}
		jsonReply(w, map[string]any{"key": "LocalKey987654321", "remember": z.remember})
	case strings.HasSuffix(path, "/publications/items"):
		list(z.publications)
	case r.Method == http.MethodGet && z.readStatus != 0:
		w.WriteHeader(z.readStatus)
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/items/top"):
		list(z.top)
	case r.Method == http.MethodGet && (strings.HasSuffix(path, "/tags") || strings.HasSuffix(path, "/items/trash")):
		list(nil)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/items"):
		if z.writeStatus != 0 {
			w.WriteHeader(z.writeStatus)
			return
		}
		var objs []map[string]any
		_ = json.Unmarshal(body, &objs)
		success := map[string]string{}
		for i, o := range objs {
			z.written = append(z.written, o)
			success[strconv.Itoa(i)] = fmt.Sprintf("NEWKEY%02d", len(z.written))
		}
		jsonReply(w, map[string]any{"success": success})
	default:
		http.NotFound(w, r)
	}
}

func (z *fakeZoteroWeb) requests() []seen {
	z.mu.Lock()
	defer z.mu.Unlock()
	return slices.Clone(z.reqs)
}

func (z *fakeZoteroWeb) writtenTitles() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	var out []string
	for _, o := range z.written {
		out = append(out, fmt.Sprint(o["title"]))
	}
	return out
}

const testORCID = "0000-0002-1825-0097"

// fakeSources stands in for ORCID and doi.org. The ORCID record of testORCID
// lists the papers, and a name search finds that record.
type fakeSources struct {
	papers []string // titles
	down   bool
	during func() // runs while the record is being fetched

	mu   sync.Mutex
	reqs []string
}

func serveSources(t *testing.T, titles ...string) *fakeSources {
	t.Helper()
	s := &fakeSources{papers: titles}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	set(t, &papers.ORCIDURL, srv.URL)
	set(t, &papers.DOIURL, srv.URL)
	set(t, &papers.Sleep, func(context.Context, time.Duration) error { return nil })
	return s
}

func (s *fakeSources) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, r.URL.Path+"?"+r.URL.Query().Get("q"))
	switch {
	case s.down:
		w.WriteHeader(http.StatusInternalServerError)
	case r.URL.Path == "/v3.0/expanded-search/":
		jsonReply(w, map[string]any{"expanded-result": []any{map[string]any{"orcid-id": testORCID, "given-names": "Jane",
			"family-names": "Doe", "institution-name": []string{"Sea University", evil}}}})
	case r.URL.Path == "/v3.0/"+testORCID+"/works":
		if s.during != nil {
			s.during()
		}
		var groups []any
		for _, title := range s.papers {
			groups = append(groups, map[string]any{"work-summary": []any{map[string]any{"type": "report",
				"title": map[string]any{"title": map[string]any{"value": title}}}}})
		}
		jsonReply(w, map[string]any{"group": groups})
	default:
		http.NotFound(w, r)
	}
}

func (s *fakeSources) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.reqs)
}
