package publish

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// CHANGED-LINES-1 (ADR-022 A5, task #2551, D190 way B): the changed lines of ONE file of a pull request that waits for the person's Merge, read from GitHub when the person opens the file
// on the console's Changes tab, and nowhere else. The reader is the console's, never a Chat tool: it is built by the Bridge for the project pages and no MCP tool reaches it.
//
// It reads, with the project's publish token (asked of the credential helper for this read only and wiped after it), three calls to the one host of apiBase, for the project's own
// owner/repo of the registry: the pull request (its head must be the commit the request names, the one Merge would bring), one page of its files, and the pull request again (the head
// must still be that commit, because GitHub's list of files names no commit of its own). The file is the one whose name is exactly the path the console gives; the path is never put in
// a URL and never sent to GitHub. Nothing is stored and nothing is logged: not the patch, not the path, not a line of GitHub's answer. GitHub's patch is untrusted text: the console
// cleans, redacts, caps and escapes it before a person sees it.

// The closed words of a read that shows no lines.
const (
	LinesNoRequest   = "lines_no_request"     // no request to merge waits for this agent: there is no commit Merge would bring
	LinesMoved       = "lines_moved"          // the branch moved after the request was made: its lines are not the ones Merge would bring
	LinesNotInPull   = "lines_not_in_pull"    // the pull request does not change this file at the request's commit
	LinesNoPatch     = "lines_no_patch"       // GitHub gives no lines for this file (a binary file, or a change too large for GitHub to show)
	LinesBinary      = "lines_binary"         // the patch holds a NUL byte: a binary file, no byte of it is shown
	LinesTooMany     = "lines_too_many_files" // more files than one page of GitHub's list (a request to merge never has more: rule 7 reads one page)
	LinesCredential  = "lines_credential"     // the publish token is not accepted
	LinesUnavailable = "lines_unavailable"    // GitHub could not be read just now
)

// The bounds of one read (ADR-023 section 3's numbers: 256 KiB of patch per file).
const (
	LinesPatchMax = 256 << 10
	linesPathMax  = 4096
)

// LinesQuery names the file: the request's id, its workspace and agent (all must be the waiting request's own), the project's remote now, and the file's path in the repository.
type LinesQuery struct {
	Project, WorkspaceID, Agent, Request, Path string
	Remote                                     projects.Remote
}

// LinesResult is what the console shows. Word is "" when Patch holds the file's lines.
type LinesResult struct {
	Word                 string
	Head                 string // the commit the lines are of (the request's head)
	Status               string // a closed word of GitHub's statuses, "" for one it does not know
	Additions, Deletions int
	Patch                string // GitHub's patch, untrusted, at most LinesPatchMax bytes and cut at a line's end
	Cut                  bool   // GitHub's patch was longer; Size is its whole size in bytes
	Size                 int
}

// LinesReader is the reader. Its zero value is not usable: use NewLinesReader.
type LinesReader struct {
	dir   string
	token func(context.Context, string, projects.Remote) ([]byte, *Error)
	gh    *GitHub
	Now   func() time.Time
}

// NewLinesReader builds the reader over the registry directory (where the requests to merge are kept), the publish token's reader and the publisher's own GitHub client.
func NewLinesReader(registryDir string, token func(context.Context, string, projects.Remote) ([]byte, *Error), gh *GitHub) *LinesReader {
	return &LinesReader{dir: registryDir, token: token, gh: gh, Now: time.Now}
}

var linesStatus = map[string]bool{"added": true, "removed": true, "modified": true, "renamed": true, "copied": true, "changed": true, "unchanged": true}

// linesPathOK is a path as the session's model names a file of the repository: relative, clean of NUL and of line breaks, within its bound. Any other cannot be a name in GitHub's list.
func linesPathOK(p string) bool {
	return p != "" && len(p) <= linesPathMax && utf8.ValidString(p) && !strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "\x00\r\n")
}

