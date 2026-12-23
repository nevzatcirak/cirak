package docker

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// ADR-038 A4 3.2 (CN2): the closed reader of the login helper's stream and the allow-list of the approval link.

var testShapes = ConnectShapes{CodePrompt: "Paste code here if prompted >", TokenPrefix: "sk-ant-oat01-"}

func TestConnectLinkAllowList(t *testing.T) {
	long := "https://claude.ai/" + strings.Repeat("a", 2030)
	for _, c := range []struct {
		in string
		ok bool
	}{
		{"https://claude.ai/oauth/authorize?code=true&client_id=x", true},
		{"https://x.claude.ai/a", true},
		{"https://claude.com/a", true},
		{"https://console.anthropic.com/a", true},
		{"https://claude.ai./a", true},
		{"https://CLAUDE.AI/a", true}, // compared in lower case
		{"https://evilclaude.ai/a", false},
		{"https://claude.ai.evil.com/a", false},
		{"https://notclaude.com/a", false},
		{"https://xn--claude-9ua.ai/a", false},
		{"https://x.xn--80ak6aa92e.claude.ai/a", false},
		{"https://cläude.ai/a", false},
		{"https://claude.ai:443/a", false},
		{"https://user@claude.ai/a", false},
		{"https://user:pw@claude.ai/a", false},
		{"https://evil@x.claude.ai/a", false},
		{"https://claude.ai@evil.com/a", false},
		{"https://127.0.0.1/a", false},
		{"https://[::1]/a", false},
		{"https://2130706433/a", false},
		{"http://claude.ai/a", false},
		{"HTTPS://claude.ai/a", false},
		{"https://claude.ai/a b", false},
		{"https://claude.ai/a\tb", false},
		{"https://claude.ai/a\x00", false},
		{"https://claude.ai/é", false},
		{"https://claude.ai", true},
		{"https://.claude.ai/a", false},
		{"https://a..claude.ai/a", false},
		{"https://claude.ai\\@evil.com/a", false},
		{"https:///claude.ai", false},
		{"ftp://claude.ai/a", false},
		{"", false},
		{long, true},
		{long + "a", false}, // 2 049
	} {
		if got := connectLinkOK(c.in); got != c.ok {
			t.Errorf("connectLinkOK(%.60q) = %v, want %v", c.in, got, c.ok)
		}
	}
}

func feed(t *testing.T, r *ConnectReader, s string) []ConnectEvent {
	t.Helper()
	ev, err := r.Feed([]byte(s))
	if err != nil {
		t.Fatalf("feed %q: %v", s, err)
	}
	return ev
}

func TestConnectReaderRecognisesOnlyThreeShapes(t *testing.T) {
	r := NewConnectReader(testShapes)
	ev := feed(t, r, "\x1b[2J\x1b[1;32mWelcome to the CLI\x1b[0m\r\nsome chatter with https://claude.ai/x inside\r\nhttps://claude.ai/oauth/a?x=1\r\n")
	if len(ev) != 1 || ev[0].Kind != EventLink || ev[0].Link != "https://claude.ai/oauth/a?x=1" {
		t.Fatalf("link: %+v", ev)
	}
	ev = feed(t, r, "Paste code here if prompted >")
	if len(ev) != 1 || ev[0].Kind != EventCodePrompt {
		t.Fatalf("prompt without a line end: %+v", ev)
	}
	if ev = feed(t, r, " \r\nPaste code here if prompted >"); len(ev) != 0 {
		t.Fatalf("a prompt is reported once: %+v", ev)
	}
	ev = feed(t, r, "\r\nYour token:\r\nsk-ant-oat01-AbC_123-xyz\r\n")
	if len(ev) != 1 || ev[0].Kind != EventToken || string(ev[0].Token) != "sk-ant-oat01-AbC_123-xyz" {
		t.Fatalf("token: %+v", ev)
	}
}

