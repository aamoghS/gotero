package gotero

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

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
	if got := c.apiKey.Reveal(); got != testKey {
		t.Fatalf("reveal() = %q", got)
	}
}
