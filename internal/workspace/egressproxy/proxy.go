// Package egressproxy is the egress proxy of a workspace (ADR-038 section 7.4, D106): an HTTP CONNECT proxy that allows HTTPS to the exact host names of its allow list and
// nothing else. It runs in its own container, on the workspace's internal network and an egress network, with no capability, a read-only root and no state.
//
// What it refuses, each with a status and no body that says more: any method but CONNECT (no plain HTTP, no `GET http://...`), any port but 443, a target that is an address
// literal (IPv4, IPv6, with or without brackets, decimal or hex spellings are not host names and are refused as literals too), a name that is not exactly in the list (no
// wildcard, no suffix match, and a name that is not in lower case is refused, not folded), a name that resolves to anything but public unicast addresses (loopback, private, link-local, CGNAT, multicast, unspecified, the
// documentation ranges, IPv4-mapped and 6to4/Teredo forms of those), and a name with no address. It resolves the name itself, checks every address it got and dials one of
// those addresses, never the name again (no second resolution to rebind). Domain fronting stays the accepted residual of ADR-035 Q8: the proxy sees the name in CONNECT, not
// the one in the TLS handshake.
package egressproxy

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// hostPattern is the name shape of claudecode.ValidEgressHost (one exact lower-case DNS name, at least one dot, no wildcard); the proxy does not import the adapter.
var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// ParseAllow reads the allow file: one exact host name per line, blank lines ignored. Anything else (an upper-case name, a wildcard, a path, an address literal, a name twice)
// is an error, so a typo is never a silent hole; at most 256 names.
func ParseAllow(raw []byte) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, l := range strings.Split(string(raw), "\n") {
		if l == "" {
			continue
		}
		if len(l) > 253 || !hostPattern.MatchString(l) || IsLiteral(l) || seen[l] {
			return nil, errors.New("allow list: not one exact host name")
		}
		seen[l] = true
		out = append(out, l)
		if len(out) > 256 {
			return nil, errors.New("allow list: too many names")
		}
	}
	if len(out) == 0 {
		return nil, errors.New("allow list: empty")
	}
	return out, nil
}

// ParseAllowEnv reads the allow list from its environment form: the names, comma-separated (the Bridge's CIRAK_PROXY_ALLOW). A comma-only or empty list is an error, as an empty
// file is: a proxy that allows nothing is a mistake, not a setting.
func ParseAllowEnv(v string) ([]string, error) {
	return ParseAllow([]byte(strings.ReplaceAll(v, ",", "\n") + "\n"))
}

// IsLiteral says whether h is an address spelled as a number: dotted, bracketed, colon form, or an all-digit or 0x name that a resolver library would read as an address.
func IsLiteral(h string) bool {
	h = strings.Trim(h, "[]")
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	if strings.ContainsAny(h, ":%") {
		return true
	}
	last := h[strings.LastIndex(h, ".")+1:]
	for _, c := range last { // a final label that is all digits or 0x... is a number, not a name (inet_aton reads 1.2.3.4294967295)
		if c < '0' || c > '9' {
			return strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" && len(last) > 2
		}
	}
	return true
}

var denied = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b::/96", "100::/64", "2001::/32", "2001:db8::/32", "fc00::/7", "fe80::/10", "ff00::/8",
		"::/96", "::ffff:0:0:0/96", "64:ff9b:1::/48", "fec0::/10", "3fff::/20", // IPv4-compatible, SIIT, local-use NAT64, site-local (deprecated), documentation (RFC 9637): none is a public destination
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

