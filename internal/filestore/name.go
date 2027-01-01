package filestore

import (
	"cmp"
	"path"
	"regexp"
	"strings"
	"unicode"
)

// maxNameBytes leaves room for a " (99)" suffix and a temp-file prefix inside
// the 255 byte limit most filesystems impose.
const maxNameBytes = 200

// windowsReserved matches the device names Windows reserves, with any extension.
var windowsReserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[1-9¹²³]) *(\.|$)`)

// SanitizeFilename reduces a server-supplied filename to a safe base name:
// directory parts are dropped, characters Windows forbids are replaced, and
// reserved or empty results become fallback-based names.
func SanitizeFilename(name, fallback string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return cmp.Or(cleanComponent(name), cleanComponent(fallback), "_")
}

// SanitizeDirName makes a collection name usable as one directory level.
func SanitizeDirName(name string) string {
	return cmp.Or(cleanComponent(name), "_")
}

// cleanComponent cleans s into one path component, or "" when nothing is left.
// Bidirectional controls go because they can reorder the visible characters of
// a name, so "Paper\u202efdp.exe" displays as "Paperexe.pdf".
func cleanComponent(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Bidi_Control, r):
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
	if windowsReserved.MatchString(s) {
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
	return strings.ToValidUTF8(s[:limit-len(ext)], "") + ext // drops a rune cut in half
}
