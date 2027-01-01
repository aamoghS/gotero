package papers

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const maxCSLBytes = 8 << 20

// cslTypes maps the types Crossref, DataCite and CSL use to Zotero item types.
var cslTypes = map[string]string{
	"journal-article": "journalArticle", "article-journal": "journalArticle",
	"proceedings-article": "conferencePaper", "paper-conference": "conferencePaper",
	"posted-content": "preprint", "article": "preprint",
	"book": "book", "monograph": "book", "edited-book": "book", "reference-book": "book",
	"book-chapter": "bookSection", "chapter": "bookSection", "book-section": "bookSection", "book-part": "bookSection", "reference-entry": "bookSection",
	"dataset": "dataset", "dissertation": "thesis", "thesis": "thesis", "report": "report", "report-series": "report",
	"software": "computerProgram", "article-magazine": "magazineArticle", "article-newspaper": "newspaperArticle",
	"webpage": "webpage", "post-weblog": "blogPost", "speech": "presentation", "patent": "patent", "standard": "standard", "manuscript": "manuscript",
}

// The fields below follow https://api.zotero.org/itemTypeFields.
var containerFields = map[string]string{
	"journalArticle": "publicationTitle", "conferencePaper": "proceedingsTitle", "bookSection": "bookTitle",
	"magazineArticle": "publicationTitle", "newspaperArticle": "publicationTitle", "blogPost": "blogTitle", "webpage": "websiteTitle",
}

var publisherFields = map[string]string{
	"conferencePaper": "publisher", "book": "publisher", "bookSection": "publisher", "document": "publisher", "standard": "publisher",
	"preprint": "repository", "dataset": "repository", "thesis": "university", "report": "institution", "manuscript": "institution",
	"computerProgram": "company",
}

var fieldTypes = map[string]string{
	"conferenceName": "conferencePaper",
	"volume":         "journalArticle conferencePaper book bookSection magazineArticle newspaperArticle",
	"issue":          "journalArticle conferencePaper magazineArticle newspaperArticle",
	"pages":          "journalArticle conferencePaper bookSection report magazineArticle newspaperArticle",
	"ISSN":           "journalArticle conferencePaper magazineArticle newspaperArticle",
	"ISBN":           "book bookSection conferencePaper report thesis",
	"language":       "journalArticle conferencePaper preprint book bookSection dataset thesis report document magazineArticle newspaperArticle webpage blogPost presentation patent standard manuscript",
}

var (
	primaryCreators = map[string]string{"computerProgram": "programmer", "presentation": "presenter", "patent": "inventor"}
	editorTypes     = []string{"journalArticle", "conferencePaper", "preprint", "book", "bookSection", "report", "document", "standard"}
)

// text reads a value that arrives as a string, a number, a list (the first
// non-empty element) or an object with a name.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*t = text(textOf(v))
	return nil
}

func textOf(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case []any:
		for _, e := range v {
			if s := textOf(e); s != "" {
				return s
			}
		}
	case map[string]any:
		return textOf(v["name"])
	}
	return ""
}

type cslPerson struct {
	Family      text `json:"family"`
	Given       text `json:"given"`
	Literal     text `json:"literal"`
	Name        text `json:"name"`
	NonDropping text `json:"non-dropping-particle"`
	Dropping    text `json:"dropping-particle"`
}

// familyName is the family name with the particles CSL holds apart, as in
// "van der Berg" and "al-Kindi".
func (p cslPerson) familyName() string {
	family := PlainText(string(p.Family))
	if family == "" {
		return ""
	}
	// The order is dropping, non-dropping, family, so the inner one goes first.
	for _, particle := range []text{p.NonDropping, p.Dropping} {
		switch s := PlainText(string(particle)); {
		case s == "":
		case strings.HasSuffix(s, "-"), strings.HasSuffix(s, "'"), strings.HasSuffix(s, "’"):
			family = s + family
		default:
			family = s + " " + family
		}
	}
	return family
}

type cslDate struct {
	Parts [][]text `json:"date-parts"`
}

type csl struct {
	Type            text        `json:"type"`
	Title           text        `json:"title"`
	Subtitle        text        `json:"subtitle"`
	Container       text        `json:"container-title"`
	Publisher       text        `json:"publisher"`
	Institution     text        `json:"institution"`
	Event           text        `json:"event"`
	EventTitle      text        `json:"event-title"`
	Volume          text        `json:"volume"`
	Issue           text        `json:"issue"`
	Page            text        `json:"page"`
	ISSN            text        `json:"ISSN"`
	ISBN            text        `json:"ISBN"`
	URL             text        `json:"URL"`
	DOI             text        `json:"DOI"`
	Language        text        `json:"language"`
	Abstract        text        `json:"abstract"`
	Author          []cslPerson `json:"author"`
	Editor          []cslPerson `json:"editor"`
	Issued          cslDate     `json:"issued"`
	Published       cslDate     `json:"published"`
	PublishedPrint  cslDate     `json:"published-print"`
	PublishedOnline cslDate     `json:"published-online"`
}