// Public says whether an address may be dialled: a unicast address outside every denied range. An IPv4-mapped IPv6 address is checked as its IPv4 form, and a 6to4 address (2002::/16)
// as the IPv4 address it embeds; 2002::/16 and Teredo (2001::/32) are refused whole.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	if a.Is6() && a.As16()[0] == 0x20 && a.As16()[1] == 0x02 {
		return false
	}
	for _, p := range denied {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// Config is the proxy's whole configuration. Resolve and Dial are the real network in production (nil); a test gives fakes.
type Config struct {
	Allow     []string
	Resolve   func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial      func(ctx context.Context, addr netip.AddrPort) (net.Conn, error)
	MaxConns  int           // simultaneous tunnels; default 64
	Idle      time.Duration // a tunnel with no byte either way for this long is closed; default 5 minutes
	Connect   time.Duration // resolve and dial together; default 15 seconds
	OnRefused func(reason string)
	// Password (D195 (3), Kubernetes): when set, every request must carry `Proxy-Authorization: Basic` of "cirak:<Password>", compared in constant time; anything else is
	// 407 before the request is read further. Without it (the Docker provider) the proxy is reached only from its own workspace's network and asks for nothing.
	Password string
}

// ProxyUser is the user name of the credential.
const ProxyUser = "cirak"

// Handler serves the proxy. Use it with an http.Server that has ReadHeaderTimeout and a small MaxHeaderBytes.
type Handler struct {
	allow map[string]bool
	cfg   Config
	open  atomic.Int64
}

// New returns a handler; an empty allow list is an error (a proxy that allows nothing is a mistake, not a configuration).
func New(cfg Config) (*Handler, error) {
	if len(cfg.Allow) == 0 {
		return nil, errors.New("egressproxy: empty allow list")
	}
	if cfg.Password != "" && (len(cfg.Password) < 32 || len(cfg.Password) > 256 || strings.ContainsAny(cfg.Password, ":@/ \t\r\n")) {
		return nil, errors.New("egressproxy: the password must be 32 to 256 characters with no separator")
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 64
	}
	if cfg.Idle <= 0 {
		cfg.Idle = 5 * time.Minute
	}
	if cfg.Connect <= 0 {
		cfg.Connect = 15 * time.Second
	}
	if cfg.Resolve == nil {
		cfg.Resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if cfg.Dial == nil {
		cfg.Dial = func(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", a.String())
		}
	}
	h := &Handler{allow: map[string]bool{}, cfg: cfg}
	for _, n := range cfg.Allow {
		h.allow[n] = true
	}
	return h, nil
}

func (h *Handler) refuse(w http.ResponseWriter, status int, reason string) {
	if h.cfg.OnRefused != nil {
		h.cfg.OnRefused(reason)
	}
	w.Header().Set("Content-Length", "0")
	w.WriteHeader(status)
}

// ServeHTTP is the whole proxy.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.cfg.Password != "" && !h.authorized(r.Header.Get("Proxy-Authorization")) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="cirak"`)
		h.refuse(w, http.StatusProxyAuthRequired, "credential")
		return
	}
	if r.Method != http.MethodConnect {
		h.refuse(w, http.StatusMethodNotAllowed, "method") // no plain HTTP: the one thing the proxy does is CONNECT
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != "443" {
		h.refuse(w, http.StatusForbidden, "port")
		return
	}
	if host != strings.ToLower(host) || IsLiteral(host) || !h.allow[host] {
		h.refuse(w, http.StatusForbidden, "host")
		return
	}
	if h.open.Add(1) > int64(h.cfg.MaxConns) {
		h.open.Add(-1)
		h.refuse(w, http.StatusServiceUnavailable, "busy")
		return
	}
	defer h.open.Add(-1)
	ctx, cancel := context.WithTimeout(r.Context(), h.cfg.Connect)
	addrs, err := h.cfg.Resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		cancel()
		h.refuse(w, http.StatusBadGateway, "resolve")
		return
	}
	for _, a := range addrs { // every address must be public: one private answer refuses the name (a name that points inside is not a name to allow)
		if !Public(a) {
			cancel()
			h.refuse(w, http.StatusForbidden, "range")
			return
		}
	}
	var up net.Conn
	for _, a := range addrs {
		if up, err = h.cfg.Dial(ctx, netip.AddrPortFrom(a.Unmap(), 443)); err == nil {
			break
		}
	}
	cancel()
	if err != nil || up == nil {
		h.refuse(w, http.StatusBadGateway, "dial")
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = up.Close()
		h.refuse(w, http.StatusInternalServerError, "hijack")
		return
	}
	cl, rw, err := hj.Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	_, _ = io.WriteString(cl, "HTTP/1.1 200 Connection Established\r\n\r\n")
	splice(cl, rw.Reader, up, h.cfg.Idle)
}

// splice copies both ways until either side ends or the tunnel is idle; both ends are closed.
func splice(client net.Conn, clientRd *bufio.Reader, up net.Conn, idle time.Duration) {
	var once sync.Once
	closeBoth := func() { once.Do(func() { _ = client.Close(); _ = up.Close() }) }
	defer closeBoth()
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	touch := func() { last.Store(time.Now().UnixNano()) }
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(&touching{up, touch}, clientRd)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(&touching{client, touch}, up)
		done <- struct{}{}
	}()
	tick := time.NewTicker(idle / 4)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			if time.Since(time.Unix(0, last.Load())) > idle {
				return
			}
		}
	}
}

type touching struct {
	w     io.Writer
	touch func()
}

func (t *touching) Write(p []byte) (int, error) { t.touch(); return t.w.Write(p) }

// authorized compares the request's credential with the proxy's, in constant time over the whole value.
func (h *Handler) authorized(v string) bool {
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(ProxyUser+":"+h.cfg.Password))
	return subtle.ConstantTimeCompare([]byte(v), []byte(want)) == 1
}
