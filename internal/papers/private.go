package papers

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A page is untrusted, and can redirect to an address that only this computer or
// its network reaches. Such an address is fetched only when the URL the user
// gave is on one itself.

var (
	// shared is carrier-grade NAT space, which VPNs such as Tailscale also use.
	shared = netip.MustParsePrefix("100.64.0.0/10")
	// Addresses under these carry an IPv4 address that is reached in the end.
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// private reports whether a is such an address. Tests replace it.
var private = func(a netip.AddrPort) bool {
	ip := a.Addr().Unmap()
	switch b := ip.As16(); {
	case nat64.Contains(ip):
		ip = netip.AddrFrom4([4]byte(b[12:]))
	case sixToFour.Contains(ip):
		ip = netip.AddrFrom4([4]byte(b[2:6]))
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || shared.Contains(ip)
}

var errPrivate = errors.New("zotero: refusing to connect to a private address")

// chain is the fetches made for one URL: its robots.txt, itself and where they
// redirect. The others may reach a private address only while private addresses
// answer, starting with the first.
type chain struct {
	started, private bool
	host             string // the host and port of the URL the user gave
}

type chainKey struct{}

func withChain(ctx context.Context) context.Context {
	return context.WithValue(ctx, chainKey{}, &chain{})
}

// guard is the transport of every fetch.
type guard struct{}

func (guard) RoundTrip(req *http.Request) (*http.Response, error) {
	c := req.Context().Value(chainKey{}).(*chain)
	find := http.ProxyFromEnvironment
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		find = t.Proxy
	}
	var proxy *url.URL
	if find != nil {
		var err error
		if proxy, err = find(req); err != nil {
			return nil, err
		}
	}
	first := !c.started
	if first {
		c.started, c.host = true, req.URL.Host
	}
	switch {
	case proxy != nil:
		// Only the proxy sees the connection, and its name lookups may not agree
		// with ones made here, so only an address written out earns any trust.
		written, err := writtenPrivate(req.URL)
		if err != nil {
			return nil, err
		}
		c.private = (first || c.private) && written
		if !c.private && (written || req.URL.Host != c.host && privateHost(req.Context(), req.URL)) {
			return nil, errPrivate
		}
	case first || c.private:
		// The connection says where the answer came from, which a second
		// lookup of the name might not.
		c.private = false
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			a, err := netip.ParseAddrPort(i.Conn.RemoteAddr().String())
			c.private = err == nil && private(a)
		}}))
	default:
		return direct().RoundTrip(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// writtenPrivate reports whether u names a private address without a lookup. A
// host that ends in a number but is not an address as netip writes it, such as
// 127.1 or 0x7f000001, is refused, since a proxy may read it as one.
func writtenPrivate(u *url.URL) (bool, error) {
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		return private(netip.AddrPortFrom(ip, portOf(u))), nil
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	last := name[strings.LastIndexByte(name, '.')+1:]
	digits := "0123456789"
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		last, digits = "0"+hex, "0123456789abcdef"
	}
	if last != "" && strings.Trim(last, digits) == "" {
		return false, errPrivate
	}
	return name == "localhost" || strings.HasSuffix(name, ".localhost"), nil
}

func portOf(u *url.URL) uint16 {
	port, _ := strconv.ParseUint(u.Port(), 10, 16)
	return uint16(port)
}

// privateHost reports whether u's host resolves to a private address here. It
// is for requests through a proxy, where only the proxy sees the connection. A
// name that does not resolve here is left to the proxy.
func privateHost(ctx context.Context, u *url.URL) bool {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	return err == nil && slices.ContainsFunc(ips, func(ip netip.Addr) bool { return private(netip.AddrPortFrom(ip, portOf(u))) })
}

// direct is the default transport without its proxy, refusing private addresses
// once names are resolved. It has its own connections, so that one a trusted
// fetch opened is never reused.
var direct = sync.OnceValue(func() *http.Transport {
	t := &http.Transport{ForceAttemptHTTP2: true}
	if d, ok := http.DefaultTransport.(*http.Transport); ok {
		t = d.Clone()
	}
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if a, err := netip.ParseAddrPort(address); err != nil || private(a) {
			return errPrivate
		}
		return nil
	}}
	t.Proxy, t.DialContext, t.DialTLSContext = nil, dialer.DialContext, nil
	return t
})
