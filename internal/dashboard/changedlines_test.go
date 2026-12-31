package dashboard

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// CHANGED-LINES-1 (task #2551): one file's changed lines on the Changes tab, on a click only, at the waiting request's commit, cleaned, redacted, capped and escaped.

type linesPages struct {
	fakeProjectPages
	mu  sync.Mutex
	qs  []ChangedLinesQuery
	ans ChangedLinesAnswer
}

func (l *linesPages) ChangedLines(_ context.Context, q ChangedLinesQuery) ChangedLinesAnswer {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.qs = append(l.qs, q)
	return l.ans
}

func (l *linesPages) calls() []ChangedLinesQuery {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ChangedLinesQuery(nil), l.qs...)
}

const linesHead = "0123456789abcdef0123456789abcdef01234567"

// the agent's own key, a key that runs across lines, an e-mail address, markup, terminal escapes, direction and zero-width characters, a line far longer than a screen
var hostileDiff = "@@ -1,4 +1,12 @@\n context line\n-<script>alert(1)</script>\n+</pre><img src=x onerror=alert(1)>\n+token := \"ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123\"\n" +
	"+\x1b[31mred\x1b[0m ‮gnp.exe‬ zero​width\n+-----BEGIN RSA PRIVATE KEY-----\n+MIIEowIBAAKCAQEAsecretsecretsecret\n+-----END RSA PRIVATE KEY-----\n+mail elif@example.com\n" +
	"+" + strings.Repeat("w", 3000) + "\n+safe line\n"

func linesGet(t *testing.T, lp *linesPages, target string) (int, string, string) {
	t.Helper()
	o := Options{Projects: lp, Now: func() time.Time { return v2Now }}
	w := httptest.NewRecorder()
	NewHandlerOptions(fit2Source(fit2Model()), nil, o).ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	return w.Code, w.Body.String(), w.Header().Get("Cache-Control")
}

func linesRig(asks ...ProjectMergeAsk) *linesPages {
	return &linesPages{fakeProjectPages: fakeProjectPages{m: fit3Model(asks...)}, ans: ChangedLinesAnswer{Head: linesHead, Status: "modified", Additions: 9, Deletions: 1, Patch: hostileDiff}}
}

func TestLinesEachFileOpensOnlyWhereARequestWaitsAndTheTabReadsNoLine(t *testing.T) {
	lp := linesRig(fit3Ask("pending"))
	code, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi?tab=changes")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	for i, p := range []string{"internal/refusal.go", "internal/refusal_test.go", "x.go"} {
		if want := `<a class="hrow-text" href="/projects/login-keycloak/main/kindi/changes/` + string(rune('0'+i)) + `">` + p + `</a>`; !strings.Contains(body, want) {
			t.Errorf("the tab lacks %q", want)
		}
	}
	if n := len(lp.calls()); n != 0 || strings.Contains(body, `<pre class="diff"`) {
		t.Errorf("the tab read lines (%d reads): the lines are read on a click only", n)
	}
	// no waiting request, a request decided, or a source without the reader: no file opens
	for name, l := range map[string]*linesPages{"no request": linesRig(), "declined": linesRig(fit3Ask("declined"))} {
		if _, b, _ := linesGet(t, l, "/projects/login-keycloak/main/kindi?tab=changes"); strings.Contains(b, "/changes/0") {
			t.Errorf("%s: a file opens", name)
		}
	}
	o := Options{Projects: fakeProjectPages{m: fit3Model(fit3Ask("pending"))}, Now: func() time.Time { return v2Now }}
	w := httptest.NewRecorder()
	NewHandlerOptions(fit2Source(fit2Model()), nil, o).ServeHTTP(w, httptest.NewRequest("GET", "/projects/login-keycloak/main/kindi?tab=changes", nil))
	if strings.Contains(w.Body.String(), "/changes/0") {
		t.Error("a source without the reader offers a file to open")
	}
}

