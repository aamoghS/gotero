package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// visible makes a server-controlled string safe to print to a terminal. It
// replaces C0 controls (tab, newline and carriage return included), DEL, C1
// controls and invalid UTF-8 with \xNN or \uNNNN, so a name cannot carry an
// escape sequence such as OSC 52 or a cursor move. Raw bibtex and ris output
// is the server's bytes and does not pass through it.
func visible(s string) string {
	clean := true
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r >= 0x80 && r <= 0x9f:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}
