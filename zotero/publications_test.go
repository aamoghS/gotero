package zotero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aamoghS/gotero/v3/internal/papers"
)

type orcidPaper struct {
	kind, title, year, url string
	dois                   []string
}

func orcidRecord(works ...orcidPaper) string {
	var groups []any
	for _, w := range works {
		ids := []any{}
		for _, d := range w.dois {
			ids = append(ids, map[string]any{"external-id-type": "doi", "external-id-value": d, "external-id-relationship": "self"})
		}
		groups = append(groups, map[string]any{"work-summary": []any{map[string]any{
			"type": w.kind, "title": map[string]any{"title": map[string]any{"value": w.title}}, "url": map[string]any{"value": w.url},
			"publication-date": map[string]any{"year": map[string]any{"value": w.year}}, "external-ids": map[string]any{"external-id": ids},
		}}})
	}
	b, _ := json.Marshal(map[string]any{"group": groups})
	return string(b)
}

func cslRecord(kind, title, family string, year int) string {
	b, _ := json.Marshal(map[string]any{"type": kind, "title": title, "container-title": "Journal",
		"author": []any{map[string]any{"given": "Jane", "family": family}}, "issued": map[string]any{"date-parts": []any{[]any{year}}}})
	return string(b)
}

// sources stands in for ORCID, doi.org and a publications page.
type sources struct {
	orcid      string
	csl        map[string]string // by lower-case DOI
	page       string
	pageStatus int
	url        string
	rec        recorder
}

func serveSources(t *testing.T, s *sources) *sources {
	t.Helper()
	srv := httptest.NewServer(s.rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		switch path := r.URL.Path; {
		case strings.HasPrefix(path, "/v3.0/"):
			fmt.Fprint(w, s.orcid)
		case path == "/robots.txt":
			http.NotFound(w, r)
		case path == "/pubs":
			if s.pageStatus != 0 {
				w.WriteHeader(s.pageStatus)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, s.page)
		default:
			body, ok := s.csl[strings.ToLower(path[1:])]
			if !ok {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	oldORCID, oldDOI, oldSleep := papers.ORCIDURL, papers.DOIURL, papers.Sleep
	t.Cleanup(func() { papers.ORCIDURL, papers.DOIURL, papers.Sleep = oldORCID, oldDOI, oldSleep })
	papers.ORCIDURL, papers.DOIURL = srv.URL, srv.URL
	papers.Sleep = func(context.Context, time.Duration) error { return nil }
	s.url = srv.URL
	return s
}

// fakeZotero is a user library that records its writes.
type fakeZotero struct {
	top, trash []any
	refuse     string // title of an item whose write fails
	status     int    // non-zero answers every write with this status
	noID       int    // how many requests for the server ID fail first
	rec        recorder
	written    []map[string]any
}

func (z *fakeZotero) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	z.rec.wrap(func(w http.ResponseWriter, r *http.Request) {
		if z.noID > 0 && !strings.Contains(r.URL.Path, "/items") {
			z.noID--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Zotero-Server-ID", "SRV1")
		list := func(items []any) {
			w.Header().Set("Total-Results", strconv.Itoa(len(items)))
			writeJSON(w, http.StatusOK, append([]any{}, items...))
		}
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/items/top"):
			list(z.top)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/items/trash"):
			list(z.trash)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/items"):
			if z.status != 0 {
				w.WriteHeader(z.status)
				return
			}
			var objs []map[string]any
			_ = json.NewDecoder(r.Body).Decode(&objs)
			success, failed := map[string]string{}, map[string]any{}
			for i, o := range objs {
				if z.refuse != "" && o["title"] == z.refuse {
					failed[strconv.Itoa(i)] = map[string]any{"code": 400, "message": "no such field"}
					continue
				}
				z.written = append(z.written, o)
				key, _ := o["key"].(string)
				if key == "" {
					key = fmt.Sprintf("NEWKEY%02d", len(z.written))
				}
				success[strconv.Itoa(i)] = key
			}
			writeJSON(w, http.StatusOK, map[string]any{"success": success, "failed": failed})
		}
	})(w, r)
}

func libraryItem(key string, version int, data map[string]any) any {
	d := map[string]any{"key": key, "version": version, "itemType": "journalArticle"}
	maps.Copy(d, data)
	return map[string]any{"key": key, "version": version, "data": d}
}

// by is the creators of a library item with these family names.
func by(family ...string) []any {
	out := []any{}
	for _, f := range family {
		out = append(out, map[string]any{"creatorType": "author", "firstName": "A", "lastName": f})
	}
	return out
}

func syncEnv(t *testing.T, z *fakeZotero, opts ...Option) *testEnv {
	t.Helper()
	return newEnvFor(t, Library{Type: UserLibrary, ID: "7"}, z, opts...)
}

func titles(ps []Publication) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Title)
	}
	slices.Sort(out)
	return out
}