func TestLinesAHostileDiffIsCleanedRedactedCutAndEscaped(t *testing.T) {
	lp := linesRig(fit3Ask("pending"))
	code, body, cache := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0?path=/etc/passwd&request=ffff")
	if code != 200 || cache != "no-store" {
		t.Fatalf("%d %q", code, cache)
	}
	qs := lp.calls()
	if len(qs) != 1 || qs[0] != (ChangedLinesQuery{Project: "login-keycloak", WorkspaceID: fit2WS, Agent: "kindi", Request: askID, Path: "internal/refusal.go"}) {
		t.Fatalf("the read: %+v (the path is the list's, never the request's)", qs)
	}
	for _, want := range []string{
		"as pushed, the commit Merge brings", // said in What Cirak checks; the page says nothing when the lines are what Merge brings
		`<pre class="diff" tabindex="0" aria-label="Changed lines of internal/refusal.go">`,
		`<span class="ln del"><span class="mk">−</span><span class="tx">&lt;script&gt;alert(1)&lt;/script&gt;</span></span>`,
		`<span class="ln add"><span class="mk">&#43;</span><span class="tx">&lt;/pre&gt;&lt;img src=x onerror=alert(1)&gt;</span></span>`,
		`<span class="ln add"><span class="mk">&#43;</span><span class="tx">token := &#34;[redacted]&#34;</span></span>`,
		`<span class="ln add"><span class="mk">&#43;</span><span class="tx">[redacted]</span></span><span class="ln add"><span class="mk">&#43;</span><span class="tx">[redacted]</span></span><span class="ln add"><span class="mk">&#43;</span><span class="tx">[redacted]</span></span>`, // the key across three lines: each line says so
		`<span class="ln add"><span class="mk">&#43;</span><span class="tx">mail [redacted]</span></span>`,
		`<span class="ln add"><span class="mk">&#43;</span><span class="tx">safe line</span></span>`,
		`<span class="ln gap"><span class="visually-hidden">Changes from line 1</span></span>`,
		"5 lines hold a value that looks like a secret; it is hidden and shows as [redacted]. Open the file in VS Code to see it.",
		"1 line is longer than 1,000 characters and cut.",
		`<li class="hrow hrow-open" aria-current="true"><section class="lines" aria-labelledby="lines-h"><h2 id="lines-h">internal/refusal.go</h2>`,
		`data-merge="merge"`, // the request's Merge stands beside the lines it brings
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the open file lacks %q", want)
		}
	}
	for _, bad := range []string{"<script>alert", "<img src", "ghp_ABCDEF", "secretsecret", "elif@example.com", "\x1b", "‮", "‬", "​", strings.Repeat("w", 1001)} {
		if strings.Contains(body, bad) {
			t.Errorf("the page shows %q", bad)
		}
	}
	if !strings.Contains(body, strings.Repeat("w", 999)+"…") {
		t.Error("the long line is not cut at 1,000 characters with a mark")
	}
	if !utf8.ValidString(body) {
		t.Error("the page is not valid UTF-8")
	}
}

