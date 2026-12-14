package middleware

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"syscall"
	"time"

	"github.com/mockzilla/mockzilla/v2/pkg/config"
)

var errUpstreamAddressNotAllowed = errors.New("upstream address not allowed")

var (
	alwaysBlockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("fd00:ec2::/32"),
		netip.MustParsePrefix("100.100.100.200/32"),
	}

	nonPublicPrefixes = []netip.Prefix{
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("::/128"),
		netip.MustParsePrefix("224.0.0.0/4"),
		netip.MustParsePrefix("ff00::/8"),
		netip.MustParsePrefix("255.255.255.255/32"),
	}

	embeddedV4Prefixes = []struct {
		prefix netip.Prefix
		offset int
	}{
		{netip.MustParsePrefix("64:ff9b::/96"), 12},
		{netip.MustParsePrefix("2002::/16"), 2},
	}

	v4CompatiblePrefix = netip.MustParsePrefix("::/96")
)

var errUpstreamHostNotAllowed = errors.New("upstream host not allowed")

// UpstreamPolicy is the server operator's rules for upstream calls.
type UpstreamPolicy struct {
	AllowPrivate bool
	AllowHosts   []string
}

var defaultUpstreamTransport = newUpstreamTransport(false, nil, http.ProxyFromEnvironment)

var upstreamTransports sync.Map

// upstreamTransportFor returns the shared transport for a policy, building it on first use.
func upstreamTransportFor(p UpstreamPolicy) (http.RoundTripper, error) {
	hosts, err := config.ParseAllowHosts(p.AllowHosts)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%t|%s", p.AllowPrivate, hosts.Key())
	if rt, ok := upstreamTransports.Load(key); ok {
		return rt.(http.RoundTripper), nil
	}
	rt, _ := upstreamTransports.LoadOrStore(key, newUpstreamTransport(p.AllowPrivate, hosts, http.ProxyFromEnvironment))
	return rt.(http.RoundTripper), nil
}

type upstreamGuard struct {
	allowPrivate bool
	hosts        *config.HostMatcher
	proxies      sync.Map
}

// hostGate refuses every request, redirect hops included, whose host is not listed.
type hostGate struct {
	next  http.RoundTripper
	hosts *config.HostMatcher
}

func (h *hostGate) RoundTrip(req *http.Request) (*http.Response, error) {
	if !h.hosts.MatchURL(req.URL) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("%w: %s (not in upstream.allowHosts)", errUpstreamHostNotAllowed, req.URL.Hostname())
	}
	return h.next.RoundTrip(req)
}

func newUpstreamTransport(allowPrivate bool, hosts *config.HostMatcher, proxyFunc func(*http.Request) (*url.URL, error)) http.RoundTripper {
	g := &upstreamGuard{allowPrivate: allowPrivate, hosts: hosts}
	newDialer := func(allowPrivate bool) *net.Dialer {
		return &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   upstreamDialControl(allowPrivate),
		}
	}
	strict, toProxy := newDialer(allowPrivate), newDialer(true)
	listed := toProxy

	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = g.guardProxy(proxyFunc)
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, ok := g.proxies.Load(addr); ok {
			return toProxy.DialContext(ctx, network, addr)
		}
		if g.hosts.MatchAddr(addr) {
			return listed.DialContext(ctx, network, addr)
		}
		return strict.DialContext(ctx, network, addr)
	}
	if hosts == nil {
		return t
	}
	return &hostGate{next: t, hosts: hosts}
}

// guardProxy checks the request's target before it goes to the proxy, since the dial check then sees only the proxy.
func (g *upstreamGuard) guardProxy(next func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		proxy, err := next(req)
		if err != nil || proxy == nil {
			return proxy, err
		}
		if err := g.checkTarget(req); err != nil {
			return nil, err
		}
		g.proxies.Store(proxyDialAddr(proxy), struct{}{})
		return proxy, nil
	}
}

func (g *upstreamGuard) checkTarget(req *http.Request) error {
	allowPrivate := g.allowPrivate || g.hosts.MatchURL(req.URL)
	host := req.URL.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		return refuseBlocked(ip, allowPrivate)
	}
	addrs, err := net.DefaultResolver.LookupNetIP(req.Context(), "ip", host)
	if err != nil {
		// A proxied network often cannot resolve outside names; the proxy will.
		return nil
	}
	for _, ip := range addrs {
		if err := refuseBlocked(ip, allowPrivate); err != nil {
			return err
		}
	}
	return nil
}

func proxyDialAddr(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func refuseBlocked(ip netip.Addr, allowPrivate bool) error {
	if reason := blockedReason(ip, allowPrivate); reason != "" {
		return fmt.Errorf("%w: %s (%s)", errUpstreamAddressNotAllowed, normalizeUpstreamAddr(ip), reason)
	}
	return nil
}

func upstreamDialControl(allowPrivate bool) func(network, address string, c syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: %s", errUpstreamAddressNotAllowed, address)
		}
		return refuseBlocked(ap.Addr(), allowPrivate)
	}
}

func normalizeUpstreamAddr(ip netip.Addr) netip.Addr {
	ip = ip.WithZone("").Unmap()
	if !ip.Is6() {
		return ip
	}
	b := ip.As16()
	for _, e := range embeddedV4Prefixes {
		if e.prefix.Contains(ip) {
			return netip.AddrFrom4([4]byte(b[e.offset : e.offset+4]))
		}
	}
	// IPv4-compatible ::a.b.c.d, excluding :: and ::1
	if ip != netip.IPv6Unspecified() && ip != netip.IPv6Loopback() && v4CompatiblePrefix.Contains(ip) {
		return netip.AddrFrom4([4]byte(b[12:16]))
	}
	return ip
}

const (
	reasonMetadata = "cloud metadata address"
	reasonPrivate  = "private address; set upstream.allowPrivate: true to allow it"
)

// blockedReason returns why ip must not be dialed, or "" when it may be.
// Cloud metadata addresses are always blocked; other non-public ranges unless allowPrivate is set.
func blockedReason(ip netip.Addr, allowPrivate bool) string {
	ip = normalizeUpstreamAddr(ip)
	for _, p := range alwaysBlockedPrefixes {
		if p.Contains(ip) {
			return reasonMetadata
		}
	}
	if allowPrivate {
		return ""
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(ip) {
			return reasonPrivate
		}
	}
	return ""
}

func isBlockedUpstreamAddr(ip netip.Addr, allowPrivate bool) bool {
	return blockedReason(ip, allowPrivate) != ""
}
