package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D70 (task #1124): the tail of a session's NATIVE transcript is read, read-only and bounded, for a session the Bridge did not run (its own history store is
// empty) and to find a question the session asks and nobody answered. The file is hostile text written by an agent: one admitted file, opened once without
// following a link, regular, owned by the service user, a single link; only its last window is read; lines are bounded; nothing in it is trusted, executed or echoed
// unredacted; a malformed line is skipped, never an error of the whole read. The recorded-open sentinel below proves nothing else is opened.

var now0 = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func jl(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func userText(at, text string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":%q}}`, at, text)
}
func assistantText(at, text string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":%q}]}}`, at, text)
}
func askQuestion(at, id, q string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"I need a choice."},{"type":"tool_use","id":%q,"name":"AskUserQuestion","input":{"questions":[{"question":%q,"header":"Pick","options":[{"label":"Alpha","description":"first"},{"label":"Beta","description":"second"}],"multiSelect":false}]}}]}}`, at, id, q)
}
func toolResult(at, id, text string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":%q}]}}`, at, id, text)
}
func bashUse(at, id string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":"echo sk-ant-api03-SECRETSECRET"}}]}}`, at, id)
}

type tailRig struct {
	t    *testing.T
	dir  string
	path string
}

func newTailRig(t *testing.T) *tailRig {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &tailRig{t: t, dir: d, path: filepath.Join(d, "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f.jsonl")}
}

func (r *tailRig) write(body string) {
	r.t.Helper()
	if err := os.WriteFile(r.path, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *tailRig) read(o TailOptions) (Tail, error) {
	r.t.Helper()
	if o.Now.IsZero() {
		o.Now = now0
	}
	return ReadTail(context.Background(), osForTest{}, r.path, uint32(os.Geteuid()), o)
}

func TestReadTailReturnsTheConversationInOrderRedactedAndCapped(t *testing.T) {
	r := newTailRig(t)
	r.write(jl(
		userText("2026-12-12T09:00:00Z", "please fix the bug"),
		assistantText("2026-12-12T09:00:05Z", "Looking. token is sk-ant-api03-ABCDEFGH1234 and ok"),
		bashUse("2026-12-12T09:00:06Z", "toolu_1"),
		toolResult("2026-12-12T09:00:07Z", "toolu_1", "Authorization: Bearer abcdefghijkl\ndone"),
		assistantText("2026-12-12T09:00:09Z", "Fixed."),
	))
	tl, err := r.read(TailOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, rec := range tl.Records {
		kinds = append(kinds, rec.Role+"/"+rec.Kind)
	}
	if got := strings.Join(kinds, ","); got != "user/text,assistant/text,assistant/tool_use,tool/tool_result,assistant/text" {
		t.Fatalf("records: %s", got)
	}
	all := ""
	for _, rec := range tl.Records {
		all += rec.Text + "\n"
	}
	for _, leak := range []string{"sk-ant-api03", "ABCDEFGH1234", "abcdefghijkl", "SECRETSECRET"} {
		if strings.Contains(all, leak) {
			t.Errorf("%q reached the records: %q", leak, all)
		}
	}
	if !strings.Contains(all, "[REDACTED]") || !strings.Contains(all, "please fix the bug") || !strings.Contains(all, "Fixed.") {
		t.Errorf("the redacted conversation is wrong:\n%s", all)
	}
	// a tool use other than the question carries its name only, never its input
	for _, rec := range tl.Records {
		if rec.Kind == "tool_use" && (rec.Tool != "Bash" || strings.Contains(rec.Text, "echo")) {
			t.Errorf("a tool input reached the records: %+v", rec)
		}
	}
	if tl.Records[0].At.IsZero() || !tl.Records[0].At.Equal(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("the record time: %v", tl.Records[0].At)
	}
	if tl.Truncated || tl.Waiting != nil {
		t.Errorf("a short answered conversation: truncated %v waiting %+v", tl.Truncated, tl.Waiting)
	}
}

func TestReadTailFindsOnlyAnUnansweredQuestionThatIsTheLastThing(t *testing.T) {
	q := "Which database should I use?"
	cases := []struct {
		name  string
		lines []string
		want  bool
	}{
		{"unanswered, last", []string{userText("2026-12-12T09:00:00Z", "go"), askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q)}, true},
		{"answered by its tool result", []string{askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q), toolResult("2026-12-12T09:31:00Z", "toolu_q1", "Alpha")}, false},
		{"superseded by a typed prompt", []string{askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q), userText("2026-12-12T09:40:00Z", "never mind, do X")}, false},
		{"superseded by more assistant work", []string{askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q), assistantText("2026-12-12T09:31:00Z", "continuing anyway")}, false},
		{"the result of another tool does not answer it", []string{askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q), toolResult("2026-12-12T09:31:00Z", "toolu_other", "x")}, false},
		{"an older answered question and a newer unanswered one", []string{askQuestion("2026-12-12T09:00:00Z", "toolu_q0", "old?"), toolResult("2026-12-12T09:01:00Z", "toolu_q0", "A"), askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q)}, true},
		{"a running tool is not a question", []string{bashUse("2026-12-12T09:30:00Z", "toolu_b1")}, false},
		{"no question at all", []string{userText("2026-12-12T09:00:00Z", "hi"), assistantText("2026-12-12T09:00:02Z", "hello")}, false},
		{"a sidechain question is not the session's", []string{strings.Replace(askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q), `{"type":"assistant"`, `{"isSidechain":true,"type":"assistant"`, 1)}, false},
	}
	for _, tc := range cases {
		r := newTailRig(t)
		r.write(jl(tc.lines...))
		tl, err := r.read(TailOptions{})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := tl.Waiting != nil; got != tc.want {
			t.Errorf("%s: waiting %v, want %v (%+v)", tc.name, got, tc.want, tl.Waiting)
			continue
		}
		if tc.want {
			w := tl.Waiting
			if !strings.Contains(w.Question, q) || !strings.Contains(w.Question, "Alpha") || w.ToolUseID != "toolu_q1" || !w.At.Equal(time.Date(2026, 12, 12, 9, 30, 0, 0, time.UTC)) {
				t.Errorf("%s: waiting %+v", tc.name, w)
			}
			if age := w.Age(now0); age != 30*time.Minute {
				t.Errorf("%s: age %v, want 30m", tc.name, age)
			}
		}
	}
}

