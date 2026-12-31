// Package secret holds a value that must never be printed.
package secret

import (
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[REDACTED]"

// Secret holds an API key. Its formatting methods print a placeholder, and
// because it wraps a pointer, fmt's reflection-based printing of the structs
// that contain it ("%+v" of a Client) shows an address instead of the key.
type Secret struct{ v *string }

func NewSecret(s string) Secret {
	if s == "" {
		return Secret{}
	}
	return Secret{&s}
}

func (s Secret) Set() bool { return s.v != nil }

func (s Secret) Reveal() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}

func (Secret) String() string   { return redacted }
func (Secret) GoString() string { return redacted }

func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }
