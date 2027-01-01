package papers

import (
	"slices"
	"testing"
)

func TestDOINormalisesTheWaysADOIIsWritten(t *testing.T) {
	for in, want := range map[string]string{
		"10.1038/Nature14539":                  "10.1038/nature14539",
		" doi:10.1038/nature14539 ":            "10.1038/nature14539",
		"DOI: 10.1038/nature14539.":            "10.1038/nature14539",
		"https://doi.org/10.1038/nature14539":  "10.1038/nature14539",
		"http://dx.doi.org/10.1000/a%2Fb":      "10.1000/a/b",
		"doi.org/10.1000/xyz);":                "10.1000/xyz",
		"10.1016/S0021-9797(03)00025-X":        "10.1016/s0021-9797(03)00025-x",
		"10.1016/S0021-9797(03)00025-X)":       "10.1016/s0021-9797(03)00025-x",
		"10.1002/(SICI)1<433::AID>3.0.CO;2-M,": "10.1002/(sici)1<433::aid>3.0.co;2-m",
		"https://example.org/10.1000/xyz":      "",
		"11.1000/xyz":                          "",
		"10.1000/":                             "",
		"10.1000/a b":                          "",
		"10.1000/a\x1b[2J":                     "",
		"":                                     "",
	} {
		if got := DOI(in); got != want {
			t.Errorf("DOI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestArXivLinksBecomeTheirDOIWithoutAVersion(t *testing.T) {
	for in, want := range map[string]string{
		"https://arxiv.org/abs/1706.03762":          "10.48550/arXiv.1706.03762",
		"https://arxiv.org/abs/1706.03762v7":        "10.48550/arXiv.1706.03762",
		"http://www.arxiv.org/pdf/1706.03762v2.pdf": "10.48550/arXiv.1706.03762",
		"https://arxiv.org/abs/hep-th/9901001v3":    "10.48550/arXiv.hep-th/9901001",
		"arXiv:2003.00001":                          "10.48550/arXiv.2003.00001",
		"https://arxiv.org/list/cs.CL/recent":       "",
		"https://example.org/abs/1706.03762":        "",
		"https://notarxiv.org/abs/1706.03762":       "",
	} {
		if got := ArXivDOI(in); got != want {
			t.Errorf("ArXivDOI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFoldIgnoresCaseAccentsAndPunctuation(t *testing.T) {
	for in, want := range map[string]string{
		"García-López":               "garcialopez",
		"Garci\u0301a":               "garcia",
		"O'Brien":                    "obrien",
		"Łukasz Müller":              "lukaszmuller",
		"Søren Straße":               "sorenstrasse",
		"<i>In vivo</i>: A &amp; B!": "invivoab",
		"Ωmega 3":                    "ωmega3",
	} {
		if got := Fold(PlainText(in)); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSamePaper(t *testing.T) {
	a := ID{DOIs: []string{"10.1/a"}, Title: "ocean", Year: "2020"}
	tests := []struct {
		name string
		b    ID
		want bool
	}{
		{"shared DOI", ID{DOIs: []string{"10.1/b", "10.1/a"}}, true},
		{"other DOI, same title and year", ID{DOIs: []string{"10.1/b"}, Title: "ocean", Year: "2020"}, false},
		{"no DOI, same title and year", ID{Title: "ocean", Year: "2020"}, true},
		{"no DOI, unknown year", ID{Title: "ocean"}, true},
		{"no DOI, other year", ID{Title: "ocean", Year: "2019"}, false},
		{"preprint, same title, other year and DOI", ID{DOIs: []string{"10.1/p"}, Title: "ocean", Year: "2019", Preprint: true}, true},
		{"preprint, other title", ID{Title: "sea", Preprint: true}, false},
		{"no title at all", ID{Preprint: true}, false},
	}
	for _, tt := range tests {
		if got := a.Same(tt.b); got != tt.want || tt.b.Same(a) != tt.want {
			t.Errorf("%s: Same = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestItemIDReadsEveryPlaceAnItemKeepsADOI(t *testing.T) {
	id := ItemID("journalArticle", "An <i>Ocean</i>", "March 2020", "https://doi.org/10.1000/A",
		"tex.foo: x\nDOI: 10.1000/B\narXiv: 1706.03762 [cs]", "https://doi.org/10.1000/c", "arXiv:2003.00001")
	want := []string{"10.1000/a", "10.1000/b", "10.48550/arxiv.1706.03762", "10.1000/c", "10.48550/arxiv.2003.00001"}
	if !slices.Equal(id.DOIs, want) || id.Title != "anocean" || id.Year != "2020" {
		t.Fatalf("got %+v", id)
	}
	if !ItemID("preprint", "x", "", "", "", "", "").Preprint {
		t.Fatal("a preprint item is a preprint")
	}
}

func TestMergeKeepsOnePerPaper(t *testing.T) {
	orcid := Work{ID: ID{DOIs: []string{"10.1/pub", "10.1/alt"}, Title: "ocean", Year: "2021"}, DOI: "10.1/pub"}
	page := Work{ID: ID{DOIs: []string{"10.1/alt"}}, DOI: "10.1/alt", FromPage: true}
	other := Work{ID: ID{DOIs: []string{"10.1/x"}}, DOI: "10.1/x", FromPage: true}
	for _, in := range [][]Work{{orcid, page, other, other}, {page, orcid, other}} {
		got := Merge(in)
		if len(got) != 2 || got[0].DOI != "10.1/pub" || got[0].FromPage || !got[1].FromPage {
			t.Fatalf("Merge(%+v) = %+v", in, got)
		}
		if !slices.Contains(got[0].ID.DOIs, "10.1/pub") || !slices.Contains(got[0].ID.DOIs, "10.1/alt") {
			t.Fatalf("DOIs lost: %+v", got[0].ID)
		}
	}
}

// bioRxiv and medRxiv DOIs carry no version, though their page addresses do.
func TestDOIDropsAPreprintVersion(t *testing.T) {
	for in, want := range map[string]string{
		"10.1101/2022.11.28.516756v1":       "10.1101/2022.11.28.516756",
		"https://doi.org/10.1101/865063v12": "10.1101/865063",
		"10.1101/gr.123456.111":             "10.1101/gr.123456.111",
		"10.1000/2022.11.28.516756v1":       "10.1000/2022.11.28.516756v1",
	} {
		if got := DOI(in); got != want {
			t.Errorf("DOI(%q) = %q, want %q", in, got, want)
		}
	}
}
