package filestore

import (
	"crypto/md5"
	"encoding/hex"
	"strings"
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
		if got := SanitizeFilename(tt.in, "FALLBACK"); got != tt.want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSanitizeFilenameTruncatesOnRuneBoundaryKeepingExtension(t *testing.T) {
	got := SanitizeFilename(strings.Repeat("é", 300)+".pdf", "F")
	if len(got) > maxNameBytes || !strings.HasSuffix(got, ".pdf") || !utf8.ValidString(got) {
		t.Fatalf("got %d bytes, valid=%v, suffix ok=%v", len(got), utf8.ValidString(got), strings.HasSuffix(got, ".pdf"))
	}
}

func TestSanitizeFilenameDropsAnOverlongExtension(t *testing.T) {
	got := SanitizeFilename(strings.Repeat("a", 300)+"."+strings.Repeat("b", 20), "F")
	if len(got) > maxNameBytes || strings.Contains(got, ".") {
		t.Fatalf("got %q (%d bytes), want a truncated name without the long extension", got, len(got))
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
		if got := SanitizeDirName(tt.in); got != tt.want {
			t.Errorf("SanitizeDirName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func sum(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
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
		got := SanitizeFilename(tt.name, tt.fallback)
		if got != tt.want || strings.ContainsAny(got, `/\`) {
			t.Errorf("SanitizeFilename(%q, %q) = %q, want %q", tt.name, tt.fallback, got, tt.want)
		}
	}
	if got := SanitizeDirName(""); got != "_" {
		t.Errorf("SanitizeDirName(\"\") = %q", got)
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
		if got := SanitizeFilename(tt.in, "FALLBACK"); got != tt.want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if got := SanitizeDirName("Papers‮txt"); got != "Paperstxt" {
		t.Errorf("SanitizeDirName kept a bidi control: %q", got)
	}
}
