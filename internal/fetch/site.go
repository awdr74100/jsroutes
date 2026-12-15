package fetch

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Scope selects which of a page's scripts are fetched.
type Scope int

// Scopes, narrowest first.
const (
	Origin Scope = iota // same scheme, host and port as the page
	Site                // the page's registrable domain and its subdomains
	All                 // any public host; private ones only from a private page
)

// ParseScope parses a scope name: origin, site or all.
func ParseScope(s string) (Scope, error) {
	switch s {
	case "origin":
		return Origin, nil
	case "site":
		return Site, nil
	case "all":
		return All, nil
	}
	return 0, fmt.Errorf("want origin, site or all, got %q", s)
}

// page is the context requests are checked against: the URL the user
// gave and the final URL after redirects.
type page struct {
	given, final *url.URL
	scope        Scope
	private      bool   // page is on a private address, so its scripts may be
	host         string // Host header override for the page's own host
}

// inScope reports whether u may be fetched for the page.
func (p *page) inScope(u *url.URL) bool {
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return false
	}
	switch p.scope {
	case Origin:
		return strings.EqualFold(u.Scheme, p.final.Scheme) && hostKey(u) == hostKey(p.final)
	case Site:
		return site(u.Hostname()) == site(p.given.Hostname())
	case All:
		return true
	}
	return false
}

// pageHop reports whether the page may redirect to u: within its site,
// or to any public host for scope All.
func (p *page) pageHop(u *url.URL) bool {
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return false
	}
	return p.scope == All || site(u.Hostname()) == site(p.given.Hostname())
}

// trusted reports whether u may receive the user's headers: it is on the
// site the user named, and is not plain HTTP when the user named HTTPS.
func (p *page) trusted(u *url.URL) bool {
	return site(u.Hostname()) == site(p.given.Hostname()) &&
		(!strings.EqualFold(p.given.Scheme, "https") || strings.EqualFold(u.Scheme, "https"))
}

// hostOverride reports whether u is the page's own host and so gets the
// user's Host header.
func (p *page) hostOverride(u *url.URL) bool {
	return p.host != "" && hostKey(u) == hostKey(p.given)
}

// hostKey normalizes u's host for comparison: lower case, no trailing
// dot, and an explicit port, defaulting to the scheme's.
func hostKey(u *url.URL) string {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	return net.JoinHostPort(host, port)
}

// hostPort returns the address a proxy is dialed at.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = defaultPort(u.Scheme)
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func defaultPort(scheme string) string {
	switch strings.ToLower(scheme) {
	case "https", "wss":
		return "443"
	case "socks5", "socks5h":
		return "1080"
	}
	return "80"
}

// site returns host's registrable domain: app.example.com and
// static.example.com are one site; example.github.io and
// other.github.io are two. An IP address or a name with no public suffix
// is its own site.
func site(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if net.ParseIP(host) != nil {
		return host
	}
	if d, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return d
	}
	return host
}

// private reports whether a public page must not reach a: loopback,
// private networks, link-local (including cloud metadata), shared
// address space and unspecified addresses.
func private(a netip.Addr) bool {
	a = a.Unmap()
	if a.Is6() && nat64.Contains(a) {
		b := a.As16() // 64:ff9b::/96 carries an IPv4 address in its last four bytes
		return private(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

var (
	nat64 = netip.MustParsePrefix("64:ff9b::/96")
	// reserved are ranges not reachable on the internet that the checks
	// above do not cover.
	reserved = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),     // "this network"
		netip.MustParsePrefix("100.64.0.0/10"), // shared address space (carrier-grade NAT)
		netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
		netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
		netip.MustParsePrefix("240.0.0.0/4"),   // reserved, and broadcast
		netip.MustParsePrefix("fec0::/10"),     // site-local, deprecated but routed by some
	}
)

// privateHost reports whether host is a private address, or a name that
// is private by its form.
func privateHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if a, err := netip.ParseAddr(host); err == nil {
		return private(a)
	}
	if a, ok := ipv4Loose(host); ok {
		return private(a)
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localdomain") || !strings.Contains(host, ".")
}

// ipv4Loose reads an IPv4 address in the forms inet_aton accepts, which a
// proxy or a resolver may: one to four parts, each decimal, octal (0177)
// or hexadecimal (0x7f), the last filling the bytes left - 127.1,
// 0x7f.1, 2130706433.
func ipv4Loose(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	var vals []uint64
	for _, p := range parts {
		v, err := strconv.ParseUint(p, 0, 32) // base 0: 0x.. hexadecimal, 0.. octal
		if err != nil || p == "" {
			return netip.Addr{}, false
		}
		vals = append(vals, v)
	}
	var n uint64
	for i, v := range vals[:len(vals)-1] {
		if v > 0xff {
			return netip.Addr{}, false
		}
		n |= v << (8 * (3 - uint(i)))
	}
	last := vals[len(vals)-1]
	if last >= 1<<(8*(5-uint(len(vals)))) {
		return netip.Addr{}, false
	}
	n |= last
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(n)) //nolint:gosec // n < 1<<32: each part was bounded above
	return netip.AddrFrom4(b), true
}