func wantTitles(t *testing.T, what string, got []Publication, want ...string) {
	t.Helper()
	slices.Sort(want)
	if !slices.Equal(titles(got), append([]string{}, want...)) {
		t.Errorf("%s = %q, want %q", what, titles(got), want)
	}
}

const testORCID = "0000-0002-1825-0097"

func TestSyncPublicationsAddsMarksAndSkips(t *testing.T) {
	s := serveSources(t, &sources{
		orcid: orcidRecord(
			orcidPaper{kind: "journal-article", title: "New paper", year: "2021", dois: []string{"10.1000/new"}},
			orcidPaper{kind: "journal-article", title: "Marked paper", year: "2020", dois: []string{"10.1000/MARK"}},
			orcidPaper{kind: "journal-article", title: "Present paper", year: "2019", dois: []string{"10.1000/present"}},
			orcidPaper{kind: "journal-article", title: "Trashed paper", year: "2018", dois: []string{"10.1000/trash"}},
			orcidPaper{kind: "conference-poster", title: "Sea Poster", year: "2019", url: "https://example.org/p"},
			orcidPaper{kind: "book", title: "Old Book!", year: "1999"},
		),
		csl: map[string]string{"10.1000/new": cslRecord("journal-article", "New Paper", "Doe", 2021)},
	})
	z := &fakeZotero{
		top: []any{
			libraryItem("MARKKEY1", 5, map[string]any{"title": "Marked paper", "DOI": "https://doi.org/10.1000/mark"}),
			libraryItem("HAVEKEY1", 6, map[string]any{"title": "Something else", "extra": "DOI: 10.1000/Present", "inPublications": true}),
			libraryItem("BOOKKEY1", 7, map[string]any{"title": "old book", "itemType": "book", "date": "May 1999", "creators": by("Doe")}),
			libraryItem("NOTEKEY1", 8, map[string]any{"title": "Sea Poster", "itemType": "note"}),
		},
		trash: []any{libraryItem("BINKEY01", 9, map[string]any{"title": "x", "DOI": "10.1000/trash"})},
	}
	env := syncEnv(t, z)

	rep, err := env.SyncPublications(t.Context(), PublicationOptions{ORCID: "https://orcid.org/" + testORCID, Author: "Doe"})
	if err != nil {
		t.Fatal(err)
	}
	wantTitles(t, "Added", rep.Added, "New Paper", "Sea Poster")
	wantTitles(t, "Marked", rep.Marked, "Marked paper", "old book")
	wantTitles(t, "Present", rep.Present, "Something else")
	wantTitles(t, "Skipped", rep.Skipped, "Trashed paper")
	wantTitles(t, "Failed", rep.Failed)
	if len(rep.Skipped) == 1 && rep.Skipped[0].Reason != "in the trash" {
		t.Errorf("reason %q", rep.Skipped[0].Reason)
	}
	if len(rep.Known) != 6 {
		t.Errorf("Known %q", rep.Known)
	}

	byTitle := map[string]map[string]any{}
	var marks []string
	for _, o := range z.written {
		if key, ok := o["key"].(string); ok && key != "" {
			b, _ := json.Marshal(o)
			marks = append(marks, string(b))
			continue
		}
		byTitle[o["title"].(string)] = o
	}
	slices.Sort(marks)
	want := []string{`{"inPublications":true,"key":"BOOKKEY1","version":7}`, `{"inPublications":true,"key":"MARKKEY1","version":5}`}
	if !slices.Equal(marks, want) {
		t.Errorf("marks %q", marks)
	}
	p := byTitle["New Paper"]
	if p["itemType"] != "journalArticle" || p["DOI"] != "10.1000/new" || p["inPublications"] != true || p["publicationTitle"] != "Journal" ||
		p["date"] != "2021" || p["url"] != "https://doi.org/10.1000/new" || !strings.Contains(fmt.Sprint(p["creators"]), "lastName:Doe") {
		t.Errorf("created %v", p)
	}
	poster := byTitle["Sea Poster"]
	if poster["itemType"] != "presentation" || poster["date"] != "2019" || poster["url"] != "https://example.org/p" || poster["inPublications"] != true {
		t.Errorf("created %v", poster)
	}

	for _, r := range s.rec.all() {
		if r.Header.Get("Zotero-API-Key") != "" || strings.Contains(fmt.Sprint(r.Header, r.Query), testKey) {
			t.Fatalf("the Zotero key reached %s", r.Path)
		}
		if strings.HasPrefix(r.Path, "/10.") && r.Path != "/10.1000/new" {
			t.Errorf("looked up %s, which the library already answers for", r.Path)
		}
	}
}

