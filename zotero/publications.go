package zotero

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aamoghS/gotero/v3/internal/papers"
)

// PublicationOptions says where SyncPublications looks for the user's papers.
type PublicationOptions struct {
	// ORCID is an ORCID iD, bare or as an https://orcid.org/ URL.
	ORCID string
	// URLs are web pages that list papers, such as a lab's page about you.
	URLs []string
	// Author is your family name, required with URLs. A paper that only a page
	// lists is added when one of its creators has this family name.
	Author string
	// DryRun reports what would change and writes nothing.
	DryRun bool
	// Known is PublicationReport.Known of earlier runs. Those papers are not
	// added again, so one you removed from My Publications stays removed.
	Known []string
}

// Publication is one paper of a PublicationReport.
type Publication struct {
	Title, Year, DOI string
	// Author is the paper's first creator, when there is one: of the library
	// item when the paper is one, else of its record.
	Author string
	Key    string // the item's key, when it has one
	Reason string // why the paper was skipped
	Err    error  // why the paper failed
}

// PublicationReport says what SyncPublications did, or with DryRun would do.
type PublicationReport struct {
	Added   []Publication // new items in My Publications
	Marked  []Publication // items of the library put into My Publications
	Present []Publication // already there
	Skipped []Publication
	Failed  []Publication
	// Known is PublicationOptions.Known with the papers now in the library.
	// Save it and pass it to the next run. Its strings are opaque.
	Known []string
}

// SyncPublications finds your papers on your ORCID record and on the web pages
// you name, and puts them into My Publications, which zotero.org shows to
// everyone on your profile. A paper already in the library is marked, not
// created again. One in the trash, or one Known says you removed, is left
// alone. It needs a user library, and write access unless DryRun is set.
//
// An item that shares only the title with a paper is marked only when one of
// its creators has the family name of an author of the paper, or Author.
// Otherwise the paper is added, or skipped when there is no name to compare or
// the names are only similar.
//
// Metadata comes from doi.org. No Zotero key is sent to it, to ORCID, or to a
// page. A paper that fails is reported in PublicationReport.Failed and the
// others carry on. The error is for what stops more than one paper: bad
// options, a source that cannot be read, or a refused write request.
func (c *Client) SyncPublications(ctx context.Context, o PublicationOptions) (PublicationReport, error) {
	rep := PublicationReport{Known: o.Known}
	if c.lib.Type != UserLibrary {
		return rep, ErrNotUserLib
	}
	if !o.DryRun {
		if err := c.checkWritable(); err != nil {
			return rep, err
		}
	}
	works, sourceErr := papers.Find(ctx, o.ORCID, o.URLs, o.Author)
	if len(works) == 0 {
		return rep, sourceErr
	}
	s, err := c.readPublications(ctx, o)
	if err != nil {
		return rep, errors.Join(sourceErr, err)
	}
	s.author = o.Author

	// Settle what the listing itself answers, then look up only the rest.
	var pending []papers.Work
	for _, w := range works {
		if !s.settle(w, false) {
			pending = append(pending, w)
		}
	}
	errs := papers.Resolve(ctx, pending)
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	// Papers that only a page lists and that lack the author's name are set
	// apart first, so that none of them is merged into one of the user's.
	var mine, others []papers.Work
	for i, w := range pending {
		switch {
		case errs[i] != nil:
			p := s.describe(w, -1)
			p.Err = errs[i]
			s.rep.Failed = append(s.rep.Failed, p)
		case w.FromPage && !w.Meta.IsBy(o.Author):
			others = append(others, w)
		default:
			mine = append(mine, w)
		}
	}
	// The versions of a paper share a title, which is known only now.
	for _, w := range papers.Merge(mine) {
		s.settle(w, true)
	}
	for _, w := range papers.Merge(others) {
		if verdict, i := s.decide(w); verdict != papers.Merged {
			p := s.describe(w, i)
			p.Reason = fmt.Sprintf("no creator has the family name %q", o.Author)
			s.rep.Skipped = append(s.rep.Skipped, p)
		}
	}

	if o.DryRun {
		for _, m := range s.marks {
			s.rep.Marked = append(s.rep.Marked, m.paper)
		}
		for _, a := range s.adds {
			s.rep.Added = append(s.rep.Added, a.paper)
		}
		return s.rep, sourceErr
	}
	writeErr := s.write(ctx, c)
	s.rep.Known = s.plan.Known()
	return s.rep, errors.Join(sourceErr, writeErr)
}

