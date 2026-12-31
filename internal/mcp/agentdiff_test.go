package mcp

import (
	"context"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
)

// AGENT-DIFF (task #2752): the get_agent_diff tool's boundary. The reader is a fake: these tests pin what Chat can say, what comes back and what is marked, hidden and named as left out.

type fakeDiff struct {
	mu   sync.Mutex
	qs   []AgentDiffQuery
	ans  AgentDiffAnswer
	fail error
}

func (f *fakeDiff) AgentDiff(_ context.Context, q AgentDiffQuery) (AgentDiffAnswer, error) {
	f.mu.Lock()
	f.qs = append(f.qs, q)
	f.mu.Unlock()
	return f.ans, f.fail
}

func diffServer(t *testing.T, readOnly bool, d AgentDiffRunner) (*sdk.ClientSession, context.Context) {
	t.Helper()
	s := &Server{Token: strings.Repeat("t", 32), ReadOnly: readOnly, Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, AgentDiff: d}}
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	c, err := mcpclient.Connect(ctx, ts.URL, s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, ctx
}

func callDiff(t *testing.T, c *sdk.ClientSession, ctx context.Context, a map[string]any) AgentDiffOutput {
	t.Helper()
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "get_agent_diff", Arguments: a})
	if err != nil || r.IsError {
		t.Fatalf("%v %+v", err, r)
	}
	return decode[AgentDiffOutput](t, r)
}

func TestGetAgentDiffIsRegisteredOnlyWithAReaderAndIsAllowedReadOnly(t *testing.T) {
	c, ctx := diffServer(t, false, nil)
	for _, n := range toolNames(t, c, ctx) {
		if n == "get_agent_diff" {
			t.Fatal("registered without a reader")
		}
	}
	f := &fakeDiff{}
	c, ctx = diffServer(t, true, f) // a read-only Bridge keeps it
	found := false
	for _, n := range toolNames(t, c, ctx) {
		found = found || n == "get_agent_diff"
	}
	if !found {
		t.Fatal("not registered with a reader on a read-only Bridge")
	}
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1"}); out.State != "ok" {
		t.Errorf("read-only: %+v", out)
	}
	tools, _ := c.ListTools(ctx, nil)
	for _, tl := range tools.Tools {
		if tl.Name == "get_agent_diff" {
			props := tl.InputSchema.(map[string]any)["properties"].(map[string]any)
			if len(props) != 5 || props["project"] == nil || props["workspace"] == nil || props["agent"] == nil || props["file"] == nil || props["cursor"] == nil {
				t.Errorf("the input has %v", props)
			}
			if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
				t.Errorf("not annotated read-only: %+v", tl.Annotations)
			}
		}
	}
}

func TestGetAgentDiffListHasCountsTotalsAndNamesWhatItLeftOut(t *testing.T) {
	f := &fakeDiff{ans: AgentDiffAnswer{Base: strings.Repeat("a", 40), Files: []AgentDiffFileInfo{
		{Path: "a.txt", Added: 3, Removed: 1, LinesKnown: true, Committed: true},
		{Path: "bin.dat", Binary: true},
		{Path: "new.txt", New: true},
		{Path: "sk-ant-abcdefgh12345678.txt", Added: 1, LinesKnown: true},
	}, Left: 2, FilesCut: true}}
	c, ctx := diffServer(t, false, f)
	out := callDiff(t, c, ctx, map[string]any{"project": "shyntr", "agent": "a1"})
	if !out.Untrusted || !strings.Contains(out.Notice, "untrusted") || out.State != "ok" || out.Workspace != "main" || out.Base == "" {
		t.Errorf("%+v", out)
	}
	if len(out.Files) != 3 || out.Files[0].Path != "a.txt" || *out.Files[0].Added != 3 || *out.Files[0].Removed != 1 || !out.Files[0].Committed || out.Files[1].Added != nil || !out.Files[1].Binary || !out.Files[2].New || out.Files[2].Committed {
		t.Errorf("files %+v", out.Files)
	}
	if out.Totals == nil || out.Totals.Files != 3 || out.Totals.Added != 3 || out.Totals.Removed != 1 || out.Totals.UncountedFiles != 2 {
		t.Errorf("totals %+v", out.Totals)
	}
	// a name that looks like a credential is hidden and counted; the cap and the cut are named
	if lo := out.LeftOut; lo == nil || lo.Files != 3 || lo.Hidden != 1 || len(lo.Why) < 3 {
		t.Errorf("left out %+v", out.LeftOut)
	}
	if len(f.qs) != 1 || f.qs[0].Project != "shyntr" || f.qs[0].Workspace != "main" || f.qs[0].Agent != "a1" || f.qs[0].File != "" {
		t.Errorf("the query %+v", f.qs)
	}
}