func TestTheQuestionIsRedactedAndCapped(t *testing.T) {
	r := newTailRig(t)
	long := strings.Repeat("why? ", 2000)
	r.write(jl(askQuestion("2026-12-12T09:30:00Z", "toolu_q1", "key sk-ant-api03-ABCDEFGH1234 "+long)))
	tl, err := r.read(TailOptions{})
	if err != nil || tl.Waiting == nil {
		t.Fatalf("%v %+v", err, tl.Waiting)
	}
	if strings.Contains(tl.Waiting.Question, "sk-ant") || len(tl.Waiting.Question) > MaxQuestionBytes+64 || !strings.Contains(tl.Waiting.Question, "[REDACTED]") {
		t.Errorf("the question: %d bytes %q", len(tl.Waiting.Question), tl.Waiting.Question[:80])
	}
}

func TestReadTailSurvivesHostileContent(t *testing.T) {
	huge := strings.Repeat("x", MaxTailLineBytes+10)
	deep := strings.Repeat("[", 100000)
	r := newTailRig(t)
	r.write("not json at all\n" +
		"\x00\x01\x02 binary\n" +
		`{"type":"user","message":{"role":"user","content":12345}}` + "\n" +
		`{"type":"user","message":{"role":"user","content":[null,1,"x",{"type":"text","text":42},{"type":"tool_result","tool_use_id":7,"content":{"a":1}}]}}` + "\n" +
		`{"type":"assistant","message":"nope"}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"tool_use","name":["x"],"id":{}}]}}` + "\n" +
		`{"type":"user","timestamp":"yesterday-ish","message":{"role":"user","content":"kept"}}` + "\n" +
		huge + "\n" + deep + "\n" +
		`{"type":"assistant","timestamp":"2026-12-12T09:59:00Z","message":{"role":"assistant","content":[{"type":"text","text":"still here"}]}}` + "\r\n" +
		`{"type":"assistant","timestamp":"2026-12-12T10:00:00Z","message":{"role":"assistant","content":[{"type":"text","text":"no final newline"}]}}`)
	tl, err := r.read(TailOptions{})
	if err != nil {
		t.Fatalf("a hostile file made the read fail: %v", err)
	}
	joined := ""
	for _, rec := range tl.Records {
		joined += rec.Text + "|"
	}
	for _, want := range []string{"kept", "still here", "no final newline"} {
		if !strings.Contains(joined, want) {
			t.Errorf("%q was lost: %q", want, joined)
		}
	}
	if tl.Skipped == 0 || tl.OversizeLines != 2 {
		t.Errorf("skipped %d, oversize %d", tl.Skipped, tl.OversizeLines)
	}
	for _, rec := range tl.Records {
		if len(rec.Text) > MaxTailTextBytes+64 {
			t.Errorf("a record of %d bytes", len(rec.Text))
		}
	}
	if tl.Waiting != nil {
		t.Errorf("a question from nowhere: %+v", tl.Waiting)
	}
}