// PublicationLibrary names the library SyncPublications writes to, as the
// strings of PublicationReport.Known file it. Keep it with anything saved for
// one library, such as its ORCID iD. In local mode the library ID is always 0,
// so it asks Zotero for the server ID. It needs a user library.
func (c *Client) PublicationLibrary(ctx context.Context) (string, error) {
	if c.lib.Type != UserLibrary {
		return "", ErrNotUserLib
	}
	if !c.local {
		return "users/" + c.lib.ID, nil
	}
	id, err := c.localServerID(ctx)
	if err != nil {
		return "", err
	}
	return "local/" + id, nil
}

// publicationWrite is a paper waiting to be written, as plan entry entry.
type publicationWrite struct {
	entry int
	paper Publication
	data  ItemData // the new item; unused when marking
}

type publicationSync struct {
	author      string // PublicationOptions.Author
	plan        *papers.Plan
	items       []Item // the library's items, in the order the plan has them
	marks, adds []publicationWrite
	rep         PublicationReport
}

// readPublications loads the top-level items and the trash into a plan.
func (c *Client) readPublications(ctx context.Context, o PublicationOptions) (*publicationSync, error) {
	// Removals are remembered per library.
	scope, err := c.PublicationLibrary(ctx)
	if err != nil {
		// Without the library's name no removal would be recognized, and the
		// papers would come back. A dry run only shows them.
		if !o.DryRun {
			return nil, err
		}
		scope = "local"
	}
	s := &publicationSync{plan: papers.NewPlan(scope, o.Known), rep: PublicationReport{Known: o.Known}}
	for it, err := range c.Top(nil).All(ctx) {
		if err != nil {
			return nil, err
		}
		if isWork(it) {
			s.items = append(s.items, it)
			s.plan.InLibrary(paperID(it), string(it.Data.Fields["inPublications"]) == "true")
		}
	}
	for it, err := range c.Trash(nil).All(ctx) {
		if err != nil {
			return nil, err
		}
		if isWork(it) {
			s.plan.InTrash(paperID(it))
		}
	}
	return s, nil
}

// isWork reports whether it can be in My Publications on its own.
func isWork(it Item) bool {
	switch it.Data.ItemType {
	case "note", "attachment", "annotation":
		return false
	}
	return it.Data.ParentItem == ""
}

func paperID(it Item) papers.ID {
	d := it.Data
	return papers.ItemID(d.ItemType, d.Title, cmp.Or(it.Meta.ParsedDate, d.Date), d.Field("DOI"), d.Field("extra"), d.URL, d.Field("archiveID"))
}

func (s *publicationSync) decide(w papers.Work) (papers.Verdict, int) {
	return s.plan.Decide(w.ID, func(i int) (same, known bool) {
		item := papers.Meta{Creators: creatorsOf(s.items[i])}
		// Compared both ways, as either side may write a name as one.
		same = item.SharesCreator(w.Meta) || w.Meta.SharesCreator(item) || item.HasCreator(s.author)
		// Names that are only similar show neither that it is the paper nor that
		// it is not.
		given := papers.Meta{Creators: []papers.Creator{{Last: s.author}}}
		known = len(item.Creators) > 0 && (len(w.Meta.Creators) > 0 || s.author != "") &&
			!item.SimilarCreator(w.Meta) && !item.SimilarCreator(given)
		return same, known
	})
}

func creatorsOf(it Item) []papers.Creator {
	var out []papers.Creator
	for _, c := range it.Data.Creators {
		out = append(out, papers.Creator{Type: c.CreatorType, First: c.FirstName, Last: c.LastName, Name: c.Name})
	}
	return out
}

// firstAuthor is the first author's name, or "".
func firstAuthor(creators []papers.Creator) string {
	creators = papers.Meta{Creators: creators}.Authors()
	if len(creators) == 0 {
		return ""
	}
	c := creators[0]
	return cmp.Or(c.Name, strings.TrimSpace(c.First+" "+c.Last))
}

