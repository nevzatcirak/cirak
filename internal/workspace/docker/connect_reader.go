package docker

import (
	"bytes"
	"errors"
	"strings"
)

// ADR-038 A4 3.2 (CN2): the closed reader of the login helper's stream. The helper's command prints to a pseudo-terminal; this reader is the only code that reads it. It keeps no
// log of what it reads and has no call that takes stream bytes into a log, an error or a message: every line that is not one of three shapes is dropped unread.

// MaxConnectOutput is the whole stream the reader accepts (64 KiB); one byte more ends the helper with `connect_output_too_long`.
const MaxConnectOutput = 64 << 10

// connectLineMax is the longest line the reader keeps (a link is at most 2 048 characters, a token at most 1 024, a prompt is short). A longer line is dropped to its end.
const connectLineMax = 4096

const (
	connectLinkMax  = 2048
	connectTokenMax = 1024
)

// ErrConnectOutputTooLong is the word `connect_output_too_long`.
var ErrConnectOutputTooLong = errors.New("connect_output_too_long")

// ConnectShapes are the two fixed shapes of the maintainer's one probe (A4 3.5). They are injected values: an empty one never matches, so until the probe records them the reader
// recognises a link and nothing else.
type ConnectShapes struct {
	CodePrompt  string // the whole line (or the unfinished last line) that asks for a pasted code
	TokenPrefix string // the fixed start of the token's line
}

// ConnectEventKind says which of the shapes a line was.
type ConnectEventKind int

const (
	// EventLink is an approval link that passed the allow-list; Link holds it.
	EventLink ConnectEventKind = iota + 1
	// EventLinkRefused is a line that began like a link and did not pass: it carries no text (the connect counts as failed).
	EventLinkRefused
	// EventCodePrompt is the prompt for a code, reported once.
	EventCodePrompt
	// EventToken is the token line; Token is a copy the caller zeroes with ZeroBytes.
	EventToken
)

// ConnectEvent is one recognised line.
type ConnectEvent struct {
	Kind  ConnectEventKind
	Link  string
	Token []byte
}

// ConnectReader reads the stream in chunks. It is not safe for concurrent use.
type ConnectReader struct {
	shapes     ConnectShapes
	total      int
	line       []byte
	over       bool // the current line is longer than connectLineMax: dropped to its end
	promptSeen bool
	ended      bool
}

// NewConnectReader returns a reader for the given shapes.
func NewConnectReader(s ConnectShapes) *ConnectReader { return &ConnectReader{shapes: s} }

// ZeroBytes overwrites b (a token or a code held in a []byte).
func ZeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// Close zeroes what the reader holds.
func (r *ConnectReader) Close() {
	ZeroBytes(r.line)
	r.line = r.line[:0]
}

// Feed reads one chunk and returns the lines it completed that are one of the shapes. After the 64 KiB bound it returns ErrConnectOutputTooLong, now and for every later call.
func (r *ConnectReader) Feed(p []byte) ([]ConnectEvent, error) {
	if r.ended {
		return nil, ErrConnectOutputTooLong
	}
	if r.total+len(p) > MaxConnectOutput {
		r.ended = true
		r.Close()
		return nil, ErrConnectOutputTooLong
	}
	r.total += len(p)
	var out []ConnectEvent
	for _, b := range p {
		if b == '\n' {
			if !r.over {
				out = r.endLine(out)
			}
			ZeroBytes(r.line)
			r.line, r.over = r.line[:0], false
			continue
		}
		if r.over {
			continue
		}
		r.line = append(r.line, b)
		if len(r.line) > connectLineMax {
			ZeroBytes(r.line)
			r.line, r.over = r.line[:0], true
		}
	}
	// a prompt has no line end: the unfinished last line is looked at for it alone
	if !r.promptSeen && !r.over && r.shapes.CodePrompt != "" && len(r.line) > 0 {
		s := connectStrip(r.line)
		if string(bytes.TrimSpace(s)) == r.shapes.CodePrompt {
			r.promptSeen = true
			out = append(out, ConnectEvent{Kind: EventCodePrompt})
		}
		ZeroBytes(s)
	}
	return out, nil
}

func (r *ConnectReader) endLine(out []ConnectEvent) []ConnectEvent {
	s := bytes.TrimSpace(connectStrip(r.line))
	defer ZeroBytes(s)
	switch {
	case len(s) == 0:
	case bytes.HasPrefix(s, []byte("https://")):
		if connectLinkOK(string(s)) {
			out = append(out, ConnectEvent{Kind: EventLink, Link: string(s)})
		} else {
			out = append(out, ConnectEvent{Kind: EventLinkRefused})
		}
	case r.shapes.CodePrompt != "" && string(s) == r.shapes.CodePrompt:
		if !r.promptSeen {
			r.promptSeen = true
			out = append(out, ConnectEvent{Kind: EventCodePrompt})
		}
	case r.shapes.TokenPrefix != "" && connectTokenOK(s, r.shapes.TokenPrefix):
		out = append(out, ConnectEvent{Kind: EventToken, Token: append([]byte(nil), s...)})
	}
	return out
}

// connectTokenOK: the fixed prefix, at least one more character, printable ASCII without a space, at most 1 024 characters in all.
func connectTokenOK(s []byte, prefix string) bool {
	if len(s) <= len(prefix) || len(s) > connectTokenMax || !bytes.HasPrefix(s, []byte(prefix)) {
		return false
	}
	for _, c := range s {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// connectStrip returns a copy of line without terminal control sequences (CSI, OSC, a two-byte escape) and without any control character; text outside ASCII is kept (the link check
// refuses it).
func connectStrip(line []byte) []byte {
	out := make([]byte, 0, len(line))
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == 0x1b:
			if i+1 >= len(line) {
				return out
			}
			switch line[i+1] {
			case '[':
				i += 2
				for i < len(line) && !(line[i] >= 0x40 && line[i] <= 0x7e) {
					i++
				}
			case ']':
				i += 2
				for i < len(line) && line[i] != 0x07 && !(line[i] == 0x1b && i+1 < len(line) && line[i+1] == '\\') {
					i++
				}
				if i < len(line) && line[i] == 0x1b {
					i++
				}
			default:
				i++
			}
		case c < 0x20 || c == 0x7f:
		default:
			out = append(out, c)
		}
	}
	return out
}

// connectSuffixes are the vendor's host suffixes (A4 3.2).
var connectSuffixes = []string{"claude.ai", "claude.com", "anthropic.com"}

// connectLinkOK is the allow-list of the approval link: `https://` only, at most 2 048 printable ASCII characters (no space, no control character), no userinfo and no port (so no IPv6
// literal), a host that is a listed suffix or ends in a dot and a listed suffix at a label boundary (compared in lower case), no empty label, no `xn--` label and no IP literal.
func connectLinkOK(s string) bool {
	if len(s) > connectLinkMax || !strings.HasPrefix(s, "https://") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	rest := s[len("https://"):]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	host := rest[:end]
	if host == "" || strings.ContainsAny(host, "@:[]\\%") {
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || allDigitsAndDots(host) {
		return false
	}
	for _, l := range strings.Split(host, ".") {
		if l == "" || strings.HasPrefix(l, "xn--") {
			return false
		}
	}
	for _, suf := range connectSuffixes {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return true
		}
	}
	return false
}

func allDigitsAndDots(h string) bool {
	for i := 0; i < len(h); i++ {
		if !(h[i] >= '0' && h[i] <= '9' || h[i] == '.') {
			return false
		}
	}
	return true
}
