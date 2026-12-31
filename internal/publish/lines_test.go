package publish

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// CHANGED-LINES-1 (task #2551): the lines of one file of a request that waits, read from GitHub at the request's commit.

// hostilePatch is a diff an agent can write: markup, control and direction characters, a line far longer than any screen, a NUL-free body.
const hostilePatch = "@@ -1,3 +1,4 @@\n context\n-<script>alert(1)</script>\n+</pre><img src=x onerror=alert(1)>\n+\x1b[31mred\x1b[0m ‮gnp.exe‬ ​\n+" +
	"x\n"

type lrig struct {
	*mrig
	l  *LinesReader
	id string
}

func newLRig(t *testing.T) *lrig {
	t.Helper()
	r := newMRig(t)
	r.req.Level = "ask"
	a := r.ask()
	if a.Word != "" || a.ID == "" {
		t.Fatalf("the request: %+v", a)
	}
	l := NewLinesReader(r.dir, func(context.Context, string, projects.Remote) ([]byte, *Error) { return []byte(ghToken), nil }, r.f.client(r.m.gh.timeout))
	l.Now = r.m.Now
	r.f.mu.Lock()
	r.f.calls = nil
	r.f.mu.Unlock()
	return &lrig{mrig: r, l: l, id: a.ID}
}

func (r *lrig) files(files ...map[string]any) {
	r.f.over["GET /repos/org/repo/pulls/7/files"] = mresp{body: files}
}

func (r *lrig) query(path string) LinesQuery {
	return LinesQuery{Project: mProject, WorkspaceID: string(mWS), Agent: "a1", Request: r.id, Path: path, Remote: projects.Remote{Org: "org", Repo: "repo"}}
}

func (r *lrig) lines(path string) LinesResult { return r.l.Lines(context.Background(), r.query(path)) }

func TestTheLinesOfAFileAreGitHubsPatchAtTheRequestsCommit(t *testing.T) {
	r := newLRig(t)
	r.files(map[string]any{"filename": "README.md", "status": "modified", "patch": "@@ -1 +1 @@\n-a\n+b\n"},
		map[string]any{"filename": "internal/x.go", "status": "modified", "additions": 3, "deletions": 1, "patch": hostilePatch})
	got := r.lines("internal/x.go")
	if got.Word != "" || got.Patch != hostilePatch || got.Head != mHead || got.Status != "modified" || got.Additions != 3 || got.Deletions != 1 || got.Cut {
		t.Fatalf("%+v", got)
	}
	r.f.mu.Lock()
	calls := append([]string(nil), r.f.calls...)
	r.f.mu.Unlock()
	want := []string{"GET /repos/org/repo/pulls/7?", "GET /repos/org/repo/pulls/7/files?per_page=100", "GET /repos/org/repo/pulls/7?"}
	if strings.Join(calls, " | ") != strings.Join(want, " | ") {
		t.Errorf("the calls: %q", calls) // the head before and after the list, nothing else, and the path in no URL
	}
	r.noPut(t)
}

