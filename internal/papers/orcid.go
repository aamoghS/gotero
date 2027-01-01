package papers

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const maxORCIDBytes = 32 << 20

var orcidRE = regexp.MustCompile(`(?i)^(?:(?:https?://)?orcid\.org/)?(\d{4}-\d{4}-\d{4}-\d{3}[\dx])/?$`)

// ParseORCID returns the bare ORCID iD of s, which may be the iD or its
// https://orcid.org/ URL, after checking its ISO 7064 check digit.
func ParseORCID(s string) (string, error) {
	if m := orcidRE.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		id := strings.ToUpper(m[1])
		digits := strings.ReplaceAll(id, "-", "")
		total := 0
		for _, d := range digits[:15] {
			total = (total + int(d-'0')) * 2
		}
		if "0123456789X"[(12-total%11)%11] == digits[15] {
			return id, nil
		}
	}
	return "", fmt.Errorf("zotero: %q is not an ORCID iD, such as 0000-0002-1825-0097", s)
}

// orcidJSON fetches one ORCID public API document into out.
func orcidJSON(ctx context.Context, path string, out any) error {
	resp, err := get(ctx, ORCIDURL+path, "application/json", maxORCIDBytes, nil)
	if err != nil {
		return fmt.Errorf("zotero: ORCID: %w", err)
	}
	if resp.status != http.StatusOK {
		return fmt.Errorf("zotero: ORCID answered %d %s", resp.status, http.StatusText(resp.status))
	}
	if err := json.Unmarshal(resp.body, out); err != nil {
		return fmt.Errorf("zotero: ORCID: %w", err)
	}
	return nil
}

var orcidTypes = map[string]string{
	"journal-article": "journalArticle", "book": "book", "edited-book": "book", "book-chapter": "bookSection",
	"conference-paper": "conferencePaper", "conference-abstract": "conferencePaper", "conference-poster": "presentation",
	"dissertation": "thesis", "dissertation-thesis": "thesis", "preprint": "preprint", "report": "report",
	"working-paper": "report", "data-set": "dataset", "software": "computerProgram", "magazine-article": "magazineArticle",
	"newspaper-article": "newspaperArticle", "website": "webpage", "online-resource": "webpage", "patent": "patent",
	"standards-and-policy": "standard",
}

type orcidValue struct {
	Value string `json:"value"`
}

type orcidSummary struct {
	Type         string `json:"type"`
	DisplayIndex string `json:"display-index"`
	Title        struct {
		Title orcidValue `json:"title"`
	} `json:"title"`
	Journal orcidValue `json:"journal-title"`
	URL     orcidValue `json:"url"`
	Date    struct {
		Year  orcidValue `json:"year"`
		Month orcidValue `json:"month"`
		Day   orcidValue `json:"day"`
	} `json:"publication-date"`
	ExternalIDs struct {
		ExternalID []struct {
			Type         string `json:"external-id-type"`
			Value        string `json:"external-id-value"`
			Relationship string `json:"external-id-relationship"`
		} `json:"external-id"`
	} `json:"external-ids"`
}

// Works lists the works on an ORCID record, one per paper: ORCID groups the
// versions of a paper, and the published one is preferred.
func Works(ctx context.Context, id string) ([]Work, error) {
	var doc struct {
		Group []struct {
			Summaries []orcidSummary `json:"work-summary"`
		} `json:"group"`
	}
	if err := orcidJSON(ctx, "/v3.0/"+url.PathEscape(id)+"/works", &doc); err != nil {
		return nil, err
	}
	var out []Work
	for _, g := range doc.Group {
		if w, ok := orcidWork(g.Summaries); ok {
			out = append(out, w)
		}
	}
	return out, nil
}

