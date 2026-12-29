package console

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

// FIRST-LOGIN, D191: the peer behind a reverse proxy. The failure budget is keyed on the TCP peer (ADR-031 section 3), and behind a proxy every browser has the proxy's address: a
// person outside who turns the setup code over and the owner who sets the first password would be ONE peer, and the budget would refuse the owner. The operator therefore names the
// proxies (console.trusted_proxies); for the password sign-in's own routes a request from one of them is counted under the address its X-Forwarded-For names. Nothing else of the
// gate uses it: the forward-auth path and every other count stay on the TCP peer, as ADR-031 says.

// ParseProxy reads one entry of console.trusted_proxies: an IP address or a CIDR range. A range that covers the whole of an address family is refused (it would trust everybody).
func ParseProxy(s string) (netip.Prefix, error) {
	if s == "" {
		return netip.Prefix{}, fmt.Errorf("an empty entry")
	}
	var p netip.Prefix
	if strings.Contains(s, "/") {
		var err error
		if p, err = netip.ParsePrefix(s); err != nil {
			return netip.Prefix{}, fmt.Errorf("%q is not an IP address or a CIDR range", clipStr(s, 40))
		}
		if p.Bits() == 0 {
			return netip.Prefix{}, fmt.Errorf("%q would name every address a proxy: name the proxy's own address or its network", clipStr(s, 40))
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an IP address or a CIDR range", clipStr(s, 40))
	}
	return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
}

func clipStr(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// peerTrusted says the TCP peer is one of the named proxies.
func peerTrusted(list []netip.Prefix, peer string) bool {
	a, err := netip.ParseAddr(peer)
	return err == nil && trusted(list, a)
}

func trusted(list []netip.Prefix, a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// clientOf is the address a request of the password sign-in is counted under: the TCP peer, unless the peer is one of the named proxies, and then the rightmost address of
// X-Forwarded-For that is not a named proxy (a proxy appends the address it saw, so the left of the header is the client's own word and is never read). A header that is missing or
// does not parse gives the TCP peer. forwarded says the request carried a forwarded-address header at all.
func clientOf(list []netip.Prefix, peer string, h http.Header) (client string, forwarded bool) {
	forwarded = h.Get("X-Forwarded-For") != "" || h.Get("Forwarded") != "" || h.Get("X-Real-Ip") != ""
	pa, err := netip.ParseAddr(peer)
	if err != nil || !trusted(list, pa) {
		return peer, forwarded
	}
	var parts []string
	for _, v := range h.Values("X-Forwarded-For") {
		parts = append(parts, strings.Split(v, ",")...)
	}
	for i := len(parts) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil {
			return peer, forwarded // not an address: the proxy's own count, never a guess
		}
		if !trusted(list, a) {
			return a.Unmap().String(), forwarded
		}
	}
	return peer, forwarded
}