func TestReadTailReadsOnlyTheLastWindowAndSaysSo(t *testing.T) {
	r := newTailRig(t)
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		b.WriteString(userText("2026-12-12T08:00:00Z", fmt.Sprintf("old message %05d %s", i, strings.Repeat("p", 40))) + "\n")
	}
	b.WriteString(askQuestion("2026-12-12T09:30:00Z", "toolu_q1", "last question?") + "\n")
	r.write(b.String())
	rf := &recordingTail{TailFS: osForTest{}}
	tl, err := ReadTail(context.Background(), rf, r.path, uint32(os.Geteuid()), TailOptions{Now: now0, MaxBytes: 16 << 10, MaxRecords: 50})
	if err != nil {
		t.Fatal(err)
	}
	if !tl.Truncated {
		t.Error("an earlier part of the file was not read, and the result does not say so")
	}
	if rf.bytes > 16<<10 {
		t.Errorf("%d bytes were read, the window is 16 KiB", rf.bytes)
	}
	if len(tl.Records) > 50 {
		t.Errorf("%d records, at most 50", len(tl.Records))
	}
	// the cut fell inside a line: that fragment is dropped, not read as a line that failed to parse
	if tl.Skipped != 0 {
		t.Errorf("%d lines skipped: the fragment at the start of the window was parsed", tl.Skipped)
	}
	if tl.Waiting == nil || tl.Waiting.ToolUseID != "toolu_q1" {
		t.Errorf("the question at the end of a big file: %+v", tl.Waiting)
	}
	// the first line of the window is a fragment: it never becomes a record
	for _, rec := range tl.Records {
		if strings.HasPrefix(rec.Text, "pppp") || rec.Text == "" {
			t.Errorf("a fragment became a record: %q", rec.Text)
		}
	}
}

// recordingTail counts every open and every byte read: the recorded-open sentinel of ADR-021 A1 section 6.
type recordingTail struct {
	TailFS
	opened []string
	bytes  int
}

func (r *recordingTail) OpenTail(p string) (TailFile, error) {
	r.opened = append(r.opened, p)
	f, err := r.TailFS.OpenTail(p)
	if err != nil {
		return nil, err
	}
	return &countingFile{TailFile: f, r: r}, nil
}

type countingFile struct {
	TailFile
	r *recordingTail
}

func (c *countingFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := c.TailFile.ReadAt(p, off)
	c.r.bytes += n
	return n, err
}

func TestReadTailOpensExactlyTheAdmittedFileOnce(t *testing.T) {
	r := newTailRig(t)
	r.write(jl(userText("2026-12-12T09:00:00Z", "hi")))
	rf := &recordingTail{TailFS: osForTest{}}
	if _, err := ReadTail(context.Background(), rf, r.path, uint32(os.Geteuid()), TailOptions{Now: now0}); err != nil {
		t.Fatal(err)
	}
	if len(rf.opened) != 1 || rf.opened[0] != r.path {
		t.Fatalf("opened %v, want exactly %s once", rf.opened, r.path)
	}
}

