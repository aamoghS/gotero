package papers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	maxPageBytes   = 5 << 20
	maxRobotsBytes = 500 << 10
	maxPageIDs     = 1000
	// maxAddress bounds the work of matching an address against robots.txt.
	maxAddress = 8 << 10
)

// It does not repeat the address, which can be megabytes long.
var errTooLong = errors.New("zotero: an address over 8 KB is not read")

// CheckURL reports whether raw is a page that Page may read.
func CheckURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errors.New("zotero: a publications page needs an http or https URL")
	}
	if u.User != nil {
		return nil, errors.New("zotero: a publications page URL cannot hold a user name or password")
	}
	if host := "." + strings.ToLower(u.Hostname()); strings.Contains(host, ".scholar.google.") {
		return nil, errors.New("zotero: Google Scholar cannot be read; use an ORCID iD or your own publications page")
	}
	return u, nil
}

// Page reads one web page and returns the papers it names by a DOI or arXiv
// link, a "doi:" mention or a citation meta tag. It runs no JavaScript,
// follows no links, and obeys robots.txt.
func Page(ctx context.Context, raw string) ([]Work, error) {
	u, err := CheckURL(raw)
	if err != nil {
		return nil, err
	}
	ctx = withChain(ctx) // robots.txt, the page and their redirects
	if err := allowed(ctx, u); err != nil {
		return nil, err
	}
	resp, err := get(ctx, u.String(), "text/html,application/xhtml+xml", maxPageBytes, allowed)
	if err != nil {
		return nil, fmt.Errorf("zotero: %s cannot be read: %w", u, err)
	}
	if resp.status != http.StatusOK {
		return nil, fmt.Errorf("zotero: %s cannot be read: the site answered %d %s", u, resp.status, http.StatusText(resp.status))
	}
	contentType := resp.header.Get("Content-Type")
	if contentType == "" {
		contentType = http.DetectContentType(resp.body)
	}
	if kind, _, _ := mime.ParseMediaType(contentType); kind != "text/html" && kind != "application/xhtml+xml" {
		return nil, fmt.Errorf("zotero: %s is not an HTML page", u)
	}
	dois := pageDOIs(string(resp.body))
	switch {
	case len(dois) == 0 && (bytes.Contains(bytes.ToLower(resp.body), []byte("captcha")) || bytes.Contains(resp.body, []byte("cf-challenge"))):
		return nil, fmt.Errorf("zotero: %s asks for a captcha and cannot be read", u)
	case len(dois) == 0:
		return nil, fmt.Errorf("zotero: no DOI or arXiv link on %s (a list built with JavaScript cannot be read)", u)
	case len(dois) > maxPageIDs:
		return nil, fmt.Errorf("zotero: %s names more than %d papers, the most gotero reads from one page", u, maxPageIDs)
	}
	works := make([]Work, len(dois))
	for i, d := range dois {
		low := strings.ToLower(d)
		works[i] = Work{DOI: d, FromPage: true, ID: ID{DOIs: []string{low}, Preprint: strings.HasPrefix(low, arxivPrefix)}}
	}
	return works, nil
}