func TestConnectReaderSplitsAnywhereAndStripsSequences(t *testing.T) {
	in := "\x1b]0;title\x07\x1b[31mhttps://claude.ai/a\x1b[0m\r\n\x1b[?25lsk-ant-oat01-ZZ\r\n"
	for cut := 0; cut <= len(in); cut++ {
		r := NewConnectReader(testShapes)
		var all []ConnectEvent
		all = append(all, feed(t, r, in[:cut])...)
		all = append(all, feed(t, r, in[cut:])...)
		if len(all) != 2 || all[0].Link != "https://claude.ai/a" || string(all[1].Token) != "sk-ant-oat01-ZZ" {
			t.Fatalf("cut %d: %+v", cut, all)
		}
	}
}

func TestConnectReaderRefusedLinkAndBadTokenShapes(t *testing.T) {
	r := NewConnectReader(testShapes)
	ev := feed(t, r, "https://evilclaude.ai/a\r\n")
	if len(ev) != 1 || ev[0].Kind != EventLinkRefused || ev[0].Link != "" {
		t.Fatalf("a refused link carries no text: %+v", ev)
	}
	for _, line := range []string{"sk-ant-oat01-", "sk-ant-oat01-a b", "sk-ant-oat01-é", "xsk-ant-oat01-a", "sk-ant-oat01-" + strings.Repeat("a", 1012)} {
		if ev := feed(t, NewConnectReader(testShapes), line+"\r\n"); len(ev) != 0 {
			t.Errorf("%.40q gave %+v", line, ev)
		}
	}
	if ev := feed(t, NewConnectReader(testShapes), "sk-ant-oat01-"+strings.Repeat("a", 1011)+"\r\n"); len(ev) != 1 { // exactly 1 024
		t.Errorf("1 024 characters: %+v", ev)
	}
	// without a recorded shape nothing matches it
	if ev := feed(t, NewConnectReader(ConnectShapes{}), "Paste code here if prompted >\r\nsk-ant-oat01-a\r\n"); len(ev) != 0 {
		t.Errorf("empty shapes: %+v", ev)
	}
}

func TestConnectReaderEndsAtSixtyFourKiBPlusOne(t *testing.T) {
	r := NewConnectReader(testShapes)
	if _, err := r.Feed(bytes.Repeat([]byte("x"), MaxConnectOutput)); err != nil {
		t.Fatalf("exactly the bound: %v", err)
	}
	if _, err := r.Feed([]byte("x")); !errors.Is(err, ErrConnectOutputTooLong) {
		t.Fatalf("one over: %v", err)
	}
	if _, err := r.Feed([]byte("x")); !errors.Is(err, ErrConnectOutputTooLong) {
		t.Fatalf("stays ended: %v", err)
	}
	// a line with no end never grows the buffer past a line's own bound
	r = NewConnectReader(testShapes)
	for i := 0; i < 15; i++ {
		if _, err := r.Feed(bytes.Repeat([]byte("y"), 4000)); err != nil {
			t.Fatal(err)
		}
	}
	if r.buffered() > connectLineMax {
		t.Fatalf("buffered %d", r.buffered())
	}
	if ev := feed(t, r, "\r\nhttps://claude.ai/a\r\n"); len(ev) != 1 {
		t.Fatalf("recovers after the long line: %+v", ev)
	}
}

func TestConnectReaderZeroesTheTokenBuffers(t *testing.T) {
	r := NewConnectReader(testShapes)
	ev := feed(t, r, "sk-ant-oat01-SECRETSECRET\r\n")
	if bytes.Contains(r.raw(), []byte("SECRETSECRET")) {
		t.Fatal("the line buffer still holds the token after the line")
	}
	tok := ev[0].Token
	ZeroBytes(tok)
	if bytes.Contains(tok, []byte("SECRET")) || tok[0] != 0 {
		t.Fatal("ZeroBytes")
	}
}