func TestSyncPublicationsLeavesRemovedPapersRemoved(t *testing.T) {
	serveSources(t, &sources{
		orcid: orcidRecord(
			orcidPaper{kind: "journal-article", title: "A", year: "2021", dois: []string{"10.1000/a"}},
			orcidPaper{kind: "journal-article", title: "B", year: "2020", dois: []string{"10.1000/b"}},
		),
		csl: map[string]string{"10.1000/a": cslRecord("journal-article", "A", "Doe", 2021), "10.1000/b": cslRecord("journal-article", "B", "Doe", 2020)},
	})
	first, err := syncEnv(t, &fakeZotero{}).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID})
	if err != nil || len(first.Added) != 2 {
		t.Fatalf("first run: %+v, %v", first, err)
	}

	// The user took A out of My Publications and deleted B for good.
	z := &fakeZotero{top: []any{libraryItem("AAAAKEY1", 3, map[string]any{"title": "A", "DOI": "10.1000/a"})}}
	second, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, Known: first.Known})
	if err != nil {
		t.Fatal(err)
	}
	wantTitles(t, "Skipped", second.Skipped, "A", "B")
	if len(z.written) != 0 || !slices.Equal(second.Known, first.Known) {
		t.Errorf("wrote %v, Known %q", z.written, second.Known)
	}

	// What one account removed says nothing about another.
	other := newEnvFor(t, Library{Type: UserLibrary, ID: "8"}, &fakeZotero{})
	rep, err := other.SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, Known: first.Known})
	if err != nil || len(rep.Added) != 2 || len(rep.Known) != 4 {
		t.Fatalf("other account: %+v, %v", rep, err)
	}
}

func TestSyncPublicationsMergesVersionsAndLeavesOutOtherPeople(t *testing.T) {
	s := serveSources(t, &sources{
		orcid: orcidRecord(orcidPaper{kind: "preprint", title: "Waves", year: "2020", dois: []string{"10.48550/arXiv.2001.00001"}}),
		page: `<a href="https://doi.org/10.1000/waves">published</a> <a href="https://arxiv.org/abs/2001.00001v2">arXiv</a>
		  <a href="https://doi.org/10.1000/other">cited</a> <a href="https://doi.org/10.1000/shelf">cited, in the library</a>`,
		csl: map[string]string{
			"10.1000/waves":             cslRecord("journal-article", "Waves", "Döe", 2021),
			"10.48550/arxiv.2001.00001": cslRecord("article", "Waves", "Doe", 2020),
			"10.1000/other":             cslRecord("journal-article", "Other work", "Smith", 2021),
			"10.1000/shelf":             cslRecord("journal-article", "On the shelf", "Smith", 2000),
		},
	})
	z := &fakeZotero{top: []any{libraryItem("SHELF001", 2, map[string]any{"title": "On the shelf", "DOI": "10.1000/shelf"})}}
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, URLs: []string{s.url + "/pubs"}, Author: "doe"})
	if err != nil {
		t.Fatal(err)
	}
	wantTitles(t, "Added", rep.Added, "Waves")
	wantTitles(t, "Marked", rep.Marked)
	wantTitles(t, "Skipped", rep.Skipped, "Other work", "On the shelf")
	wantTitles(t, "Failed", rep.Failed)
	if len(z.written) != 1 || z.written[0]["DOI"] != "10.1000/waves" {
		t.Errorf("wrote %v", z.written)
	}
	for _, p := range rep.Skipped {
		if !strings.Contains(p.Reason, `"doe"`) {
			t.Errorf("reason %q", p.Reason)
		}
	}
	if len(rep.Known) != 1 || !strings.Contains(rep.Known[0], "10.1000/waves") || !strings.Contains(rep.Known[0], "10.48550/arxiv.2001.00001") {
		t.Errorf("Known %q", rep.Known)
	}
}

