package main

import "testing"

func TestVisible(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain ünïcode", "plain ünïcode"},
		{"a\tb\nc\rd", `a\x09b\x0ac\x0dd`},
		{"\x1b]52;c;Zg==\x07", `\x1b]52;c;Zg==\x07`},
		{"\x7f\u0080\u009b\u009f", `\x7f\u0080\u009b\u009f`},
		{"bad\xff\xfe", `bad\xff\xfe`},
		{"\u00a0ok", "\u00a0ok"},
		// The Bidi_Control characters reorder what is on the screen.
		{"\u061c\u200e\u200f", `\u061c\u200e\u200f`},
		{"a\u202agpj\u202b\u202c\u202d\u202e.exe", `a\u202agpj\u202b\u202c\u202d\u202e.exe`},
		{"\u2066\u2067\u2068\u2069", `\u2066\u2067\u2068\u2069`},
		{"\u200d\u2030", "\u200d\u2030"},
	}
	for _, tt := range tests {
		if got := visible(tt.in); got != tt.want {
			t.Errorf("visible(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