func TestGetAgentDiffOfAWholeListLeavesNothingOutExceptTheUncounted(t *testing.T) {
	f := &fakeDiff{ans: AgentDiffAnswer{Files: []AgentDiffFileInfo{{Path: "a.txt", Added: 1, LinesKnown: true}}}}
	c, ctx := diffServer(t, false, f)
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1"}); out.LeftOut != nil || out.Totals.Files != 1 {
		t.Errorf("%+v", out)
	}
	f.ans = AgentDiffAnswer{}
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1"}); len(out.Files) != 0 || out.Totals == nil || out.Totals.Files != 0 || out.State != "ok" {
		t.Errorf("an empty list: %+v", out)
	}
}

func TestGetAgentDiffPatchComesInPagesOfAtMost16KiBThatJoinToTheWholeAndSaysWhenTheReadWasCut(t *testing.T) {
	var sb strings.Builder
	for i := 0; sb.Len() < 40<<10; i++ {
		sb.WriteString("+line of the patch number " + strings.Repeat("x", i%50) + "\n")
	}
	patch := sb.String()
	f := &fakeDiff{ans: AgentDiffAnswer{Patch: patch, PatchCut: true, PatchSize: len(patch)}}
	c, ctx := diffServer(t, false, f)
	var got strings.Builder
	cursor, pages := "", 0
	for {
		a := map[string]any{"project": "p", "agent": "a1", "file": "src/a.go"}
		if cursor != "" {
			a["cursor"] = cursor
		}
		out := callDiff(t, c, ctx, a)
		if out.Patch == nil || out.File != "src/a.go" || !out.Untrusted {
			t.Fatalf("%+v", out)
		}
		if len(out.Patch.Text) > AgentDiffPageMax || out.Patch.Bytes != len(out.Patch.Text) || out.Patch.Offset != got.Len() || out.Patch.TotalBytes != len(patch) {
			t.Fatalf("page %d: %d bytes, offset %d, total %d", pages, len(out.Patch.Text), out.Patch.Offset, out.Patch.TotalBytes)
		}
		if out.LeftOut == nil || !strings.Contains(strings.Join(out.LeftOut.Why, " "), "256 KiB") {
			t.Errorf("a cut read is not named: %+v", out.LeftOut)
		}
		got.WriteString(out.Patch.Text)
		pages++
		if cursor = out.Patch.NextCursor; cursor == "" {
			break
		}
		if pages > 10 {
			t.Fatal("too many pages")
		}
	}
	if got.String() != patch || pages != 3 {
		t.Errorf("%d pages; joined == patch: %v", pages, got.String() == patch)
	}
	if len(f.qs) != 3 || f.qs[0].File != "src/a.go" {
		t.Errorf("queries %+v", f.qs)
	}
}

func TestGetAgentDiffPatchHidesCredentialShapesAndSaysSo(t *testing.T) {
	f := &fakeDiff{ans: AgentDiffAnswer{Patch: "+key = sk-ant-abcdefgh12345678\n+Authorization: Bearer abcdef123456\n+ok\n"}}
	c, ctx := diffServer(t, false, f)
	out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "k.txt"})
	if strings.Contains(out.Patch.Text, "sk-ant-abcdefgh") || strings.Contains(out.Patch.Text, "abcdef123456") || !strings.Contains(out.Patch.Text, "[REDACTED]") || !strings.Contains(out.Patch.Text, "+ok\n") {
		t.Errorf("text %q", out.Patch.Text)
	}
	if out.LeftOut == nil || out.LeftOut.Hidden == 0 || !strings.Contains(strings.Join(out.LeftOut.Why, " "), "REDACTED") {
		t.Errorf("hiding is not named: %+v", out.LeftOut)
	}
	// a clean patch names nothing
	f.ans = AgentDiffAnswer{Patch: "+ok\n"}
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "k.txt"}); out.LeftOut != nil {
		t.Errorf("%+v", out.LeftOut)
	}
}