func TestSyncPublicationsCarriesOnPastAFailedPaper(t *testing.T) {
	serveSources(t, &sources{
		orcid: orcidRecord(
			orcidPaper{kind: "journal-article", title: "Gone", dois: []string{"10.1000/gone"}},
			orcidPaper{kind: "report", title: "Rejected"},
			orcidPaper{kind: "report", title: "Fine"},
		),
	})
	z := &fakeZotero{refuse: "Rejected"}
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID})
	if err != nil {
		t.Fatal(err)
	}
	wantTitles(t, "Added", rep.Added, "Fine")
	wantTitles(t, "Failed", rep.Failed, "Gone", "Rejected")
	for _, p := range rep.Failed {
		if p.Err == nil {
			t.Errorf("%s has no error", p.Title)
		}
	}
	if len(rep.Known) != 1 {
		t.Errorf("only the paper that was added is remembered: %q", rep.Known)
	}
}

func TestSyncPublicationsReturnsARefusedWrite(t *testing.T) {
	serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "report", title: "Fine"})})
	rep, err := syncEnv(t, &fakeZotero{status: http.StatusForbidden}).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID})
	if !errors.Is(err, ErrForbidden) || len(rep.Failed) != 1 || len(rep.Added) != 0 || len(rep.Known) != 0 {
		t.Fatalf("got %+v, %v", rep, err)
	}
}

func TestSyncPublicationsDryRunWritesNothing(t *testing.T) {
	serveSources(t, &sources{orcid: orcidRecord(
		orcidPaper{kind: "report", title: "New"},
		orcidPaper{kind: "report", title: "Shelf"},
	)})
	z := &fakeZotero{top: []any{libraryItem("SHELF001", 2, map[string]any{"title": "Shelf", "creators": by("Doe")})}}
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, Author: "Doe", DryRun: true, Known: []string{"users/1 {}"}})
	if err != nil {
		t.Fatal(err)
	}
	wantTitles(t, "Added", rep.Added, "New")
	wantTitles(t, "Marked", rep.Marked, "Shelf")
	for _, r := range z.rec.all() {
		if r.Method != http.MethodGet {
			t.Errorf("dry run sent %s %s", r.Method, r.Path)
		}
	}
	if !slices.Equal(rep.Known, []string{"users/1 {}"}) {
		t.Errorf("Known %q", rep.Known)
	}
}

func TestSyncPublicationsKeepsTheOtherSourceWhenOneFails(t *testing.T) {
	s := serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "report", title: "New"}), pageStatus: http.StatusForbidden})
	rep, err := syncEnv(t, &fakeZotero{}).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, URLs: []string{s.url + "/pubs"}, Author: "Doe"})
	if err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("got %v", err)
	}
	wantTitles(t, "Added", rep.Added, "New")
}

func TestSyncPublicationsRefusals(t *testing.T) {
	s := serveSources(t, &sources{orcid: orcidRecord()})
	z := &fakeZotero{}
	user := syncEnv(t, z)
	for name, o := range map[string]PublicationOptions{
		"no source":          {},
		"bad ORCID":          {ORCID: "0000-0002-1825-0098"},
		"page without name":  {URLs: []string{s.url + "/pubs"}},
		"name of no letters": {URLs: []string{s.url + "/pubs"}, Author: " - "},
		"scholar":            {URLs: []string{"https://scholar.google.com/x"}, Author: "Doe"},
	} {
		if _, err := user.SyncPublications(t.Context(), o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := newEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID}); !errors.Is(err, ErrNotUserLib) {
		t.Errorf("group: %v", err)
	}
	if _, err := syncEnv(t, z, WithLocal()).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	if n := z.rec.count() + s.rec.count(); n != 0 {
		t.Errorf("%d requests sent", n)
	}
}