func TestLinesAFileWithNoLinesSaysWhyInOneSentence(t *testing.T) {
	for word, want := range map[string]string{
		"lines_moved": "The branch moved after the request was made", "lines_not_in_pull": "The pull request does not change this file at the request&#39;s commit.",
		"lines_no_patch": "GitHub gives no lines for this file: a binary file, or a change too large for GitHub to show. Open it on GitHub.",
		"lines_binary":   "A binary file changed; no byte of it is shown.", "lines_too_many_files": "more files than Cirak reads in one page",
		"lines_credential": "did not accept the publishing token", "lines_unavailable": "GitHub could not be read just now.", "lines_some_new_word": "GitHub could not be read just now.",
		"lines_no_request": "No request to merge waits for this agent",
	} {
		lp := linesRig(fit3Ask("pending"))
		lp.ans = ChangedLinesAnswer{Word: word, Patch: hostileDiff}
		_, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/1")
		if !strings.Contains(body, want) || strings.Contains(body, `<pre class="diff"`) || strings.Contains(body, "onerror") {
			t.Errorf("%s: the sentence %q, or lines shown", word, want)
		}
	}
	// a file opened where no request waits says so, and nothing is read
	lp := linesRig()
	if _, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0"); !strings.Contains(body, "No request to merge waits for this agent") || len(lp.calls()) != 0 {
		t.Error("no request: no sentence, or a read")
	}
	// a cut patch says how much is not shown
	lp = linesRig(fit3Ask("pending"))
	lp.ans = ChangedLinesAnswer{Head: linesHead, Patch: "@@ -1 +1 @@\n+a\n", Cut: true, Size: 14 + 41*1024}
	if _, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0"); !strings.Contains(body, "The rest of this file&#39;s changes, 41 KiB, is not shown.") {
		t.Error("the cut is not said")
	}
}

func TestLinesAFileOutsideTheRepositoryIsInNoPullRequest(t *testing.T) {
	m := fit2Model()
	m.Changes = []FileChange{{Path: "/home/agent/.bashrc", Edits: 1, Added: 1}}
	lp := linesRig(fit3Ask("pending"))
	o := Options{Projects: lp, Now: func() time.Time { return v2Now }}
	w := httptest.NewRecorder()
	NewHandlerOptions(fit2Source(m), nil, o).ServeHTTP(w, httptest.NewRequest("GET", "/projects/login-keycloak/main/kindi/changes/0", nil))
	if !strings.Contains(w.Body.String(), "The pull request does not change this file") || len(lp.calls()) != 0 {
		t.Errorf("a file outside the repository: %d reads", len(lp.calls()))
	}
}

func TestLinesTheRouteTakesOnlyAPlaceInTheList(t *testing.T) {
	lp := linesRig(fit3Ask("pending"))
	for _, p := range []string{"3", "49", "50", "00", "01", "-1", "+1", "x", "1x", "", "0/1"} {
		if code, _, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/"+p); code != 404 {
			t.Errorf("/changes/%s = %d", p, code)
		}
	}
	for _, p := range []string{"/projects/login-keycloak/main/kindi/lines/0", "/projects/login-keycloak/main/kindi/changes", "/projects/login-keycloak/main/nobody/changes/0"} {
		if code, _, _ := linesGet(t, lp, p); code != 404 {
			t.Errorf("%s = %d", p, code)
		}
	}
	if n := len(lp.calls()); n != 0 {
		t.Errorf("%d reads for routes that name no file", n)
	}
	for in, want := range map[string]int{"0": 0, "9": 9, "10": 10, "49": 49} {
		if n, ok := changedLinesIndex(in); !ok || n != want {
			t.Errorf("%s: %d %v", in, n, ok)
		}
	}
}

func TestLinesRedactionMarksEveryLineAValueCovers(t *testing.T) {
	d := fit2Dash(t)
	s, n := d.redactPatch("@@\n+a\n+-----BEGIN PRIVATE KEY-----\n+abc\n-def\n ghi\n+-----END PRIVATE KEY-----\n+z")
	if want := "@@\n+a\n+[redacted]\n+[redacted]\n-[redacted]\n [redacted]\n+[redacted]\n+z"; s != want || n != 5 {
		t.Errorf("%q %d", s, n)
	}
	if s, n := d.redactPatch("+nothing here\n"); n != 0 || s != "+nothing here\n" {
		t.Errorf("%q %d", s, n)
	}
}

