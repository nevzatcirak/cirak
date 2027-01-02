package dashboard

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// ADR-041 T3 (D86 item 1, Q2, Q6): the per-item route GET /session/claudecode/<id>/transcript/output/<execution_id>:<seq>/{input|output}. It answers
// ONE redacted, cleaned and capped (4 KiB) input or output of one tool call, resolved by the Source from the Bridge's own store (never from a path in
// the request), and it is the only place the page's tool input and output can be read.

// partSource serves fixed parts and records what it was asked.
type partSource struct {
	NullSource
	mu    sync.Mutex
	asked []string
	parts map[string]TranscriptPart // "<execution>:<seq>/<part>"
	err   error
}

func (s *partSource) TranscriptPart(ctx context.Context, harness, id, execution string, seq int64, part string) (TranscriptPart, error) {
	key := execution + ":" + itoa64(seq) + "/" + part
	s.mu.Lock()
	s.asked = append(s.asked, harness+"|"+id+"|"+key)
	s.mu.Unlock()
	if s.err != nil {
		return TranscriptPart{}, s.err
	}
	if harness != "claudecode" || id != "ses_t3" {
		return TranscriptPart{}, ErrNotFound
	}
	p, ok := s.parts[key]
	if !ok {
		return TranscriptPart{}, ErrNotFound
	}
	return p, nil
}

func (s *partSource) calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

const t3Base = "/session/claudecode/ses_t3/transcript/output/"

// t3Hostile is every hostile shape of invariant 2 in one string, with planted secrets.
var t3Hostile = "<script>alert(1)</script> \"><img src=x onerror=alert(2)> javascript:alert(3) ‮evil‬ nul\x00byte " +
	plantedAnt + " " + plantedGhp + " " + plantedAKIA + " " + plantedBearer + " mail me at someone.private@example.org"

func t3Source() *partSource {
	return &partSource{parts: map[string]TranscriptPart{
		"exec_1:7/input":  {Tool: "Bash", Text: "curl -H '" + plantedBearer + "' https://example.test && echo " + plantedGhp, Recorded: true},
		"exec_1:7/output": {Tool: "Bash", Text: t3Hostile, Recorded: true},
		"exec_1:8/output": {Tool: "Bash", Recorded: false},
		"exec_1:9/output": {Tool: "<b>Bash</b>", Text: strings.Repeat("x", 3000) + strings.Repeat("é", 3000), Recorded: true},
		"exec_1:10/input": {Tool: "Read", Text: `{"file_path":"/srv/a.go"}`, Recorded: true},
	}}
}

func t3Get(t *testing.T, src Source, target string) (int, string) {
	t.Helper()
	code, body, _ := v2Get(t, s4Handler(src, nil), target)
	return code, body
}

func TestT3PartRouteServesTheRedactedOutputOfOneToolCall(t *testing.T) {
	src := t3Source()
	code, body := t3Get(t, src, t3Base+"exec_1:7/output")
	if code != 200 {
		t.Fatalf("code %d\n%s", code, body)
	}
	s4Check(t, "output", body)
	if strings.Contains(body, "someone.private@example.org") {
		t.Error("the e-mail rule of D86 Q2 was not applied")
	}
	for _, raw := range []string{"<script>alert(1)", "<img src=x", "‮", "\x00"} {
		if strings.Contains(body, raw) {
			t.Errorf("the output carries %q unescaped or uncleaned", raw)
		}
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("the escaped text is missing: the output was not shown")
	}
	if !strings.Contains(body, "Output of a Bash call") {
		t.Errorf("the heading names neither the part nor the tool:\n%s", body)
	}
	if got := src.calls(); len(got) != 1 || got[0] != "claudecode|ses_t3|exec_1:7/output" {
		t.Errorf("the source was asked %q", got)
	}
}

func TestT3PartRouteServesTheRedactedInput(t *testing.T) {
	code, body := t3Get(t, t3Source(), t3Base+"exec_1:7/input")
	if code != 200 {
		t.Fatalf("code %d", code)
	}
	s4Check(t, "input", body)
	if !strings.Contains(body, "Input of a Bash call") || !strings.Contains(body, "curl -H") {
		t.Errorf("the input page:\n%s", body)
	}
}

func TestT3PartRouteSaysNotRecorded(t *testing.T) {
	code, body := t3Get(t, t3Source(), t3Base+"exec_1:8/output")
	if code != 200 || !strings.Contains(body, "not recorded") {
		t.Fatalf("code %d, body:\n%s", code, body)
	}
}

