package filestore

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func newTestFolder(t *testing.T, dir string) *Folder {
	t.Helper()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	f, err := s.Folder(".")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func mustClaim(t *testing.T, f *Folder, key, name, sum string) ClaimResult {
	t.Helper()
	r, err := f.Claim(key, name, sum)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestClaimDedupesCollisionsInsteadOfOverwriting(t *testing.T) {
	dir := t.TempDir()
	f := newTestFolder(t, dir)
	var got []string
	for i, content := range []string{"one", "two", "three"} {
		r := mustClaim(t, f, "KEY"+string(rune('A'+i)), "a.pdf", sum(content))
		if r.Action != placeNew {
			t.Fatalf("different content must get a new name, got action %v", r.Action)
		}
		got = append(got, r.Name)
	}
	if want := []string{"a.pdf", "a (2).pdf", "a (3).pdf"}; !slices.Equal(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
	if names := listNames(t, dir); !slices.Equal(names, []string{"a (2).pdf", "a (3).pdf", "a.pdf"}) {
		t.Fatalf("every claimed name should be reserved on disk, got %v", names)
	}
}

func TestClaimSkipsIdenticalContentClaimedInThisRun(t *testing.T) {
	f := newTestFolder(t, t.TempDir())
	first := mustClaim(t, f, "KEYA", "a.pdf", sum("same"))
	again := mustClaim(t, f, "KEYB", "a.pdf", sum("same"))
	if again.Action != PlaceSkip || again.Name != first.Name {
		t.Fatalf("claim = %+v, want the first name and a skip", again)
	}
	if r := mustClaim(t, f, "KEYC", "a.pdf", ""); r.Action != placeNew || r.Name == first.Name {
		t.Fatalf("unknown checksums cannot be matched and must get a fresh name, got %+v", r)
	}
}

func TestClaimSeesFilesAlreadyOnDisk(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := mustClaim(t, newTestFolder(t, dir), "KEYA", "a.pdf", sum("new"))
	if r.Action != placeNew || r.Name != "a (2).pdf" {
		t.Fatalf("different content on disk: got %+v, want a new a (2).pdf", r)
	}
	r = mustClaim(t, newTestFolder(t, dir), "KEYB", "a.pdf", sum("old"))
	if r.Action != PlaceSkip || r.Name != "a.pdf" || !r.Adopted {
		t.Fatalf("same content on disk: got %+v, want a.pdf adopted and skipped", r)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.pdf")); string(data) != "old" {
		t.Fatal("the existing file was modified")
	}
}

func TestClaimTreatsNamesDifferingByCaseAsTheSame(t *testing.T) {
	f := newTestFolder(t, t.TempDir())
	mustClaim(t, f, "KEYA", "Paper.pdf", "")
	if r := mustClaim(t, f, "KEYB", "paper.pdf", ""); r.Name != "paper (2).pdf" {
		t.Fatalf("got %q; Windows and macOS would have overwritten the first file", r.Name)
	}
}

func TestReleasedClaimCanBeReusedAndLeavesNoPlaceholder(t *testing.T) {
	dir := t.TempDir()
	f := newTestFolder(t, dir)
	r := mustClaim(t, f, "KEYA", "a.pdf", "")
	f.Release(r.Name, r.Action)
	if names := listNames(t, dir); len(names) != 0 {
		t.Fatalf("released claim left %v", names)
	}
	if again := mustClaim(t, f, "KEYB", "a.pdf", ""); again.Name != "a.pdf" {
		t.Fatalf("got %q, want the released name back", again.Name)
	}
}

func TestConcurrentClaimsAreUniqueEvenAcrossStores(t *testing.T) {
	dir := t.TempDir()
	var (
		mu   sync.Mutex
		seen = map[string]bool{}
		wg   sync.WaitGroup
	)
	for i := range 32 {
		wg.Go(func() {
			s, err := OpenStore(dir)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			f, err := s.Folder(".")
			if err != nil {
				t.Error(err)
				return
			}
			r, err := f.Claim("KEY"+string(rune('A'+i)), "a.pdf", "")
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if seen[r.Name] {
				t.Errorf("name %q handed out twice", r.Name)
			}
			seen[r.Name] = true
		})
	}
	wg.Wait()
	if len(seen) != 32 {
		t.Fatalf("%d unique names, want 32", len(seen))
	}
}

func TestManifestRemembersWhichFileBelongsToWhichAttachment(t *testing.T) {
	dir := t.TempDir()
	f := newTestFolder(t, dir)
	r := mustClaim(t, f, "KEYA", "a.pdf", sum("v1"))
	if err := os.WriteFile(filepath.Join(dir, r.Name), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.Commit("KEYA", r.Name, sum("v1")); err != nil {
		t.Fatal(err)
	}

	later := mustClaim(t, newTestFolder(t, dir), "KEYA", "renamed.pdf", sum("v2"))
	if later.Action != placeOwn || later.Name != "a.pdf" {
		t.Fatalf("changed content: got %+v, want to replace a.pdf in place", later)
	}
	same := mustClaim(t, newTestFolder(t, dir), "KEYA", "a.pdf", sum("v1"))
	if same.Action != PlaceSkip || same.Name != "a.pdf" {
		t.Fatalf("unchanged content: got %+v, want a skip", same)
	}
	other := mustClaim(t, newTestFolder(t, dir), "KEYB", "a.pdf", sum("v9"))
	if other.Action != placeNew || other.Name != "a (2).pdf" {
		t.Fatalf("another attachment with the same name: got %+v, want a (2).pdf", other)
	}
}

func TestManifestEntriesWithUnsafeNamesAreIgnored(t *testing.T) {
	dir := t.TempDir()
	manifest := `{"KEYA":"../../evil.pdf","KEYB":"sub/x.pdf","KEYC":"..","KEYD":"` + manifestName + `","KEYE":"ok.pdf"}`
	if err := os.WriteFile(filepath.Join(dir, manifestName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newTestFolder(t, dir)
	for _, key := range []string{"KEYA", "KEYB", "KEYC", "KEYD"} {
		if name, ok := f.files[key]; ok {
			t.Errorf("manifest name %q for %s was accepted", name, key)
		}
	}
	if f.files["KEYE"] != "ok.pdf" {
		t.Errorf("a valid entry was dropped: %v", f.files)
	}
	if r := mustClaim(t, f, "KEYA", "evil.pdf", ""); strings.ContainsAny(r.Name, `/\`) {
		t.Errorf("claimed %q", r.Name)
	}
}

func TestWriteFileStoresMatchingContentAndRejectsABadChecksum(t *testing.T) {
	dir := t.TempDir()
	f := newTestFolder(t, dir)
	if f.Dir() != dir {
		t.Fatalf("Dir = %q, want %q", f.Dir(), dir)
	}
	if err := f.WriteFile("paper.pdf", strings.NewReader("pdf-bytes"), sum("pdf-bytes")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "paper.pdf"))
	if err != nil || string(got) != "pdf-bytes" {
		t.Fatalf("wrote %q, %v", got, err)
	}
	if err := f.WriteFile("bad.pdf", strings.NewReader("pdf-bytes"), sum("other")); err == nil {
		t.Fatal("checksum mismatch succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.pdf")); !os.IsNotExist(err) {
		t.Fatal("a failed write left bad.pdf behind")
	}
}

func TestOpenStoreRefusesAFilePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(path); err == nil {
		t.Fatal("OpenStore succeeded on a file")
	}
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