func TestSyncPublicationsThroughTheLocalAPI(t *testing.T) {
	serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "report", title: "New"})})
	z := &fakeZotero{}
	rep, err := syncEnv(t, z, WithLocalKey("local-key")).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID})
	if err != nil || len(rep.Added) != 1 {
		t.Fatalf("got %+v, %v", rep, err)
	}
	if len(rep.Known) != 1 || !strings.HasPrefix(rep.Known[0], "local/SRV1 ") {
		t.Errorf("Known %q", rep.Known)
	}
	last := z.rec.all()[z.rec.count()-1]
	if last.Path != "/users/0/items" || last.Header.Get("Zotero-API-Key") != "local-key" || last.Header.Get("Zotero-Server-ID") != "SRV1" {
		t.Errorf("write %s %v", last.Path, last.Header)
	}
}

// Removals are filed by server ID. When it cannot be read, a removed paper must
// not come back.
func TestSyncPublicationsKeepsRemovalsWithoutTheServerID(t *testing.T) {
	serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "report", title: "New"})})
	o := PublicationOptions{ORCID: testORCID}
	rep, err := syncEnv(t, &fakeZotero{}, WithLocalKey("local-key")).SyncPublications(t.Context(), o)
	if err != nil || len(rep.Known) != 1 {
		t.Fatalf("got %+v, %v", rep, err)
	}
	o.Known = rep.Known
	z := &fakeZotero{noID: 1}
	again, err := syncEnv(t, z, WithLocalKey("local-key")).SyncPublications(t.Context(), o)
	if err == nil || len(z.written) != 0 || !slices.Equal(again.Known, rep.Known) {
		t.Errorf("got %+v, %v, wrote %v", again, err, z.written)
	}
}

// A page often names a paper twice, by DOI and by arXiv link. Their titles,
// which tie them together, are known only after the lookups.
func TestSyncPublicationsReportsAPagePaperOnce(t *testing.T) {
	s := serveSources(t, &sources{
		page: `<a href="https://doi.org/10.1000/cited">x</a> <a href="https://arxiv.org/abs/2001.00002">x</a>`,
		csl: map[string]string{
			"10.1000/cited":             cslRecord("journal-article", "Cited", "Smith", 2021),
			"10.48550/arxiv.2001.00002": cslRecord("article", "Cited", "Smith", 2020),
		},
	})
	rep, err := syncEnv(t, &fakeZotero{}).SyncPublications(t.Context(), PublicationOptions{URLs: []string{s.url + "/pubs"}, Author: "Doe"})
	if err != nil {
		t.Fatal(err)
	}
	wantTitles(t, "Skipped", rep.Skipped, "Cited")
	wantTitles(t, "Added", rep.Added)
}

// Someone else's paper under the title of yours is not yours.
func TestSyncPublicationsNeverSwapsInAnotherAuthorsPaper(t *testing.T) {
	s := serveSources(t, &sources{
		orcid: orcidRecord(orcidPaper{kind: "report", title: "Introduction", year: "2021"}),
		page:  `<a href="https://doi.org/10.1000/theirs">x</a>`,
		csl:   map[string]string{"10.1000/theirs": cslRecord("journal-article", "Introduction", "Smith", 2021)},
	})
	z := &fakeZotero{}
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, URLs: []string{s.url + "/pubs"}, Author: "Doe"})
	if err != nil || len(rep.Added) != 1 || len(z.written) != 1 {
		t.Fatalf("got %+v, %v", rep, err)
	}
	if z.written[0]["itemType"] != "report" || z.written[0]["DOI"] != nil {
		t.Errorf("wrote %v", z.written[0])
	}
}

// Your own paper, without a DOI on ORCID, takes the details of the page's DOI.
func TestSyncPublicationsTakesTheDOIAPageGivesYourPaper(t *testing.T) {
	s := serveSources(t, &sources{
		orcid: orcidRecord(orcidPaper{kind: "report", title: "Reefs", year: "2021"}),
		page:  `<a href="https://doi.org/10.1000/reefs">x</a>`,
		csl:   map[string]string{"10.1000/reefs": cslRecord("journal-article", "Reefs", "Doe", 2021)},
	})
	z := &fakeZotero{}
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, URLs: []string{s.url + "/pubs"}, Author: "Doe"})
	if err != nil || len(rep.Added) != 1 || len(z.written) != 1 || z.written[0]["DOI"] != "10.1000/reefs" {
		t.Fatalf("got %+v, %v, wrote %v", rep, err, z.written)
	}
}

