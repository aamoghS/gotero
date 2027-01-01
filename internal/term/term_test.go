package term

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegularFileIsNotATerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "not-a-tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if IsTerminal(f) {
		t.Fatal("a regular file was reported as a terminal")
	}
	restore, ok := HideEcho(f)
	if ok {
		t.Fatal("HideEcho succeeded on a regular file")
	}
	restore()
}
