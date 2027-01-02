package opencode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

// OC-BIG (#3235): the history is decoded as a stream; a user message whose info.summary.diffs is over the old 8 MiB is skipped without being held and without failing the read.

func userWithDiffs(id string, files, patchBytes int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"info":{"id":%q,"role":"user","sessionID":"ses_a","time":{"created":5},"summary":{"title":"t","body":"b","diffs":[`, id)
	patch := strings.Repeat("x", patchBytes) // a patch with "escapes" \" in it is not needed: the bytes are skipped
	for i := 0; i < files; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"file":"f%d.go","before":"%s","after":"%s","patch":"%s","additions":%d,"deletions":%d,"status":"modified"}`, i, patch[:1], patch[:1], patch, i+1, i)
	}
	b.WriteString(`]}},"parts":[{"type":"text","text":"hello"}]}`)
	return b.String()
}

func normalMsg(id, role string) string {
	return fmt.Sprintf(`{"info":{"id":%q,"role":%q,"sessionID":"ses_a","time":{"created":1,"completed":2}},"parts":[{"type":"text","text":"ok"}]}`, id, role)
}

func TestAUserMessageWithTwentyMiBOfDiffsIsReadWithoutHoldingItsPatches(t *testing.T) {
	body := "[" + normalMsg("msg_1", "assistant") + "," + userWithDiffs("msg_2", 20, 1<<20) + "," + normalMsg("msg_3", "assistant") + "]"
	if len(body) < 20<<20 {
		t.Fatalf("the fixture is %d bytes", len(body))
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	msgs, err := decodeMessages(strings.NewReader(body))
	runtime.ReadMemStats(&after)
	if err != nil || len(msgs) != 3 || msgs[0].Info.ID != "msg_1" || msgs[1].Info.ID != "msg_2" || msgs[2].Info.ID != "msg_3" {
		t.Fatalf("%d messages, %v", len(msgs), err)
	}
	// what is kept of the big message: the file, additions and deletions of each diff, never a patch
	if st := msgs[1].Info.DiffState(); st != DiffChanges {
		t.Errorf("diff state %q", st)
	}
	sum := string(msgs[1].Info.Summary)
	if len(sum) > 2<<10 || strings.Contains(sum, "patch") || !strings.Contains(sum, `"file":"f19.go"`) || !strings.Contains(sum, `"additions":20`) || !strings.Contains(sum, `"deletions":19`) {
		t.Errorf("the kept summary: %d bytes: %.300s", len(sum), sum)
	}
	if !strings.Contains(string(msgs[1].Parts[0]), "hello") {
		t.Errorf("the parts of the big message were lost: %s", msgs[1].Parts)
	}
	// nothing of the 20 MiB was allocated (the body itself is the test's string): well under a tenth of it
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 4<<20 {
		t.Errorf("reading allocated %d bytes for a body of %d", grown, len(body))
	}
}

func TestTheSummaryKeepsTheStatesTheDiffRuleReads(t *testing.T) {
	for name, tc := range map[string]struct {
		summary string
		want    DiffState
	}{
		"none":             {"", DiffNotComputed},
		"no diffs":         {`,"summary":{"title":"t"}`, DiffNotComputed},
		"diffs null":       {`,"summary":{"diffs":null}`, DiffNotComputed},
		"diffs not array":  {`,"summary":{"diffs":"x"}`, DiffNotComputed},
		"diffs empty":      {`,"summary":{"diffs":[]}`, DiffComputedEmpty},
		"one diff":         {`,"summary":{"diffs":[{"file":"a"}]}`, DiffChanges},
		"an item of other": {`,"summary":{"diffs":[7]}`, DiffChanges},
		"summary a string": {`,"summary":"x"`, DiffNotComputed},
	} {
		body := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}` + tc.summary + `},"parts":[]}]`
		msgs, err := decodeMessages(strings.NewReader(body))
		if err != nil || len(msgs) != 1 || msgs[0].Info.DiffState() != tc.want {
			t.Errorf("%s: %v %v", name, msgs, err)
		}
	}
}

func TestARealOverLimitTextIsRefusedAndTheWireBoundIsTheOtherBound(t *testing.T) {
	big := `[{"info":{"id":"msg_1","role":"assistant","sessionID":"ses_a","time":{"created":1}},"parts":[{"type":"text","text":"` + strings.Repeat("y", 9<<20) + `"}]}]`
	if _, err := decodeMessages(strings.NewReader(big)); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("a 9 MiB text: %v", err)
	}
	ok := `[{"info":{"id":"msg_1","role":"assistant","sessionID":"ses_a","time":{"created":1}},"parts":[{"type":"text","text":"` + strings.Repeat("y", 7<<20) + `"}]}]`
	if msgs, err := decodeMessages(strings.NewReader(ok)); err != nil || len(msgs) != 1 {
		t.Fatalf("a 7 MiB text: %v", err)
	}
	// a body over the wire bound: 70 MiB of skipped payload
	wire := "[" + userWithDiffs("msg_2", 70, 1<<20) + "]"
	if _, err := decodeMessages(strings.NewReader(wire)); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("a body of %d bytes: %v", len(wire), err)
	}
}

func TestMalformedHistoryIsInvalidAndAShortBodyIsNotAMessage(t *testing.T) {
	for name, body := range map[string]string{
		"not an array":  `{"info":{}}`,
		"cut":           `[{"info":{"id":"msg_1","role":"user"`,
		"no info":       `[{"parts":[]}]`,
		"bad member":    `[{"info":{"id":"msg_1" "role":"user"},"parts":[]}]`,
		"text after":    `[1]`,
		"info a string": `[{"info":"x","parts":[]}]`,
	} {
		if _, err := decodeMessages(strings.NewReader(body)); !errors.Is(err, ErrInvalidResponse) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if msgs, err := decodeMessages(strings.NewReader(` [ ] `)); err != nil || len(msgs) != 0 {
		t.Errorf("empty: %v %v", msgs, err)
	}
	if msgs, err := decodeMessages(strings.NewReader(`null`)); err != nil || len(msgs) != 0 { // the old reader took null as an empty list
		t.Errorf("null: %v %v", msgs, err)
	}
	deep := "[" + strings.Repeat(`{"a":`, 400) + "1" + strings.Repeat("}", 400) + "]"
	if _, err := decodeMessages(strings.NewReader(deep)); err == nil {
		t.Error("a nesting of 400 was walked")
	}
}

// through the client: History, HistoryPage and Message all read the big message; ErrResponseTooLarge is still the words of a real over-limit message
func TestTheClientReadsABigUserMessageInEveryHistoryRead(t *testing.T) {
	list := "[" + normalMsg("msg_1", "assistant") + "," + userWithDiffs("msg_2", 12, 1<<20) + "]"
	one := userWithDiffs("msg_2", 12, 1<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/message/msg_2") {
			_, _ = io.WriteString(w, one)
			return
		}
		w.Header().Set("X-Next-Cursor", "msg_1")
		_, _ = io.WriteString(w, list)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if m, err := c.History(ctx, "ses_a"); err != nil || len(m) != 2 {
		t.Errorf("History: %d %v", len(m), err)
	}
	m, next, err := c.HistoryPage(ctx, "ses_a", 50, "")
	if err != nil || len(m) != 2 || next != "msg_1" {
		t.Errorf("HistoryPage: %d %q %v", len(m), next, err)
	}
	if one, err := c.Message(ctx, "ses_a", "msg_2"); err != nil || one.Info.ID != "msg_2" || len(one.Info.Summary) > 2<<10 {
		t.Errorf("Message: %v %d", err, len(one.Info.Summary))
	}
}

var _ = bytes.MinRead

// OC-C2 (#3242): the client of a workspace's OpenCode goes over the unix socket the provider gives, with the Basic credential, and reads the same answers.
func TestTheUnixClientTalksOverTheSocketWithTheCredential(t *testing.T) {
	dir := t.TempDir()
	sock := dir + "/oc.sock"
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("no unix sockets here: " + err.Error())
	}
	var gotUser, gotPass string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser, gotPass, _ = r.BasicAuth()
		_, _ = io.WriteString(w, `[{"id":"ses_w1","directory":"/work/turing","title":"t"}]`)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	c, err := NewUnix(sock, "opencode", "pw-123")
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.List(context.Background())
	if err != nil || len(list) != 1 || list[0].ID != "ses_w1" || gotUser != "opencode" || gotPass != "pw-123" {
		t.Fatalf("%v %v %q %q", list, err, gotUser, gotPass)
	}
	for _, bad := range []string{"", "relative.sock", "/a/../b.sock", "/a\n/b"} {
		if _, err := NewUnix(bad, "u", "p"); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// OC-BIG-2 (#3247, B's P3-1 to P3-4 of #3239): a broken body is refused as the old decoder refused it; a skipped value that is deep does not refuse the page; the sentence "a message too large"
// belongs to a read that went down to one message; the tests that B's mutants found missing.

func TestABrokenBodyIsRefusedAsTheOldDecoderDid(t *testing.T) {
	ok := `{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[]}`
	for name, body := range map[string]string{
		"a word that begins with n":       `nope`,
		"null with a letter more":         `nullx`,
		"nul":                             `nul`,
		"garbage after the end":           `[` + ok + `]garbage`,
		"a second array after the end":    `[] []`,
		"a comma before the end":          `[` + ok + `,]`,
		"a comma before the end, empty":   `[,]`,
		"a comma before the end of diffs": `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1},"summary":{"diffs":[{"file":"a"},]}},"parts":[]}]`,
		"two commas":                      `[` + ok + `,,` + ok + `]`,
	} {
		if _, err := decodeMessages(strings.NewReader(body)); !errors.Is(err, ErrInvalidResponse) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, body := range map[string]string{"null": `null`, "null in blanks": " \n null \t", "the message": `[` + ok + `]`, "blanks after": `[` + ok + "] \n"} {
		if _, err := decodeMessages(strings.NewReader(body)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := decodeMessage(strings.NewReader(ok + "x")); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("a message with garbage after it: %v", err)
	}
}

func deepValue(n int) string { return strings.Repeat(`{"a":`, n) + "1" + strings.Repeat("}", n) }

func TestASkippedValueThatIsDeepDoesNotRefuseThePage(t *testing.T) {
	deep := deepValue(300)
	for name, body := range map[string]string{
		"an unknown key of the message":   `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[],"unknown":` + deep + `}]`,
		"another key of the summary":      `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1},"summary":{"x":` + deep + `,"diffs":[]}},"parts":[]}]`,
		"a key of a diff that is skipped": `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1},"summary":{"diffs":[{"file":"a","patch":` + deep + `}]}},"parts":[]}]`,
	} {
		msgs, err := decodeMessages(strings.NewReader(body))
		if err != nil || len(msgs) != 1 {
			t.Errorf("%s: %d messages, %v", name, len(msgs), err)
		}
	}
	// a skipped value of 5000 levels is read without recursion and without holding it
	huge := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[],"unknown":` + deepValue(5000) + `}]`
	if msgs, err := decodeMessages(strings.NewReader(huge)); err != nil || len(msgs) != 1 {
		t.Errorf("5000 levels: %v", err)
	}
	// a value that is KEPT is still bounded in depth, and a skipped one that is cut is invalid
	kept := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1},"x":` + deep + `},"parts":[]}]`
	if _, err := decodeMessages(strings.NewReader(kept)); err == nil {
		t.Error("a kept value of 300 levels was taken")
	}
	cut := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[],"unknown":` + deep[:len(deep)-5]
	if _, err := decodeMessages(strings.NewReader(cut)); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("a cut skipped value: %v", err)
	}
}