func TestLinesTheFileIsReadByItsWholePathNotByWhatThePageShows(t *testing.T) {
	long := "internal/" + strings.Repeat("deep/", 30) + "elif@example.com.go"
	m := fit2Model()
	m.Changes = []FileChange{{Path: "/work/kindi/" + long, Edits: 1, Added: 1}}
	lp := linesRig(fit3Ask("pending"))
	o := Options{Projects: lp, Now: func() time.Time { return v2Now }}
	w := httptest.NewRecorder()
	NewHandlerOptions(fit2Source(m), nil, o).ServeHTTP(w, httptest.NewRequest("GET", "/projects/login-keycloak/main/kindi/changes/0", nil))
	if qs := lp.calls(); len(qs) != 1 || qs[0].Path != long {
		t.Fatalf("the read's path: %+v", qs)
	}
	if strings.Contains(w.Body.String(), "elif@example.com") { // the page shows the path cleaned, redacted and cut, as the tab does
		t.Error("the page shows the path's e-mail address")
	}
}

// CHANGED-LINES-2 (task #2573): where no request to merge waits, a file opens in the agent's own copy (way A), with the same cleaning, caps and sentences.
type ownPages struct {
	fakeProjectPages
	mu  sync.Mutex
	qs  []AgentLinesQuery
	ans ChangedLinesAnswer
}

func (o *ownPages) AgentLines(_ context.Context, q AgentLinesQuery) ChangedLinesAnswer {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.qs = append(o.qs, q)
	return o.ans
}

func (o *ownPages) calls() []AgentLinesQuery {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]AgentLinesQuery(nil), o.qs...)
}

type bothPages struct {
	*linesPages
	own *ownPages
}

func (b bothPages) AgentLines(ctx context.Context, q AgentLinesQuery) ChangedLinesAnswer {
	return b.own.AgentLines(ctx, q)
}

func ownGet(t *testing.T, src ProjectPagesSource, target string) (int, string) {
	t.Helper()
	o := Options{Projects: src, Now: func() time.Time { return v2Now }}
	w := httptest.NewRecorder()
	NewHandlerOptions(fit2Source(fit2Model()), nil, o).ServeHTTP(w, httptest.NewRequest("GET", target, nil))
	return w.Code, w.Body.String()
}

func TestOwnCopyFilesOpenWhereNoRequestWaitsAndShowTheCopysLines(t *testing.T) {
	op := &ownPages{fakeProjectPages: fakeProjectPages{m: fit3Model()}, ans: ChangedLinesAnswer{Head: linesHead, Patch: hostileDiff}}
	_, tab := ownGet(t, op, "/projects/login-keycloak/main/kindi?tab=changes")
	if !strings.Contains(tab, `href="/projects/login-keycloak/main/kindi/changes/0"`) || len(op.calls()) != 0 {
		t.Fatalf("the tab: no link, or a read (%d)", len(op.calls()))
	}
	code, body := ownGet(t, op, "/projects/login-keycloak/main/kindi/changes/0?path=/etc/passwd")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	qs := op.calls()
	if len(qs) != 1 || qs[0] != (AgentLinesQuery{Project: "login-keycloak", WorkspaceID: fit2WS, Agent: "kindi", Directory: "/work/kindi", Path: "internal/refusal.go"}) {
		t.Fatalf("the read: %+v", qs)
	}
	for _, want := range []string{
		"In the agent&#39;s own copy as it is now, not published; against commit <code>0123456</code>, where its work began", // LANG-2b: the catalogue text, its apostrophe escaped by html/template
		`<span class="ln del"><span class="mk">−</span><span class="tx">&lt;script&gt;alert(1)&lt;/script&gt;</span></span>`, `<span class="ln add"><span class="mk">&#43;</span><span class="tx">token := &#34;[redacted]&#34;</span></span>`,
		"5 lines hold a value that looks like a secret", "1 line is longer than 1,000 characters and cut.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the copy's lines lack %q", want)
		}
	}
	for _, bad := range []string{"<script>alert", "ghp_ABCDEF", "secretsecret", "\x1b", "‮", "As pushed", "data-merge="} {
		if strings.Contains(body, bad) {
			t.Errorf("the page shows %q", bad)
		}
	}
}

