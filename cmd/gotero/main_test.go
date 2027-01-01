package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aamoghS/gotero/v3/zotero"
)

func TestResolveLibrary(t *testing.T) {
	tests := []struct {
		name                     string
		user, group              string
		userSet, groupSet, local bool
		want                     zotero.Library
		wantErr                  bool
	}{
		{name: "user", user: "1", want: zotero.Library{Type: zotero.UserLibrary, ID: "1"}},
		{name: "group", group: "2", want: zotero.Library{Type: zotero.GroupLibrary, ID: "2"}},
		{name: "explicit group beats env user", user: "1", group: "2", groupSet: true, want: zotero.Library{Type: zotero.GroupLibrary, ID: "2"}},
		{name: "explicit user beats env group", user: "1", group: "2", userSet: true, want: zotero.Library{Type: zotero.UserLibrary, ID: "1"}},
		{name: "both explicit", user: "1", group: "2", userSet: true, groupSet: true, wantErr: true},
		{name: "both from env", user: "1", group: "2", wantErr: true},
		{name: "neither", wantErr: true},
		{name: "local needs no id", local: true, want: zotero.Library{Type: zotero.UserLibrary, ID: "0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveLibrary(tt.user, tt.group, tt.userSet, tt.groupSet, tt.local)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestUsageNeverPrintsTheAPIKey(t *testing.T) {
	t.Setenv("ZOTERO_API_KEY", "env-secret-key")
	var out, errb bytes.Buffer
	if code := run(t.Context(), []string{"-api-key", "flag-secret-key", "-h"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if s := errb.String() + out.String(); strings.Contains(s, "secret-key") || !strings.Contains(s, "-api-key") {
		t.Fatalf("help output:\n%s", s)
	}
	errb.Reset()
	if code := run(t.Context(), []string{"export", "-h"}, &out, &errb); code != 0 || strings.Contains(errb.String(), "secret-key") {
		t.Fatalf("export -h: exit %d\n%s", code, errb.String())
	}
}

func TestUsageErrors(t *testing.T) {
	tests := [][]string{
		nil,
		{"nope"},
		{"-user", "1", "export"},
		{"-user", "1", "upload"},
		{"-user", "1", "items", "-format", "xml"},
		{"-user", "1", "tags", "extra"},
		{"-user", "1", "-bogus", "tags"},
	}
	for _, args := range tests {
		var out, errb bytes.Buffer
		if code := run(t.Context(), args, &out, &errb); code != 2 {
			t.Errorf("run(%v) = %d, want 2; stderr: %s", args, code, errb.String())
		}
	}
}

func TestMissingLibraryIsReportedBeforeAnyRequest(t *testing.T) {
	t.Setenv("ZOTERO_USER_ID", "")
	t.Setenv("ZOTERO_GROUP_ID", "")
	var out, errb bytes.Buffer
	if code := run(t.Context(), []string{"tags"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "-user or -group") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

// localZotero serves a tiny library on the desktop local API port.
func localZotero(t *testing.T) *http.ServeMux {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:23119")
	if err != nil {
		t.Skipf("local API port is busy: %v", err)
	}
	mux := http.NewServeMux()
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: mux}}
	srv.Start()
	t.Cleanup(srv.Close)
	return mux
}

func jsonReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestCommandsAgainstTheLocalAPI(t *testing.T) {
	mux := localZotero(t)
	var itemQuery string
	mux.HandleFunc("GET /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) {
		col := func(key, name, parent string, n int) map[string]any {
			var p any = false
			if parent != "" {
				p = parent
			}
			return map[string]any{"key": key, "meta": map[string]any{"numItems": n}, "data": map[string]any{"key": key, "name": name, "parentCollection": p}}
		}
		jsonReply(w, []any{col("SUB00001", "Sub", "ROOT0001", 1), col("ROOT0001", "Papers", "", 2)})
	})
	mux.HandleFunc("GET /api/users/0/items", func(w http.ResponseWriter, r *http.Request) {
		itemQuery = r.URL.RawQuery
		if f := r.URL.Query().Get("format"); f == "bibtex" {
			fmt.Fprint(w, "@book{a}\n")
			return
		}
		jsonReply(w, []any{map[string]any{"key": "ABCD2345", "version": 3, "data": map[string]any{"key": "ABCD2345", "itemType": "book", "title": "Ocean", "publisher": "P"}}})
	})
	mux.HandleFunc("GET /api/users/0/tags", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, []any{map[string]any{"tag": "sea", "meta": map[string]any{"numItems": 4}}})
	})
	mux.HandleFunc("GET /api/users/0/collections/ROOT0001/items/top", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, []any{map[string]any{"key": "ATT00001", "data": map[string]any{
			"key": "ATT00001", "itemType": "attachment", "linkMode": "imported_file", "contentType": "application/pdf", "filename": "a.pdf",
		}}})
	})
	mux.HandleFunc("GET /api/users/0/collections/SUB00001/items/top", func(w http.ResponseWriter, r *http.Request) { jsonReply(w, []any{}) })
	mux.HandleFunc("GET /api/users/0/items/ATT00001/file", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "%PDF-fake") })

	run1 := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(context.Background(), append([]string{"-local"}, args...), &out, &errb)
		return code, out.String(), errb.String()
	}

	code, out, errs := run1("collections")
	if code != 0 || out != "Papers  ROOT0001  (2 items)\n  Sub  SUB00001  (1 items)\n" {
		t.Fatalf("collections: %d %q %q", code, out, errs)
	}

	code, out, errs = run1("items", "-q", "ocean", "-tag", "a", "-tag", "b", "-type", "book", "-limit", "5")
	if code != 0 || !strings.Contains(out, `"title": "Ocean"`) || !strings.Contains(out, `"publisher": "P"`) {
		t.Fatalf("items: %d %q %q", code, out, errs)
	}
	for _, want := range []string{"q=ocean", "tag=a", "tag=b", "itemType=book", "limit=5"} {
		if !strings.Contains(itemQuery, want) {
			t.Errorf("items query %q lacks %q", itemQuery, want)
		}
	}

	code, out, errs = run1("items", "-format", "bibtex", "-all")
	if code != 0 || out != "@book{a}\n" {
		t.Fatalf("items bibtex: %d %q %q", code, out, errs)
	}

	code, out, errs = run1("tags")
	if code != 0 || out != "sea\t4\n" {
		t.Fatalf("tags: %d %q %q", code, out, errs)
	}

	var tail, errb2 bytes.Buffer
	if code := run(context.Background(), []string{"tags", "-local"}, &tail, &errb2); code != 0 || tail.String() != "sea\t4\n" {
		t.Fatalf("global flag after the command: %d %q %q", code, tail.String(), errb2.String())
	}

	dir := t.TempDir()
	code, out, errs = run1("export", "-output-dir", dir, "-concurrency", "2", "Papers")
	if code != 0 || out != "downloaded 1, skipped 0, failed 0\n" {
		t.Fatalf("export: %d %q %q", code, out, errs)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "Papers", "a.pdf")); err != nil || string(b) != "%PDF-fake" {
		t.Fatalf("exported file: %q, %v", b, err)
	}

	if code, _, errs = run1("export", "-output-dir", dir, "Missing"); code != 1 || !strings.Contains(errs, "not found") {
		t.Fatalf("missing collection: %d %q", code, errs)
	}
	if code, _, errs = run1("upload", filepath.Join(dir, "Papers", "a.pdf")); code != 1 || !strings.Contains(errs, "read-only") || !strings.Contains(errs, "gotero authorize") {
		t.Fatalf("upload in local mode: %d %q", code, errs)
	}
}

