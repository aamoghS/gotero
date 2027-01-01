package papers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const publicationPage = `<!doctype html><html><head>
<meta name="citation_doi" content="10.1000/meta">
<meta content="doi:10.1000/dc" name="DC.Identifier">
<meta name="dc.identifier" content="ISBN 12345">
<style>.x{background:url(https://doi.org/10.1000/style)}</style>
<script>var x = "https://doi.org/10.1000/script";</script>
</head><body>
<!-- <a href="https://doi.org/10.1000/commented">old</a> -->
<ul>
<li><a href="https://doi.org/10.1000/Link">paper</a></li>
<li><a href='http://dx.doi.org/10.1000%2Fencoded?locatt=x'>paper</a></li>
<li>(doi:10.1000/paren(1)x).</li>
<li><b>DOI:</b> <span>10.1000/text</span>, 2020.</li>
<li>doi: 10.1000/amp&amp;ersand;</li>
<li>https://doi.org/10.1000/plain.</li>
<li>Same again: doi:10.1000/LINK</li>
<li><a href="https://arxiv.org/abs/2001.00001v2">arXiv</a> <a href=https://arxiv.org/pdf/2001.00001v3.pdf>pdf</a></li>
<li>see https://arxiv.org/abs/hep-th/9901001</li>
<li>version 10.1000/bare is not marked as a DOI</li>
</ul></body></html>`

// page serves html at /pubs with the given robots.txt and returns the server URL.
func page(t *testing.T, robots, html string) string {
	t.Helper()
	srv, _ := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "gotero/3" {
			t.Errorf("user agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/robots.txt":
			if robots == "" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, robots)
		case "/pubs":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, html)
		case "/moved":
			http.Redirect(w, r, "/private/pubs", http.StatusFound)
		default:
			t.Errorf("fetched %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	return srv.URL
}

func TestPageFindsLinksTextAndMetaTags(t *testing.T) {
	base := page(t, "", publicationPage)
	works, err := Page(t.Context(), base+"/pubs")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range works {
		got = append(got, w.DOI)
		if !w.FromPage || len(w.ID.DOIs) != 1 {
			t.Errorf("work %+v", w)
		}
	}
	want := []string{"10.1000/meta", "10.1000/dc", "10.1000/Link", "10.1000/encoded", "10.48550/arXiv.2001.00001",
		"10.1000/paren(1)x", "10.1000/text", "10.1000/amp&ersand", "10.1000/plain", "10.48550/arXiv.hep-th/9901001"}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestPageWithNothingToReadIsAnError(t *testing.T) {
	base := page(t, "", "<html><body><div id=app></div><script src=app.js></script></body></html>")
	if _, err := Page(t.Context(), base+"/pubs"); err == nil || !strings.Contains(err.Error(), "no DOI or arXiv link") {
		t.Fatalf("got %v", err)
	}
	base = page(t, "", `<html><body><div class="g-recaptcha"></div></body></html>`)
	if _, err := Page(t.Context(), base+"/pubs"); err == nil || !strings.Contains(err.Error(), "captcha") {
		t.Fatalf("got %v", err)
	}
}

func TestPageObeysRobots(t *testing.T) {
	for name, tt := range map[string]struct {
		robots, path string
		allowed      bool
	}{
		"disallow all":              {"User-agent: *\nDisallow: /\n", "/pubs", false},
		"disallow other path":       {"User-agent: *\nDisallow: /private\n", "/pubs", true},
		"empty disallow":            {"User-agent: *\nDisallow:\n", "/pubs", true},
		"group for gotero wins":     {"User-agent: *\nDisallow: /\n\nUser-agent: Gotero\nDisallow: /private\n", "/pubs", true},
		"gotero refused":            {"User-agent: other\nUser-agent: gotero # us\nDisallow: /pubs\n\nUser-agent: *\nAllow: /\n", "/pubs", false},
		"longest rule wins":         {"User-agent: *\nDisallow: /\nAllow: /pub\n", "/pubs", true},
		"wildcard and end anchor":   {"User-agent: *\nDisallow: /*bs$\n", "/pubs", false},
		"end anchor does not match": {"User-agent: *\nDisallow: /pu$\n", "/pubs", true},
		"redirect into disallowed":  {"User-agent: *\nDisallow: /private\n", "/moved", false},
	} {
		base := page(t, tt.robots, "doi:10.1000/a")
		_, err := Page(t.Context(), base+tt.path)
		if tt.allowed && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !tt.allowed && (err == nil || !strings.Contains(err.Error(), "robots.txt")) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestPageRefusals(t *testing.T) {
	status, robotsStatus := http.StatusForbidden, http.StatusNotFound
	contentType := "text/html"
	srv, _ := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(robotsStatus)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		fmt.Fprint(w, "doi:10.1000/a")
	}))
	for _, s := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusNotFound} {
		status = s
		if _, err := Page(t.Context(), srv.URL+"/pubs"); err == nil || !strings.Contains(err.Error(), "cannot be read") {
			t.Errorf("%d: got %v", s, err)
		}
	}
	status, contentType = http.StatusOK, "application/pdf"
	if _, err := Page(t.Context(), srv.URL+"/pubs"); err == nil || !strings.Contains(err.Error(), "not an HTML page") {
		t.Errorf("pdf: got %v", err)
	}
	contentType, robotsStatus = "text/html", http.StatusInternalServerError
	if _, err := Page(t.Context(), srv.URL+"/pubs"); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Errorf("robots 500: got %v", err)
	}
}