// fakeTail serves canned descriptor facts over a real file's bytes, so the refusal rules of ReadTail itself are tested without a real hostile file system.
type fakeTail struct {
	info   TailInfo
	data   []byte
	opened int
}

func (f *fakeTail) OpenTail(string) (TailFile, error) { f.opened++; return &fakeFile{f: f}, nil }

type fakeFile struct{ f *fakeTail }

func (x *fakeFile) Stat() (TailInfo, error) { return x.f.info, nil }
func (x *fakeFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(x.f.data)) {
		return 0, errors.New("EOF")
	}
	return copy(p, x.f.data[off:]), nil
}
func (x *fakeFile) Close() error { return nil }

func TestReadTailRefusesADescriptorThatIsNotOursAndSingleLinkAndRegular(t *testing.T) {
	data := []byte(jl(userText("2026-12-12T09:00:00Z", "hi")))
	good := TailInfo{Size: int64(len(data)), Mode: 0o600, UID: 1000, Nlink: 1}
	if _, err := ReadTail(context.Background(), &fakeTail{info: good, data: data}, "/x", 1000, TailOptions{Now: now0}); err != nil {
		t.Fatalf("the good descriptor: %v", err)
	}
	for name, mod := range map[string]func(*TailInfo){
		"another owner":    func(i *TailInfo) { i.UID = 1001 },
		"root's file":      func(i *TailInfo) { i.UID = 0 },
		"two links":        func(i *TailInfo) { i.Nlink = 2 },
		"no link":          func(i *TailInfo) { i.Nlink = 0 },
		"a directory":      func(i *TailInfo) { i.Mode |= fs.ModeDir },
		"a symbolic link":  func(i *TailInfo) { i.Mode |= fs.ModeSymlink },
		"a named pipe":     func(i *TailInfo) { i.Mode |= fs.ModeNamedPipe },
		"a device":         func(i *TailInfo) { i.Mode |= fs.ModeDevice },
		"a socket":         func(i *TailInfo) { i.Mode |= fs.ModeSocket },
		"an irregular one": func(i *TailInfo) { i.Mode |= fs.ModeIrregular },
		"a negative size":  func(i *TailInfo) { i.Size = -1 },
	} {
		info := good
		mod(&info)
		if _, err := ReadTail(context.Background(), &fakeTail{info: info, data: data}, "/x", 1000, TailOptions{Now: now0}); !errors.Is(err, ErrTailRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReadTailOnAnEmptyFileHasNothingToSay(t *testing.T) {
	r := newTailRig(t)
	r.write("")
	tl, err := r.read(TailOptions{})
	if err != nil || len(tl.Records) != 0 || tl.Waiting != nil || tl.Truncated {
		t.Fatalf("%v %+v", err, tl)
	}
}

// osForTest is a plain-file TailFS for the reader's own tests (the production OSTail is in claudewire, because this package makes no OS call): it opens with os and reads on
// the descriptor.
type osForTest struct{}

func (osForTest) OpenTail(p string) (TailFile, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	return &osTestFile{f: f}, nil
}

type osTestFile struct{ f *os.File }

func (o *osTestFile) Stat() (TailInfo, error) {
	st, err := o.f.Stat()
	if err != nil {
		return TailInfo{}, err
	}
	return TailInfo{Size: st.Size(), Mode: st.Mode(), UID: uint32(os.Geteuid()), Nlink: 1, MTime: st.ModTime()}, nil
}
func (o *osTestFile) ReadAt(p []byte, off int64) (int, error) { return o.f.ReadAt(p, off) }
func (o *osTestFile) Close() error                            { return o.f.Close() }

// ---- review #1127 (P3-2, P3-3) ----------------------------------------------------------------------------------------------------------------------------------------

// The question limit: at most 4 questions, each with at most 6 option labels; anything more is not in the text (the 2 KiB cap alone would let 40 short ones through).
func TestTheQuestionKeepsAtMostFourQuestionsAndSixOptionsEach(t *testing.T) {
	var qs, opts []string
	for i := 0; i < 40; i++ {
		qs = append(qs, fmt.Sprintf(`{"question":"Q%02d?","options":[%s]}`, i, `{"label":"o1"},{"label":"o2"},{"label":"o3"},{"label":"o4"},{"label":"o5"},{"label":"o6"},{"label":"o7"},{"label":"o8"}`))
	}
	_ = opts
	line := `{"type":"assistant","timestamp":"2026-12-12T09:30:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_q","name":"AskUserQuestion","input":{"questions":[` + strings.Join(qs, ",") + `]}}]}}` + "\n"
	r := newTailRig(t)
	r.write(line)
	tl, err := r.read(TailOptions{})
	if err != nil || tl.Waiting == nil {
		t.Fatalf("%v %+v", err, tl.Waiting)
	}
	q := tl.Waiting.Question
	for _, want := range []string{"Q00?", "Q01?", "Q02?", "Q03?"} {
		if !strings.Contains(q, want) {
			t.Errorf("the question lacks %s: %q", want, q)
		}
	}
	for _, unwanted := range []string{"Q04?", "Q05?", "Q39?"} {
		if strings.Contains(q, unwanted) {
			t.Errorf("more than 4 questions reached the text (%s): %q", unwanted, q)
		}
	}
	if strings.Contains(q, "o7") || strings.Contains(q, "o8") || !strings.Contains(q, "o6") {
		t.Errorf("the option limit is not 6: %q", q)
	}
}

// Control characters of a transcript never reach an MCP client or a terminal: ESC (an ANSI sequence), NUL, DEL, the C0 controls, and the C1 controls (U+009B is a CSI to some
// terminals). Newline and tab stay.
func TestControlCharactersNeverReachTheRecordsOrTheQuestion(t *testing.T) {
	hostile := "a\x1b[31mred\x1b[0m b\x00nul c\x7fdel d\u009b2J e\u0085nel f\x07bell g\x08bs h\r\nok\tend"
	r := newTailRig(t)
	js := func(v string) string { b, _ := json.Marshal(v); return string(b) } // a JSON string with every control character escaped the JSON way (%q is Go's, not JSON's)
	line1 := `{"type":"user","timestamp":"2026-12-12T09:00:00Z","message":{"role":"user","content":` + js(hostile) + `}}`
	line2 := `{"type":"assistant","timestamp":"2026-12-12T09:30:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_q","name":"AskUserQuestion","input":{"questions":[{"question":` + js(hostile) + `,"header":` + js(hostile) + `,"options":[{"label":` + js(hostile) + `}]}]}}]}}`
	r.write(line1 + "\n" + line2 + "\n")
	tl, err := r.read(TailOptions{})
	if err != nil || tl.Waiting == nil || len(tl.Records) != 2 {
		t.Fatalf("%v %+v", err, tl)
	}
	for name, text := range map[string]string{"a text record": tl.Records[0].Text, "the question": tl.Waiting.Question} {
		for i, c := range text {
			if c == '\n' || c == '\t' {
				continue
			}
			if c < 0x20 || c == 0x7f || c >= 0x80 && c <= 0x9f {
				t.Errorf("%s: control character %U at byte %d: %q", name, c, i, text)
			}
		}
		if !strings.Contains(text, "red") || !strings.Contains(text, "ok") {
			t.Errorf("%s lost its text: %q", name, text)
		}
	}
}

// Review #1130 N2: the boundaries of the control-character filter are exact. U+001F, DEL, U+0080 and U+009F become a space; U+0020, U+007E and
// U+00A0 (a no-break space, not a control) stay. A filter that is one off at either end of the C1 range or at DEL is caught here.
func TestControlCharacterBoundariesAreExact(t *testing.T) {
	for _, c := range []struct {
		r    rune
		keep bool
	}{
		{0x1f, false}, {0x20, true}, {0x7e, true}, {0x7f, false}, {0x80, false}, {0x9b, false}, {0x9f, false}, {0xa0, true}, {0xa1, true},
	} {
		got := tailText("a"+string(c.r)+"b", 100)
		if want := "a" + string(c.r) + "b"; c.keep && got != want {
			t.Errorf("%U was changed: %q", c.r, got)
		}
		if !c.keep && got != "a b" {
			t.Errorf("%U was kept: %q", c.r, got)
		}
	}
	for _, c := range []rune{'\n', '\t'} {
		if got := tailText("a"+string(c)+"b", 100); got != "a"+string(c)+"b" {
			t.Errorf("%q was changed: %q", c, got)
		}
	}
}

// slowTail serves the data a few bytes per ReadAt and lets a hook run after each, so the read loop is long enough to be cancelled.
type slowTail struct {
	data   []byte
	chunk  int
	calls  int
	opened int
	maxReq int // the largest read a caller asked for
	after  func(call int)
}

func (s *slowTail) OpenTail(string) (TailFile, error) { s.opened++; return &slowFile{s: s}, nil }

type slowFile struct{ s *slowTail }

func (f *slowFile) Stat() (TailInfo, error) {
	return TailInfo{Size: int64(len(f.s.data)), Mode: 0o600, UID: 1000, Nlink: 1}, nil
}
func (f *slowFile) ReadAt(p []byte, off int64) (int, error) {
	f.s.calls++
	if len(p) > f.s.maxReq {
		f.s.maxReq = len(p)
	}
	if f.s.after != nil {
		defer f.s.after(f.s.calls)
	}
	if off >= int64(len(f.s.data)) {
		return 0, errors.New("EOF")
	}
	n := copy(p[:min(len(p), f.s.chunk)], f.s.data[off:])
	return n, nil
}
func (f *slowFile) Close() error { return nil }

// P3-2: the read stops when its context ends (between reads: a read the kernel has blocked cannot be interrupted from here, and the documentation says so).
func TestReadTailStopsWhenItsContextEnds(t *testing.T) {
	data := []byte(strings.Repeat(userText("2026-12-12T09:00:00Z", "line of text")+"\n", 4000))
	// already cancelled: nothing is opened, nothing is read
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &slowTail{data: data, chunk: 1024}
	if _, err := ReadTail(ctx, s, "/x", 1000, TailOptions{Now: now0}); !errors.Is(err, context.Canceled) || s.calls != 0 || s.opened != 0 {
		t.Fatalf("a cancelled context: %v after %d reads and %d opens", err, s.calls, s.opened)
	}
	// cancelled in the middle: the loop ends within one more read
	ctx2, cancel2 := context.WithCancel(context.Background())
	s2 := &slowTail{data: data, chunk: 1024, after: func(call int) {
		if call == 3 {
			cancel2()
		}
	}}
	_, err := ReadTail(ctx2, s2, "/x", 1000, TailOptions{Now: now0})
	if !errors.Is(err, context.Canceled) || s2.calls > 4 {
		t.Fatalf("cancelled after the third read: %v after %d reads (the window is %d bytes)", err, s2.calls, MaxTailBytes)
	}
	// no single read is bigger than a chunk: the context can only be checked between reads
	if s2.maxReq > 32<<10 {
		t.Errorf("a read of %d bytes was asked for in one call: the context cannot be checked inside it", s2.maxReq)
	}
	// an expired deadline is the same
	ctx3, cancel3 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel3()
	if _, err := ReadTail(ctx3, &slowTail{data: data, chunk: 1024}, "/x", 1000, TailOptions{Now: now0}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an expired deadline: %v", err)
	}
	// a live context reads the whole window
	s4 := &slowTail{data: data, chunk: 1024}
	tl, err := ReadTail(context.Background(), s4, "/x", 1000, TailOptions{Now: now0})
	if err != nil || len(tl.Records) == 0 {
		t.Fatalf("a live context: %v %d records", err, len(tl.Records))
	}
}

// D71 DQ-A (review #1130 N1): waiting_for_input fails closed. A line after the question that the reader cannot read (malformed JSON, a conversation line or block
// in a shape it does not know, a line over the line bound) may be the answer, so the question is not reported as waiting; WaitingWithheld says why. A well-formed
// line of another type (a summary, a system note) or a subagent's line carries no answer and changes nothing; an unreadable line BEFORE the question changes nothing.
func TestAWaitingQuestionFailsClosedWhenALineAfterItCannotBeRead(t *testing.T) {
	q := "Which database should I use?"
	ask := askQuestion("2026-12-12T09:30:00Z", "toolu_q1", q)
	cases := []struct {
		name     string
		lines    []string
		waiting  bool
		withheld bool
	}{
		{"nothing after the question", []string{ask}, true, false},
		{"malformed JSON after the question", []string{ask, `{"type":"user","message":`}, false, true},
		{"#1130 N1: the answer in a shape the reader skips", []string{ask, `{"type":"user","timestamp":"2026-12-12T09:31:00Z","message":{"role":"user","content":{"answer":"Alpha"}}}`}, false, true},
		{"a conversation line whose message cannot be read", []string{ask, `{"type":"user","timestamp":"2026-12-12T09:31:00Z","message":"Alpha"}`}, false, true},
		{"a tool result block in a shape the reader drops", []string{ask, `{"type":"user","timestamp":"2026-12-12T09:31:00Z","message":{"role":"user","content":[{"type":"tool_result","content":"Alpha"}]}}`}, false, true},
		{"a block that is not an object", []string{ask, `{"type":"user","timestamp":"2026-12-12T09:31:00Z","message":{"role":"user","content":["Alpha"]}}`}, false, true},
		{"a line over the line bound", []string{ask, `{"type":"user","message":{"role":"user","content":"` + strings.Repeat("a", MaxTailLineBytes) + `"}}`}, false, true},
		{"a block of a type the reader does not read", []string{ask, `{"type":"user","timestamp":"2026-12-12T09:31:00Z","message":{"role":"user","content":[{"type":"answer","value":"Alpha"}]}}`}, false, true},
		{"a dropped block BEFORE the question in its own line changes nothing", []string{strings.Replace(ask, `"content":[{"type":"text"`, `"content":[{"type":"mystery"},{"type":"text"`, 1)}, true, false},
		{"a dropped block AFTER the question in its own line withholds it", []string{strings.Replace(ask, `"multiSelect":false}]}}]}}`, `"multiSelect":false}]}},{"type":"mystery"}]}}`, 1)}, false, true},
		{"the assistant's thinking next to the question changes nothing", []string{strings.Replace(ask, `"content":[{"type":"text"`, `"content":[{"type":"thinking","thinking":"hmm"},{"type":"text"`, 1)}, true, false},
		{"a line of the assistant's thinking only, after the question, carries no answer", []string{ask, `{"type":"assistant","timestamp":"2026-12-12T09:31:00Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"waiting"}]}}`}, true, false},
		{"a well-formed line of another type carries no answer", []string{ask, `{"type":"summary","summary":"a title","leafUuid":"x"}`}, true, false},
		{"a subagent's line carries no answer", []string{ask, strings.Replace(userText("2026-12-12T09:31:00Z", "Alpha"), `{"type":"user"`, `{"isSidechain":true,"type":"user"`, 1)}, true, false},
		{"an unreadable line before the question changes nothing", []string{`{"type":"user","message":`, ask}, true, false},
		{"an answered question stays answered whatever follows", []string{ask, toolResult("2026-12-12T09:31:00Z", "toolu_q1", "Alpha"), `{"broken`}, false, false},
	}
	for _, tc := range cases {
		r := newTailRig(t)
		r.write(jl(tc.lines...))
		tl, err := r.read(TailOptions{})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := tl.Waiting != nil; got != tc.waiting {
			t.Errorf("%s: waiting %v, want %v", tc.name, got, tc.waiting)
		}
		if tl.WaitingWithheld != tc.withheld {
			t.Errorf("%s: withheld %v, want %v", tc.name, tl.WaitingWithheld, tc.withheld)
		}
	}
}
