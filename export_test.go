package gotero

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func attJSON(key, parent, filename, linkMode, content string) map[string]any {
	data := map[string]any{
		"key": key, "version": 1, "itemType": "attachment", "linkMode": linkMode,
		"contentType": "application/pdf", "filename": filename, "md5": sum(content), "title": filename,
	}
	if parent != "" {
		data["parentItem"] = parent
	}
	return map[string]any{"key": key, "version": 1, "data": data}
}

func parentJSON(key string, children int) map[string]any {
	return map[string]any{
		"key": key, "version": 1, "meta": map[string]any{"numChildren": children},
		"data": map[string]any{"key": key, "version": 1, "itemType": "journalArticle", "title": "Paper " + key},
	}
}

func noteJSON(key, parent string) map[string]any {
	return map[string]any{"key": key, "version": 1, "data": map[string]any{"key": key, "itemType": "note", "parentItem": parent, "note": "<p>x</p>"}}
}

// fakeLibrary is a small Zotero group library plus a separate storage host
// that stands in for S3. Attachment files redirect from the API to storage.
type fakeLibrary struct {
	t        *testing.T
	storage  *httptest.Server
	mux      *http.ServeMux
	contents map[string]string // attachment key to file content
	itemJSON map[string]map[string]any

	mu          sync.Mutex
	fileHits    map[string]int
	storageKeys []string // API keys the storage host received
	abortFor    map[string]bool
	inflight    atomic.Int32
	maxInflight atomic.Int32
	gate        bool
	onStorage   func()
}

func newFakeLibrary(t *testing.T) *fakeLibrary {
	f := &fakeLibrary{t: t, mux: http.NewServeMux(), contents: map[string]string{}, itemJSON: map[string]map[string]any{}, fileHits: map[string]int{}, abortFor: map[string]bool{}}
	f.storage = httptest.NewServer(http.HandlerFunc(f.serveStorage))
	t.Cleanup(f.storage.Close)

	f.mux.HandleFunc("GET /groups/1/items/{key}", func(w http.ResponseWriter, r *http.Request) {
		j, ok := f.itemJSON[r.PathValue("key")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, 200, j)
	})
	f.mux.HandleFunc("GET /groups/1/items/{key}/file", func(w http.ResponseWriter, r *http.Request) {
		key := r.PathValue("key")
		f.mu.Lock()
		f.fileHits[key]++
		f.mu.Unlock()
		if _, ok := f.contents[key]; !ok {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, f.storage.URL+"/blob/"+key, http.StatusFound)
	})
	return f
}

func (f *fakeLibrary) serveStorage(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.storageKeys = append(f.storageKeys, r.Header.Get("Zotero-API-Key"))
	f.mu.Unlock()

	if f.onStorage != nil {
		f.onStorage()
	}
	key := strings.TrimPrefix(r.URL.Path, "/blob/")
	if f.gate {
		n := f.inflight.Add(1)
		defer f.inflight.Add(-1)
		for {
			if m := f.maxInflight.Load(); n <= m || f.maxInflight.CompareAndSwap(m, n) {
				break
			}
		}
		for deadline := time.Now().Add(time.Second); f.inflight.Load() < 2 && time.Now().Before(deadline); {
			time.Sleep(5 * time.Millisecond)
		}
	}
	body := f.contents[key]
	if f.abortFor[key] {
		w.Header().Set("Content-Length", fmt.Sprint(len(body)+1000))
		_, _ = w.Write([]byte(body[:3]))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	_, _ = w.Write([]byte(body))
}

func (f *fakeLibrary) addAttachment(key, parent, filename, linkMode, content string) map[string]any {
	f.contents[key] = content
	f.itemJSON[key] = attJSON(key, parent, filename, linkMode, content)
	return attJSON(key, parent, filename, linkMode, content)
}

func (f *fakeLibrary) serveList(path string, items ...any) {
	f.mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Total-Results", fmt.Sprint(len(items)))
		writeJSON(w, 200, items)
	})
}

func (f *fakeLibrary) hits(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fileHits[key]
}

func (f *fakeLibrary) storageSawKey() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.storageKeys, func(k string) bool { return k != "" })
}