// orcidWork makes one Work of a group's summaries. A group with neither a DOI
// nor a title is nothing to add.
func orcidWork(summaries []orcidSummary) (Work, bool) {
	if len(summaries) == 0 {
		return Work{}, false
	}
	// Published versions first, then the user's preferred source.
	preprint := func(s orcidSummary) int {
		if s.Type == "preprint" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(summaries, func(a, b orcidSummary) int {
		x, _ := strconv.Atoi(a.DisplayIndex)
		y, _ := strconv.Atoi(b.DisplayIndex)
		return cmp.Or(cmp.Compare(preprint(a), preprint(b)), cmp.Compare(y, x))
	})
	type doi struct {
		value string
		rank  int
	}
	var dois []doi
	for _, s := range summaries {
		for _, x := range s.ExternalIDs.ExternalID {
			if !strings.EqualFold(x.Type, "doi") || x.Relationship != "self" {
				continue
			}
			if d := CleanDOI(x.Value); d != "" {
				rank := 2 * preprint(s)
				if strings.HasPrefix(strings.ToLower(d), arxivPrefix) {
					rank++
				}
				dois = append(dois, doi{d, rank})
			}
		}
	}
	slices.SortStableFunc(dois, func(a, b doi) int { return cmp.Compare(a.rank, b.rank) })

	best := summaries[0]
	m := Meta{ItemType: cmp.Or(orcidTypes[best.Type], "document"), Title: PlainText(best.Title.Title.Value), Date: orcidDate(best), Fields: map[string]string{}}
	if u, err := url.Parse(best.URL.Value); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		m.URL = best.URL.Value
	}
	if f := containerFields[m.ItemType]; f != "" && best.Journal.Value != "" {
		m.Fields[f] = PlainText(best.Journal.Value)
	}
	w := Work{ID: ID{Title: Fold(m.Title), Year: Year(m.Date)}, Meta: m}
	for _, d := range dois {
		if w.DOI == "" {
			w.DOI = d.value
		}
		if low := strings.ToLower(d.value); !slices.Contains(w.ID.DOIs, low) {
			w.ID.DOIs = append(w.ID.DOIs, low)
		}
	}
	w.ID.Preprint = m.ItemType == "preprint" || onlyArXiv(w.ID.DOIs)
	return w, w.DOI != "" || w.ID.Title != ""
}

// orcidDate writes the publication date as far as it is known.
func orcidDate(s orcidSummary) string {
	return isoDate(s.Date.Year.Value, s.Date.Month.Value, s.Date.Day.Value)
}

// isoDate joins date parts as YYYY, YYYY-MM or YYYY-MM-DD.
func isoDate(parts ...string) string {
	var out string
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n <= 0 {
			break
		}
		if i == 0 {
			out = fmt.Sprintf("%04d", n)
		} else {
			out += fmt.Sprintf("-%02d", n)
		}
	}
	return out
}

// Author is one ORCID record a name search found.
type Author struct {
	ID           string
	Name         string
	Institutions []string
}

// SearchAuthors returns up to ten ORCID records under the name.
func SearchAuthors(ctx context.Context, given, family string) ([]Author, error) {
	quote := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	q := url.Values{"q": {"given-names:" + quote(given) + " AND family-name:" + quote(family)}, "rows": {"10"}}
	var doc struct {
		Result []struct {
			ID           string   `json:"orcid-id"`
			Given        string   `json:"given-names"`
			Family       string   `json:"family-names"`
			Credit       string   `json:"credit-name"`
			Institutions []string `json:"institution-name"`
		} `json:"expanded-result"`
	}
	if err := orcidJSON(ctx, "/v3.0/expanded-search/?"+q.Encode(), &doc); err != nil {
		return nil, err
	}
	var out []Author
	for _, r := range doc.Result {
		id, err := ParseORCID(r.ID)
		if err != nil {
			continue
		}
		out = append(out, Author{ID: id, Name: cmp.Or(r.Credit, strings.TrimSpace(r.Given+" "+r.Family)), Institutions: r.Institutions})
	}
	return out, nil
}
