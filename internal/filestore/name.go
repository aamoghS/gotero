package filestore

import (
	"path"
	"strings"
	"unicode/utf8"
)

// maxNameBytes leaves room for a " (99)" suffix and a temp-file prefix inside
// the 255 byte limit most filesystems impose.
const maxNameBytes = 200

var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
	"CONIN$": true, "CONOUT$": true,
	"COM\u00b9": true, "COM\u00b2": true, "COM\u00b3": true,
	"LPT\u00b9": true, "LPT\u00b2": true, "LPT\u00b3": true,
}

// SanitizeFilename reduces a server-supplied filename to a safe base name:
// directory parts are dropped, characters Windows forbids are replaced, and
// reserved or empty results become fallback-based names.
func SanitizeFilename(name, fallback string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return sanitizeComponent(name, fallback)
}

// SanitizeDirName makes a collection name usable as one directory level.
func SanitizeDirName(name string) string {
	return sanitizeComponent(strings.NewReplacer("/", "_", `\`, "_").Replace(name), "_")
}

// sanitizeComponent cleans s into one path component. When nothing is left it
// uses the cleaned fallback, and "_" if that is empty too, so the result never
// holds a separator or a dot-only name even when the fallback is server data.
func sanitizeComponent(s, fallback string) string {
	if c := cleanComponent(s); c != "" {
		return c
	}
	if c := cleanComponent(fallback); c != "" {
		return c
	}
	return "_"
}

// isBidiControl reports whether r is a Unicode bidirectional control. They can
// reorder the visible characters of a name, so "Paper\u202efdp.exe" displays as
// "Paperexe.pdf".
func isBidiControl(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func cleanComponent(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case isBidiControl(r):
			return -1
		case r < 0x20 || r == 0x7f:
			return '_'
		case r == ':':
			return '-'
		case r == '"':
			return '\''
		case strings.ContainsRune(`<>|?*/\`, r):
			return '_'
		}
		return r
	}, s)
	s = strings.TrimRight(strings.TrimSpace(s), ". ")
	if s == "" {
		return ""
	}
	if windowsReserved[strings.ToUpper(strings.TrimRight(strings.SplitN(s, ".", 2)[0], " "))] {
		s = "_" + s
	}
	return truncateName(s, maxNameBytes)
}

func truncateName(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	ext := path.Ext(s)
	if len(ext) > 16 {
		ext = ""
	}
	cut := limit - len(ext)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ext
}