// A title is not proof: making a stranger's item public needs a DOI or an
// author in common.
// The item is what becomes public, whatever the source calls it.
func TestSyncPublicationsReportsTheItemItMarks(t *testing.T) {
	serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "journal-article", title: "My Paper", year: "2020", dois: []string{"10.1000/mistyped"}})})
	z := &fakeZotero{top: []any{libraryItem("ITEMKEY1", 4, map[string]any{
		"title": "A Stranger's Paper", "date": "1999", "DOI": "10.1000/mistyped", "creators": by("Smith")})}}
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, DryRun: true})
	if err != nil || len(rep.Marked) != 1 {
		t.Fatalf("got %+v, %v", rep, err)
	}
	if p := rep.Marked[0]; p.Title != "A Stranger's Paper" || p.Year != "1999" || p.Author != "A Smith" {
		t.Errorf("reported %+v, want the item's own title, year and author", p)
	}
}

func TestSyncPublicationsMarksOnATitleOnlyWithAnAuthorInCommon(t *testing.T) {
	chapter := orcidPaper{kind: "book-chapter", title: "Introduction", year: "2019"}
	preprint := orcidPaper{kind: "preprint", title: "Attention", year: "2024", dois: []string{"10.48550/arXiv.2401.00001"}}
	records := map[string]string{"10.48550/arxiv.2401.00001": cslRecord("article", "Attention", "Doe", 2024)}
	for name, tt := range map[string]struct {
		work      orcidPaper
		item      map[string]any
		author    string
		want      string // added, marked or skipped
		firstName string // Publication.Author
	}{
		"stranger, paper without DOI":  {chapter, map[string]any{"date": "2019", "DOI": "10.1000/theirs", "creators": by("Smith")}, "", "skipped", ""},
		"stranger, the name was given": {chapter, map[string]any{"date": "2019", "DOI": "10.1000/theirs", "creators": by("Smith")}, "Doe", "added", ""},
		"item without creators":        {chapter, map[string]any{"date": "2019"}, "Doe", "skipped", ""},
		"stranger's older article":     {preprint, map[string]any{"date": "2007", "creators": by("Smith")}, "", "added", "Jane Doe"},
		"the record's author":          {preprint, map[string]any{"date": "2024", "creators": by("Roe", "Doe")}, "", "marked", "A Roe"},
		"the name that was given":      {chapter, map[string]any{"date": "2019", "creators": by("Döe")}, "doe", "marked", "A Döe"},
	} {
		t.Run(name, func(t *testing.T) {
			serveSources(t, &sources{orcid: orcidRecord(tt.work), csl: records})
			tt.item["title"] = tt.work.title
			z := &fakeZotero{top: []any{libraryItem("ITEMKEY1", 4, tt.item)}}
			rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, Author: tt.author})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]Publication{"added": rep.Added, "marked": rep.Marked, "skipped": rep.Skipped}
			if len(got[tt.want]) != 1 || len(rep.Added)+len(rep.Marked)+len(rep.Skipped) != 1 {
				t.Fatalf("want one paper %s, got %+v", tt.want, rep)
			}
			p := got[tt.want][0]
			if p.Author != tt.firstName {
				t.Errorf("Author %q, want %q", p.Author, tt.firstName)
			}
			switch tt.want {
			case "skipped":
				if !strings.Contains(p.Reason, "same title") && !strings.Contains(p.Reason, "this title") || len(z.written) != 0 || len(rep.Known) != 0 {
					t.Errorf("reason %q, wrote %v, Known %q", p.Reason, z.written, rep.Known)
				}
			case "added":
				if len(z.written) != 1 || z.written[0]["key"] != nil {
					t.Errorf("want a new item, wrote %v", z.written)
				}
			case "marked":
				if len(z.written) != 1 || z.written[0]["key"] != "ITEMKEY1" {
					t.Errorf("want ITEMKEY1 marked, wrote %v", z.written)
				}
			}
		})
	}
}