func TestAuthorizePrintsTheLocalKey(t *testing.T) {
	t.Setenv("ZOTERO_LOCAL_KEY", "stale-key") // must not be sent to authorize
	mux := localZotero(t)
	mux.HandleFunc("GET /api/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Zotero-Server-ID", "SERVER01")
	})
	mux.HandleFunc("POST /api/local/authorize", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["appName"] != "notes" || r.Header.Get("Zotero-Server-ID") != "SERVER01" || r.Header.Get("Zotero-API-Key") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		jsonReply(w, map[string]any{"key": "LOCALKEY\u001b[31m", "remember": false})
	})
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"authorize", "-app", "notes"}, &out, &errb)
	if code != 0 {
		t.Fatalf("authorize: %d %q", code, errb.String())
	}
	if strings.ContainsRune(out.String(), 0x1b) || !strings.HasPrefix(out.String(), "LOCALKEY") {
		t.Fatalf("stdout %q, want the key with control characters escaped", out.String())
	}
	if !strings.Contains(errb.String(), "single-use") {
		t.Fatalf("stderr %q, want the single-use note", errb.String())
	}
}

func TestPrintTreeStopsOnCycles(t *testing.T) {
	a := &zotero.CollectionNode{}
	b := &zotero.CollectionNode{}
	a.Data.Name, b.Data.Name = "A", "B"
	a.Children = []*zotero.CollectionNode{b, a}
	b.Children = []*zotero.CollectionNode{a}

	var out bytes.Buffer
	printTree(&out, []*zotero.CollectionNode{a}, 0)
	if got := strings.Count(out.String(), "\n"); got != 2 {
		t.Fatalf("printed %d lines, want one per collection:\n%s", got, out.String())
	}
}

