package zotero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// manifestName is the file the store keeps its manifest in, in each output folder.
const manifestName = ".gotero.json"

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
	if got := listNames(t, root); !slices.Equal(got, []string{manifestName, "Sub A", "Sub_B", "alpha (2).pdf", "alpha.pdf", "evil.pdf"}) {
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
	if got := listNames(t, filepath.Join(root, "Sub A")); !slices.Equal(got, []string{manifestName, "Deep", "alpha.pdf"}) {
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
	if got := listNames(t, filepath.Join(out, "Papers")); !slices.Equal(got, []string{manifestName, "Sub A", "Sub_B", "alpha (2).pdf", "alpha.pdf", "evil.pdf"}) {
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

// liveLibrary is a one-collection library whose attachments can change
// between exports. Each attachment advertises an md5 that need not match what
// the file endpoint serves.
type liveLibrary struct {
	mu   sync.Mutex
	atts []*liveAtt
}

type liveAtt struct{ key, filename, body, md5 string }

func (l *liveLibrary) set(key, filename, body string) {
	l.setAdvertised(key, filename, body, sum(body))
}

func (l *liveLibrary) setAdvertised(key, filename, body, md5 string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range l.atts {
		if a.key == key {
			a.filename, a.body, a.md5 = filename, body, md5
			return
		}
	}
	l.atts = append(l.atts, &liveAtt{key, filename, body, md5})
}

func (a *liveAtt) json() map[string]any {
	j := attJSON(a.key, "", a.filename, "imported_file", "")
	j["data"].(map[string]any)["md5"] = a.md5
	return j
}

func (l *liveLibrary) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch p := r.URL.Path; {
	case p == "/groups/1/collections":
		writeJSON(w, 200, []any{collectionJSON("ROOT0001", "Papers", "")})
	case p == "/groups/1/collections/ROOT0001/items/top":
		var items []any
		for _, a := range l.atts {
			items = append(items, a.json())
		}
		w.Header().Set("Total-Results", fmt.Sprint(len(items)))
		writeJSON(w, 200, items)
	default:
		for _, a := range l.atts {
			switch p {
			case "/groups/1/items/" + a.key + "/file":
				_, _ = w.Write([]byte(a.body))
				return
			case "/groups/1/items/" + a.key:
				writeJSON(w, 200, a.json())
				return
			}
		}
		http.NotFound(w, r)
	}
}

func export(t *testing.T, env *testEnv, out string, concurrency int) ExportReport {
	t.Helper()
	rep, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{Concurrency: concurrency})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestReExportReplacesTheAttachmentsOwnFileInPlace(t *testing.T) {
	lib := &liveLibrary{}
	env := newEnv(t, lib)
	out := t.TempDir()
	papers := filepath.Join(out, "Papers")

	for run, body := range []string{"version one", "version two", "version three"} {
		lib.set("ATT00001", "paper.pdf", body)
		rep := export(t, env, out, 0)
		if rep.Downloaded != 1 || rep.Failed != 0 {
			t.Fatalf("run %d: %+v", run+1, rep)
		}
		if got := listNames(t, papers); !slices.Equal(got, []string{manifestName, "paper.pdf"}) {
			t.Fatalf("run %d left %v, want one file that is updated in place", run+1, got)
		}
		if got := readFile(t, papers, "paper.pdf"); got != body {
			t.Fatalf("run %d: paper.pdf holds %q, want %q", run+1, got, body)
		}
	}
	if rep := export(t, env, out, 0); rep.Downloaded != 0 || rep.Skipped != 1 {
		t.Fatalf("an unchanged re-export should skip: %+v", rep)
	}
}

func TestReExportKeepsEachAttachmentsFileWhenNamesCollide(t *testing.T) {
	lib := &liveLibrary{}
	lib.set("ATT0000A", "same.pdf", "first")
	lib.set("ATT0000B", "same.pdf", "second")
	env := newEnv(t, lib)
	out := t.TempDir()
	papers := filepath.Join(out, "Papers")

	export(t, env, out, 1)
	if got := listNames(t, papers); !slices.Equal(got, []string{manifestName, "same (2).pdf", "same.pdf"}) {
		t.Fatalf("first run left %v", got)
	}
	lib.set("ATT0000B", "same.pdf", "second, edited")
	rep := export(t, env, out, 1)
	if rep.Downloaded != 1 || rep.Skipped != 1 {
		t.Fatalf("second run %+v, want one update and one skip", rep)
	}
	if got := listNames(t, papers); !slices.Equal(got, []string{manifestName, "same (2).pdf", "same.pdf"}) {
		t.Fatalf("second run left %v, want no third copy", got)
	}
	if readFile(t, papers, "same.pdf") != "first" || readFile(t, papers, "same (2).pdf") != "second, edited" {
		t.Fatal("an attachment's file was swapped or not updated")
	}
}

func TestDownloadWithWrongChecksumFailsAndLeavesNothingNew(t *testing.T) {
	lib := &liveLibrary{}
	lib.setAdvertised("ATT00001", "paper.pdf", "corrupt bytes", sum("the real bytes"))
	env := newEnv(t, lib, WithMaxRetries(0))
	out := t.TempDir()
	papers := filepath.Join(out, "Papers")

	rep := export(t, env, out, 0)
	if rep.Failed != 1 || rep.Downloaded != 0 || !strings.Contains(rep.Errors[0].Error(), "checksum") {
		t.Fatalf("report %+v, want one checksum failure", rep)
	}
	if got := listNames(t, papers); len(got) != 0 {
		t.Fatalf("a corrupt download left %v", got)
	}

	lib.set("ATT00001", "paper.pdf", "good")
	export(t, env, out, 0)
	lib.setAdvertised("ATT00001", "paper.pdf", "corrupt again", sum("good v2"))
	if rep := export(t, env, out, 0); rep.Failed != 1 {
		t.Fatalf("report %+v", rep)
	}
	if got := readFile(t, papers, "paper.pdf"); got != "good" {
		t.Fatalf("a corrupt update replaced the file with %q", got)
	}
	if got := listNames(t, papers); !slices.Equal(got, []string{manifestName, "paper.pdf"}) {
		t.Fatalf("left %v", got)
	}

	dir := t.TempDir()
	if _, err := env.Dump(t.Context(), "ATT00001", dir); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("Dump err = %v, want a checksum error", err)
	}
	if got := listNames(t, dir); len(got) != 0 {
		t.Fatalf("Dump left %v", got)
	}
}

func TestExportIgnoresAManifestEntryThatPointsOutsideTheFolder(t *testing.T) {
	lib := &liveLibrary{}
	lib.set("ATT00001", "paper.pdf", "content")
	env := newEnv(t, lib)
	base := t.TempDir()
	out := filepath.Join(base, "out")
	papers := filepath.Join(out, "Papers")
	if err := os.MkdirAll(papers, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(papers, manifestName), []byte(`{"ATT00001":"../../escaped.pdf"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	export(t, env, out, 0)
	if got := listNames(t, base); !slices.Equal(got, []string{"out"}) {
		t.Fatalf("export wrote outside the output directory: %v", got)
	}
	if got := readFile(t, papers, "paper.pdf"); got != "content" {
		t.Fatalf("paper.pdf holds %q", got)
	}
}

func TestConcurrentDumpsWithTheSameFilenameKeepEveryFile(t *testing.T) {
	lib := newFakeLibrary(t)
	lib.gate = true
	keys := []string{"ATT0000A", "ATT0000B", "ATT0000C", "ATT0000D"}
	for _, k := range keys {
		lib.addAttachment(k, "", "same.pdf", "imported_file", "content of "+k)
	}
	env := newEnv(t, lib.mux)
	dir := t.TempDir()

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		paths = map[string]bool{}
	)
	for _, k := range keys {
		wg.Go(func() {
			p, err := env.Dump(t.Context(), k, dir)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			paths[p] = true
		})
	}
	wg.Wait()

	if len(paths) != 4 {
		t.Fatalf("Dumps returned %d distinct paths, want 4: %v", len(paths), paths)
	}
	got := map[string]bool{}
	for p := range paths {
		got[readFile(t, p)] = true
	}
	for _, k := range keys {
		if !got["content of "+k] {
			t.Errorf("the file for %s was overwritten", k)
		}
	}
	if m := readManifest(t, dir); len(m) != 4 {
		t.Errorf("manifest %v lost entries of concurrent dumps", m)
	}
}

func TestConcurrentDumpsOfSameAttachmentDoNotDuplicateFiles(t *testing.T) {
	lib := newFakeLibrary(t)
	lib.addAttachment("ATT00001", "", "paper.pdf", "imported_file", "same content")
	lib.onStorage = func() { time.Sleep(25 * time.Millisecond) }
	env := newEnv(t, lib.mux)
	dir := t.TempDir()

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		paths []string
	)
	for range 4 {
		wg.Go(func() {
			p, err := env.Dump(t.Context(), "ATT00001", dir)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			paths = append(paths, p)
			mu.Unlock()
		})
	}
	wg.Wait()

	wantPath := filepath.Join(dir, "paper.pdf")
	for _, p := range paths {
		if p != wantPath {
			t.Fatalf("concurrent Dump returned %q, want %q", p, wantPath)
		}
	}
	if got := listNames(t, dir); !slices.Equal(got, []string{manifestName, "paper.pdf"}) {
		t.Fatalf("folder left %v, want only manifest and paper.pdf", got)
	}
	if readFile(t, dir, "paper.pdf") != "same content" {
		t.Fatal("paper.pdf has the wrong content")
	}
	if m := readManifest(t, dir); m["ATT00001"] != "paper.pdf" {
		t.Fatalf("manifest = %v, want ATT00001 -> paper.pdf", m)
	}
	if hits := lib.hits("ATT00001"); hits != 1 {
		t.Fatalf("file endpoint hit %d times, want 1", hits)
	}
}

func TestConcurrentExportsOfSameAttachmentWithoutChecksumDoNotDuplicateFiles(t *testing.T) {
	lib := &liveLibrary{}
	lib.setAdvertised("ATT00001", "paper.pdf", "same content", "")
	env := newEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/file") {
			time.Sleep(25 * time.Millisecond)
		}
		lib.ServeHTTP(w, r)
	}))
	out := t.TempDir()

	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{Concurrency: 2}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	papers := filepath.Join(out, "Papers")
	if got := listNames(t, papers); !slices.Equal(got, []string{manifestName, "paper.pdf"}) {
		t.Fatalf("folder left %v, want only manifest and paper.pdf", got)
	}
	if m := readManifest(t, papers); m["ATT00001"] != "paper.pdf" {
		t.Fatalf("manifest = %v, want ATT00001 -> paper.pdf", m)
	}
}

// readManifest decodes the manifest kept in dir, failing the test on an entry
// that is not a plain file name.
func readManifest(t *testing.T, dir string) map[string]string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(readFile(t, dir, manifestName)), &m); err != nil {
		t.Fatalf("manifest in %s: %v", dir, err)
	}
	for key, name := range m {
		if name == "" || name == "." || name == ".." || name == manifestName || strings.ContainsAny(name, "/\\:\x00") {
			t.Fatalf("manifest entry %s names %q, not a plain file name", key, name)
		}
	}
	return m
}

func evilKeyServer(key, filename string) http.HandlerFunc {
	att := func() map[string]any {
		return map[string]any{"key": key, "version": 1, "meta": map[string]any{}, "data": map[string]any{
			"key": key, "version": 1, "itemType": "attachment", "linkMode": "imported_file",
			"contentType": "application/pdf", "filename": filename, "title": "",
		}}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/file"):
			_, _ = w.Write([]byte("PWNED"))
		case strings.HasSuffix(p, "/collections"):
			writeJSON(w, 200, []any{collectionJSON("COLL0001", "Papers", "")})
		case strings.HasSuffix(p, "/items/top"):
			writeJSON(w, 200, []any{att()})
		default:
			writeJSON(w, 200, att())
		}
	}
}

func TestServerSuppliedKeysCannotEscapeTheOutputDirectory(t *testing.T) {
	for _, key := range []string{"../../escaped/", `..\..\escaped\`, "../../../../escaped", ".."} {
		for _, filename := range []string{"", ".."} {
			t.Run(fmt.Sprintf("key=%q,filename=%q", key, filename), func(t *testing.T) {
				env := newEnv(t, evilKeyServer(key, filename))
				base := t.TempDir()
				out := filepath.Join(base, "a", "b", "out")

				// A key that is a dot segment is refused before any file request.
				refused := key == ".."
				p, err := env.Dump(t.Context(), "ABCD2345", out)
				if refused != (err != nil) {
					t.Fatalf("Dump err = %v, refused = %v", err, refused)
				}
				if err == nil {
					if rel, err := filepath.Rel(out, p); err != nil || rel == ".." || filepath.Dir(rel) != "." {
						t.Fatalf("Dump wrote %q outside %q", p, out)
					}
				}
				rep, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{})
				if !refused && (err != nil || rep.Downloaded+rep.Skipped != 1) {
					t.Fatalf("export %+v, %v", rep, err)
				}
				if refused && rep.Downloaded+rep.Skipped != 0 {
					t.Fatalf("export of a refused key downloaded something: %+v, %v", rep, err)
				}
				if got := listNames(t, filepath.Join(base, "a", "b")); !slices.Equal(got, []string{"out"}) {
					t.Fatalf("something was written beside the output directory: %v", got)
				}
				if got := listNames(t, filepath.Join(base, "a")); !slices.Equal(got, []string{"b"}) {
					t.Fatalf("something was written above the output directory: %v", got)
				}
			})
		}
	}
}

func TestExportDoesNotFollowASymlinkOutOfTheOutputDirectory(t *testing.T) {
	lib := &liveLibrary{}
	lib.set("ATT00001", "paper.pdf", "content")
	env := newEnv(t, lib)
	base := t.TempDir()
	out, outside := filepath.Join(base, "out"), filepath.Join(base, "outside")
	for _, d := range []string{out, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(out, "Papers")); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}

	if _, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{}); err == nil {
		t.Fatal("want an error when the collection folder is a symlink leaving the output directory")
	}
	if got := listNames(t, outside); len(got) != 0 {
		t.Fatalf("export followed the symlink and wrote %v", got)
	}
}

func TestExportedPDFsAlwaysEndInPDFAndLoseBidiControls(t *testing.T) {
	lib := &liveLibrary{}
	lib.set("ATT0000A", "Paper\u202efdp.exe", "a")
	lib.set("ATT0000B", "report.exe", "b")
	lib.set("ATT0000C", "Normal.PDF", "c")
	lib.set("ATT0000D", "", "d")
	env := newEnv(t, lib)
	out := t.TempDir()

	export(t, env, out, 0)
	got := listNames(t, filepath.Join(out, "Papers"))
	want := []string{manifestName, "ATT0000D.pdf", "Normal.PDF", "Paperfdp.exe.pdf", "report.exe.pdf"}
	if !slices.Equal(got, want) {
		t.Fatalf("names %q, want %q", got, want)
	}
}

func TestExportReturnsListingFailuresAndStillExportsTheRest(t *testing.T) {
	f := newFakeLibrary(t)
	f.serveList("/groups/1/collections",
		collectionJSON("ROOT0001", "Papers", ""),
		collectionJSON("SUBA0001", "Sub A", "ROOT0001"),
	)
	f.serveList("/groups/1/collections/ROOT0001/items/top", f.addAttachment("ATT00001", "", "root.pdf", "imported_file", "root content"))
	f.mux.HandleFunc("GET /groups/1/collections/SUBA0001/items/top", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	env := newEnv(t, f.mux, WithMaxRetries(0))
	out := t.TempDir()

	rep, err := env.ExportCollection(t.Context(), "Papers", out, ExportOptions{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 || !strings.Contains(err.Error(), "SUBA0001") {
		t.Fatalf("err = %v, want the failed listing of SUBA0001", err)
	}
	if rep.Failed != 0 || rep.Downloaded != 1 || readFile(t, out, "Papers", "root.pdf") != "root content" {
		t.Fatalf("report %+v, want the rest of the export to finish", rep)
	}
}

func TestExportReturnsAnErrorWhenChildrenCannotBeListed(t *testing.T) {
	f := newFakeLibrary(t)
	f.serveList("/groups/1/collections", collectionJSON("ROOT0001", "Papers", ""))
	f.serveList("/groups/1/collections/ROOT0001/items/top", parentJSON("PARENT01", 1))
	f.mux.HandleFunc("GET /groups/1/items/PARENT01/children", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	env := newEnv(t, f.mux, WithMaxRetries(0))
	_, err := env.ExportCollection(t.Context(), "Papers", t.TempDir(), ExportOptions{})
	if err == nil || !strings.Contains(err.Error(), "PARENT01") {
		t.Fatalf("err = %v, want the failed children listing of PARENT01", err)
	}
}

func TestLocalModeFilesComeFromTheFileURLTheAPIRedirectsTo(t *testing.T) {
	stored := filepath.Join(t.TempDir(), "storage dir", "Local Paper.pdf")
	if err := os.MkdirAll(filepath.Dir(stored), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stored, []byte("local pdf bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	slashed := filepath.ToSlash(stored)
	location := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(slashed, "/")}).String()

	var redirectTo atomic.Value
	redirectTo.Store(location)
	env := newEnvFor(t, Library{Type: UserLibrary, ID: "0"}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/0/items/ATT00001":
			writeJSON(w, 200, attJSON("ATT00001", "", "Local Paper.pdf", "imported_file", "local pdf bytes"))
		case "/users/0/items/ATT00001/file":
			w.Header().Set("Location", redirectTo.Load().(string))
			w.WriteHeader(http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}), WithLocal())

	rc, err := env.File(t.Context(), "ATT00001")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "local pdf bytes" {
		t.Fatalf("File read %q", b)
	}

	dir := t.TempDir()
	p, err := env.Dump(t.Context(), "ATT00001", dir)
	if err != nil || readFile(t, p) != "local pdf bytes" || filepath.Base(p) != "Local Paper.pdf" {
		t.Fatalf("Dump = %q, %v", p, err)
	}

	for _, bad := range []string{"http://127.0.0.1:1/x.pdf", "file://otherhost/share/x.pdf", (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(dir), "/")}).String()} {
		redirectTo.Store(bad)
		if rc, err := env.File(t.Context(), "ATT00001"); err == nil {
			rc.Close()
			t.Errorf("File followed a redirect to %q", bad)
		}
	}
}

func TestFileURLPath(t *testing.T) {
	tests := []struct{ in, want string }{
		{"file:///home/me/Zotero/storage/ABCD1234/a%20b.pdf", "/home/me/Zotero/storage/ABCD1234/a b.pdf"},
		{"file://localhost/tmp/a.pdf", "/tmp/a.pdf"},
	}
	if runtime.GOOS == "windows" {
		tests = []struct{ in, want string }{
			{"file:///C:/Users/me/Zotero/storage/ABCD1234/a%20b.pdf", `C:\Users\me\Zotero\storage\ABCD1234\a b.pdf`},
			{"file://C:/Users/me/a.pdf", `C:\Users\me\a.pdf`},
			{"file://localhost/C:/a.pdf", `C:\a.pdf`},
		}
	}
	for _, tt := range tests {
		if got, err := fileURLPath(tt.in); err != nil || got != tt.want {
			t.Errorf("fileURLPath(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
		}
	}
	for _, bad := range []string{"", "http://x/a.pdf", "file://server/share/a.pdf", "file:///", "%zz"} {
		if got, err := fileURLPath(bad); err == nil {
			t.Errorf("fileURLPath(%q) = %q, want an error", bad, got)
		}
	}
}
