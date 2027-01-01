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
	"sync"
	"syscall"
	"time"
)

// A page is untrusted, and can redirect to an address that only this computer or
// its network reaches. Such an address is fetched only when the URL the user
// gave is on one itself.

// shared is carrier-grade NAT space, which VPNs such as Tailscale also use.
var shared = netip.MustParsePrefix("100.64.0.0/10")

// private reports whether a is such an address. Tests replace it.
var private = func(a netip.AddrPort) bool {
	ip := a.Addr().Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || shared.Contains(ip)
}

var errPrivate = errors.New("zotero: refusing to connect to a private address")

// chain is the fetches made for one URL: its robots.txt, itself and where they
// redirect. Whether the first is answered from a private address says whether
// the others may be.
type chain struct{ started, private bool }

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
	switch {
	case !c.started:
		c.started = true
		if proxy != nil {
			c.private = privateHost(req.Context(), req.URL)
			break
		}
		// The connection says where the answer came from, which a second
		// lookup of the name might not.
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			a, err := netip.ParseAddrPort(i.Conn.RemoteAddr().String())
			c.private = err == nil && private(a)
		}}))
	case c.private:
	case proxy == nil:
		return direct().RoundTrip(req)
	case privateHost(req.Context(), req.URL):
		return nil, errPrivate
	}
	return http.DefaultTransport.RoundTrip(req)
}

// privateHost reports whether u's host resolves to a private address here. It
// is for requests through a proxy, where only the proxy sees the connection. A
// name that does not resolve here is left to the proxy.
func privateHost(ctx context.Context, u *url.URL) bool {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	port, _ := strconv.ParseUint(u.Port(), 10, 16)
	return err == nil && slices.ContainsFunc(ips, func(ip netip.Addr) bool { return private(netip.AddrPortFrom(ip, uint16(port))) })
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
