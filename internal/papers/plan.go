package papers

import (
	"encoding/json"
	"slices"
	"strings"
)

// Verdict says what a listed paper needs.
type Verdict int

const (
	Merged  Verdict = iota // the same paper as one already dealt with
	Present                // in My Publications already
	Removed                // seen in the library before, and taken out since
	Trashed                // in the trash
	Mark                   // in the library, outside My Publications
	Add                    // not in the library
	Unsure                 // an entry has its title, and nothing says whether it is the paper
)

type entry struct {
	id              ID
	published, done bool
}

// Plan compares listed papers with a library, its trash, and what earlier runs
// saw there. A library entry is named by the order it was given in.
type Plan struct {
	scope        string
	library      []entry
	trash, known []ID
	remembered   []string
}

// NewPlan starts a plan for one library. known is Known of earlier plans;
// entries of other scopes are kept and ignored.
func NewPlan(scope string, known []string) *Plan {
	p := &Plan{scope: scope, remembered: slices.Clone(known)}
	for _, line := range known {
		var id ID
		if rest, ok := strings.CutPrefix(line, scope+" "); ok && json.Unmarshal([]byte(rest), &id) == nil {
			p.known = append(p.known, id)
		}
	}
	return p
}

// InLibrary adds the next library entry.
func (p *Plan) InLibrary(id ID, published bool) {
	p.library = append(p.library, entry{id: id, published: published})
}

// InTrash adds an entry of the trash.
func (p *Plan) InTrash(id ID) { p.trash = append(p.trash, id) }

// Decide says what the paper needs. i is its library entry, or -1. A Present
// entry is settled by the call, so the next listing of it is Merged.
//
// An entry outside My Publications that shares only the title may be someone
// else's paper, and marking it would make it public. byAuthor says whether
// entry j is by an author of the paper; known is false when it cannot tell.
func (p *Plan) Decide(id ID, byAuthor func(j int) (same, known bool)) (v Verdict, i int) {
	i = -1
	unsure := false
	for j, e := range p.library {
		if !e.id.Same(id) {
			continue
		}
		if !e.published && !e.id.sharesDOI(id) {
			if same, known := byAuthor(j); !same {
				unsure = unsure || !known
				continue
			}
		}
		// A published entry comes first, then one that shares the DOI.
		if i < 0 || e.published && !p.library[i].published ||
			e.published == p.library[i].published && e.id.sharesDOI(id) && !p.library[i].id.sharesDOI(id) {
			i = j
		}
	}
	if i >= 0 {
		switch e := &p.library[i]; {
		case e.done:
			e.id = e.id.Merge(id)
			return Merged, i
		case e.published:
			e.id, e.done = e.id.Merge(id), true
			return Present, i
		}
	}
	switch {
	case i < 0 && slices.ContainsFunc(p.trash, id.Same):
		return Trashed, i
	case slices.ContainsFunc(p.known, func(k ID) bool { return k.Same(id) || i >= 0 && k.Same(p.library[i].id) }):
		return Removed, i
	case i >= 0:
		return Mark, i
	case unsure:
		return Unsure, i
	}
	return Add, i
}

// Take settles a paper that is about to be published: library entry i, or with
// i -1 a new entry. It returns the entry.
func (p *Plan) Take(i int, id ID) int {
	if i < 0 {
		p.InLibrary(id, true)
		i = len(p.library) - 1
	}
	e := &p.library[i]
	e.id, e.published, e.done = e.id.Merge(id), true, true
	return i
}

// Remember records that the library holds the paper, so that a later run does
// not bring it back once it is gone.
func (p *Plan) Remember(id ID) {
	b, err := json.Marshal(id)
	if line := p.scope + " " + string(b); err == nil && !slices.Contains(p.remembered, line) {
		p.remembered = append(p.remembered, line)
	}
}

// RememberEntry is Remember for library entry i.
func (p *Plan) RememberEntry(i int) { p.Remember(p.library[i].id) }

// Known returns what NewPlan was given and what was remembered since.
func (p *Plan) Known() []string { return p.remembered }
