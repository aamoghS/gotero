package papers

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestParseORCIDChecksTheChecksum(t *testing.T) {
	for in, want := range map[string]string{
		"0000-0002-1825-0097":                   "0000-0002-1825-0097",
		"https://orcid.org/0000-0002-1825-0097": "0000-0002-1825-0097",
		"http://orcid.org/0000-0002-1825-0097/": "0000-0002-1825-0097",
		" orcid.org/0000-0002-1694-233x ":       "0000-0002-1694-233X",
	} {
		got, err := ParseORCID(in)
		if err != nil || got != want {
			t.Errorf("ParseORCID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0000-0002-1825-0098", "0000-0002-1694-2331", "0000000218250097", "0000-0002-1825-009", "https://example.org/0000-0002-1825-0097", "0000-0002-1825-0097/works"} {
		if got, err := ParseORCID(in); err == nil {
			t.Errorf("ParseORCID(%q) = %q, want an error", in, got)
		}
	}
}

const orcidWorks = `{"group":[
 {"external-ids":{"external-id":[]},"work-summary":[
  {"display-index":"5","type":"preprint","title":{"title":{"value":"Ocean <i>waves</i>"}},"publication-date":{"year":{"value":"2020"}},
   "external-ids":{"external-id":[{"external-id-type":"doi","external-id-value":"10.48550/arXiv.2001.00001","external-id-relationship":"self"}]}},
  {"display-index":"1","type":"journal-article","title":{"title":{"value":"Ocean waves"}},"publication-date":{"year":{"value":"2021"},"month":{"value":"03"},"day":null},
   "external-ids":{"external-id":[
    {"external-id-type":"issn","external-id-value":"0264-3561","external-id-relationship":"part-of"},
    {"external-id-type":"doi","external-id-value":"10.9999/book","external-id-relationship":"part-of"},
    {"external-id-type":"doi","external-id-value":"https://doi.org/10.1000/Waves","external-id-relationship":"self"}]}}]},
 {"work-summary":[
  {"type":"conference-poster","display-index":"2","title":{"title":{"value":"A poster"}},"url":{"value":"https://example.org/poster"},"journal-title":{"value":"Proc. Sea"},
   "publication-date":{"year":{"value":"2019"},"month":{"value":"7"},"day":{"value":"2"}},"external-ids":null},
  {"type":"other","display-index":"1","title":{"title":{"value":"ignored duplicate"}}}]},
 {"work-summary":[{"type":"data-set","title":null,"url":{"value":"javascript:alert(1)"}}]},
 {"work-summary":[{"type":"software","title":{"title":{"value":"Tool"}},"url":{"value":"javascript:alert(1)"}}]}
]}`

func TestWorksTakesOnePaperPerGroupAndPrefersThePublishedVersion(t *testing.T) {
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3.0/0000-0002-1825-0097/works" || r.Header.Get("Accept") != "application/json" {
			t.Errorf("request %s %v", r.URL, r.Header)
		}
		fmt.Fprint(w, orcidWorks)
	}))
	works, err := Works(t.Context(), "0000-0002-1825-0097")
	if err != nil {
		t.Fatal(err)
	}
	if len(works) != 3 {
		t.Fatalf("got %d works: %+v", len(works), works)
	}
	w := works[0]
	if w.DOI != "10.1000/Waves" || !slices.Equal(w.ID.DOIs, []string{"10.1000/waves", "10.48550/arxiv.2001.00001"}) ||
		w.ID.Preprint || w.Meta.ItemType != "journalArticle" || w.Meta.Title != "Ocean waves" || w.Meta.Date != "2021-03" || w.ID.Year != "2021" || w.FromPage {
		t.Fatalf("group 0: %+v", w)
	}
	p := works[1]
	if p.DOI != "" || p.Meta.ItemType != "presentation" || p.Meta.Title != "A poster" || p.Meta.Date != "2019-07-02" || p.Meta.URL != "https://example.org/poster" || p.ID.Title != "aposter" {
		t.Fatalf("group 1: %+v", p)
	}
	if works[2].Meta.URL != "" || works[2].Meta.ItemType != "computerProgram" {
		t.Fatalf("a javascript URL must be dropped: %+v", works[2].Meta)
	}
}

func TestWorksReportsAnUnknownRecord(t *testing.T) {
	serve(t, http.NotFoundHandler())
	if _, err := Works(t.Context(), "0000-0002-1825-0097"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("got %v", err)
	}
}

func TestSearchAuthorsQuotesTheName(t *testing.T) {
	var query string
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3.0/expanded-search/" || r.URL.Query().Get("rows") != "10" {
			t.Errorf("request %s", r.URL)
		}
		query = r.URL.Query().Get("q")
		fmt.Fprint(w, `{"expanded-result":[
		 {"orcid-id":"0000-0002-1825-0097","given-names":"Josiah","family-names":"Carberry","credit-name":null,"email":["j@example.org"],"institution-name":["Brown University","Wesleyan University"]},
		 {"orcid-id":"not-an-id","given-names":"Bad"},
		 {"orcid-id":"0000-0002-1694-233X","given-names":"J","family-names":"C","credit-name":"J. Carberry","institution-name":[]}],"num-found":3}`)
	}))
	got, err := SearchAuthors(t.Context(), `Jo"si\ah`, "O'Brien) OR x:(y")
	if err != nil {
		t.Fatal(err)
	}
	if want := `given-names:"Jo\"si\\ah" AND family-name:"O'Brien) OR x:(y"`; query != want {
		t.Fatalf("query %s, want %s", query, want)
	}
	if len(got) != 2 || got[0].ID != "0000-0002-1825-0097" || got[0].Name != "Josiah Carberry" || len(got[0].Institutions) != 2 || got[1].Name != "J. Carberry" {
		t.Fatalf("got %+v", got)
	}
}

func TestSearchAuthorsWithNoHit(t *testing.T) {
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"expanded-result":null,"num-found":0}`) }))
	if got, err := SearchAuthors(t.Context(), "A", "B"); err != nil || len(got) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
}