// describe names a paper in the report, from its source or its library item.
func (s *publicationSync) describe(w papers.Work, entry int) Publication {
	p := Publication{Title: w.Meta.Title, Year: papers.Year(w.Meta.Date), DOI: w.DOI, Author: firstAuthor(w.Meta.Creators)}
	if entry >= 0 && entry < len(s.items) {
		it := s.items[entry]
		p.Key = it.Key
		// The item's own details: it is the item that becomes public.
		p.Author = cmp.Or(firstAuthor(creatorsOf(it)), p.Author)
		p.Title = cmp.Or(it.Data.Title, p.Title)
		p.Year = cmp.Or(papers.Year(cmp.Or(it.Meta.ParsedDate, it.Data.Date)), p.Year)
	}
	p.Title = cmp.Or(p.Title, w.DOI)
	return p
}

// settle decides one paper. It reports false for a paper that first needs its
// metadata: a new one, one whose library item is in doubt, or one that only a
// web page says is yours.
func (s *publicationSync) settle(w papers.Work, lookedUp bool) bool {
	verdict, i := s.decide(w)
	p := s.describe(w, i)
	skip := func(reason string) {
		p.Reason = reason
		s.rep.Skipped = append(s.rep.Skipped, p)
	}
	switch verdict {
	case papers.Merged:
		return true
	case papers.Present:
		s.rep.Present = append(s.rep.Present, p)
		s.plan.RememberEntry(i)
		return true
	case papers.Removed:
		skip("added before and removed from My Publications since")
		return true
	case papers.Trashed:
		skip("in the trash")
		s.plan.Remember(w.ID)
		return true
	}
	if !lookedUp && (w.FromPage || verdict == papers.Add || verdict == papers.Unsure) {
		return false
	}
	if verdict == papers.Unsure {
		skip("the library has an item with this title, and no author shows it is the same paper; if it is yours, add it to My Publications in Zotero")
		return true
	}
	write := publicationWrite{entry: s.plan.Take(i, w.ID), paper: p}
	if verdict == papers.Mark {
		s.marks = append(s.marks, write)
		return true
	}
	write.data = publicationItem(w.Meta)
	s.adds = append(s.adds, write)
	return true
}

// publicationItem is the new item for a paper.
func publicationItem(m papers.Meta) ItemData {
	d := ItemData{ItemType: m.ItemType, Title: m.Title, AbstractNote: m.Abstract, Date: m.Date, URL: m.URL}
	for _, cr := range m.Creators {
		d.Creators = append(d.Creators, Creator{CreatorType: cr.Type, FirstName: cr.First, LastName: cr.Last, Name: cr.Name})
	}
	// SetField fails only for typed fields and values that cannot be encoded.
	for name, value := range m.Fields {
		_ = d.SetField(name, value)
	}
	_ = d.SetField("inPublications", true)
	return d
}

// write marks and creates the planned papers and reports each one.
func (s *publicationSync) write(ctx context.Context, c *Client) error {
	marked := make([]Item, len(s.marks))
	for i, m := range s.marks {
		marked[i] = s.items[m.entry]
	}
	res, markErr := c.patchItems(ctx, marked, nil, func(Item) (map[string]any, bool) {
		return map[string]any{"inPublications": true}, true
	})
	s.record(res, markErr, s.marks, &s.rep.Marked)

	datas := make([]ItemData, len(s.adds))
	for i, a := range s.adds {
		datas[i] = a.data
	}
	res, addErr := c.CreateItems(ctx, datas)
	s.record(res, addErr, s.adds, &s.rep.Added)
	return cmp.Or(markErr, addErr)
}

func (s *publicationSync) record(res WriteResult, err error, writes []publicationWrite, done *[]Publication) {
	for i, w := range writes {
		p := w.paper
		key, ok := res.Success[i]
		if !ok {
			key, ok = res.Unchanged[i]
		}
		if ok {
			p.Key = cmp.Or(key, p.Key)
			*done = append(*done, p)
			s.plan.RememberEntry(w.entry)
			continue
		}
		if f, refused := res.Failed[i]; refused {
			p.Err = fmt.Errorf("zotero: %d %s", f.Code, f.Message)
		} else {
			p.Err = cmp.Or(err, errors.New("zotero: the write result does not mention this paper"))
		}
		s.rep.Failed = append(s.rep.Failed, p)
	}
}