func TestOwnCopySaysWhyThereAreNoLines(t *testing.T) {
	for word, want := range map[string]string{
		"lines_stopped": "The workspace is stopped. Start it to see the lines; opening a file never starts it.", "lines_no_base": "cannot find the commit this agent&#39;s work began from",
		"lines_no_change": "This file has no change against the commit the agent&#39;s work began from.", "lines_no_git": "has no git",
		"lines_binary": "A binary file changed; no byte of it is shown.", "lines_unavailable": "The agent&#39;s copy could not be read just now.",
		"lines_credential": "The agent&#39;s copy could not be read just now.", "lines_new_word": "The agent&#39;s copy could not be read just now.",
	} {
		op := &ownPages{fakeProjectPages: fakeProjectPages{m: fit3Model()}, ans: ChangedLinesAnswer{Word: word, Patch: hostileDiff}}
		_, body := ownGet(t, op, "/projects/login-keycloak/main/kindi/changes/1")
		if !strings.Contains(body, want) || strings.Contains(body, `<pre class="diff"`) || strings.Contains(body, "GitHub") {
			t.Errorf("%s: no %q, or lines, or a GitHub sentence", word, want)
		}
	}
	op := &ownPages{fakeProjectPages: fakeProjectPages{m: fit3Model()}, ans: ChangedLinesAnswer{Head: linesHead, Patch: "@@ -1 +1 @@\n+a\n", Cut: true}}
	if _, body := ownGet(t, op, "/projects/login-keycloak/main/kindi/changes/0"); !strings.Contains(body, "The rest of this file&#39;s changes is not shown.") {
		t.Error("a cut of unknown size is not said")
	}
}

func TestOwnCopyIsNotReadWhereARequestWaitsNorForAFileOutsideTheRepository(t *testing.T) {
	lp := linesRig(fit3Ask("pending"))
	both := bothPages{linesPages: lp, own: &ownPages{fakeProjectPages: lp.fakeProjectPages}}
	if _, body := ownGet(t, both, "/projects/login-keycloak/main/kindi/changes/0"); len(lp.calls()) != 1 || len(both.own.calls()) != 0 || !strings.Contains(body, "as pushed, the commit Merge brings") {
		t.Errorf("a waiting request: GitHub %d, copy %d", len(lp.calls()), len(both.own.calls()))
	}
	m := fit2Model()
	m.Changes = []FileChange{{Path: "/home/agent/.bashrc", Edits: 1, Added: 1}}
	op := &ownPages{fakeProjectPages: fakeProjectPages{m: fit3Model()}}
	o := Options{Projects: op, Now: func() time.Time { return v2Now }}
	w := httptest.NewRecorder()
	NewHandlerOptions(fit2Source(m), nil, o).ServeHTTP(w, httptest.NewRequest("GET", "/projects/login-keycloak/main/kindi/changes/0", nil))
	if len(op.calls()) != 0 || !strings.Contains(w.Body.String(), "This file has no change") {
		t.Errorf("a file outside the repository: %d reads", len(op.calls()))
	}
}

