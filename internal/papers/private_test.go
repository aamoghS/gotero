package papers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPrivateAddresses(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "127.8.9.1": true, "10.0.0.1": true, "172.16.0.1": true, "192.168.1.1": true,
		"169.254.169.254": true, "224.0.0.1": true, "0.0.0.0": true, "100.64.0.1": true, "100.127.255.254": true,
		"::1": true, "::": true, "fe80::1": true, "fe80::1%eth0": true, "ff02::1": true, "fd00::1": true,
		"::ffff:127.0.0.1": true, "::ffff:10.0.0.1": true,
		"93.184.216.34": false, "172.32.0.1": false, "100.63.0.1": false, "100.128.0.1": false, "2606:2800:220:1::1": false, "::ffff:8.8.8.8": false,
	} {
		if got := private(netip.AddrPortFrom(netip.MustParseAddr(addr), 80)); got != want {
			t.Errorf("%s: got %v", addr, got)
		}
	}
}

// site is a server that redirects /to?url to url and otherwise names a paper.
type site struct {
	url    string
	robots atomic.Value // where robots.txt redirects, if anywhere
	hits   atomic.Int32
}

func newSite(t *testing.T) *site {
	s := &site{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		to := r.URL.Query().Get("url")
		if r.URL.Path == "/robots.txt" {
			to, _ = s.robots.Load().(string)
			if to == "" {
				http.NotFound(w, r)
				return
			}
		}
		if to != "" {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "doi:10.1000/a")
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

func (s *site) to(target string) string { return s.url + "/to?url=" + url.QueryEscape(target) }

// makePublic has s stand in for a site on the internet.
func makePublic(t *testing.T, s *site) {
	u, err := url.Parse(s.url)
	if err != nil {
		t.Fatal(err)
	}
	old := private
	private = func(a netip.AddrPort) bool { return fmt.Sprint(a.Port()) != u.Port() && old(a) }
	t.Cleanup(func() { private = old })
}

func TestAPublicPageCannotRedirectToAPrivateAddress(t *testing.T) {
	public, inside := newSite(t), newSite(t)
	makePublic(t, public)
	byName := strings.Replace(inside.url, "127.0.0.1", "localhost", 1)
	refused := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "private address") {
			t.Errorf("%s: got %v", what, err)
		}
	}

	_, err := Page(t.Context(), public.to(inside.url+"/pubs"))
	refused("page", err)
	_, err = Page(t.Context(), public.to(byName+"/pubs"))
	refused("page, by name", err)
	public.robots.Store(inside.url + "/robots.txt")
	_, err = Page(t.Context(), public.url+"/pubs")
	refused("robots.txt", err)
	_, err = get(t.Context(), public.to(inside.url+"/x"), "text/plain", 100, nil)
	refused("a lookup", err)
	if n := inside.hits.Load(); n != 0 {
		t.Errorf("the private server got %d requests", n)
	}
}

func TestAPrivateURLMayRedirectToAnotherPrivateAddress(t *testing.T) {
	typed, other := newSite(t), newSite(t)
	typed.robots.Store(other.url + "/none.txt")
	if works, err := Page(t.Context(), typed.to(other.url+"/pubs")); err != nil || len(works) != 1 {
		t.Fatalf("got %v, %v", works, err)
	}
}

// A proxy is usually on a private address itself, and does the name lookups.
func TestFetchesThroughAProxy(t *testing.T) {
	var asked []string
	var target string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Host+r.URL.Path)
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/move":
			http.Redirect(w, r, target, http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "doi:10.1000/a")
		}
	}))
	t.Cleanup(proxy.Close)
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	through := old.(*http.Transport).Clone()
	through.Proxy = http.ProxyURL(proxyURL)
	http.DefaultTransport = through
	t.Cleanup(func() { http.DefaultTransport = old; through.CloseIdleConnections() })

	for _, to := range []string{"http://pubs.invalid/pubs", "http://other.invalid/pubs"} {
		target = to
		if works, err := Page(t.Context(), "http://pubs.invalid/move"); err != nil || len(works) != 1 {
			t.Errorf("to %s: got %v, %v", to, works, err)
		}
	}
	for _, to := range []string{"http://127.0.0.1:9/x", "http://10.1.2.3/x", "http://[::1]/x", "http://localhost/x"} {
		target, asked = to, nil
		if _, err := Page(t.Context(), "http://pubs.invalid/move"); err == nil || !strings.Contains(err.Error(), "private address") {
			t.Errorf("to %s: got %v, asked the proxy for %q", to, err, asked)
		}
	}
}
