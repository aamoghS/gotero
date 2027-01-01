//go:build unix

package gotero

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestDownloadedFilesFollowTheUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	lib := standardLibrary(t)
	env := newEnv(t, lib.mux)
	p, err := env.Dump(t.Context(), "ATT00006", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("%s has mode %v, want 0600: a umask of 077 must not be overridden", filepath.Base(p), got)
	}
}
