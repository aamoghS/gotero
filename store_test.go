package gotero

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func newTestFolder(t *testing.T, dir string) *folder {
	t.Helper()
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	f, err := s.folder(".")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func mustClaim(t *testing.T, f *folder, key, name, sum string) claimResult {
	t.Helper()
	r, err := f.claim(key, name, sum)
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
		if r.action != placeNew {
			t.Fatalf("different content must get a new name, got action %v", r.action)
		}
		got = append(got, r.name)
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
	if again.action != placeSkip || again.name != first.name {
		t.Fatalf("claim = %+v, want the first name and a skip", again)
	}
	if r := mustClaim(t, f, "KEYC", "a.pdf", ""); r.action != placeNew || r.name == first.name {
		t.Fatalf("unknown checksums cannot be matched and must get a fresh name, got %+v", r)
	}
}

func TestClaimSeesFilesAlreadyOnDisk(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := mustClaim(t, newTestFolder(t, dir), "KEYA", "a.pdf", sum("new"))
	if r.action != placeNew || r.name != "a (2).pdf" {
		t.Fatalf("different content on disk: got %+v, want a new a (2).pdf", r)
	}
	r = mustClaim(t, newTestFolder(t, dir), "KEYB", "a.pdf", sum("old"))
	if r.action != placeSkip || r.name != "a.pdf" || !r.adopted {
		t.Fatalf("same content on disk: got %+v, want a.pdf adopted and skipped", r)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.pdf")); string(data) != "old" {
		t.Fatal("the existing file was modified")
	}
}

func TestClaimTreatsNamesDifferingByCaseAsTheSame(t *testing.T) {
	f := newTestFolder(t, t.TempDir())
	mustClaim(t, f, "KEYA", "Paper.pdf", "")
	if r := mustClaim(t, f, "KEYB", "paper.pdf", ""); r.name != "paper (2).pdf" {
		t.Fatalf("got %q; Windows and macOS would have overwritten the first file", r.name)
	}
}

func TestReleasedClaimCanBeReusedAndLeavesNoPlaceholder(t *testing.T) {
	dir := t.TempDir()
	f := newTestFolder(t, dir)
	r := mustClaim(t, f, "KEYA", "a.pdf", "")
	f.release(r.name, r.action)
	if names := listNames(t, dir); len(names) != 0 {
		t.Fatalf("released claim left %v", names)
	}
	if again := mustClaim(t, f, "KEYB", "a.pdf", ""); again.name != "a.pdf" {
		t.Fatalf("got %q, want the released name back", again.name)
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
			s, err := openStore(dir)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.close()
			f, err := s.folder(".")
			if err != nil {
				t.Error(err)
				return
			}
			r, err := f.claim("KEY"+string(rune('A'+i)), "a.pdf", "")
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if seen[r.name] {
				t.Errorf("name %q handed out twice", r.name)
			}
			seen[r.name] = true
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
	if err := os.WriteFile(filepath.Join(dir, r.name), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.commit("KEYA", r.name, sum("v1")); err != nil {
		t.Fatal(err)
	}

	later := mustClaim(t, newTestFolder(t, dir), "KEYA", "renamed.pdf", sum("v2"))
	if later.action != placeOwn || later.name != "a.pdf" {
		t.Fatalf("changed content: got %+v, want to replace a.pdf in place", later)
	}
	same := mustClaim(t, newTestFolder(t, dir), "KEYA", "a.pdf", sum("v1"))
	if same.action != placeSkip || same.name != "a.pdf" {
		t.Fatalf("unchanged content: got %+v, want a skip", same)
	}
	other := mustClaim(t, newTestFolder(t, dir), "KEYB", "a.pdf", sum("v9"))
	if other.action != placeNew || other.name != "a (2).pdf" {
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
	if r := mustClaim(t, f, "KEYA", "evil.pdf", ""); strings.ContainsAny(r.name, `/\`) {
		t.Errorf("claimed %q", r.name)
	}
}
