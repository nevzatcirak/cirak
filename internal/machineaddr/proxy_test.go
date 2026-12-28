package machineaddr

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
)

var sigV2 = []byte("\r\n\r\n\x00\r\nQUIT\n")

const traefik = "10.9.0.2"

func trust(t *testing.T) *Trust {
	t.Helper()
	tr, err := NewTrust([]string{traefik, "fd00::9"}, false)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func tcp(s string) net.Addr {
	ap := netip.MustParseAddrPort(s)
	return &net.TCPAddr{IP: ap.Addr().AsSlice(), Port: int(ap.Port())}
}

func read(t *testing.T, in []byte, peer net.Addr, tr *Trust) (netip.AddrPort, error, []byte) {
	t.Helper()
	br := bufio.NewReaderSize(bytes.NewReader(in), 512)
	src, err := ReadProxy(br, peer, tr)
	rest, _ := io.ReadAll(br)
	return src, err, rest
}

func v2(cmd, fam byte, body []byte) []byte {
	b := append([]byte{}, sigV2...)
	b = append(b, 0x20|cmd, fam)
	b = binary.BigEndian.AppendUint16(b, uint16(len(body)))
	return append(b, body...)
}

func v2tcp4(src, dst string, sp, dp uint16, tlv []byte) []byte {
	body := append(netip.MustParseAddr(src).AsSlice(), netip.MustParseAddr(dst).AsSlice()...)
	body = binary.BigEndian.AppendUint16(body, sp)
	body = binary.BigEndian.AppendUint16(body, dp)
	return v2(1, 0x11, append(body, tlv...))
}

func v2tcp6(src, dst string, sp, dp uint16) []byte {
	body := append(netip.MustParseAddr(src).AsSlice(), netip.MustParseAddr(dst).AsSlice()...)
	body = binary.BigEndian.AppendUint16(body, sp)
	body = binary.BigEndian.AppendUint16(body, dp)
	return v2(1, 0x21, body)
}

const hello = "\x16\x03\x01\x02\x00rest-of-the-client-hello"

func TestTrustRefusesAnAddressOtherProcessesShareAndAcceptsADedicatedOne(t *testing.T) {
	for _, bad := range []string{"127.0.0.1", "::1", "0.0.0.0", "::", "not-an-ip", "10.0.0.0/8", "fe80::1%eth0", "224.0.0.1", "::ffff:127.0.0.1"} {
		if _, err := NewTrust([]string{bad}, false); err == nil {
			t.Errorf("%q was trusted", bad)
		}
	}
	if _, err := NewTrust(nil, false); err == nil {
		t.Error("an empty trust was made: nothing would be trusted, so the listener must not be switched on")
	}
	tr := trust(t)
	if !tr.Trusted(tcp(traefik+":4000")) || !tr.Trusted(tcp("[::ffff:"+traefik+"]:4000")) || !tr.Trusted(tcp("[fd00::9]:1")) || tr.Trusted(tcp("10.9.0.3:4000")) {
		t.Fatal("the trusted set is wrong")
	}
	if tr.Trusted(&net.UnixAddr{Name: "/run/x.sock", Net: "unix"}) || tr.Trusted(nil) {
		t.Fatal("a Unix socket was trusted without the unix flag")
	}
	tu, err := NewTrust(nil, true)
	if err != nil || !tu.Trusted(&net.UnixAddr{Name: "/run/x.sock", Net: "unix"}) {
		t.Fatalf("%v", err)
	}
}

func TestAnUntrustedPeerThatSendsAHeaderIsRefused(t *testing.T) {
	tr := trust(t)
	for name, in := range map[string][]byte{
		"v1":        []byte("PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\r\n" + hello),
		"v1 prefix": []byte("PROXY "),
		"v2":        append(v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, nil), hello...),
		"v2 prefix": sigV2[:8],
	} {
		if _, err, _ := read(t, in, tcp("198.51.100.4:3333"), tr); !errors.Is(err, ErrUntrustedHeader) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnUntrustedPeerWithoutAHeaderIsItsOwnAddressAndNothingIsConsumed(t *testing.T) {
	src, err, rest := read(t, []byte(hello), tcp("[::ffff:198.51.100.4]:3333"), trust(t))
	if err != nil || src != netip.MustParseAddrPort("198.51.100.4:3333") || string(rest) != hello {
		t.Fatalf("%v %v %q", src, err, rest)
	}
	// a Unix peer that is not trusted has no address to compare
	if _, err, _ := read(t, []byte(hello), &net.UnixAddr{Name: "/run/x.sock", Net: "unix"}, trust(t)); !errors.Is(err, ErrNoAddress) {
		t.Fatal(err)
	}
}

func TestATrustedPeerWithoutAHeaderIsRefusedAndNothingIsGuessed(t *testing.T) {
	for name, in := range map[string]string{"tls": hello, "empty": "", "almost v1": "PROXY", "lower case": "proxy TCP4 1.2.3.4 5.6.7.8 1 2\r\n"} {
		if _, err, _ := read(t, []byte(in), tcp(traefik+":4000"), trust(t)); !errors.Is(err, ErrMissingHeader) && !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err, _ := read(t, []byte(hello), tcp(traefik+":4000"), trust(t)); !errors.Is(err, ErrMissingHeader) {
		t.Fatal(err)
	}
}

func TestVersion1FromTheTrustedPeer(t *testing.T) {
	tr := trust(t)
	ok := map[string]string{
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\r\n":                      "203.0.113.7:5555",
		"PROXY TCP6 2001:db8::7 2001:db8::1 65535 443\r\n":                  "[2001:db8::7]:65535",
		"PROXY TCP6 ::ffff:203.0.113.7 ::ffff:10.9.0.1 0 443\r\n":           "203.0.113.7:0",
		"PROXY TCP6 2001:db8:aaaa:bbbb:cccc:dddd:eeee:ffff ::1 65535 1\r\n": "[2001:db8:aaaa:bbbb:cccc:dddd:eeee:ffff]:65535",
	}
	for in, want := range ok {
		src, err, rest := read(t, []byte(in+hello), tcp(traefik+":4000"), tr)
		if err != nil || src.String() != want || string(rest) != hello {
			t.Errorf("%q: %v %v %q", in, src, err, rest)
		}
	}
	bad := map[string]error{
		"PROXY UNKNOWN\r\n":                                          ErrNoAddress,
		"PROXY UNKNOWN 1.2.3.4 5.6.7.8 1 2\r\n":                      ErrNoAddress,
		"PROXY TCP4 0.0.0.0 10.9.0.1 5555 443\r\n":                   ErrNoAddress,
		"PROXY TCP6 :: ::1 5555 443\r\n":                             ErrNoAddress,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\n":                 ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\r":                 ErrMalformed,
		"PROXY TCP4  203.0.113.7 10.9.0.1 5555 443\r\n":              ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555\r\n":                   ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443 9\r\n":             ErrMalformed,
		"PROXY TCP4 2001:db8::7 10.9.0.1 5555 443\r\n":               ErrMalformed,
		"PROXY TCP6 203.0.113.7 2001:db8::1 5555 443\r\n":            ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 65536 443\r\n":              ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 05555 443\r\n":              ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 +555 443\r\n":               ErrMalformed,
		"PROXY TCP4 203.0.113.007 10.9.0.1 5555 443\r\n":             ErrMalformed,
		"PROXY TCP6 fe80::1%eth0 2001:db8::1 5555 443\r\n":           ErrMalformed,
		"PROXY UDP4 203.0.113.7 10.9.0.1 5555 443\r\n":               ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\r\nX":              nil, // the rest is the TLS stream's
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\x00\r\n":           ErrMalformed,
		"PROXY TCP4 203.0.113.7\r\n10.9.0.1 5555 443\r\n":            ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443 " + "\r\n":         ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 4430000000\r\n":        ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 5555 443":                   ErrMalformed,
		"PROXY TCP4 203.0.113.7 10.9.0.1 " + strings.Repeat("1", 90): ErrTooLong,
	}
	for in, want := range bad {
		_, err, _ := read(t, []byte(in), tcp(traefik+":4000"), tr)
		if want == nil {
			if err != nil {
				t.Errorf("%q: %v", in, err)
			}
			continue
		}
		if !errors.Is(err, want) {
			t.Errorf("%q: %v, want %v", in, err, want)
		}
	}
}

func TestVersion1IsInvalidAfter107Characters(t *testing.T) {
	tr := trust(t)
	// the longest legal line: TCP6, two full addresses, two five-digit ports: 104 characters
	long := "PROXY TCP6 fd00:ffff:ffff:ffff:ffff:ffff:ffff:fff1 ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff 65535 65535\r\n"
	if len(long) > 107 {
		t.Fatalf("%d", len(long))
	}
	if _, err, _ := read(t, []byte(long), tcp(traefik+":4000"), tr); err != nil {
		t.Fatalf("%d characters: %v", len(long), err)
	}
	// 107 characters without the line's end, then more: refused without reading further
	over := "PROXY TCP4 " + strings.Repeat("9", 107-len("PROXY TCP4 ")) + "\r\n"
	if _, err, rest := read(t, []byte(over+hello), tcp(traefik+":4000"), tr); !errors.Is(err, ErrTooLong) || len(rest) < len(hello) {
		t.Fatalf("%v, %d left", err, len(rest))
	}
}

func TestVersion2FromTheTrustedPeer(t *testing.T) {
	tr := trust(t)
	src, err, rest := read(t, append(v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, nil), hello...), tcp(traefik+":4000"), tr)
	if err != nil || src.String() != "203.0.113.7:5555" || string(rest) != hello {
		t.Fatalf("%v %v %q", src, err, rest)
	}
	src, err, _ = read(t, v2tcp6("2001:db8::7", "2001:db8::1", 1, 443), tcp("[fd00::9]:4000"), tr)
	if err != nil || src.String() != "[2001:db8::7]:1" {
		t.Fatalf("%v %v", src, err)
	}
	src, err, _ = read(t, v2tcp6("::ffff:203.0.113.7", "::1", 2, 443), tcp(traefik+":4000"), tr)
	if err != nil || src.String() != "203.0.113.7:2" {
		t.Fatalf("mapped: %v %v", src, err)
	}
	// TLVs inside the cap are skipped
	tlv := []byte{0x04, 0x00, 0x03, 'a', 'b', 'c', 0x01, 0x00, 0x00}
	src, err, rest = read(t, append(v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, tlv), hello...), tcp(traefik+":4000"), tr)
	if err != nil || src.String() != "203.0.113.7:5555" || string(rest) != hello {
		t.Fatalf("tlv: %v %v %q", src, err, rest)
	}
}

func TestVersion2RefusesWhatCarriesNoClientAddressOrIsOutOfBounds(t *testing.T) {
	tr := trust(t)
	addr4 := v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, nil)[16:]
	cases := map[string]struct {
		in   []byte
		want error
	}{
		"LOCAL":                {v2(0, 0x11, addr4), ErrNoAddress},
		"UNSPEC family":        {v2(1, 0x00, nil), ErrNoAddress},
		"unix family":          {v2(1, 0x31, make([]byte, 216)), ErrNoAddress},
		"UDP":                  {v2(1, 0x12, addr4), ErrMalformed},
		"unknown family":       {v2(1, 0x41, addr4), ErrMalformed},
		"unknown command":      {v2(2, 0x11, addr4), ErrMalformed},
		"version 1 in v2":      {append(append(append([]byte{}, sigV2...), 0x11, 0x11, 0, 12), addr4...), ErrMalformed},
		"unspecified source":   {v2tcp4("0.0.0.0", "10.9.0.1", 1, 443, nil), ErrNoAddress},
		"short body":           {v2(1, 0x11, addr4[:8]), ErrMalformed},
		"truncated":            {v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, nil)[:20], ErrMalformed},
		"over 256":             {v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, make([]byte, 241-12+3)), ErrTooLong},
		"bad tlv length":       {v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, []byte{0x04, 0x00, 0x09, 'a'}), ErrMalformed},
		"half a tlv header":    {v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, []byte{0x04, 0x00}), ErrMalformed},
		"multicast source":     {v2tcp4("224.0.0.1", "10.9.0.1", 1, 443, nil), ErrNoAddress},
		"signature off by one": {append([]byte("\r\n\r\n\x00\r\nQUIX\n"), addr4...), ErrMissingHeader},
	}
	for name, c := range cases {
		if _, err, _ := read(t, c.in, tcp(traefik+":4000"), tr); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// exactly 256 bytes in all is accepted
	exact := v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, append([]byte{0x04, 0x00, 225}, make([]byte, 225)...))
	if len(exact) != 256 {
		t.Fatalf("%d", len(exact))
	}
	if _, err, _ := read(t, exact, tcp(traefik+":4000"), tr); err != nil {
		t.Fatalf("256 bytes: %v", err)
	}
}

