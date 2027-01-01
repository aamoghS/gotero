package zotero

import (
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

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