// Lookup fetches the metadata of a DOI from its registration agency. hint is
// the item type another source gave the paper, used where the agency only says
// "article" for a dataset, software or a thesis.
func Lookup(ctx context.Context, doi, hint string) (Meta, error) {
	parts := strings.Split(doi, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	resp, err := get(ctx, DOIURL+"/"+strings.Join(parts, "/"), "application/vnd.citationstyles.csl+json", maxCSLBytes, nil)
	switch {
	case err != nil:
		return Meta{}, fmt.Errorf("zotero: DOI %s: %w", doi, err)
	case resp.status == http.StatusNotFound:
		return Meta{}, fmt.Errorf("zotero: doi.org does not know DOI %s", doi)
	case resp.status != http.StatusOK:
		return Meta{}, fmt.Errorf("zotero: doi.org answered %d %s for DOI %s", resp.status, http.StatusText(resp.status), doi)
	}
	var c csl
	if err := json.Unmarshal(resp.body, &c); err != nil {
		return Meta{}, fmt.Errorf("zotero: no citation metadata for DOI %s", doi)
	}
	m := c.meta(doi, hint)
	if m.Title == "" {
		return Meta{}, fmt.Errorf("zotero: the metadata of DOI %s has no title", doi)
	}
	return m, nil
}

func (c *csl) meta(doi, hint string) Meta {
	itemType := cslTypes[string(c.Type)]
	if itemType == "" {
		itemType = "document"
		if c.Container != "" {
			itemType = "journalArticle"
		}
	}
	vague := itemType == "journalArticle" || itemType == "preprint" || itemType == "document"
	if vague && slices.Contains([]string{"dataset", "computerProgram", "thesis"}, hint) {
		itemType = hint
	}

	m := Meta{ItemType: itemType, Title: PlainText(string(c.Title)), Fields: map[string]string{},
		Abstract: PlainText(abstractTitleRE.ReplaceAllString(string(c.Abstract), ""))}
	if sub := PlainText(string(c.Subtitle)); sub != "" && m.Title != "" && !strings.Contains(Fold(m.Title), Fold(sub)) {
		m.Title += ": " + sub
	}
	for _, d := range []cslDate{c.Issued, c.Published, c.PublishedPrint, c.PublishedOnline} {
		if len(d.Parts) > 0 {
			if m.Date = isoDate(d.Parts[0]...); m.Date != "" {
				break
			}
		}
	}

	link := string(c.URL)
	if d := CleanDOI(link); d != "" {
		link = "https://doi.org/" + d
	}
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = "https://doi.org/" + doi
	}
	m.URL = link

	creators := func(people []cslPerson, kind string) {
		for _, p := range people {
			given, family := PlainText(string(p.Given)), p.familyName()
			if given != "" && family != "" {
				c := Creator{Type: kind, First: given, Last: family}
				if bare := PlainText(string(p.Family)); bare != family {
					c.Bare = bare
				}
				m.Creators = append(m.Creators, c)
			} else if name := PlainText(cmp.Or(string(p.Literal), string(p.Name), family, given)); name != "" {
				m.Creators = append(m.Creators, Creator{Type: kind, Name: name})
			}
		}
	}
	creators(c.Author, cmp.Or(primaryCreators[itemType], "author"))
	editor := "contributor"
	if slices.Contains(editorTypes, itemType) {
		editor = "editor"
	}
	creators(c.Editor, editor)

	set := func(field string, value text) {
		if v := PlainText(string(value)); field != "" && v != "" {
			m.Fields[field] = v
		}
	}
	publisher := c.Publisher
	if itemType == "preprint" {
		publisher = cmp.Or(c.Institution, c.Container, c.Publisher)
	}
	set(containerFields[itemType], c.Container)
	set(publisherFields[itemType], publisher)
	for field, value := range map[string]text{
		"conferenceName": cmp.Or(c.Event, c.EventTitle), "volume": c.Volume, "issue": c.Issue, "pages": c.Page,
		"ISSN": c.ISSN, "ISBN": c.ISBN, "language": c.Language,
	} {
		if slices.Contains(strings.Fields(fieldTypes[field]), itemType) {
			set(field, value)
		}
	}
	// Every type above has a DOI field. Agencies change the case of a DOI, so
	// the one that was asked for is kept unless it is a different DOI.
	if c.DOI == "" || strings.EqualFold(string(c.DOI), doi) {
		c.DOI = text(doi)
	}
	set("DOI", c.DOI)
	return m
}
