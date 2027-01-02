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