func TestWhatTheSummaryKeepsIsCountedAgainstTheBoundAndAnEscapeIsNotTheEndOfAString(t *testing.T) {
	// four diffs whose FILE names are 3 MiB each: what is kept of the summary is over the 8 MiB bound
	name := strings.Repeat("f", 3<<20)
	var items []string
	for i := 0; i < 4; i++ {
		items = append(items, `{"file":"`+name+`","additions":1,"deletions":0}`)
	}
	body := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1},"summary":{"diffs":[` + strings.Join(items, ",") + `]}},"parts":[]}]`
	if _, err := decodeMessages(strings.NewReader(body)); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("a summary of 12 MiB kept: %v", err)
	}
	// a skipped string with an escaped quote and an escaped backslash at its end: the value ends where the string ends
	tricky := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1},"summary":{"diffs":[{"file":"a\"b\\","patch":"x\"}]}\\","additions":3}]}},"parts":[{"type":"text","text":"q\"r\\"}]}]`
	msgs, err := decodeMessages(strings.NewReader(tricky))
	if err != nil || len(msgs) != 1 || !strings.Contains(string(msgs[0].Info.Summary), `"additions":3`) || !strings.Contains(string(msgs[0].Parts[0]), `q\"r\\`) {
		t.Fatalf("escapes: %v %v", err, msgs)
	}
	// a key of more than 256 bytes is not a key of OpenCode
	long := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[],"` + strings.Repeat("k", 300) + `":1}]`
	if _, err := decodeMessages(strings.NewReader(long)); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("a key of 300 bytes: %v", err)
	}
	// a message with no info is not a message
	if _, err := decodeMessages(strings.NewReader(`[{"parts":[]}]`)); !errors.Is(err, ErrInvalidResponse) {
		t.Errorf("no info: %v", err)
	}
}

// ErrMessageTooLarge is what a read of ONE message that is over the bound answers (and is an ErrResponseTooLarge too); a page of many that is over it is the generic one
func TestTheTooLargeSentenceBelongsToAReadOfOneMessage(t *testing.T) {
	huge := `{"info":{"id":"msg_h","role":"assistant","sessionID":"ses_a","time":{"created":1,"completed":2}},"parts":[{"type":"text","text":"` + strings.Repeat("y", 9<<20) + `"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/message/msg_h") {
			_, _ = io.WriteString(w, huge)
			return
		}
		_, _ = io.WriteString(w, "["+huge+"]")
	}))
	defer srv.Close()
	c, err := New(srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, _, err = c.HistoryPage(ctx, "ses_a", 1, "")
	if !errors.Is(err, ErrMessageTooLarge) || !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("one message: %v", err)
	}
	_, _, err = c.HistoryPage(ctx, "ses_a", 50, "")
	if errors.Is(err, ErrMessageTooLarge) || !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("a page of many: %v", err)
	}
	if _, err = c.Message(ctx, "ses_a", "msg_h"); !errors.Is(err, ErrMessageTooLarge) {
		t.Errorf("Message: %v", err)
	}
	if _, err = c.History(ctx, "ses_a"); errors.Is(err, ErrMessageTooLarge) || !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("the whole history: %v", err)
	}
}