func TestAForgedHeaderNeverYieldsTheProxysOwnAddress(t *testing.T) {
	tr := trust(t)
	// the proxy's own address in the header is a client address like any other (a proxy that forwards itself), but LOCAL/UNKNOWN never fall back to the peer
	for _, in := range [][]byte{[]byte("PROXY UNKNOWN\r\n"), v2(0, 0x11, v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, nil)[16:])} {
		src, err, _ := read(t, in, tcp(traefik+":4000"), tr)
		if err == nil || src.IsValid() {
			t.Fatalf("%q: %v %v", in, src, err)
		}
	}
}

func TestEveryErrorHasAClosedReason(t *testing.T) {
	for err, want := range map[error]string{ErrUntrustedHeader: "proxy_untrusted", ErrMissingHeader: "proxy_missing", ErrMalformed: "proxy_malformed", ErrTooLong: "proxy_too_long",
		ErrNoAddress: ReasonUnknown, io.ErrUnexpectedEOF: "proxy_malformed", errors.New("x"): "proxy_malformed"} {
		if got := ReasonOf(err); got != want {
			t.Errorf("%v: %q", err, got)
		}
	}
	if ReasonOf(nil) != "" {
		t.Error("nil has a reason")
	}
}

func FuzzReadProxy(f *testing.F) {
	f.Add([]byte("PROXY TCP4 203.0.113.7 10.9.0.1 5555 443\r\n" + hello))
	f.Add([]byte("PROXY TCP6 2001:db8::7 2001:db8::1 65535 443\r\n"))
	f.Add([]byte("PROXY UNKNOWN\r\n"))
	f.Add(v2tcp4("203.0.113.7", "10.9.0.1", 5555, 443, []byte{0x04, 0x00, 0x01, 'x'}))
	f.Add(v2tcp6("2001:db8::7", "2001:db8::1", 1, 2))
	f.Add(v2(0, 0x11, nil))
	f.Add([]byte(hello))
	tr, err := NewTrust([]string{traefik}, false)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		br := bufio.NewReaderSize(bytes.NewReader(in), 512)
		src, err := ReadProxy(br, tcp(traefik+":4000"), tr)
		consumed := len(in) - br.Buffered()
		if rest, _ := io.ReadAll(br); true {
			consumed = len(in) - len(rest)
		}
		if consumed > 256 {
			t.Fatalf("read %d bytes of a header", consumed)
		}
		if err != nil {
			if src.IsValid() {
				t.Fatalf("an error with an address: %v %v", src, err)
			}
			if ReasonOf(err) == "" {
				t.Fatalf("an error without a reason: %v", err)
			}
			return
		}
		a := src.Addr()
		if !a.IsValid() || a.IsUnspecified() || a.Is4In6() || a.Zone() != "" || a.IsMulticast() {
			t.Fatalf("a bad address passed: %v", src)
		}
		if _, err := Normalize(a); err != nil {
			t.Fatalf("an address that cannot be compared passed: %v", src)
		}
		// an untrusted peer: the header is refused, or nothing is read
		br2 := bufio.NewReaderSize(bytes.NewReader(in), 512)
		if s2, err := ReadProxy(br2, tcp("198.51.100.4:1"), tr); err == nil {
			if rest, _ := io.ReadAll(br2); !bytes.Equal(rest, in) || s2.String() != "198.51.100.4:1" {
				t.Fatalf("an untrusted peer's bytes were consumed or its address replaced")
			}
		}
	})
}
