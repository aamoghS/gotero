package papers

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// lookup answers one DOI request with body and returns what Lookup made of it.
func lookup(t *testing.T, body string) Meta {
	t.Helper()
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/vnd.citationstyles.csl+json" {
			t.Errorf("accept %q", r.Header.Get("Accept"))
		}
		_, _ = w.Write([]byte(body))
	}))
	m, err := Lookup(t.Context(), "10.1000/x", "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func fixture(t *testing.T, name string) Meta {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return lookup(t, string(b))
}

func check(t *testing.T, m Meta, itemType, title, date string, fields map[string]string) {
	t.Helper()
	if m.ItemType != itemType || m.Title != title || m.Date != date {
		t.Errorf("got %s %q %q, want %s %q %q", m.ItemType, m.Title, m.Date, itemType, title, date)
	}
	for k, v := range fields {
		if m.Fields[k] != v {
			t.Errorf("%s: field %s = %q, want %q", itemType, k, m.Fields[k], v)
		}
	}
}

func TestLookupMapsRealRecords(t *testing.T) {
	m := fixture(t, "csl-journal")
	check(t, m, "journalArticle", "Deep learning", "2015-05-27", map[string]string{
		"publicationTitle": "Nature", "volume": "521", "issue": "7553", "pages": "436-444", "ISSN": "0028-0836", "DOI": "10.1038/nature14539", "language": "en"})
	if m.URL != "https://doi.org/10.1038/nature14539" || !slices.Equal(m.Creators[:1], []Creator{{Type: "author", First: "Yann", Last: "LeCun"}}) {
		t.Errorf("journal: %q %+v", m.URL, m.Creators)
	}
	if _, ok := m.Fields["publisher"]; ok {
		t.Error("journalArticle keeps no publisher")
	}

	check(t, fixture(t, "csl-proceedings"), "conferencePaper", "Optuna: A Next-generation Hyperparameter Optimization Framework", "2019-07-25", map[string]string{
		"proceedingsTitle": "Proceedings of the 25th ACM SIGKDD International Conference on Knowledge Discovery & Data Mining",
		"conferenceName":   "KDD '19: The 25th ACM SIGKDD Conference on Knowledge Discovery and Data Mining", "publisher": "ACM", "pages": "2623-2631"})

	m = fixture(t, "csl-arxiv")
	check(t, m, "preprint", "Attention Is All You Need", "2017", map[string]string{"repository": "arXiv"})
	if m.URL != "https://arxiv.org/abs/1706.03762" || !strings.HasPrefix(m.Abstract, "The dominant") {
		t.Errorf("arxiv: %q %q", m.URL, m.Abstract)
	}

	m = fixture(t, "csl-biorxiv")
	check(t, m, "preprint", "A SARS-CoV-2-Human Protein-Protein Interaction Map Reveals Drug Targets and Potential Drug-Repurposing", "2020-03-22", map[string]string{"repository": "bioRxiv"})
	if strings.ContainsAny(m.Abstract, "<>\n") || !strings.HasPrefix(m.Abstract, "An outbreak") {
		t.Errorf("abstract keeps markup: %q", m.Abstract)
	}

	check(t, fixture(t, "csl-chapter"), "bookSection", "Visualizing and Understanding Convolutional Networks", "2014", map[string]string{
		"bookTitle": "Lecture Notes in Computer Science", "publisher": "Springer International Publishing", "ISBN": "9783319105895", "pages": "818-833"})
	check(t, fixture(t, "csl-book"), "book", "Convex Optimization", "2004-03-08", map[string]string{"publisher": "Cambridge University Press", "ISBN": "9780521833783"})
}

func TestLookupCopesWithTheShapesAgenciesSend(t *testing.T) {
	m := lookup(t, `{"type":"dissertation","title":["  The &lt;i&gt;Sea&lt;/i&gt; H<sub>2</sub>O ",""],"publisher":"Univ","issued":{"date-parts":[["2018","4"]]},
	  "author":[{"literal":"Ocean Lab"},{"name":"Reef Group"},{"family":"Plato"},{"given":"A","family":"B"},{}],"editor":[{"given":"E","family":"Ed"}],
	  "volume":7,"URL":"javascript:alert(1)","abstract":"<jats:title>Abstract</jats:title><jats:p>One.</jats:p><jats:p>Two &amp; three.</jats:p>"}`)
	check(t, m, "thesis", "The Sea H2O", "2018-04", map[string]string{"university": "Univ", "DOI": "10.1000/x"})
	want := []Creator{{Type: "author", Name: "Ocean Lab"}, {Type: "author", Name: "Reef Group"}, {Type: "author", Name: "Plato"},
		{Type: "author", First: "A", Last: "B"}, {Type: "contributor", First: "E", Last: "Ed"}}
	if !slices.Equal(m.Creators, want) {
		t.Errorf("creators %+v", m.Creators)
	}
	if _, ok := m.Fields["volume"]; ok {
		t.Error("thesis has no volume field")
	}
	if m.Abstract != "One. Two & three." || m.URL != "https://doi.org/10.1000/x" {
		t.Errorf("abstract %q url %q", m.Abstract, m.URL)
	}

	check(t, lookup(t, `{"type":"report","title":"R","publisher":"Inst","issued":{"date-parts":[[null]]},"published-online":{"date-parts":[[2001,2,3]]}}`),
		"report", "R", "2001-02-03", map[string]string{"institution": "Inst"})
	check(t, lookup(t, `{"type":"dataset","title":"D","publisher":"Zenodo"}`), "dataset", "D", "", map[string]string{"repository": "Zenodo"})
	check(t, lookup(t, `{"type":"paper-conference","title":"P","event":{"name":"Conf"}}`), "conferencePaper", "P", "", map[string]string{"conferenceName": "Conf"})
	check(t, lookup(t, `{"type":"something-new","title":"N","container-title":["J","K"]}`), "journalArticle", "N", "", map[string]string{"publicationTitle": "J"})
	check(t, lookup(t, `{"title":"N"}`), "document", "N", "", nil)
	sw := lookup(t, `{"type":"software","title":"S","author":[{"given":"A","family":"B"}],"language":"en"}`)
	if sw.ItemType != "computerProgram" || sw.Creators[0].Type != "programmer" || sw.Fields["language"] != "" {
		t.Errorf("software: %+v", sw)
	}
}