const evil = "\x1b]52;c;ZXZpbA==\x07\x1b[2J\u009b31m\x7f\xff"

// assertTerminalSafe fails if s holds a byte a terminal would act on: C0
// controls other than the newline and tab the CLI prints itself, DEL, C1
// controls (as U+0080-U+009F or the raw 0x9b byte).
func assertTerminalSafe(t *testing.T, what, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 0x20 && c != '\n' && c != '\t') || c == 0x7f || c == 0x9b {
			t.Errorf("%s holds raw byte 0x%02x: %q", what, c, s)
			return
		}
	}
	for _, r := range s {
		if r >= 0x80 && r <= 0x9f {
			t.Errorf("%s holds rune U+%04X: %q", what, r, s)
			return
		}
	}
}

func TestVisible(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain ünïcode", "plain ünïcode"},
		{"a\tb\nc\rd", `a\x09b\x0ac\x0dd`},
		{"\x1b]52;c;Zg==\x07", `\x1b]52;c;Zg==\x07`},
		{"\x7f\u0080\u009b\u009f", `\x7f\u0080\u009b\u009f`},
		{"bad\xff\xfe", `bad\xff\xfe`},
		{"\u00a0ok", "\u00a0ok"},
	}
	for _, tt := range tests {
		if got := visible(tt.in); got != tt.want {
			t.Errorf("visible(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestServerStringsNeverReachTheTerminalRaw(t *testing.T) {
	mux := localZotero(t)
	failCollections := false
	mux.HandleFunc("GET /api/users/0/collections", func(w http.ResponseWriter, r *http.Request) {
		if failCollections {
			http.Error(w, "denied "+evil, http.StatusBadRequest)
			return
		}
		jsonReply(w, []any{map[string]any{"key": "ROOT0001", "meta": map[string]any{"numItems": 1},
			"data": map[string]any{"key": "ROOT0001", "name": "Papers" + evil, "parentCollection": false}}})
	})
	mux.HandleFunc("GET /api/users/0/tags", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, []any{map[string]any{"tag": "tag" + evil, "meta": map[string]any{"numItems": 4}}})
	})
	mux.HandleFunc("GET /api/users/0/collections/ROOT0001/items/top", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, []any{map[string]any{"key": "ATT00001", "data": map[string]any{
			"key": "ATT00001", "itemType": "attachment", "linkMode": "imported_file", "contentType": "application/pdf", "filename": "a" + evil + ".pdf",
		}}})
	})
	mux.HandleFunc("GET /api/users/0/items/ATT00001/file", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no file "+evil, http.StatusBadRequest)
	})

	run1 := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(context.Background(), append([]string{"-local"}, args...), &out, &errb)
		return code, out.String(), errb.String()
	}

	code, out, errs := run1("collections")
	if code != 0 || !strings.Contains(out, `Papers\x1b]52;c;ZXZpbA==\x07`) {
		t.Fatalf("collections: %d %q %q", code, out, errs)
	}
	assertTerminalSafe(t, "collections stdout", out)
	assertTerminalSafe(t, "collections stderr", errs)

	code, out, errs = run1("tags")
	if code != 0 || !strings.Contains(out, `tag\x1b]52;c;`) {
		t.Fatalf("tags: %d %q %q", code, out, errs)
	}
	assertTerminalSafe(t, "tags stdout", out)
	assertTerminalSafe(t, "tags stderr", errs)

	code, out, errs = run1("export", "-output-dir", t.TempDir(), "Papers"+evil)
	if code != 1 || !strings.Contains(errs, `\x1b`) {
		t.Fatalf("export: %d %q %q", code, out, errs)
	}
	assertTerminalSafe(t, "export stdout", out)
	assertTerminalSafe(t, "export stderr", errs)

	failCollections = true
	code, out, errs = run1("collections")
	if code != 1 || !strings.Contains(errs, `denied \x1b]52`) {
		t.Fatalf("api error: %d %q %q", code, out, errs)
	}
	assertTerminalSafe(t, "api error stdout", out)
	assertTerminalSafe(t, "api error stderr", errs)
}

func TestTypedLocalKeyImpliesLocalButTheEnvironmentDoesNot(t *testing.T) {
	t.Setenv("ZOTERO_LOCAL_KEY", "from-env")
	g := newGlobals(io.Discard)
	if err := g.parse(g.flagSet("tags"), nil); err != nil || g.local {
		t.Fatalf("env key alone switched to local mode: %v %v", g.local, err)
	}
	g = newGlobals(io.Discard)
	if err := g.parse(g.flagSet("tags"), []string{"-local-key", "typed"}); err != nil || !g.local || g.localKey != "typed" {
		t.Fatalf("typed -local-key: local=%v key=%q err=%v", g.local, g.localKey, err)
	}
}
