package wshost

import (
	"bytes"
	"io"
	"regexp"
	"strings"
	"testing"
)

const (
	dom   = "ws.nevzatcirak.com"
	lab   = "abcdefghijklmnopqrstuvwxyz" // 26 characters of the label alphabet
	lab2  = "234567abcdefghijklmnopqrst"
	tok   = "q7q7q7q7q7q7q7q7q7q7q7q7q7"
	valid = "z2z2z2z2z2z2z2z2z2z2z2z2z2"
)

func TestAnIdIsALabelAndBack(t *testing.T) {
	for _, id := range []string{"ws_" + lab, "ws_" + lab2, "ws_" + strings.Repeat("a", 26), "ws_" + strings.Repeat("7", 26)} {
		l, ok := LabelFromID(id)
		if !ok || "ws_"+l != id {
			t.Errorf("%q: %q %v", id, l, ok)
		}
		if back, ok := IDFromLabel(l); !ok || back != id {
			t.Errorf("label %q came back as %q", l, back)
		}
	}
	for _, bad := range []string{"", "ws_", "ws_" + lab[:25], "ws_" + lab + "a", "WS_" + lab, "ws-" + lab, "ws_" + strings.Repeat("A", 26), "ws_" + strings.Repeat("1", 26), "ws_" + strings.Repeat("8", 26),
		"ws_" + strings.Repeat("0", 26), lab, " ws_" + lab, "ws_" + lab + "\n", "ws_" + lab[:25] + "_", "ws_" + lab[:25] + "-", "ws_" + lab[:25] + "é"} {
		if _, ok := LabelFromID(bad); ok {
			t.Errorf("an id %q was accepted", bad)
		}
	}
	for _, bad := range []string{"", lab[:25], lab + "a", strings.ToUpper(lab), "ws_" + lab[:23], strings.Repeat("1", 26)} {
		if _, ok := IDFromLabel(bad); ok {
			t.Errorf("a label %q was accepted", bad)
		}
	}
}

func TestEveryValidShapeParsesAndBuildsBack(t *testing.T) {
	cases := []Host{
		{Kind: KindEditor, Label: lab},
		{Kind: KindEditor, Label: lab2},
		{Kind: KindPort, Port: 1024, Label: lab},
		{Kind: KindPort, Port: 3000, Label: lab},
		{Kind: KindPort, Port: 5173, Label: lab2},
		{Kind: KindPort, Port: 9999, Label: lab},
		{Kind: KindPort, Port: 10000, Label: lab},
		{Kind: KindPort, Port: 65535, Label: lab},
		{Kind: KindPublic, Token: tok},
		{Kind: KindPublic, Token: valid},
	}
	for _, h := range cases {
		s, ok := Build(h, dom)
		if !ok {
			t.Errorf("%+v was not built", h)
			continue
		}
		got, ok := Parse(s, dom)
		if !ok || got != h {
			t.Errorf("%q parsed as %+v %v, want %+v", s, got, ok, h)
		}
	}
}

