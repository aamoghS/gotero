package papers

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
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
type Creator struct {
	Type, First, Last, Name string
	Bare                    string // Last without a particle that the record holds apart
}

// Authors returns the creators whose paper it is. Editors and the like count only
// when there is nobody else, as for an edited book.
func (m Meta) Authors() []Creator {
	authors := slices.DeleteFunc(slices.Clone(m.Creators), func(c Creator) bool {
		return slices.Contains([]string{"editor", "seriesEditor", "translator", "contributor"}, c.Type)
	})
	if len(authors) == 0 {
		return m.Creators
	}
	return authors
}

// HasCreator reports whether an author's family name is family, ignoring case,
// accents and punctuation.
func (m Meta) HasCreator(family string) bool {
	want := Fold(family)
	if want == "" {
		return false
	}
	return slices.ContainsFunc(m.Authors(), func(c Creator) bool {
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

// IsBy is HasCreator for a name the user gave as their own, which may leave out
// a particle such as "van der".
func (m Meta) IsBy(family string) bool {
	want := Fold(family)
	return m.HasCreator(family) || want != "" && slices.ContainsFunc(m.Authors(), func(c Creator) bool { return Fold(c.Bare) == want })
}

// SharesCreator reports whether o names an author of m by family name. A name
// written as one without a comma, such as a group's, is compared whole.
func (m Meta) SharesCreator(o Meta) bool {
	return slices.ContainsFunc(o.Authors(), func(c Creator) bool {
		family := c.Last
		if c.Name != "" {
			family, _, _ = strings.Cut(c.Name, ",")
		}
		return m.HasCreator(family)
	})
}

// SimilarCreator reports whether m and o have authors whose family names may be
// one name written two ways: an umlaut spelled out, or one name being the last
// words of the other, as when a particle is left off. Equal names are similar.
func (m Meta) SimilarCreator(o Meta) bool {
	return slices.ContainsFunc(m.Authors(), func(a Creator) bool {
		return slices.ContainsFunc(o.Authors(), func(b Creator) bool {
			short, long := looseFamily(a), looseFamily(b)
			if len(short) > len(long) {
				short, long = long, short
			}
			return len(short) > 0 && slices.Equal(short, long[len(long)-len(short):])
		})
	})
}

var umlauts = strings.NewReplacer("ae", "a", "oe", "o", "ue", "u")

// looseFamily is the words of c's family name, or of all of a single name,
// folded so that "Mueller" and "Müller" agree.
func looseFamily(c Creator) []string {
	family := c.Last
	if c.Name != "" {
		family, _, _ = strings.Cut(c.Name, ",")
	}
	var words []string
	for _, w := range strings.Fields(family) {
		if w = umlauts.Replace(Fold(w)); w != "" {
			words = append(words, w)
		}
	}
	return words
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

const lookups = 4

// Find lists the papers on the ORCID record and the pages, merged so that each
// appears once. A source that fails leaves the others, and its error is
// returned with what they listed. Nothing is requested for bad input. author,
// a family name, is required with pages.
func Find(ctx context.Context, orcid string, pages []string, author string) ([]Work, error) {
	if orcid == "" && len(pages) == 0 {
		return nil, errors.New("zotero: finding publications needs an ORCID iD or a page URL")
	}
	if orcid != "" {
		var err error
		if orcid, err = ParseORCID(orcid); err != nil {
			return nil, err
		}
	}
	for _, p := range pages {
		if _, err := CheckURL(p); err != nil {
			return nil, err
		}
	}
	if len(pages) > 0 && Fold(author) == "" {
		return nil, errors.New("zotero: a publications page needs the author's family name, so that other people's papers are left out")
	}

	var works []Work
	var errs []error
	if orcid != "" {
		found, err := Works(ctx, orcid)
		works, errs = found, append(errs, err)
	}
	for _, p := range pages {
		found, err := Page(ctx, p)
		works, errs = append(works, found...), append(errs, err)
	}
	return Merge(works), errors.Join(errs...)
}

// Resolve fills in the metadata of every work that has a DOI, a few at a time,
// and returns one error, or nil, for each work.
func Resolve(ctx context.Context, works []Work) []error {
	errs := make([]error, len(works))
	var wg sync.WaitGroup
	slots := make(chan struct{}, lookups)
	for i := range works {
		w := &works[i]
		if w.DOI == "" {
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			m, err := Lookup(ctx, w.DOI, w.Meta.ItemType)
			if err != nil {
				errs[i] = err
				return
			}
			w.Meta = m
			w.ID.Title, w.ID.Year = Fold(m.Title), cmp.Or(Year(m.Date), w.ID.Year)
			w.ID.Preprint = m.ItemType == "preprint" || onlyArXiv(w.ID.DOIs)
		})
	}
	wg.Wait()
	return errs
}
