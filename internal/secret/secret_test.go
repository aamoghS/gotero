package secret

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestEmptySecretIsUnset(t *testing.T) {
	s := NewSecret("")
	if s.Set() || s.Reveal() != "" {
		t.Fatalf("empty secret: Set=%v Reveal=%q", s.Set(), s.Reveal())
	}
}

func TestSecretNeverPrintsTheKey(t *testing.T) {
	const key = "super-secret-key"
	s := NewSecret(key)
	if !s.Set() || s.Reveal() != key {
		t.Fatalf("Set=%v Reveal=%q", s.Set(), s.Reveal())
	}
	for _, got := range []string{
		s.String(),
		s.GoString(),
		fmt.Sprintf("%v", s),
		fmt.Sprintf("%s", s),
		fmt.Sprintf("%q", s),
		fmt.Sprintf("%#v", s),
		fmt.Sprintf("%+v", struct{ Key Secret }{s}),
	} {
		if strings.Contains(got, key) {
			t.Errorf("printed the key: %q", got)
		}
		if !strings.Contains(got, redacted) && !strings.Contains(got, "0x") {
			t.Errorf("printed %q, want a redaction or a pointer", got)
		}
	}

	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("auth", "key", s)
	if strings.Contains(buf.String(), key) || !strings.Contains(buf.String(), redacted) {
		t.Fatalf("log = %q", buf.String())
	}
}