func TestGetAgentDiffCursorMustBeOneTheToolGaveForThePatchItIsRead(t *testing.T) {
	big := strings.Repeat("+abcdefghij\n", 3000)
	f := &fakeDiff{ans: AgentDiffAnswer{Patch: big}}
	c, ctx := diffServer(t, false, f)
	first := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "a.txt"})
	if first.Patch.NextCursor == "" {
		t.Fatal("no cursor")
	}
	f.ans = AgentDiffAnswer{Patch: big + "+changed after\n"} // the patch moved on
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "a.txt", "cursor": first.Patch.NextCursor}); out.State != DiffChanged || out.Patch != nil || out.Reason == "" {
		t.Errorf("a moved patch: %+v", out)
	}
	for _, bad := range []string{"x", "o5", "o5.zzzzzzzz", "o-1.0123abcd", "o999999999.0123abcd", "5.0123abcd", strings.Repeat("o", 40)} {
		if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "a.txt", "cursor": bad}); out.State != DiffBadCursor || out.Patch != nil {
			t.Errorf("%q: %+v", bad, out)
		}
	}
	f.ans = AgentDiffAnswer{Patch: big}
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "a.txt", "cursor": "o99999.00000000"}); out.State != DiffBadCursor && out.State != DiffChanged {
		t.Errorf("past the end: %+v", out)
	}
	r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "get_agent_diff", Arguments: map[string]any{"project": "p", "agent": "a1", "cursor": first.Patch.NextCursor}})
	if err == nil && !r.IsError {
		t.Error("a cursor without a file was accepted")
	}
}

func TestGetAgentDiffNeverPassesABadNameOrFileToTheReader(t *testing.T) {
	f := &fakeDiff{}
	c, ctx := diffServer(t, false, f)
	for _, bad := range []map[string]any{
		{"project": "p", "agent": "A1"}, {"project": "../p", "agent": "a1"}, {"project": "p", "agent": "a1", "workspace": "Main"}, {"project": "p"}, {"agent": "a1"}, {"project": "p", "agent": strings.Repeat("a", 40)},
	} {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "get_agent_diff", Arguments: bad})
		if err == nil && !r.IsError {
			t.Errorf("%v accepted", bad)
		}
	}
	for _, file := range []string{"/etc/passwd", "../x", "a/../b", "a//b", "./a", "a\x00b", "a\nb", "a\x1b[31m", "a\u202eb", strings.Repeat("a", 5000), "sk-ant-abcdefgh12345678"} {
		r, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "get_agent_diff", Arguments: map[string]any{"project": "p", "agent": "a1", "file": file}})
		if err != nil || r.IsError {
			continue // refused as invalid input
		}
		if out := decode[AgentDiffOutput](t, r); out.State == "ok" || out.Patch != nil {
			t.Errorf("%q: %+v", file, out)
		}
	}
	if len(f.qs) != 0 {
		t.Errorf("the reader was called %+v", f.qs)
	}
}

func TestGetAgentDiffSaysWhyThereIsNoDiffInTheReadersClosedWords(t *testing.T) {
	f := &fakeDiff{}
	c, ctx := diffServer(t, false, f)
	for _, w := range []string{DiffStopped, DiffNoBase, DiffNoGit, DiffNoChange, DiffBinary, DiffUnavailable, DiffNotFound} {
		f.ans = AgentDiffAnswer{Word: w, Base: "b"}
		out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1", "file": "a.txt"})
		if out.State != w || out.Reason == "" || out.Files != nil || out.Patch != nil || !out.Untrusted {
			t.Errorf("%s: %+v", w, out)
		}
	}
	f.ans = AgentDiffAnswer{Word: "something new"}
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1"}); out.State != DiffUnavailable {
		t.Errorf("an unknown word: %+v", out)
	}
	f.ans, f.fail = AgentDiffAnswer{}, context.DeadlineExceeded
	if out := callDiff(t, c, ctx, map[string]any{"project": "p", "agent": "a1"}); out.State != DiffUnavailable || strings.Contains(out.Reason, "deadline") {
		t.Errorf("a failing reader: %+v", out)
	}
}

