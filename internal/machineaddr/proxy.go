package machineaddr

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
)

// The PROXY protocol header (section 14.6), read before the TLS handshake. The specification is https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt;
// two rules here depart from it on purpose and nobody should "fix" them: a header that carries no client address (version 2 LOCAL, version 1
// UNKNOWN, the UNSPEC or a Unix family, an unspecified address) is REFUSED, never answered with the proxy's own address; and a trusted peer
// without a header is refused (no mixed mode: the receiver must not guess).

// Errors of ReadProxy. ErrNoAddress (approval.go) is the one for a header that carries no client address.
var (
	ErrUntrustedHeader = errors.New("proxy header from a peer that is not trusted")
	ErrMissingHeader   = errors.New("no proxy header from a trusted peer")
	ErrMalformed       = errors.New("malformed proxy header")
	ErrTooLong         = errors.New("proxy header over its bound")
)

const (
	v1Max     = 107 // a version 1 line is invalid after 107 characters, its CRLF included (the specification)
	v2Max     = 256 // a version 2 header is at most 256 bytes in all here (the record's own number, section 14.6 rule 2)
	v2HdrLen  = 16
	v1Prefix  = "PROXY "
	famTCP4   = 0x11
	famTCP6   = 0x21
	addr4Len  = 12
	addr6Len  = 36
	cmdLocal  = 0x0
	cmdProxy  = 0x1
	famUnspec = 0x00
	famUnixS  = 0x31
	famUnixD  = 0x32
)

var sigV2Bytes = []byte("\r\n\r\n\x00\r\nQUIT\n")

// Trust is the set of peers allowed to send the header: machines.trusted_proxies of section 14.6 (an explicit list, empty by default). An address
// that other local processes share is never trusted: loopback, unspecified, multicast and link-local addresses are refused, and a Unix socket is
// trusted only when the caller says only the proxy can reach it.
type Trust struct {
	addrs map[netip.Addr]bool
	unix  bool
}

// NewTrust makes the set from literal addresses (no prefixes, no zones). An empty set is refused: with nothing trusted, the listener must refuse
// to be switched on (section 14.6 rule 3), which is its decision, not a header parser's default.
func NewTrust(addrs []string, unix bool) (*Trust, error) {
	t := &Trust{addrs: map[netip.Addr]bool{}, unix: unix}
	for _, s := range addrs {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			return nil, errors.New("machines.trusted_proxies: not a literal address: " + strconv.Quote(s))
		}
		a = a.Unmap()
		if a.IsLoopback() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
			return nil, errors.New("machines.trusted_proxies: an address other processes may share cannot be trusted: " + a.String())
		}
		t.addrs[a] = true
	}
	if len(t.addrs) == 0 && !unix {
		return nil, errors.New("machines.trusted_proxies is empty: nothing would be trusted")
	}
	return t, nil
}

// Trusted says whether peer may send a header.
func (t *Trust) Trusted(peer net.Addr) bool {
	if t == nil {
		return false
	}
	switch p := peer.(type) {
	case *net.TCPAddr:
		if p == nil {
			return false
		}
		a, ok := netip.AddrFromSlice(p.IP)
		return ok && p.Zone == "" && t.addrs[a.Unmap()]
	case *net.UnixAddr:
		return p != nil && t.unix
	}
	return false
}

// ReadProxy reads the header from br before anything else is read from the connection, and returns the client's address. From a trusted peer the
// header is required; from any other peer a header is refused, nothing is consumed, and the peer's own address is the client's. The caller sets
// the connection's deadline (section 3's 10 seconds); the reads here are bounded by v1Max and v2Max.
func ReadProxy(br *bufio.Reader, peer net.Addr, t *Trust) (netip.AddrPort, error) {
	head, _ := br.Peek(len(sigV2Bytes)) // fewer bytes at the end of the stream: compared as far as they go
	looks := len(head) > 0 && (bytes.HasPrefix(sigV2Bytes, head) || bytes.HasPrefix(head, sigV2Bytes) || bytes.HasPrefix([]byte(v1Prefix), head) || bytes.HasPrefix(head, []byte(v1Prefix)))
	if !t.Trusted(peer) {
		if looks {
			return netip.AddrPort{}, ErrUntrustedHeader
		}
		if p, ok := peer.(*net.TCPAddr); ok && p != nil && p.Zone == "" {
			if a, ok := netip.AddrFromSlice(p.IP); ok && p.Port >= 0 && p.Port <= 65535 {
				return netip.AddrPortFrom(a.Unmap(), uint16(p.Port)), nil
			}
		}
		return netip.AddrPort{}, ErrNoAddress
	}
	switch {
	case bytes.HasPrefix(head, sigV2Bytes):
		src, err := readV2(br)
		return t.fromHeader(src, err)
	case bytes.HasPrefix(head, []byte(v1Prefix)):
		src, err := readV1(br)
		return t.fromHeader(src, err)
	case looks:
		return netip.AddrPort{}, ErrMalformed // the start of a header and then the end of the stream
	}
	return netip.AddrPort{}, ErrMissingHeader
}