func TestHostileNamesAreRefused(t *testing.T) {
	good := "3000--" + lab + "." + dom
	if _, ok := Parse(good, dom); !ok {
		t.Fatal("the control host was refused")
	}
	hostile := map[string]string{
		"upper case host":             strings.ToUpper(good),
		"upper case label":            "3000--" + strings.ToUpper(lab) + "." + dom,
		"upper case in code":          "CODE--" + lab + "." + dom,
		"upper case in pub":           "Pub--" + tok + "." + dom,
		"upper case domain":           "3000--" + lab + ".WS.nevzatcirak.com",
		"a port with a leading zero":  "03000--" + lab + "." + dom,
		"port 1023":                   "1023--" + lab + "." + dom,
		"port 65536":                  "65536--" + lab + "." + dom,
		"port 99999":                  "99999--" + lab + "." + dom,
		"port 0":                      "0--" + lab + "." + dom,
		"port 80":                     "80--" + lab + "." + dom,
		"port 100000":                 "100000--" + lab + "." + dom,
		"port with a plus":            "+3000--" + lab + "." + dom,
		"port with a minus":           "-3000--" + lab + "." + dom,
		"port with a space":           "3 00--" + lab + "." + dom,
		"port in hex":                 "0xbb8--" + lab + "." + dom,
		"port with letters":           "30a0--" + lab + "." + dom,
		"empty port":                  "--" + lab + "." + dom,
		"punycode":                    "xn--" + lab + "." + dom,
		"a doubled separator":         "3000----" + lab + "." + dom,
		"a single hyphen":             "3000-" + lab + "." + dom,
		"the old public shape":        "pub-3000--" + lab + "." + dom,
		"a public with a port":        "pub-3000--" + tok + "." + dom,
		"public with a label of 25":   "pub--" + lab[:25] + "." + dom,
		"id with an underscore":       "3000--ws_" + lab[:23] + "." + dom,
		"a label of 25":               "3000--" + lab[:25] + "." + dom,
		"a label of 27":               "3000--" + lab + "a." + dom,
		"a label with a digit 1":      "3000--" + lab[:25] + "1." + dom,
		"a label with a digit 8":      "3000--" + lab[:25] + "8." + dom,
		"a label with a hyphen":       "3000--" + lab[:25] + "-." + dom,
		"a label with a dot":          "3000--" + lab[:12] + "." + lab[12:] + "." + dom,
		"port and code together":      "3000code--" + lab + "." + dom,
		"code and a port":             "code3000--" + lab + "." + dom,
		"code twice":                  "code--code--" + lab + "." + dom,
		"the bare domain":             dom,
		"only the label":              lab + "." + dom,
		"an empty label":              "." + dom,
		"a trailing dot":              good + ".",
		"a leading dot":               "." + good,
		"a port in the host":          good + ":443",
		"a space":                     good + " ",
		"a leading space":             " " + good,
		"a tab":                       "3000--" + lab + "\t." + dom,
		"a newline":                   good + "\n",
		"a NUL":                       "3000--" + lab + "\x00." + dom,
		"a null byte after":           good + "\x00",
		"another domain":              "3000--" + lab + ".ws.example.com",
		"a parent domain":             "3000--" + lab + ".nevzatcirak.com",
		"a child of the domain":       "3000--" + lab + ".x." + dom,
		"the domain as a suffix only": "3000--" + lab + "." + "evil" + dom,
		"the domain without the dot":  "3000--" + lab + "ws.nevzatcirak.com",
		"an IPv4":                     "127.0.0.1",
		"an IPv6":                     "[::1]",
		"empty":                       "",
		"just dashes":                 "--",
		"long":                        strings.Repeat("a", 300) + "." + dom,
		"non-ASCII":                   "3000--" + lab[:25] + "é." + dom,
		"a backslash":                 "3000--" + lab[:25] + "\\." + dom,
		"a slash":                     "3000--" + lab[:25] + "/." + dom,
		"an at sign":                  "3000--" + lab[:25] + "@." + dom,
		"userinfo":                    "x@3000--" + lab + "." + dom,
		"a percent escape":            "3000--" + lab[:23] + "%41." + dom,
	}
	for name, h := range hostile {
		if got, ok := Parse(h, dom); ok {
			t.Errorf("%s: %q was accepted as %+v", name, h, got)
		}
	}
	// a hostile or empty domain parses nothing
	for _, d := range []string{"", "ws", ".ws.nevzatcirak.com", "ws.nevzatcirak.com.", "WS.nevzatcirak.com", "127.0.0.1", "a b.com", "-a.com", "a-.com", "ws..com", "ws.nevzatcirak.com:8443", strings.Repeat("a", 64) + ".com"} {
		if _, ok := Parse("3000--"+lab+"."+d, d); ok {
			t.Errorf("a host under the domain %q was accepted", d)
		}
		if ValidDomain(d) {
			t.Errorf("the domain %q was accepted", d)
		}
	}
	for _, d := range []string{"ws.nevzatcirak.com", "a.b", "ws.example.org", "x-y.z-w.com", "ws1.example.com"} {
		if !ValidDomain(d) {
			t.Errorf("the domain %q was refused", d)
		}
	}
}

