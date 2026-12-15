package gotero

import (
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[REDACTED]"

// secret holds an API key. Its formatting methods print a placeholder, and
// because it wraps a pointer, fmt's reflection-based printing of the structs
// that contain it ("%+v" of a Client) shows an address instead of the key.
type secret struct{ v *string }

func newSecret(s string) secret {
	if s == "" {
		return secret{}
	}
	return secret{&s}
}

func (s secret) set() bool { return s.v != nil }

func (s secret) reveal() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}

func (secret) String() string   { return redacted }
func (secret) GoString() string { return redacted }

func (secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

func (secret) LogValue() slog.Value { return slog.StringValue(redacted) }