var (
	// An unclosed element runs to the end, as in a browser. Without that the
	// search for its end is repeated for every element after it.
	hiddenRE    = regexp.MustCompile(`(?is)<!--.*?(?:-->|\z)|<script\b.*?(?:</script\s*>|\z)|<style\b.*?(?:</style\s*>|\z)`)
	elementRE   = regexp.MustCompile(`<[A-Za-z/!](?:[^<>"']|"[^"]*"|'[^']*')*>`)
	attributeRE = regexp.MustCompile(`([A-Za-z_:][-A-Za-z0-9_:.]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	doiLinkRE   = regexp.MustCompile(`(?i)\b(?:dx\.)?doi\.org/10\.[^\s"']+`)
	doiTextRE   = regexp.MustCompile(`(?i)\bdoi\s*[:\s]\s*(10\.\d{4,9}[^\s"']*)`)
	arxivLinkRE = regexp.MustCompile(`(?i)\barxiv\.org/(?:abs|pdf)/(?:\d{4}\.\d{4,5}|[a-z-]+(?:\.[a-z]{2})?/\d{7})`)
)

var doiMetaNames = []string{"citation_doi", "dc.identifier", "prism.doi", "bepress_citation_doi"}

// pageDOIs returns the DOIs an HTML page names, each once.
func pageDOIs(page string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(doi string) {
		if low := strings.ToLower(doi); doi != "" && !seen[low] {
			seen[low] = true
			out = append(out, doi)
		}
	}
	links := func(s string) {
		for _, m := range doiLinkRE.FindAllString(s, -1) {
			if i := strings.IndexAny(m, "?#"); i >= 0 {
				m = m[:i]
			}
			add(CleanDOI(strings.TrimPrefix(strings.ToLower(m[:3]), "dx.") + m[3:]))
		}
		for _, m := range arxivLinkRE.FindAllString(s, -1) {
			add(ArXivDOI("https://" + m))
		}
	}

	page = hiddenRE.ReplaceAllString(page, " ")
	for _, element := range elementRE.FindAllString(page, -1) {
		attrs := map[string]string{}
		for _, a := range attributeRE.FindAllStringSubmatch(element, -1) {
			attrs[strings.ToLower(a[1])] = html.UnescapeString(a[2] + a[3] + a[4])
		}
		links(attrs["href"])
		if name := strings.ToLower(attrs["name"]); slices.Contains(doiMetaNames, name) {
			add(CleanDOI(attrs["content"]))
		} else if name == "citation_arxiv_id" {
			add(ArXivDOI("arXiv:" + attrs["content"]))
		}
	}
	shown := html.UnescapeString(elementRE.ReplaceAllString(page, " "))
	links(shown)
	for _, m := range doiTextRE.FindAllStringSubmatch(shown, -1) {
		add(CleanDOI(m[1]))
	}
	return out
}

// allowed asks the site's robots.txt whether gotero may fetch u. Redirect
// targets are asked too.
func allowed(ctx context.Context, u *url.URL) error {
	if len(u.String()) > maxAddress {
		return errTooLong
	}
	if _, err := CheckURL(u.String()); err != nil {
		return err
	}
	robots := url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/robots.txt"}
	resp, err := get(ctx, robots.String(), "text/plain", maxRobotsBytes, nil)
	if err != nil {
		return fmt.Errorf("zotero: %s cannot be read: robots.txt: %w", u, err)
	}
	// RFC 9309: a missing file allows everything, a failing server nothing.
	if resp.status >= 500 || resp.status == http.StatusTooManyRequests {
		return fmt.Errorf("zotero: %s cannot be read: the site answered %d for robots.txt", u, resp.status)
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if resp.status != http.StatusOK {
		return nil
	}
	ok, err := robotsAllows(ctx, string(resp.body), path)
	if err == nil && !ok {
		err = fmt.Errorf("zotero: %s cannot be read: its robots.txt does not allow gotero", u)
	}
	return err
}

// robotsAllows applies the groups that name gotero, or else the "*" groups.
// The longest matching rule wins, and Allow wins a tie.
func robotsAllows(ctx context.Context, robots, path string) (bool, error) {
	type rule struct {
		pattern string
		allow   bool
	}
	var ours, others []rule
	var named, forUs, forAll, inAgents bool
	for line := range strings.Lines(robots) {
		line, _, _ = strings.Cut(line, "#")
		key, value, _ := strings.Cut(line, ":")
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if !inAgents {
				forUs, forAll, inAgents = false, false, true
			}
			agent, _, _ := strings.Cut(strings.ToLower(value), "/")
			if agent == "gotero" {
				forUs, named = true, true
			}
			forAll = forAll || agent == "*"
		case "allow", "disallow":
			inAgents = false
			if value == "" {
				continue
			}
			if forUs {
				ours = append(ours, rule{value, key == "allow"})
			}
			if forAll {
				others = append(others, rule{value, key == "allow"})
			}
		}
	}
	if named {
		others = ours
	}
	allow, longest := true, -1
	for _, r := range others {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n := len(r.pattern)
		if (n > longest || n == longest && r.allow) && robotsMatch(r.pattern, path) {
			allow, longest = r.allow, n
		}
	}
	return allow, nil
}

// robotsMatch matches a rule, where * is any run of characters and a final $
// is the end of the path.
func robotsMatch(pattern, path string) bool {
	pattern, anchored := strings.CutSuffix(pattern, "$")
	parts := strings.Split(pattern, "*")
	path, ok := strings.CutPrefix(path, parts[0])
	if !ok {
		return false
	}
	for i, part := range parts[1:] {
		if anchored && i == len(parts)-2 {
			return strings.HasSuffix(path, part)
		}
		_, after, found := strings.Cut(path, part)
		if !found {
			return false
		}
		path = after
	}
	return !anchored || path == ""
}
