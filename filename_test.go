package gotero

import (
	"crypto/md5"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFilenameNeverEscapesTheDirectory(t *testing.T) {
	tests := []struct{ in, want string }{
		{"paper.pdf", "paper.pdf"},
		{"../../x.pdf", "x.pdf"},
		{`..\..\x.pdf`, "x.pdf"},
		{"/etc/passwd", "passwd"},
		{`C:\Windows\system.ini`, "system.ini"},
		{"a/b/c.pdf", "c.pdf"},
		{"..", "FALLBACK"},
		{".", "FALLBACK"},
		{"", "FALLBACK"},
		{"a/..", "FALLBACK"},
		{"   ", "FALLBACK"},
		{"...", "FALLBACK"},
		{"CON.pdf", "_CON.pdf"},
		{"nul", "_nul"},
		{"com1.txt", "_com1.txt"},
		{"Lpt9.tar.gz", "_Lpt9.tar.gz"},
		{"console.pdf", "console.pdf"},
		{`a<b>:c"d|e?f*.pdf`, `a_b_-c'd_e_f_.pdf`},
		{"tab\there\x00.pdf", "tab_here_.pdf"},
		{"report. ", "report"},
		{"résumé.pdf", "résumé.pdf"},
	}
	for _, tt := range tests {
		if got := sanitizeFilename(tt.in, "FALLBACK"); got != tt.want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSanitizeFilenameTruncatesOnRuneBoundaryKeepingExtension(t *testing.T) {
	got := sanitizeFilename(strings.Repeat("é", 300)+".pdf", "F")
	if len(got) > maxNameBytes || !strings.HasSuffix(got, ".pdf") || !utf8.ValidString(got) {
		t.Fatalf("got %d bytes, valid=%v, suffix ok=%v", len(got), utf8.ValidString(got), strings.HasSuffix(got, ".pdf"))
	}
}

func TestSanitizeDirNameKeepsCollectionNamesReadable(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Machine Learning", "Machine Learning"},
		{"Papers/ML", "Papers_ML"},
		{`a\b`, "a_b"},
		{"..", "_"},
		{"Review: 2024", "Review- 2024"},
		{"", "_"},
	}
	for _, tt := range tests {
		if got := sanitizeDirName(tt.in); got != tt.want {
			t.Errorf("sanitizeDirName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func sum(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestClaimDedupesCollisionsInsteadOfOverwriting(t *testing.T) {
	dir := t.TempDir()
	n := newFileNamer()
	var got []string
	for _, content := range []string{"one", "two", "three"} {
		p, skip := n.claim(dir, "a.pdf", sum(content))
		if skip {
			t.Fatalf("different content must not be skipped")
		}
		got = append(got, filepath.Base(p))
	}
	if want := []string{"a.pdf", "a (2).pdf", "a (3).pdf"}; !slices.Equal(got, want) {
		t.Fatalf("names %v, want %v", got, want)
	}
}

func TestClaimSkipsIdenticalContentClaimedInThisRun(t *testing.T) {
	dir := t.TempDir()
	n := newFileNamer()
	first, _ := n.claim(dir, "a.pdf", sum("same"))
	again, skip := n.claim(dir, "a.pdf", sum("same"))
	if !skip || again != first {
		t.Fatalf("claim = %q, skip=%v, want the first path and skip", again, skip)
	}
	if _, skip := n.claim(dir, "a.pdf", ""); skip {
		t.Fatal("unknown checksums cannot be matched and must get a fresh name")
	}
}

func TestClaimSeesFilesAlreadyOnDisk(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	p, skip := newFileNamer().claim(dir, "a.pdf", sum("new"))
	if skip || filepath.Base(p) != "a (2).pdf" {
		t.Fatalf("different content on disk: got %q skip=%v, want a (2).pdf", filepath.Base(p), skip)
	}
	p, skip = newFileNamer().claim(dir, "a.pdf", sum("old"))
	if !skip || filepath.Base(p) != "a.pdf" {
		t.Fatalf("same content on disk: got %q skip=%v, want a.pdf skipped", filepath.Base(p), skip)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.pdf")); string(data) != "old" {
		t.Fatal("the existing file was modified")
	}
}

func TestClaimTreatsNamesDifferingByCaseAsTheSame(t *testing.T) {
	dir := t.TempDir()
	n := newFileNamer()
	n.claim(dir, "Paper.pdf", "")
	p, _ := n.claim(dir, "paper.pdf", "")
	if filepath.Base(p) != "paper (2).pdf" {
		t.Fatalf("got %q; Windows and macOS would have overwritten the first file", filepath.Base(p))
	}
}

func TestReleasedClaimCanBeReused(t *testing.T) {
	dir := t.TempDir()
	n := newFileNamer()
	p, _ := n.claim(dir, "a.pdf", "")
	n.release(p)
	if again, _ := n.claim(dir, "a.pdf", ""); again != p {
		t.Fatalf("got %q, want the released path %q back", again, p)
	}
}

func TestConcurrentClaimsAreUnique(t *testing.T) {
	dir := t.TempDir()
	n := newFileNamer()
	var (
		mu   sync.Mutex
		seen = map[string]bool{}
		wg   sync.WaitGroup
	)
	for range 64 {
		wg.Go(func() {
			p, _ := n.claim(dir, "a.pdf", "")
			mu.Lock()
			defer mu.Unlock()
			if seen[p] {
				t.Errorf("path %q handed out twice", p)
			}
			seen[p] = true
		})
	}
	wg.Wait()
	if len(seen) != 64 {
		t.Fatalf("%d unique paths, want 64", len(seen))
	}
}

func TestSanitizeSanitizesTheFallbackToo(t *testing.T) {
	tests := []struct{ name, fallback, want string }{
		{"", "../../x/", ".._.._x_"},
		{"..", `..\..\x\`, ".._.._x_"},
		{"", "..", "_"},
		{"", "", "_"},
		{"", "CON", "_CON"},
		{"", "ok/../../key", "ok_.._.._key"},
	}
	for _, tt := range tests {
		got := sanitizeFilename(tt.name, tt.fallback)
		if got != tt.want || strings.ContainsAny(got, `/\`) {
			t.Errorf("sanitizeFilename(%q, %q) = %q, want %q", tt.name, tt.fallback, got, tt.want)
		}
	}
	if got := sanitizeDirName(""); got != "_" {
		t.Errorf("sanitizeDirName(\"\") = %q", got)
	}
}

func TestSanitizeStripsBidiControlsAndWindowsDeviceNames(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Paper‮fdp.exe", "Paperfdp.exe"},
		{"a‎b‏c‪d‫e‬f‭g⁦h⁧i⁨j⁩k؜l.pdf", "abcdefghijkl.pdf"},
		{"‮‮", "FALLBACK"},
		{"CONIN$", "_CONIN$"},
		{"conout$.pdf", "_conout$.pdf"},
		{"COM¹.pdf", "_COM¹.pdf"},
		{"LPT²", "_LPT²"},
		{"COM⁴.pdf", "COM⁴.pdf"},
	}
	for _, tt := range tests {
		if got := sanitizeFilename(tt.in, "FALLBACK"); got != tt.want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if got := sanitizeDirName("Papers‮txt"); got != "Paperstxt" {
		t.Errorf("sanitizeDirName kept a bidi control: %q", got)
	}
}