// Lines reads the lines of one file. It never returns an error: every way to fail is a closed word.
func (r *LinesReader) Lines(ctx context.Context, q LinesQuery) LinesResult {
	if r == nil || r.gh == nil || r.token == nil || !linesPathOK(q.Path) || !askIDShape.MatchString(q.Request) {
		return LinesResult{Word: LinesNoRequest}
	}
	ask, ok := r.waiting(q)
	if !ok {
		return LinesResult{Word: LinesNoRequest}
	}
	tok, terr := r.token(ctx, q.Project, q.Remote)
	if terr != nil || len(tok) == 0 {
		wipe(tok)
		return LinesResult{Word: LinesCredential}
	}
	defer wipe(tok)
	pull := "/repos/" + q.Remote.Org + "/" + q.Remote.Repo + "/pulls/" + strconv.Itoa(ask.PR)
	if w := r.headIs(ctx, tok, pull, ask.Head); w != "" {
		return LinesResult{Word: w}
	}
	st, h, b, w := r.gh.call(ctx, tok, http.MethodGet, pull+"/files", url.Values{"per_page": {strconv.Itoa(ghPerPage)}}, nil, ghListMax)
	if w != "" || st != http.StatusOK {
		return LinesResult{Word: linesStatusWord(st)}
	}
	if hasNext(h) {
		return LinesResult{Word: LinesTooMany}
	}
	var files []struct {
		Filename  string  `json:"filename"`
		Status    string  `json:"status"`
		Additions int     `json:"additions"`
		Deletions int     `json:"deletions"`
		Patch     *string `json:"patch"`
	}
	if json.Unmarshal(b, &files) != nil || len(files) > ghPerPage {
		return LinesResult{Word: LinesUnavailable}
	}
	// the head again: the list is of the pull request as it is now, so it is the request's commit only if the head did not move during the read
	if w := r.headIs(ctx, tok, pull, ask.Head); w != "" {
		return LinesResult{Word: w}
	}
	for _, f := range files {
		if f.Filename != q.Path {
			continue
		}
		res := LinesResult{Head: ask.Head, Additions: clampLines(f.Additions), Deletions: clampLines(f.Deletions)}
		if linesStatus[f.Status] {
			res.Status = f.Status
		}
		switch {
		case f.Patch == nil || *f.Patch == "":
			res.Word = LinesNoPatch
		case strings.IndexByte(*f.Patch, 0) >= 0:
			res.Word = LinesBinary
		default:
			res.Patch, res.Cut, res.Size = cutPatch(*f.Patch, LinesPatchMax)
		}
		return res
	}
	return LinesResult{Word: LinesNotInPull, Head: ask.Head}
}

// waiting is the request of this id when it waits, for this workspace, agent and repository; the console's copy of it is not trusted, the record is read again.
func (r *LinesReader) waiting(q LinesQuery) (AskRecord, bool) {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	asks, err := Asks(r.dir, q.Project, now())
	if err != nil {
		return AskRecord{}, false
	}
	for _, a := range asks {
		if a.ID == q.Request && a.State == askPending && a.WorkspaceID == q.WorkspaceID && a.Agent == q.Agent && sameRepo(a.Org+"/"+a.Repo, q.Remote) && oidShape.MatchString(a.Head) && a.PR > 0 {
			return a, true
		}
	}
	return AskRecord{}, false
}

// headIs reads the pull request and says "" when it is open, not merged, and its head is head.
func (r *LinesReader) headIs(ctx context.Context, tok []byte, pull, head string) string {
	st, _, b, w := r.gh.call(ctx, tok, http.MethodGet, pull, nil, nil, ghAnswerMax)
	if w != "" || st != http.StatusOK {
		return linesStatusWord(st)
	}
	var g ghMergePull
	if json.Unmarshal(b, &g) != nil || g.Number <= 0 {
		return LinesUnavailable
	}
	if g.State != "open" || g.Merged || !strings.EqualFold(g.Head.SHA, head) {
		return LinesMoved
	}
	return ""
}

func linesStatusWord(st int) string {
	if st == http.StatusUnauthorized {
		return LinesCredential
	}
	return LinesUnavailable
}

func clampLines(n int) int {
	if n < 0 {
		return 0
	}
	if n > 1<<30 {
		return 1 << 30
	}
	return n
}

// cutPatch keeps at most max bytes of p, cut after the last whole line within them (a single line longer than max is cut at a character's edge).
func cutPatch(p string, max int) (string, bool, int) {
	if len(p) <= max {
		return p, false, 0
	}
	keep := p[:max]
	if i := strings.LastIndexByte(keep, '\n'); i > 0 {
		keep = keep[:i+1]
	} else {
		for len(keep) > 0 && !utf8.ValidString(keep) {
			keep = keep[:len(keep)-1]
		}
	}
	return keep, true, len(p)
}