// An item with the paper's DOI is the paper, wherever it comes in the listing.
func TestSyncPublicationsPrefersTheItemWithTheDOI(t *testing.T) {
	const title = "Deep learning: a survey"
	serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "journal-article", title: title, year: "2020", dois: []string{"10.1000/mine"}}),
		csl: map[string]string{"10.1000/mine": cslRecord("journal-article", title, "Wang", 2020)}})
	z := &fakeZotero{top: []any{
		libraryItem("STRANGER", 9, map[string]any{"title": title, "date": "2020", "creators": by("Wang")}),
		libraryItem("EXACTDOI", 4, map[string]any{"title": title, "date": "2020", "DOI": "10.1000/mine", "creators": by("Wang")}),
	}}
	// With Author the stranger's item matches by title before anything is looked up.
	rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, Author: "Wang"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Marked) != 1 || rep.Marked[0].Key != "EXACTDOI" || len(z.written) != 1 || z.written[0]["key"] != "EXACTDOI" {
		t.Fatalf("marked %+v, wrote %v", rep.Marked, z.written)
	}
}

// The user's own paper must not be added again because a name is written
// differently, and a name that is only similar proves nothing.
func TestSyncPublicationsNamesWrittenDifferently(t *testing.T) {
	person := func(family string, extra ...string) map[string]any {
		p := map[string]any{"given": "Jane", "family": family}
		for i := 0; i < len(extra); i += 2 {
			p[extra[i]] = extra[i+1]
		}
		return p
	}
	named := func(name string) []any { return []any{map[string]any{"creatorType": "author", "name": name}} }
	const title = "Deep learning: a survey"
	for name, tt := range map[string]struct {
		record map[string]any // the author on the DOI record, if it has one
		item   []any          // the creators of the library item
		author string
		want   string // added, marked or skipped
	}{
		"record with a single name":  {map[string]any{"literal": "Jane Doe"}, by("Doe"), "", "marked"},
		"umlaut spelled out":         {person("Mueller"), by("Müller"), "", "skipped"},
		"umlaut in the record":       {person("Müller"), by("Mueller"), "", "skipped"},
		"particle left off the item": {person("van der Berg"), by("Berg"), "", "skipped"},
		"particle only on the item":  {person("Berg"), by("van der Berg"), "", "skipped"},
		"particle in its own field":  {person("Berg", "non-dropping-particle", "van der"), by("van der Berg"), "", "marked"},
		"dropping particle":          {person("Beethoven", "dropping-particle", "van"), by("van Beethoven"), "", "marked"},
		"particle with a hyphen":     {person("Kindi", "non-dropping-particle", "al-"), by("al-Kindi"), "", "marked"},
		"-author spelled out":        {nil, by("Müller"), "Mueller", "skipped"},
		"two different groups":       {map[string]any{"literal": "CMS Collaboration"}, named("ATLAS Collaboration"), "", "added"},
		"a different name":           {person("Doe"), by("Smith"), "", "added"},
	} {
		t.Run(name, func(t *testing.T) {
			csl := map[string]any{"type": "journal-article", "title": title, "issued": map[string]any{"date-parts": []any{[]any{2020}}}}
			if tt.record != nil {
				csl["author"] = []any{tt.record}
			}
			record, err := json.Marshal(csl)
			if err != nil {
				t.Fatal(err)
			}
			serveSources(t, &sources{orcid: orcidRecord(orcidPaper{kind: "journal-article", title: title, year: "2020", dois: []string{"10.1000/mine"}}),
				csl: map[string]string{"10.1000/mine": string(record)}})
			z := &fakeZotero{top: []any{libraryItem("ITEMKEY1", 4, map[string]any{"title": title, "date": "2020", "creators": tt.item})}}
			rep, err := syncEnv(t, z).SyncPublications(t.Context(), PublicationOptions{ORCID: testORCID, Author: tt.author})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]int{"added": len(rep.Added), "marked": len(rep.Marked), "skipped": len(rep.Skipped)}
			wrote := map[string]int{"added": 1, "marked": 1, "skipped": 0}
			if got[tt.want] != 1 || got["added"]+got["marked"]+got["skipped"] != 1 || len(z.written) != wrote[tt.want] {
				t.Fatalf("want one paper %s, got %+v", tt.want, rep)
			}
		})
	}
}