func TestBuildRefusesWhatParseWouldRefuse(t *testing.T) {
	bad := []Host{
		{},
		{Kind: 0, Label: lab},
		{Kind: 9, Label: lab},
		{Kind: KindEditor},
		{Kind: KindEditor, Label: lab[:25]},
		{Kind: KindEditor, Label: lab, Port: 3000},
		{Kind: KindEditor, Label: lab, Token: tok},
		{Kind: KindPort, Label: lab},
		{Kind: KindPort, Label: lab, Port: 80},
		{Kind: KindPort, Label: lab, Port: 65536},
		{Kind: KindPort, Label: lab, Port: -3000},
		{Kind: KindPort, Label: lab, Port: 3000, Token: tok},
		{Kind: KindPort, Label: "X" + lab[1:], Port: 3000},
		{Kind: KindPublic},
		{Kind: KindPublic, Token: tok, Port: 3000},
		{Kind: KindPublic, Token: tok, Label: lab},
		{Kind: KindPublic, Token: tok[:25]},
	}
	for _, h := range bad {
		if s, ok := Build(h, dom); ok {
			t.Errorf("%+v was built as %q", h, s)
		}
	}
	if _, ok := Build(Host{Kind: KindEditor, Label: lab}, "ws"); ok {
		t.Error("a host was built under a domain that is not one")
	}
}

// The documented shape (ADR-038 A5 section 1) as one regular expression, plus the port bounds, is exactly what Parse accepts.
func TestParseIsTheDocumentedRegularExpression(t *testing.T) {
	re := regexp.MustCompile(`^(((code|[1-9][0-9]{3,4})--[a-z2-7]{26})|(pub--[a-z2-7]{26}))\.` + regexp.QuoteMeta(dom) + `$`)
	for _, h := range []string{"3000--" + lab + "." + dom, "code--" + lab + "." + dom, "pub--" + tok + "." + dom, "65536--" + lab + "." + dom, "1023--" + lab + "." + dom, "1024--" + lab + "." + dom,
		"03000--" + lab + "." + dom, "pub-3000--" + lab + "." + dom, "CODE--" + lab + "." + dom} {
		got, ok := Parse(h, dom)
		m := re.MatchString(h)
		if ok && !m {
			t.Errorf("%q parsed but the regular expression refuses it", h)
		}
		if m && !ok {
			if p, _, _ := strings.Cut(h, "--"); p != "code" && p != "pub" {
				if n := len(p); n >= 4 && (p < "1024" && n == 4) {
					continue // the shape is right, the port is under the bound
				}
				if p > "65535" && len(p) == 5 {
					continue
				}
			}
			t.Errorf("%q matches the regular expression but was refused (%+v)", h, got)
		}
	}
}

func TestNewTokenIsRandomAndInTheAlphabet(t *testing.T) {
	a, err := NewToken(bytes.NewReader(bytes.Repeat([]byte{0x00}, 17)))
	if err != nil || a != strings.Repeat("a", 26) {
		t.Errorf("zero bytes: %q %v", a, err)
	}
	b, err := NewToken(bytes.NewReader(bytes.Repeat([]byte{0xff}, 17)))
	if err != nil || !ValidToken(b) || b == a {
		t.Errorf("0xff bytes: %q %v", b, err)
	}
	seq := make([]byte, 17)
	for i := range seq {
		seq[i] = byte(i * 13)
	}
	c, err := NewToken(bytes.NewReader(seq))
	if err != nil || !ValidToken(c) || c == a || c == b {
		t.Errorf("sequence: %q %v", c, err)
	}
	// 130 bits: the last two bits of the 17th byte are not used, the first 130 are
	seq2 := append([]byte(nil), seq...)
	seq2[16] ^= 0x3f // only bits past the 130th
	if d, _ := NewToken(bytes.NewReader(seq2)); d != c {
		t.Errorf("a bit beyond the 130th changed the token: %q vs %q", d, c)
	}
	seq3 := append([]byte(nil), seq...)
	seq3[0] ^= 0x80
	if d, _ := NewToken(bytes.NewReader(seq3)); d == c {
		t.Error("the first bit did not change the token")
	}
	if _, err := NewToken(bytes.NewReader(make([]byte, 16))); err == nil {
		t.Error("a short reader made a token")
	}
	if _, err := NewToken(failing{}); err == nil {
		t.Error("a failing reader made a token")
	}
	// a made token is a host
	if _, ok := Build(Host{Kind: KindPublic, Token: c}, dom); !ok {
		t.Error("a made token is not a host")
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, io.ErrClosedPipe }