// The cap: at most 4 KiB of text, cut on a rune boundary, with the cut said in words; the tool name is escaped and bounded.
func TestT3PartRouteCapsAt4KiB(t *testing.T) {
	code, body := t3Get(t, t3Source(), t3Base+"exec_1:9/output")
	if code != 200 {
		t.Fatalf("code %d", code)
	}
	m := regexp.MustCompile(`(?s)<pre class="msg-text" id="tr-part-text">(.*?)</pre>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no part text:\n%s", body)
	}
	if len(m[1]) > trPartMax {
		t.Errorf("the text is %d bytes, over the %d-byte cap", len(m[1]), trPartMax)
	}
	if !utf8.ValidString(m[1]) {
		t.Error("the cut is not on a rune boundary")
	}
	if !strings.Contains(body, "cut at 4 KiB") {
		t.Error("the cut is not said")
	}
	if strings.Contains(body, "<b>Bash</b>") {
		t.Error("the tool name is not escaped")
	}
	if trPartMax != 4096 {
		t.Errorf("the cap is %d, D86 Q2 says 4 KiB", trPartMax)
	}
}

// A secret is redacted BEFORE the cap: a value that straddles the 4 KiB cut cannot leave a matching prefix the rule no longer sees.
func TestT3RedactionComesBeforeTheCap(t *testing.T) {
	src := t3Source()
	src.parts["exec_1:11/output"] = TranscriptPart{Tool: "Bash", Text: strings.Repeat("a", trPartMax-10) + " " + plantedGhp, Recorded: true}
	_, body := t3Get(t, src, t3Base+"exec_1:11/output")
	if strings.Contains(body, "ghp_PLANT") {
		t.Errorf("a prefix of the planted token survived the cut:\n%s", body[len(body)-600:])
	}
}

// A hostile source of unbounded size costs a bounded scan: the text is cut to trPartScan before the rules run.
func TestT3AHugePartIsBounded(t *testing.T) {
	src := t3Source()
	src.parts["exec_1:12/output"] = TranscriptPart{Tool: strings.Repeat("T", 5000), Text: strings.Repeat("y", 8<<20), Recorded: true}
	code, body := t3Get(t, src, t3Base+"exec_1:12/output")
	if code != 200 || len(body) > 64<<10 {
		t.Fatalf("code %d, %d bytes", code, len(body))
	}
	if strings.Contains(body, strings.Repeat("T", 65)) {
		t.Error("the tool name is not bounded")
	}
}

// The route refuses anything but a valid item and the two words, BEFORE the source is asked, with the fixed 404 text.
func TestT3PartRouteRefusesBadItemsBeforeTheSource(t *testing.T) {
	bad := []string{
		t3Base + "exec_1:7/either",
		t3Base + "exec_1:7/",
		t3Base + "exec_1:7",
		t3Base + "exec_1::7/output",
		t3Base + "exec_1:7:8/output",
		t3Base + "exec_1:x/output",
		t3Base + "exec_1:/output",
		t3Base + ":7/output",
		t3Base + "exec_1:0/output",
		t3Base + "exec_1:1234567890/output",
		t3Base + "..:7/output",
		t3Base + "exec.1:7/output",
		t3Base + "exec_1:7/output/x",
		t3Base + "exec_1:-7/output",
		"/session/opencode/ses_t3/transcript/output/exec_1:7/output",
		"/session/claudecode/ses_t3/transcript/input/exec_1:7/output",
		"/session/claudecode/bad%2Fid/transcript/output/exec_1:7/output",
	}
	for _, target := range bad {
		src := t3Source()
		code, body := t3Get(t, src, target)
		if code != 404 {
			t.Errorf("%s: %d, want 404", target, code)
		}
		if strings.Contains(body, "exec_1") {
			t.Errorf("%s: the 404 echoes the request", target)
		}
		if n := len(src.calls()); n != 0 && !strings.HasPrefix(target, "/session/opencode") {
			t.Errorf("%s: the source was asked %d time(s)", target, n)
		}
	}
}

// An unknown item, an unlisted session and a Source without the capability are the same 404; a failed read is 503.
func TestT3PartRouteNotFoundAndUnavailable(t *testing.T) {
	for _, target := range []string{t3Base + "exec_1:99/output", "/session/claudecode/ses_other/transcript/output/exec_1:7/output"} {
		if code, _ := t3Get(t, t3Source(), target); code != 404 {
			t.Errorf("%s: %d", target, code)
		}
	}
	if code, _ := t3Get(t, NullSource{}, t3Base+"exec_1:7/output"); code != 404 {
		t.Errorf("a source without the capability: %d", code)
	}
	src := t3Source()
	src.err = errors.New("store down")
	if code, _ := t3Get(t, src, t3Base+"exec_1:7/output"); code != 503 {
		t.Errorf("a failed read: %d", code)
	}
}

// The page keeps the CSP, loads no new script and carries no style attribute, event handler or javascript: URL.
func TestT3PartPageKeepsTheCSP(t *testing.T) {
	code, body, hdr := v2Get(t, s4Handler(t3Source(), nil), t3Base+"exec_1:7/output")
	if code != 200 {
		t.Fatal(code)
	}
	if hdr.Get("Content-Security-Policy") != contentSecurityPolicy || hdr.Get("Cache-Control") != "no-store" {
		t.Errorf("headers %v", hdr)
	}
	for _, m := range regexp.MustCompile(`<script[^>]*>`).FindAllString(body, -1) {
		if !regexp.MustCompile(`^<script src="/(theme|dashboard)\.js">$`).MatchString(m) {
			t.Errorf("a script tag outside the two known scripts: %s", m)
		}
	}
	attr := regexp.MustCompile(`(?i)\s(style|on[a-z]+)\s*=`)
	for _, tag := range regexp.MustCompile(`<[a-zA-Z][^>]*>`).FindAllString(body, -1) {
		if attr.MatchString(tag) || strings.Contains(strings.ToLower(tag), "javascript:") {
			t.Errorf("a tag with a style attribute, an event handler or a javascript: URL: %s", tag)
		}
	}
}

// The configured redactor is the one used (not only the default list).
func TestT3PartUsesTheConfiguredRedactor(t *testing.T) {
	red, err := NewRedactor([]string{`CUSTOMSECRET[0-9]+`})
	if err != nil {
		t.Fatal(err)
	}
	src := t3Source()
	src.parts["exec_1:13/output"] = TranscriptPart{Tool: "Bash", Text: "value CUSTOMSECRET12345 end", Recorded: true}
	_, body, _ := v2Get(t, s4Handler(src, red), t3Base+"exec_1:13/output")
	if strings.Contains(body, "CUSTOMSECRET12345") {
		t.Error("the configured redactor was not applied")
	}
}

// The capability is read-only and separate: it is not part of Source, so the method-set proof of the dashboard is unchanged.
func TestT3PartCapabilityIsNotPartOfSource(t *testing.T) {
	var s Source = NullSource{}
	if _, ok := s.(TranscriptPartSource); ok {
		t.Error("NullSource implements TranscriptPartSource: the capability leaked into Source")
	}
}

// V6-2b (#3225): one word per step, "Open": the page of the part "both" shows what was asked and what came back, each redacted and capped like its own route, each part asked of the Source once.
func TestV62bThePartBothShowsTheInputAndTheOutputOfOneCall(t *testing.T) {
	src := t3Source()
	code, body := t3Get(t, src, t3Base+"exec_1:7/both")
	if code != 200 {
		t.Fatalf("code %d\n%s", code, body)
	}
	s4Check(t, "both", body)
	for _, want := range []string{"Input of a Bash call", "Output of a Bash call", "curl -H", "&lt;script&gt;alert(1)&lt;/script&gt;"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{plantedGhp, plantedAnt, plantedBearer, "someone.private@example.org", "<script>alert(1)"} {
		if strings.Contains(body, bad) {
			t.Errorf("the page carries %q", bad)
		}
	}
	if strings.Count(body, `id="tr-part-text"`) != 1 {
		t.Error("one id for the first text only (the sheet reads it); the second is a class")
	}
	if got := src.calls(); len(got) != 2 || got[0] != "claudecode|ses_t3|exec_1:7/input" || got[1] != "claudecode|ses_t3|exec_1:7/output" {
		t.Errorf("the source was asked %q", got)
	}
	if code, body := t3Get(t, t3Source(), t3Base+"exec_1:9/both"); code != 200 || !strings.Contains(body, "not recorded") {
		t.Errorf("a part the store does not hold is said so: %d", code)
	}
	if code, _ := t3Get(t, t3Source(), t3Base+"exec_9:9/both"); code != 404 {
		t.Errorf("a call that is not there is 404, got %d", code)
	}
}
