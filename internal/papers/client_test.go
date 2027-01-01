package papers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// serve points the ORCID and doi.org roots at h and records sleeps.
func serve(t *testing.T, h http.Handler) (*httptest.Server, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	oldORCID, oldDOI, oldSleep := ORCIDURL, DOIURL, Sleep
	t.Cleanup(func() { ORCIDURL, DOIURL, Sleep = oldORCID, oldDOI, oldSleep })
	slept := &[]time.Duration{}
	ORCIDURL, DOIURL = srv.URL, srv.URL
	Sleep = func(ctx context.Context, d time.Duration) error { *slept = append(*slept, d); return ctx.Err() }
	return srv, slept
}

func TestGetHonorsRetryAfterAndGivesUp(t *testing.T) {
	calls, after := 0, "7"
	srv, slept := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", after)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	resp, err := get(t.Context(), srv.URL, "text/plain", 100, nil)
	if err != nil || resp.status != http.StatusTooManyRequests {
		t.Fatalf("got %+v, %v", resp, err)
	}
	if calls != maxRetries+1 || !slices.Equal(*slept, []time.Duration{7 * time.Second, 7 * time.Second, 7 * time.Second}) {
		t.Fatalf("calls %d, slept %v", calls, *slept)
	}

	calls, after, *slept = 0, "86400", nil
	if _, err := get(t.Context(), srv.URL, "text/plain", 100, nil); err != nil || calls != 1 || len(*slept) != 0 {
		t.Fatalf("a day's wait must not be waited: calls %d, slept %v, %v", calls, *slept, err)
	}
}

func TestGetCapsTheBodyAndSendsNoCredentials(t *testing.T) {
	var header http.Header
	srv, _ := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		_, _ = w.Write([]byte(strings.Repeat("x", 11)))
	}))
	if _, err := get(t.Context(), srv.URL, "text/plain", 10, nil); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("got %v", err)
	}
	if header.Get("User-Agent") != "gotero/3" || header.Get("Accept") != "text/plain" {
		t.Fatalf("headers %v", header)
	}
	for name := range header {
		if strings.HasPrefix(name, "Zotero") || name == "Authorization" || name == "Cookie" {
			t.Fatalf("sent %s", name)
		}
	}
}

func TestRedirectsStayOnHTTPS(t *testing.T) {
	req := func(raw string) *http.Request {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	check := redirectPolicy(nil)
	via := []*http.Request{req("https://doi.org/10.1/a")}
	if err := check(req("https://api.crossref.org/x"), via); err != nil {
		t.Fatalf("https: %v", err)
	}
	for _, target := range []string{"http://api.crossref.org/x", "file:///etc/passwd", "ftp://x/y"} {
		if err := check(req(target), via); err == nil {
			t.Fatalf("redirect to %s allowed", target)
		}
	}
	if err := check(req("https://a/6"), slices.Repeat(via, 5)); err == nil {
		t.Fatal("endless redirects allowed")
	}
}