func TestGetAgentDiffDescriptionNamesEveryWordAndTheBounds(t *testing.T) {
	for w := range agentDiffSentences {
		if !strings.Contains(getAgentDiffDescription, w) {
			t.Errorf("the description lacks %s", w)
		}
	}
	for _, want := range []string{"16 KiB", "untrusted", "never started", "left_out", "REDACTED"} {
		if !strings.Contains(getAgentDiffDescription, want) {
			t.Errorf("the description lacks %q", want)
		}
	}
}

// FIX-2814 P2-2 (A's #2827): a page with no newline and no character start (invalid UTF-8) walked back to its own offset and answered 0 bytes with the same cursor, for ever. Every page now advances,
// the cursor the tool gives is one it accepts, and the pages join to the whole.
func TestAPatchPageAlwaysAdvancesWhateverTheBytesAre(t *testing.T) {
	for name, text := range map[string]string{
		"only continuation bytes": strings.Repeat("\x80", 40000),
		"only lead bytes":         strings.Repeat("\xe2", 40000),
		"no newline, valid runes": strings.Repeat("é€😀", 9000),
		"junk then lines":         strings.Repeat("\x80", 20000) + "\n+a line\n",
		"a rune across the cut":   strings.Repeat("x", AgentDiffPageMax-1) + "€" + strings.Repeat("y", 100),
	} {
		t.Run(name, func(t *testing.T) {
			var got strings.Builder
			offset, pages := 0, 0
			for {
				o := diffPatchPage(AgentDiffOutput{}, "f", AgentDiffAnswer{Patch: text}, offset, "")
				if o.Patch == nil {
					t.Fatalf("page %d at %d: refused: %+v", pages, offset, o)
				}
				if o.Patch.Bytes == 0 && o.Patch.NextCursor != "" {
					t.Fatalf("page %d at %d: no bytes and a cursor to go on", pages, offset)
				}
				got.WriteString(o.Patch.Text)
				pages++
				if o.Patch.NextCursor == "" {
					break
				}
				n, err := strconv.Atoi(strings.TrimPrefix(strings.SplitN(o.Patch.NextCursor, ".", 2)[0], "o"))
				if err != nil || n <= offset {
					t.Fatalf("page %d: cursor %q does not advance from %d", pages, o.Patch.NextCursor, offset)
				}
				offset = n
				if pages > len(text)/(AgentDiffPageMax-4)+3 {
					t.Fatalf("%d pages for %d bytes: not bounded", pages, len(text))
				}
			}
			if got.String() != claudecode.Redact(text) {
				t.Errorf("the pages do not join to the whole (%d of %d bytes)", got.Len(), len(text))
			}
		})
	}
}

// FIX-2814 P3-2: a file whose "committed" the Bridge could not tell (git's status answer was cut) says so, and never says committed: true
func TestAFileWhoseCommittedIsUnknownSaysSoAndNeverCommittedTrue(t *testing.T) {
	f := &fakeDiff{ans: AgentDiffAnswer{Base: strings.Repeat("a", 40), Files: []AgentDiffFileInfo{
		{Path: "a.txt", Added: 1, LinesKnown: true, Committed: true},
		{Path: "b.txt", Added: 1, LinesKnown: true, CommittedUnknown: true},
	}}}
	c, ctx := diffServer(t, false, f)
	out := callDiff(t, c, ctx, map[string]any{"project": "shyntr", "agent": "a1"})
	if len(out.Files) != 2 || !out.Files[0].Committed || out.Files[0].CommittedUnknown || out.Files[1].Committed || !out.Files[1].CommittedUnknown {
		t.Errorf("files %+v", out.Files)
	}
}
