package papers

import (
	"slices"
	"strings"
)

// Work is one paper a source lists.
type Work struct {
	ID  ID
	DOI string // the DOI to look up, as the source writes it; "" when it has none
	// Meta is what the source itself says. It is all there is without a DOI.
	Meta     Meta
	FromPage bool // only a web page lists it, which may cite other people
}

// Meta describes a paper as a Zotero item. Fields holds only fields that are
// valid for ItemType.
type Meta struct {
	ItemType string
	Title    string
	Creators []Creator
	Abstract string
	Date     string
	URL      string
	Fields   map[string]string
}

// Creator is a person, or with Name set anything written as one name.
type Creator struct{ Type, First, Last, Name string }

// HasCreator reports whether a creator's family name is family, ignoring case,
// accents and punctuation.
func (m Meta) HasCreator(family string) bool {
	want := Fold(family)
	if want == "" {
		return false
	}
	return slices.ContainsFunc(m.Creators, func(c Creator) bool {
		if c.Name == "" {
			return Fold(c.Last) == want
		}
		if last, _, ok := strings.Cut(c.Name, ","); ok {
			return Fold(last) == want
		}
		words := strings.Fields(c.Name)
		return Fold(c.Name) == want || len(words) > 0 && Fold(words[len(words)-1]) == want
	})
}

// Merge folds works that are the same paper into one. The record that says
// most is kept, and of two that were looked up, the published version.
func Merge(works []Work) []Work {
	var out []Work
	for _, w := range works {
		i := slices.IndexFunc(out, func(o Work) bool { return o.ID.Same(w.ID) })
		if i < 0 {
			out = append(out, w)
			continue
		}
		keep, other := out[i], w
		if better(keep, other) {
			keep, other = other, keep
		}
		keep.ID = keep.ID.Merge(other.ID)
		keep.FromPage = keep.FromPage && other.FromPage
		out[i] = keep
	}
	return out
}

// better reports whether b is a better record of the paper than a.
func better(a, b Work) bool {
	if a.Meta.Title == "" || b.Meta.Title == "" {
		return a.Meta.Title == "" && (b.Meta.Title != "" || a.FromPage && !b.FromPage)
	}
	return b.DOI != "" && (a.DOI == "" || a.ID.Preprint && !b.ID.Preprint)
}