func TestNoRequestNoLinesAndNoCall(t *testing.T) {
	r := newLRig(t)
	for name, q := range map[string]LinesQuery{
		"another agent":     func() LinesQuery { q := r.query("internal/x.go"); q.Agent = "a2"; return q }(),
		"another workspace": func() LinesQuery { q := r.query("internal/x.go"); q.WorkspaceID = "ws-ffffffffffff"; return q }(),
		"another repo":      func() LinesQuery { q := r.query("internal/x.go"); q.Remote.Repo = "other"; return q }(),
		"another id":        func() LinesQuery { q := r.query("internal/x.go"); q.Request = strings.Repeat("f", 32); return q }(),
		"an id not of its shape": func() LinesQuery {
			q := r.query("internal/x.go")
			q.Request = "../../x"
			return q
		}(),
		"a path with a line break": r.query("internal/x.go\nREADME.md"),
		"a path with a NUL":        r.query("internal/x.go\x00"),
		"an absolute path":         r.query("/etc/passwd"),
		"no path":                  r.query(""),
		"a path too long":          r.query(strings.Repeat("a", linesPathMax+1)),
	} {
		if got := r.l.Lines(context.Background(), q); got.Word != LinesNoRequest || got.Patch != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if n := r.f.count("GET "); n != 0 {
		t.Errorf("GitHub was called %d times for no request", n)
	}
	// a request that was decided waits no more
	r.f.mu.Lock()
	r.f.calls = nil
	r.f.mu.Unlock()
	if d := r.decide(r.id, "decline"); d.Word != "" {
		t.Fatalf("decline: %+v", d)
	}
	if got := r.lines("internal/x.go"); got.Word != LinesNoRequest {
		t.Errorf("a declined request: %+v", got)
	}
}

func TestABranchThatMovedShowsNoLines(t *testing.T) {
	r := newLRig(t)
	r.f.over["GET /repos/org/repo/pulls/7"] = mresp{body: r.f.pullJSON(mOther, nil)}
	if got := r.lines("internal/x.go"); got.Word != LinesMoved || got.Patch != "" {
		t.Errorf("moved before: %+v", got)
	}
	if n := r.f.count("GET /repos/org/repo/pulls/7/files"); n != 0 {
		t.Errorf("the files were read of a head that is not the request's")
	}
	// moved while the list was read: the second look at the head catches it
	r2 := newLRig(t)
	r2.files(map[string]any{"filename": "internal/x.go", "status": "modified", "patch": hostilePatch})
	r2.f.onGet = func(string) { r2.f.over["GET /repos/org/repo/pulls/7"] = mresp{body: r2.f.pullJSON(mOther, nil)} }
	if got := r2.lines("internal/x.go"); got.Word != LinesMoved || got.Patch != "" {
		t.Errorf("moved during: %+v", got)
	}
	// merged or closed is not a commit Merge would bring
	r3 := newLRig(t)
	r3.f.over["GET /repos/org/repo/pulls/7"] = mresp{body: r3.f.pullJSON(mHead, map[string]any{"state": "closed"})}
	if got := r3.lines("internal/x.go"); got.Word != LinesMoved {
		t.Errorf("closed: %+v", got)
	}
}

func TestAFileGitHubGivesNoLinesForSaysSo(t *testing.T) {
	r := newLRig(t)
	r.files(map[string]any{"filename": "logo.png", "status": "added"}, map[string]any{"filename": "blob.bin", "status": "modified", "patch": "@@ -1 +1 @@\n-a\x00\n+b\n"},
		map[string]any{"filename": "empty", "status": "modified", "patch": ""}, map[string]any{"filename": "line\nbreak.go", "status": "added", "patch": "@@ +1 @@\n+x\n"})
	for path, want := range map[string]string{"logo": LinesNotInPull, "logo.PNG": LinesNotInPull, "logo.png": LinesNoPatch, "blob.bin": LinesBinary, "empty": LinesNoPatch, "missing.go": LinesNotInPull} {
		if got := r.lines(path); got.Word != want || got.Patch != "" {
			t.Errorf("%s: %+v", path, got)
		}
	}
	// a file name with a line break in GitHub's list is never matched: the console's path cannot hold one
	if got := r.lines("line\nbreak.go"); got.Word != LinesNoRequest {
		t.Errorf("a name with a line break: %+v", got)
	}
}

func TestALongPatchIsCutAtALineWithinTheBound(t *testing.T) {
	r := newLRig(t)
	line := "+" + strings.Repeat("é", 300) + "\n"
	big := "@@ -1 +1,2000 @@\n" + strings.Repeat(line, 2000)
	one := "@@ +1 @@\n+" + strings.Repeat("ş", LinesPatchMax)
	r.files(map[string]any{"filename": "big.go", "status": "modified", "patch": big}, map[string]any{"filename": "one.go", "status": "modified", "patch": one})
	got := r.lines("big.go")
	if got.Word != "" || !got.Cut || got.Size != len(big) || len(got.Patch) > LinesPatchMax || !strings.HasSuffix(got.Patch, "\n") || !strings.HasPrefix(big, got.Patch) {
		t.Fatalf("cut: word %q cut %v size %d len %d", got.Word, got.Cut, got.Size, len(got.Patch))
	}
	got = r.lines("one.go")
	if !got.Cut || len(got.Patch) > LinesPatchMax || !strings.HasPrefix(one, got.Patch) || strings.ContainsRune(got.Patch, '�') {
		t.Errorf("one long line: cut %v len %d", got.Cut, len(got.Patch))
	}
	if p, cut, _ := cutPatch("abc\n", 4); cut || p != "abc\n" {
		t.Errorf("a patch of exactly the bound is not cut: %q %v", p, cut)
	}
}

func TestMoreFilesThanOnePageAndAFailedReadAreWords(t *testing.T) {
	r := newLRig(t)
	r.f.over["GET /repos/org/repo/pulls/7/files"] = mresp{body: []map[string]any{{"filename": "internal/x.go", "patch": "@@\n+x\n"}}, header: map[string]string{"Link": `<https://api.github.com/x?page=2>; rel="next"`}}
	if got := r.lines("internal/x.go"); got.Word != LinesTooMany || got.Patch != "" {
		t.Errorf("next page: %+v", got)
	}
	r.f.over["GET /repos/org/repo/pulls/7/files"] = mresp{status: 500, body: map[string]any{}}
	if got := r.lines("internal/x.go"); got.Word != LinesUnavailable {
		t.Errorf("500: %+v", got)
	}
	r.f.over["GET /repos/org/repo/pulls/7/files"] = mresp{raw: "not json"}
	if got := r.lines("internal/x.go"); got.Word != LinesUnavailable {
		t.Errorf("bad json: %+v", got)
	}
	r.f.over["GET /repos/org/repo/pulls/7"] = mresp{status: 401, body: map[string]any{}}
	if got := r.lines("internal/x.go"); got.Word != LinesCredential {
		t.Errorf("401: %+v", got)
	}
	r.l.token = func(context.Context, string, projects.Remote) ([]byte, *Error) { return nil, fail(WordUnreachable) }
	if got := r.lines("internal/x.go"); got.Word != LinesCredential {
		t.Errorf("no token: %+v", got)
	}
}

func TestTheReaderLogsNothingAndIsNoChatTool(t *testing.T) {
	src, err := os.ReadFile("lines.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"log/slog"`, `"log"`, "fmt.Print", "os.WriteFile", "os.Create"} {
		if strings.Contains(string(src), bad) {
			t.Errorf("lines.go uses %s: the reader stores and logs nothing", bad)
		}
	}
	if m, _ := os.ReadFile("../mcp/tools.go"); strings.Contains(string(m), "LinesReader") {
		t.Error("a Chat tool reaches the reader")
	}
}