func readV1(br *bufio.Reader) (netip.AddrPort, error) {
	line := make([]byte, 0, v1Max)
	for {
		if len(line) == v1Max {
			return netip.AddrPort{}, ErrTooLong
		}
		c, err := br.ReadByte()
		if err != nil {
			return netip.AddrPort{}, ErrMalformed
		}
		line = append(line, c)
		if c == '\n' {
			break
		}
	}
	if len(line) < 2 || line[len(line)-2] != '\r' {
		return netip.AddrPort{}, ErrMalformed
	}
	f := bytes.Split(line[:len(line)-2], []byte(" "))
	if len(f) >= 2 && string(f[0]) == "PROXY" && string(f[1]) == "UNKNOWN" {
		return netip.AddrPort{}, ErrNoAddress // the rest of an UNKNOWN line is ignored by the specification; here it is refused, never guessed
	}
	if len(f) != 6 || string(f[0]) != "PROXY" {
		return netip.AddrPort{}, ErrMalformed
	}
	src, err1 := netip.ParseAddr(string(f[2]))
	dst, err2 := netip.ParseAddr(string(f[3]))
	sp, ok1 := port(f[4])
	_, ok2 := port(f[5])
	if err1 != nil || err2 != nil || !ok1 || !ok2 || src.Zone() != "" || dst.Zone() != "" {
		return netip.AddrPort{}, ErrMalformed
	}
	switch string(f[1]) {
	case "TCP4":
		if !src.Is4() || !dst.Is4() {
			return netip.AddrPort{}, ErrMalformed
		}
	case "TCP6":
		if !src.Is6() || !dst.Is6() {
			return netip.AddrPort{}, ErrMalformed
		}
	default:
		return netip.AddrPort{}, ErrMalformed
	}
	return client(src, sp)
}

// port is a decimal port of 0 to 65535 with no sign and no leading zero.
func port(b []byte) (uint16, bool) {
	if len(b) == 0 || len(b) > 5 || (len(b) > 1 && b[0] == '0') {
		return 0, false
	}
	n := 0
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	if n > 65535 {
		return 0, false
	}
	return uint16(n), true
}

func readV2(br *bufio.Reader) (netip.AddrPort, error) {
	var hdr [v2HdrLen]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return netip.AddrPort{}, ErrMalformed
	}
	verCmd, fam := hdr[12], hdr[13]
	n := int(binary.BigEndian.Uint16(hdr[14:16]))
	if v2HdrLen+n > v2Max {
		return netip.AddrPort{}, ErrTooLong // refused before the body is read
	}
	if verCmd>>4 != 2 {
		return netip.AddrPort{}, ErrMalformed
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(br, body); err != nil {
		return netip.AddrPort{}, ErrMalformed
	}
	switch verCmd & 0x0f {
	case cmdLocal:
		return netip.AddrPort{}, ErrNoAddress
	case cmdProxy:
	default:
		return netip.AddrPort{}, ErrMalformed
	}
	var alen int
	switch fam {
	case famTCP4:
		alen = addr4Len
	case famTCP6:
		alen = addr6Len
	case famUnspec, famUnixS, famUnixD:
		return netip.AddrPort{}, ErrNoAddress
	default:
		return netip.AddrPort{}, ErrMalformed // UDP and unknown families: this listener is TCP only
	}
	if n < alen || !tlvsOK(body[alen:]) {
		return netip.AddrPort{}, ErrMalformed
	}
	half := (alen - 4) / 2
	src, _ := netip.AddrFromSlice(body[:half])
	sp := binary.BigEndian.Uint16(body[2*half:])
	return client(src, sp)
}

// tlvsOK checks that what follows the addresses is whole TLVs (type, a two-byte length, that many bytes); their content is skipped.
func tlvsOK(b []byte) bool {
	for len(b) > 0 {
		if len(b) < 3 {
			return false
		}
		l := int(binary.BigEndian.Uint16(b[1:3]))
		if len(b) < 3+l {
			return false
		}
		b = b[3+l:]
	}
	return true
}

// fromHeader refuses a header's source that no client has: loopback, the address of a trusted proxy (the proxy's own address is never the client's,
// section 14.6), and the IPv4 addresses that are never a host's source (0.0.0.0/8, 240.0.0.0/4 with the broadcast). Review #2250 P3-5.
func (t *Trust) fromHeader(src netip.AddrPort, err error) (netip.AddrPort, error) {
	if err != nil {
		return netip.AddrPort{}, err
	}
	a := src.Addr()
	b := a.As16()
	if a.IsLoopback() || t.addrs[a] || (a.Is4() && (b[12] == 0 || b[12] >= 240)) {
		return netip.AddrPort{}, ErrNoAddress
	}
	return src, nil
}

// client is the header's source address, refused when it cannot be compared (unspecified, multicast, link-local).
func client(a netip.Addr, p uint16) (netip.AddrPort, error) {
	a = a.Unmap()
	if _, err := Normalize(a); err != nil {
		return netip.AddrPort{}, ErrNoAddress
	}
	return netip.AddrPortFrom(a, p), nil
}

// ReasonOf is the closed reason of an error of ReadProxy, for the caller's refusal and its audit line (machine.address_unknown for ErrNoAddress).
func ReasonOf(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNoAddress):
		return ReasonUnknown
	case errors.Is(err, ErrUntrustedHeader):
		return "proxy_untrusted"
	case errors.Is(err, ErrMissingHeader):
		return "proxy_missing"
	case errors.Is(err, ErrTooLong):
		return "proxy_too_long"
	}
	return "proxy_malformed"
}