// WRITTEN-88 (R-FIT10-D DQ): a file the session only wrote whole shows "+88" alone: whether it replaced lines is not known, so no "−0" is claimed. An edit knows what it took out.
func TestAFileOnlyWrittenWholeShowsItsAddedLinesAndNoRemovedCount(t *testing.T) {
	for _, c := range []struct {
		name string
		in   FileChange
		want string
	}{
		{"written whole", FileChange{Writes: 1, Added: 88}, "+88"},
		{"written twice", FileChange{Writes: 2, Added: 90}, "+90"},
		{"edited", FileChange{Edits: 1, Added: 24, Removed: 6}, "+24 −6"},
		{"edited, nothing taken out", FileChange{Edits: 1, Added: 3}, "+3 −0"},
		{"written, then edited", FileChange{Writes: 1, Edits: 1, Added: 10, Removed: 2}, "+10 −2"},
		{"nothing counted", FileChange{Edits: 1, Unreadable: 1}, ""},
		{"a write that could not be read", FileChange{Writes: 1, Unreadable: 1}, ""},
	} {
		if got := changeValue(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// R-FIT10-D P3-3: the sentence "the lines are as pushed, the commit Merge brings" is said only when lines are shown; an answer that has none (a binary file) says nothing of lines.
func TestTheFoldDoesNotSayTheLinesAreMergesWhenTheAnswerHasNone(t *testing.T) {
	lp := linesRig(fit3Ask("pending"))
	lp.ans = ChangedLinesAnswer{Head: linesHead, Word: "lines_binary"}
	_, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0")
	if strings.Contains(body, "as pushed, the commit Merge brings") {
		t.Error("the fold says the lines are Merge's, and there are none")
	}
	if !strings.Contains(body, "A binary file changed; no byte of it is shown.") {
		t.Error("the binary sentence is gone")
	}
	lp.ans = ChangedLinesAnswer{Head: linesHead, Patch: "@@ -1 +1 @@\n+a\n"}
	if _, body, _ = linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0"); !strings.Contains(body, "as pushed, the commit Merge brings") {
		t.Error("with lines the fold does not say it")
	}
}

// R-FIT10-D P3-2: a value hidden only in a hunk header stands in a gap nobody sees, so the note does not point at a marker on the page; one that hides a shown line still does.
func TestTheSecretNoteNamesTheMarkerOnlyWhenTheMarkerIsOnThePage(t *testing.T) {
	const secret = "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123"
	lp := linesRig(fit3Ask("pending"))
	lp.ans = ChangedLinesAnswer{Head: linesHead, Patch: "@@ -1 +1 @@ func " + secret + "\n+safe\n"}
	_, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0")
	if !strings.Contains(body, "1 line holds a value that looks like a secret; it is hidden. Open the file in VS Code to see it.") || strings.Contains(body, "shows as [redacted]") || strings.Contains(body, "ghp_") {
		t.Errorf("a header-only secret: %q", body)
	}
	lp.ans = ChangedLinesAnswer{Head: linesHead, Patch: "@@ -1 +1 @@ func " + secret + "\n+token := \"" + secret + "\"\n"}
	if _, body, _ = linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/0"); !strings.Contains(body, "2 lines hold a value that looks like a secret; it is hidden and shows as [redacted].") {
		t.Errorf("a shown line: %q", body)
	}
}

// R-FIT10-D P3-4: the file at place 1 of the list is the one that opens, in its own row, and it is read by its own path; the others stay links.
func TestTheSecondFileOfTheListOpensInItsOwnRowAndIsReadByItsPath(t *testing.T) {
	lp := linesRig(fit3Ask("pending"))
	lp.ans = ChangedLinesAnswer{Head: linesHead, Patch: "@@ -0,0 +1 @@\n+second\n"}
	code, body, _ := linesGet(t, lp, "/projects/login-keycloak/main/kindi/changes/1")
	if code != 200 {
		t.Fatalf("%d", code)
	}
	qs := lp.calls()
	if len(qs) != 1 || qs[0].Path != "internal/refusal_test.go" {
		t.Fatalf("the read: %+v", qs)
	}
	i := strings.Index(body, `<h2 id="lines-h">internal/refusal_test.go</h2>`)
	j := strings.Index(body, `hrow-open`)
	if i < 0 || j < 0 || j > i || strings.Count(body, `hrow-open`) != 1 {
		t.Errorf("the open row: %d %d", i, j)
	}
	if strings.Contains(body, `<h2 id="lines-h">internal/refusal.go</h2>`) {
		t.Error("file 0 is open too")
	}
	// the row of file 0 comes first and is a link, the open row is the second one: the section stands at the place of its file, not at the first row
	if a, b := strings.Index(body, `">internal/refusal.go</a>`), strings.Index(body, `hrow-open`); a < 0 || b < 0 || a > b {
		t.Errorf("the open row is not after the row of file 0: %d %d", a, b)
	}
}