func TestPageCapsTheNumberOfPapers(t *testing.T) {
	var b strings.Builder
	for i := range maxPageIDs + 1 {
		fmt.Fprintf(&b, "doi:10.1000/n%d ", i)
	}
	base := page(t, "", b.String())
	if _, err := Page(t.Context(), base+"/pubs"); err == nil || !strings.Contains(err.Error(), "more than 1000") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckURL(t *testing.T) {
	for _, ok := range []string{"http://example.org/~a/pubs", "https://example.org/pubs?x=1"} {
		if _, err := CheckURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for in, want := range map[string]string{
		"ftp://example.org/x":                         "http or https",
		"file:///etc/passwd":                          "http or https",
		"example.org/pubs":                            "http or https",
		"https://user:secret@example.org/pubs":        "user name or password",
		"https://scholar.google.com/citations?user=x": "Google Scholar",
		"https://Scholar.Google.co.uk./citations":     "Google Scholar",
		"": "http or https",
	} {
		_, err := CheckURL(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckURL(%q) = %v, want %q", in, err, want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("the password is in the error: %v", err)
		}
	}
}

func TestPageRefusesAnAddressOverTheLimit(t *testing.T) {
	var asked []string
	long := "/" + strings.Repeat("a", 64<<10)
	srv, _ := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path[:min(len(r.URL.Path), 20)])
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/pubs":
			http.Redirect(w, r, long, http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "doi:10.1000/a")
		}
	}))
	for path, requests := range map[string]int{long: 0, "/pubs": 2} {
		asked = nil
		_, err := Page(t.Context(), srv.URL+path)
		if err == nil || !strings.Contains(err.Error(), "over 8 KB") || len(err.Error()) > 200 {
			t.Errorf("got %d bytes of error: %.200v", len(fmt.Sprint(err)), err)
		}
		if len(asked) != requests {
			t.Errorf("asked for %q", asked)
		}
	}
}

// Rules times path can take a while, so an interrupt stops the matching.
func TestRobotsMatchingStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := robotsAllows(ctx, "User-agent: *\nDisallow: /x\n", "/x"); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

// A page is untrusted, so reading it must take time in proportion to its size.
// Each of these took minutes or hours when a pattern rescanned the page.
func TestHostilePagesAreReadInReasonableTime(t *testing.T) {
	const size = 1 << 20
	repeat := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	for name, page := range map[string]string{
		"unclosed comments": repeat("<!--<style></style>"),
		"unclosed scripts":  repeat("<script><style></style>"),
		"closing brackets":  "doi:10.1000/x" + repeat(")"),
	} {
		done := make(chan struct{})
		go func() {
			pageDOIs(page)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: a page of %d bytes took over 30s", name, len(page))
		}
	}
}

// As a browser does, an unclosed comment, script or style runs to the end.
func TestPageDoesNotReadAfterAnUnclosedComment(t *testing.T) {
	for _, open := range []string{"<!--", "<script>", "<style>"} {
		if got := pageDOIs("doi:10.1000/shown " + open + " doi:10.1000/hidden"); !slices.Equal(got, []string{"10.1000/shown"}) {
			t.Errorf("%s: got %q", open, got)
		}
	}
}
