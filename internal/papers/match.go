package papers

import (
	"html"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// ID is what two listings of a paper are compared by.
type ID struct {
	DOIs     []string `json:"d,omitempty"` // bare and lower case
	Title    string   `json:"t,omitempty"` // Fold of the title
	Year     string   `json:"y,omitempty"`
	Preprint bool     `json:"p,omitempty"`
}

// Same reports whether a and b are one paper: they share a DOI, or they have
// one title and either is a preprint, or one of them has no DOI and the years
// do not differ.
func (a ID) Same(b ID) bool {
	if a.sharesDOI(b) {
		return true
	}
	if a.Title == "" || a.Title != b.Title {
		return false
	}
	if a.Preprint || b.Preprint {
		return true
	}
	return (len(a.DOIs) == 0 || len(b.DOIs) == 0) && (a.Year == b.Year || a.Year == "" || b.Year == "")
}

func (a ID) sharesDOI(b ID) bool {
	return slices.ContainsFunc(a.DOIs, func(d string) bool { return slices.Contains(b.DOIs, d) })
}

// addDOI records doi once, in lower case. "" is ignored.
func (a *ID) addDOI(doi string) {
	if doi = strings.ToLower(doi); doi != "" && !slices.Contains(a.DOIs, doi) {
		a.DOIs = append(a.DOIs, doi)
	}
}

// Merge returns a with the DOIs of b added.
func (a ID) Merge(b ID) ID {
	a.DOIs = slices.Clone(a.DOIs)
	for _, d := range b.DOIs {
		a.addDOI(d)
	}
	if a.Title == "" {
		a.Title, a.Preprint = b.Title, b.Preprint
	}
	if a.Year == "" {
		a.Year = b.Year
	}
	return a
}

const arxivPrefix = "10.48550/arxiv."

var (
	doiRE       = regexp.MustCompile(`^10\.\d{4,9}(\.\d+)*/\S+$`)
	versionedRE = regexp.MustCompile(`^(10\.1101/[\d.]+)v\d+$`) // bioRxiv, medRxiv
	doiPrefixRE = regexp.MustCompile(`(?i)^(doi:\s*|(https?://)?(dx\.)?doi\.org/)`)
	arxivRE     = regexp.MustCompile(`(?i)^(?:arxiv:\s*|(?:https?://)?(?:www\.|export\.)?arxiv\.org/(?:abs|pdf)/)(\d{4}\.\d{4,5}|[a-z-]+(?:\.[a-z]{2})?/\d{7})(?:v\d+)?(?:\.pdf)?(?:[?#].*)?$`)
	yearRE      = regexp.MustCompile(`\b(1[5-9]|20)\d\d\b`)
)

// CleanDOI returns s as a bare DOI in its own case, or "" when s is not one.
func CleanDOI(s string) string {
	s = strings.TrimSpace(s)
	if p := doiPrefixRE.FindString(s); p != "" {
		s = s[len(p):]
		if u, err := url.PathUnescape(s); err == nil && strings.HasSuffix(p, "/") {
			s = u
		}
	}
	s = trimPunctuation(s)
	if m := versionedRE.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if len(s) > 256 || !doiRE.MatchString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	return s
}

// DOI is CleanDOI in lower case, the form DOIs are compared in.
func DOI(s string) string { return strings.ToLower(CleanDOI(s)) }

// trimPunctuation drops what a sentence puts after a DOI. A closing bracket
// stays when the DOI opens it.
func trimPunctuation(s string) string {
	// unopened counts the closing brackets of each kind that nothing opens. It
	// is kept up to date, as recounting at every step is quadratic.
	unopened := map[byte]int{}
	for closing, opening := range map[string]string{")": "(", "]": "[", "}": "{", ">": "<"} {
		unopened[closing[0]] = strings.Count(s, closing) - strings.Count(s, opening)
	}
	for s != "" {
		last := s[len(s)-1]
		if strings.IndexByte(".,;:'", last) < 0 {
			if unopened[last] <= 0 {
				break
			}
			unopened[last]--
		}
		s = s[:len(s)-1]
	}
	return s
}

// ArXivDOI returns the DOI arXiv gives the paper an abs or pdf link, or an
// "arXiv:" id, names, without the version. Anything else gives "".
func ArXivDOI(s string) string {
	if m := arxivRE.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		return "10.48550/arXiv." + m[1]
	}
	return ""
}

// ItemID reads the identity of a Zotero item from its fields, looking in every
// place an item keeps a DOI or an arXiv id.
func ItemID(itemType, title, date, doi, extra, link, archiveID string) ID {
	id := ID{Title: Fold(PlainText(title)), Year: Year(date)}
	id.addDOI(CleanDOI(doi))
	for line := range strings.Lines(extra) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch strings.ToLower(name) {
		case "doi":
			id.addDOI(CleanDOI(value))
		case "arxiv":
			if f := strings.Fields(value); len(f) > 0 {
				id.addDOI(ArXivDOI("arXiv:" + f[0]))
			}
		}
	}
	id.addDOI(CleanDOI(link))
	id.addDOI(ArXivDOI(link))
	id.addDOI(ArXivDOI(archiveID))
	id.Preprint = itemType == "preprint" || onlyArXiv(id.DOIs)
	return id
}

func onlyArXiv(dois []string) bool {
	return len(dois) > 0 && !slices.ContainsFunc(dois, func(d string) bool { return !strings.HasPrefix(d, arxivPrefix) })
}

// Year returns the first four-digit year in date, or "".
func Year(date string) string { return yearRE.FindString(date) }

var accents = func() map[rune]string {
	m := map[rune]string{'æ': "ae", 'œ': "oe", 'ß': "ss", 'þ': "th"}
	for plain, marked := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "d": "ďđð", "e": "èéêëēĕėęě", "g": "ĝğġģ", "h": "ĥħ", "i": "ìíîïĩīĭįı",
		"j": "ĵ", "k": "ķ", "l": "ĺļľŀł", "n": "ñńņňŋ", "o": "òóôõöøōŏő", "r": "ŕŗř", "s": "śŝşšș", "t": "ţťŧț",
		"u": "ùúûüũūŭůűų", "w": "ŵ", "y": "ýÿŷ", "z": "źżž",
	} {
		for _, r := range marked {
			m[r] = plain
		}
	}
	return m
}()

// Fold reduces a title or a name to its letters and digits, in lower case and
// without accents.
func Fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if plain, ok := accents[r]; ok {
			b.WriteString(plain)
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	markupRE        = regexp.MustCompile(`</?([A-Za-z][A-Za-z0-9:-]*)[^<>]*>`)
	abstractTitleRE = regexp.MustCompile(`(?i)<(jats:)?title>\s*abstract\s*</(jats:)?title>`)
)

var blockTags = []string{"p", "jats:p", "title", "jats:title", "sec", "jats:sec", "br", "div", "li", "jats:list-item"}

// PlainText removes markup and entities from s and collapses white space.
func PlainText(s string) string {
	s = markupRE.ReplaceAllStringFunc(html.UnescapeString(s), func(tag string) string {
		if slices.Contains(blockTags, strings.ToLower(markupRE.FindStringSubmatch(tag)[1])) {
			return " "
		}
		return ""
	})
	return strings.Join(strings.Fields(s), " ")
}