func TestASkippedValueWithCrossedBracketsIsInvalid(t *testing.T) {
	for _, skipped := range []string{`{"a":[}`, `[{]`, `{"a":1]`, `[1}`} {
		body := `[{"info":{"id":"msg_1","role":"user","sessionID":"ses_a","time":{"created":1}},"parts":[],"unknown":` + skipped + `}]`
		if _, err := decodeMessages(strings.NewReader(body)); err == nil {
			t.Errorf("%s was taken", skipped)
		}
	}
}

// the 8 MiB are the page's: two messages whose summaries keep 5 MiB each are over it together
func TestWhatTwoSummariesKeepIsCountedTogether(t *testing.T) {
	msg := func(id string) string {
		return `{"info":{"id":"` + id + `","role":"user","sessionID":"ses_a","time":{"created":1},"summary":{"diffs":[{"file":"` + strings.Repeat("f", 5<<20) + `","additions":1}]}},"parts":[]}`
	}
	if _, err := decodeMessages(strings.NewReader("[" + msg("msg_1") + "]")); err != nil {
		t.Fatalf("one of 5 MiB: %v", err)
	}
	if _, err := decodeMessages(strings.NewReader("[" + msg("msg_1") + "," + msg("msg_2") + "]")); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("two of 5 MiB: %v", err)
	}
}