// standardLibrary builds:
//
//	Papers          PARENT01(alpha.pdf, note), ATT00002(../../evil.pdf), ATT00005(alpha.pdf, other content)
//	  Sub A         PARENT02(linked.pdf as linked_file, alpha.pdf as imported_url)
//	    Deep        ATT00006(deep.pdf)
//	  Sub/B         (empty)
//	Other           ATT00007(other.pdf)
func standardLibrary(t *testing.T) *fakeLibrary {
	f := newFakeLibrary(t)
	f.serveList("/groups/1/collections",
		collectionJSON("ROOT0001", "Papers", ""),
		collectionJSON("SUBA0001", "Sub A", "ROOT0001"),
		collectionJSON("DEEP0001", "Deep", "SUBA0001"),
		collectionJSON("SUBB0001", "Sub/B", "ROOT0001"),
		collectionJSON("OTHR0001", "Other", ""),
	)
	f.serveList("/groups/1/collections/ROOT0001/items/top",
		parentJSON("PARENT01", 2),
		f.addAttachment("ATT00002", "", "../../evil.pdf", "imported_file", "evil content"),
		f.addAttachment("ATT00005", "", "alpha.pdf", "imported_file", "alpha two"),
	)
	f.serveList("/groups/1/items/PARENT01/children",
		f.addAttachment("ATT00001", "PARENT01", "alpha.pdf", "imported_file", "alpha one"),
		noteJSON("NOTE0001", "PARENT01"),
	)
	f.serveList("/groups/1/collections/SUBA0001/items/top", parentJSON("PARENT02", 2))
	f.serveList("/groups/1/items/PARENT02/children",
		f.linkedAttachment("ATT00003", "PARENT02", "linked.pdf"),
		f.addAttachment("ATT00004", "PARENT02", "alpha.pdf", "imported_url", "alpha sub"),
	)
	f.serveList("/groups/1/collections/DEEP0001/items/top", f.addAttachment("ATT00006", "", "deep.pdf", "imported_file", "deep content"))
	f.serveList("/groups/1/collections/SUBB0001/items/top")
	f.serveList("/groups/1/collections/OTHR0001/items/top", f.addAttachment("ATT00007", "", "other.pdf", "imported_file", "other content"))
	return f
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

func readFile(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExportCollectionEndToEnd(t *testing.T) {
	lib := standardLibrary(t)
	env := newEnv(t, lib.mux)
	base := t.TempDir()
	out := filepath.Join(base, "out")

	rep, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{Concurrency: 4})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Downloaded != 5 || rep.Skipped != 1 || rep.Failed != 0 || len(rep.Files) != 5 {
		t.Fatalf("report %+v, want 5 downloaded, 1 skipped, 0 failed", rep)
	}

	root := filepath.Join(out, "Papers")
	if got := listNames(t, root); !slices.Equal(got, []string{"Sub A", "Sub_B", "alpha (2).pdf", "alpha.pdf", "evil.pdf"}) {
		t.Fatalf("root folder %v", got)
	}
	if readFile(t, root, "evil.pdf") != "evil content" {
		t.Fatal("evil.pdf has the wrong content")
	}
	rootAlphas := []string{readFile(t, root, "alpha.pdf"), readFile(t, root, "alpha (2).pdf")}
	slices.Sort(rootAlphas)
	if !slices.Equal(rootAlphas, []string{"alpha one", "alpha two"}) {
		t.Fatalf("colliding names lost a file: %v", rootAlphas)
	}
	if got := listNames(t, filepath.Join(root, "Sub A")); !slices.Equal(got, []string{"Deep", "alpha.pdf"}) {
		t.Fatalf("Sub A folder %v", got)
	}
	if readFile(t, root, "Sub A", "alpha.pdf") != "alpha sub" || readFile(t, root, "Sub A", "Deep", "deep.pdf") != "deep content" {
		t.Fatal("nested files have the wrong content")
	}
	if got := listNames(t, filepath.Join(root, "Sub_B")); len(got) != 0 {
		t.Fatalf("empty collection folder should exist and be empty, got %v", got)
	}

	if got := listNames(t, base); !slices.Equal(got, []string{"out"}) {
		t.Fatalf("export wrote outside the output directory: %v", got)
	}
	if lib.hits("ATT00003") != 0 {
		t.Fatal("a linked_file attachment has no stored file; its /file URL must not be requested")
	}
	if lib.hits("ATT00007") != 0 {
		t.Fatal("an unrelated collection was exported")
	}
	if lib.storageSawKey() {
		t.Fatal("the storage host received the Zotero API key")
	}
}

func TestExportCollectionIsRepeatable(t *testing.T) {
	lib := standardLibrary(t)
	env := newEnv(t, lib.mux)
	out := t.TempDir()

	if _, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	before := lib.hits("ATT00001") + lib.hits("ATT00005")
	rep, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Downloaded != 0 || rep.Skipped != 6 || rep.Failed != 0 {
		t.Fatalf("second run %+v, want everything skipped", rep)
	}
	if after := lib.hits("ATT00001") + lib.hits("ATT00005"); after != before {
		t.Fatal("unchanged files were downloaded again")
	}
	if got := listNames(t, filepath.Join(out, "Papers")); !slices.Equal(got, []string{"Sub A", "Sub_B", "alpha (2).pdf", "alpha.pdf", "evil.pdf"}) {
		t.Fatalf("second run changed the folder: %v", got)
	}
}

func TestExportCollectionUnknownName(t *testing.T) {
	env := newEnv(t, standardLibrary(t).mux)
	_, err := env.ExportCollection(t.Context(), "Nope", t.TempDir(), ExportOptions{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestExportReportsFailedDownloadsWithoutLeavingPartialFiles(t *testing.T) {
	lib := standardLibrary(t)
	lib.abortFor["ATT00002"] = true
	env := newEnv(t, lib.mux, WithMaxRetries(0))
	out := t.TempDir()

	rep, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{Concurrency: 2})
	if err != nil {
		t.Fatalf("a failed file must not abort the export: %v", err)
	}
	if rep.Failed != 1 || rep.Downloaded != 4 || len(rep.Errors) != 1 || rep.Errors[0].ItemKey != "ATT00002" {
		t.Fatalf("report %+v", rep)
	}
	if rep.Errors[0].Err == nil || !strings.Contains(rep.Errors[0].Error(), "ATT00002") {
		t.Fatalf("error entry %+v", rep.Errors[0])
	}
	for _, name := range listNames(t, filepath.Join(out, "Papers")) {
		if name == "evil.pdf" || strings.HasSuffix(name, ".part") {
			t.Fatalf("failed download left %q behind", name)
		}
	}
}

func TestExportConcurrencyIsBoundedButParallel(t *testing.T) {
	lib := standardLibrary(t)
	lib.gate = true
	env := newEnv(t, lib.mux)

	start := time.Now()
	rep, err := env.ExportCollection(t.Context(), "Papers", t.TempDir(), ExportOptions{Concurrency: 2})
	if err != nil || rep.Downloaded != 5 {
		t.Fatalf("report %+v, err %v", rep, err)
	}
	if got := lib.maxInflight.Load(); got != 2 {
		t.Fatalf("peak concurrent downloads %d, want exactly 2 (parallel, but bounded by Concurrency)", got)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatal("downloads did not overlap")
	}
}

func TestExportStopsWhenContextIsCancelled(t *testing.T) {
	lib := standardLibrary(t)
	ctx, cancel := context.WithCancel(t.Context())
	var once sync.Once
	lib.onStorage = func() { once.Do(cancel) }
	env := newEnv(t, lib.mux)
	out := t.TempDir()

	_, err := env.ExportCollection(ctx, "Papers", out, ExportOptions{Concurrency: 2})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if strings.HasSuffix(p, ".part") {
			t.Errorf("cancelled export left %s", p)
		}
		return nil
	})
}

type recordingTransport struct {
	base  http.RoundTripper
	mu    sync.Mutex
	paths []string
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	r.paths = append(r.paths, req.URL.Path)
	r.mu.Unlock()
	return r.base.RoundTrip(req)
}

func TestDownloadsUseTheInjectedHTTPClient(t *testing.T) {
	lib := standardLibrary(t)
	rt := &recordingTransport{base: http.DefaultTransport}
	env := newEnv(t, lib.mux, WithHTTPClient(&http.Client{Transport: rt}))

	if _, err := env.Dump(t.Context(), "ATT00001", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if !slices.Contains(rt.paths, "/blob/ATT00001") {
		t.Fatalf("storage download bypassed the injected client; saw %v", rt.paths)
	}
}

func TestDumpSanitizesNameAndIsIdempotent(t *testing.T) {
	lib := standardLibrary(t)
	env := newEnv(t, lib.mux)
	base := t.TempDir()
	dir := filepath.Join(base, "dump")

	p, err := env.Dump(t.Context(), "ATT00002", dir)
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(dir, "evil.pdf") || readFile(t, p) != "evil content" {
		t.Fatalf("Dump wrote %q", p)
	}
	again, err := env.Dump(t.Context(), "ATT00002", dir)
	if err != nil || again != p || lib.hits("ATT00002") != 1 {
		t.Fatalf("second Dump = %q, %v with %d downloads, want the same path and no new download", again, err, lib.hits("ATT00002"))
	}
	if got := listNames(t, base); !slices.Equal(got, []string{"dump"}) {
		t.Fatalf("Dump wrote outside dir: %v", got)
	}
}

func TestDumpRefusesAttachmentsWithoutStoredFile(t *testing.T) {
	lib := standardLibrary(t)
	env := newEnv(t, lib.mux)
	if _, err := env.Dump(t.Context(), "ATT00003", t.TempDir()); !errors.Is(err, ErrNoStoredFile) {
		t.Fatalf("err = %v, want ErrNoStoredFile", err)
	}
	if lib.hits("ATT00003") != 0 {
		t.Fatal("Dump requested a file that does not exist")
	}
}

func TestDumpLeavesNothingWhenTheBodyFailsMidway(t *testing.T) {
	lib := standardLibrary(t)
	lib.abortFor["ATT00002"] = true
	lib.itemJSON["ATT00002"] = attJSON("ATT00002", "", "big.pdf", "imported_file", "evil content")
	env := newEnv(t, lib.mux, WithMaxRetries(0))
	dir := t.TempDir()

	if _, err := env.Dump(t.Context(), "ATT00002", dir); err == nil {
		t.Fatal("want an error for a truncated download")
	}
	if got := listNames(t, dir); len(got) != 0 {
		t.Fatalf("failed download left files behind: %v", got)
	}
	lib.abortFor["ATT00002"] = false
	if p, err := env.Dump(t.Context(), "ATT00002", dir); err != nil || filepath.Base(p) != "big.pdf" {
		t.Fatalf("retry after failure = %q, %v; the failed attempt must not have taken the name", p, err)
	}
}

func TestFileStreamsTheStoredBytes(t *testing.T) {
	lib := standardLibrary(t)
	env := newEnv(t, lib.mux)
	rc, err := env.File(t.Context(), "ATT00006")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b := make([]byte, 64)
	n, _ := rc.Read(b)
	if string(b[:n]) != "deep content" {
		t.Fatalf("read %q", b[:n])
	}
	if _, err := env.File(t.Context(), "MISSING1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file err = %v", err)
	}
}

func (f *fakeLibrary) linkedAttachment(key, parent, filename string) map[string]any {
	f.itemJSON[key] = attJSON(key, parent, filename, "linked_file", "never fetched")
	return f.itemJSON[key]
}

func TestExportTargetsVisitEachCollectionOnce(t *testing.T) {
	a := &CollectionNode{Collection: Collection{Key: "AAAA0001", Data: CollectionData{Name: "A"}}}
	b := &CollectionNode{Collection: Collection{Key: "BBBB0002", Data: CollectionData{Name: "B"}}}
	a.Children = []*CollectionNode{b, a}
	b.Children = []*CollectionNode{a, b}

	got := exportTargets(a, "out")
	want := []exportTarget{{"AAAA0001", filepath.Join("out", "A")}, {"BBBB0002", filepath.Join("out", "A", "B")}}
	if !slices.Equal(got, want) {
		t.Fatalf("targets %v, want %v", got, want)
	}
}