func TestLookupFailures(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"404":      func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) },
		"html":     func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"no title": func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"type":"book"}`)) },
	} {
		serve(t, h)
		if _, err := Lookup(t.Context(), "10.1000/x", ""); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLookupEscapesTheDOIIntoThePath(t *testing.T) {
	var path string
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath() + "?" + r.URL.RawQuery
		_, _ = w.Write([]byte(`{"title":"t"}`))
	}))
	if _, err := Lookup(t.Context(), "10.1000/a?b=1#c", ""); err != nil {
		t.Fatal(err)
	}
	if path != "/10.1000/a%3Fb=1%23c?" {
		t.Fatalf("path %q", path)
	}
}

func TestHasCreatorMatchesTheFamilyName(t *testing.T) {
	m := Meta{Creators: []Creator{{First: "Ana", Last: "García López"}, {Name: "Jane van Doe"}, {Name: "Roe, Richard"}}}
	for family, want := range map[string]bool{"garcia lopez": true, "GARCÍA-LÓPEZ": true, "Doe": true, "Roe": true, "López": false, "Ana": false, "Richard": false, "": false} {
		if got := m.HasCreator(family); got != want {
			t.Errorf("HasCreator(%q) = %v", family, got)
		}
	}
}

// An editor or translator is not an author of the paper, except of a work that
// has nobody else, such as an edited book.
func TestHasCreatorIgnoresEditorsOfSomeoneElsesPaper(t *testing.T) {
	lee := Meta{Creators: []Creator{{Type: "author", Last: "Lee"}}}
	for _, role := range []string{"editor", "seriesEditor", "translator", "contributor"} {
		chapter := Meta{Creators: []Creator{{Type: role, Last: "Lee"}, {Type: "author", Last: "Stranger"}}}
		if chapter.HasCreator("Lee") || chapter.SharesCreator(lee) || lee.SharesCreator(chapter) {
			t.Errorf("a %s counts as an author", role)
		}
		if !chapter.HasCreator("Stranger") {
			t.Errorf("the author beside a %s does not count", role)
		}
		if edited := (Meta{Creators: chapter.Creators[:1]}); !edited.HasCreator("Lee") || !edited.SharesCreator(lee) {
			t.Errorf("a work with only a %s belongs to nobody", role)
		}
	}
}

// A record may hold "van der" apart from "Berg"; people give either name.
func TestIsByTakesTheFamilyNameWithOrWithoutItsParticle(t *testing.T) {
	for _, field := range []string{"non-dropping-particle", "dropping-particle"} {
		serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"type":"article-journal","title":"T","author":[{"given":"Jan","family":"Berg","` + field + `":"van der"}]}`))
		}))
		m, err := Lookup(t.Context(), "10.1000/a", "")
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{"Berg": true, "van der Berg": true, "Goldberg": false, "der Berg": false, "": false} {
			if got := m.IsBy(name); got != want {
				t.Errorf("%s: IsBy(%q) = %v", field, name, got)
			}
		}
		if m.HasCreator("Berg") {
			t.Errorf("%s: another Berg counts as the same person", field)
		}
	}
}

// DataCite answers "article-journal" for datasets and software too.
func TestLookupTakesTheSourcesHintOnlyForAVagueType(t *testing.T) {
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"type":"article-journal","title":"T","publisher":"Zenodo"}`))
	}))
	m, err := Lookup(t.Context(), "10.5281/zenodo.1", "dataset")
	if err != nil || m.ItemType != "dataset" || m.Fields["repository"] != "Zenodo" {
		t.Fatalf("got %+v, %v", m, err)
	}
	serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"type":"book-chapter","title":"T"}`))
	}))
	if m, err := Lookup(t.Context(), "10.1/x", "dataset"); err != nil || m.ItemType != "bookSection" {
		t.Fatalf("got %+v, %v", m, err)
	}
}
