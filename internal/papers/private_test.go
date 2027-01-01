package papers

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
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
		// NAT64 and 6to4 addresses carry an IPv4 address.
		"64:ff9b::7f00:1": true, "64:ff9b::c0a8:101": true, "2002:7f00:1::": true, "2002:c0a8:101::1": true,
		"64:ff9b::808:808": false, "2002:808:808::1": false,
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

// dns answers every lookup from f, which is given a name and returns its IPv4
// addresses; none means there is no such name. Nothing leaves this computer.
func dns(t *testing.T, f func(name string) []string) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			var labels []string
			i := 12
			for ; i < n && b[i] != 0; i += int(b[i]) + 1 {
				labels = append(labels, string(b[i+1:i+1+int(b[i])]))
			}
			end := i + 5 // the root label, the type and the class
			r := append([]byte{}, b[:end]...)
			r[2], r[3] = 0x81, 0x80
			clear(r[6:12])
			ips := f(strings.ToLower(strings.Join(labels, ".")))
			switch {
			case ips == nil:
				r[3] = 0x83
			case binary.BigEndian.Uint16(b[i+1:]) == 1: // an A query
				r[7] = byte(len(ips))
				for _, ip := range ips {
					a := netip.MustParseAddr(ip).As4()
					r = append(append(r, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4), a[:]...)
				}
			}
			_, _ = pc.WriteTo(r, from)
		}
	}()
	old := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "udp4", pc.LocalAddr().String())
	}}
	t.Cleanup(func() { net.DefaultResolver = old })
}

// transport replaces the default transport with a copy that uses proxy.
func transport(t *testing.T, proxy func(*http.Request) (*url.URL, error)) {
	old := http.DefaultTransport
	tr := old.(*http.Transport).Clone()
	tr.Proxy = proxy
	http.DefaultTransport = tr
	t.Cleanup(func() { http.DefaultTransport = old; tr.CloseIdleConnections() })
}

// elsewhere has 127.0.0.2 stand for an address on the internet.
func elsewhere(t *testing.T) {
	old := private
	private = func(a netip.AddrPort) bool { return a.Addr().Unmap().String() != "127.0.0.2" && old(a) }
	t.Cleanup(func() { private = old })
}

func TestAPrivateURLLosesItsStatusOnceAPublicAddressAnswers(t *testing.T) {
	typed, public, inside := newSite(t), newSite(t), newSite(t)
	makePublic(t, public)
	_, err := Page(t.Context(), typed.to(public.to(inside.url+"/pubs")))
	if n := inside.hits.Load(); err == nil || !strings.Contains(err.Error(), "private address") || n != 0 {
		t.Errorf("got %v, and the private server got %d requests", err, n)
	}
}

// A name can answer with a private address first and a public one next.
func TestADNSRebindCannotMakeAPublicPagePrivate(t *testing.T) {
	elsewhere(t)
	transport(t, nil)
	inside := newSite(t)
	// A device on the network, on the port of the page.
	device := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		http.NotFound(w, r)
	}))
	t.Cleanup(device.Close)
	_, port, err := net.SplitHostPort(device.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.2:"+port)
	if err != nil {
		t.Skipf("no second loopback address: %v", err)
	}
	attacker := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, inside.url+"/pubs", http.StatusFound)
	})}
	go func() { _ = attacker.Serve(ln) }()
	t.Cleanup(func() { attacker.Close() })
	var asked atomic.Int32
	dns(t, func(name string) []string {
		switch {
		case name != "evil.test":
			return nil
		case asked.Add(1) == 1:
			return []string{"127.0.0.1"}
		}
		return []string{"127.0.0.2"}
	})

	_, err = Page(t.Context(), "http://evil.test:"+port+"/pubs")
	if n := inside.hits.Load(); err == nil || !strings.Contains(err.Error(), "private address") || n != 0 {
		t.Errorf("got %v, and the private server got %d requests", err, n)
	}
}

// A proxy is usually on a private address itself, and does the name lookups, so
// a lookup here does not say where it connects.
func TestFetchesThroughAProxy(t *testing.T) {
	elsewhere(t)
	dns(t, func(name string) []string {
		switch name {
		case "pubs.test":
			return []string{"127.0.0.2"}
		case "mixed.test":
			return []string{"127.0.0.2", "127.0.0.3"}
		case "inside.test":
			return []string{"127.0.0.3"}
		}
		return nil
	})
	var asked, hops []string
	var target string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Host+r.URL.Path)
		switch r.URL.Path {
		case "/robots.txt":
			http.NotFound(w, r)
		case "/move":
			to := target
			if len(hops) > 0 {
				to, hops = hops[0], hops[1:]
			}
			http.Redirect(w, r, to, http.StatusFound)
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
	inside := newSite(t)
	// As Go does by default, this sends one loopback address directly.
	transport(t, func(r *http.Request) (*url.URL, error) {
		if "http://"+r.URL.Host == inside.url {
			return nil, nil
		}
		return proxyURL, nil
	})
	allowed := func(from, to string) {
		t.Helper()
		target = to
		if works, err := Page(t.Context(), from); err != nil || len(works) != 1 {
			t.Errorf("%s to %s: got %v, %v", from, to, works, err)
		}
	}
	refused := func(from, to string) {
		t.Helper()
		target, asked = to, nil
		if _, err := Page(t.Context(), from); err == nil || !strings.Contains(err.Error(), "private address") {
			t.Errorf("%s to %s: got %v, asked the proxy for %q", from, to, err, asked)
		}
	}

	allowed("http://pubs.test/move", "http://pubs.test/pubs")
	allowed("http://pubs.test/move", "http://other.test/pubs") // left to the proxy
	allowed("http://mixed.test/move", "http://mixed.test/pubs")
	allowed("http://10.0.0.5/move", "http://10.0.0.6/pubs")
	for _, from := range []string{"http://pubs.test/move", "http://mixed.test/move"} {
		for _, to := range []string{
			"http://127.0.0.1:9/x", "http://10.1.2.3/x", "http://[::1]/x", "http://[64:ff9b::a01:203]/x",
			"http://localhost/x", "http://LocalHost./x", "http://a.localhost/x", "http://inside.test/x",
			"http://127.1/x", "http://2130706433/x", "http://0x7f.1/x", "http://127.0.0.1./x", "http://0x7f000001/x",
			inside.url + "/x",
		} {
			refused(from, to)
		}
	}
	// A private address the user gave stops being one after a public answer.
	hops = []string{"http://pubs.test/move", "http://10.0.0.6/x"}
	refused("http://10.0.0.5/move", "")
	if n := inside.hits.Load(); n != 0 {
		t.Errorf("the private server got %d requests", n)
	}
}
