package publish

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// MRG-1 (task #2424, ADR-022 A4 sections 4, 5 and 14): the guard engine of merging from Chat. GuardMerge is the rules as one pure function over what GitHub answered; Merger gathers those answers
// and makes the one merge call. Nothing calls either: no tool, no console, no switch.

// The closed words of a merge (A4 section 9). None carries GitHub's text.
const (
	WordMergeNotOurs          = "merge_not_ours"
	WordMergeUnavailable      = "merge_unavailable"
	WordMergeHeadMismatch     = "merge_head_mismatch"
	WordMergeHeadNotPushed    = "merge_head_not_pushed"
	WordMergeChanged          = "merge_changed"
	WordMergeChecksFailed     = "merge_checks_failed"
	WordMergeChecksPending    = "merge_checks_pending"
	WordMergeChecksNone       = "merge_checks_none"
	WordMergeChecksUnreadable = "merge_checks_unreadable"
	WordMergeProtectedPath    = "merge_protected_path"
	WordMergeFilesUnreadable  = "merge_files_unreadable"
	WordMergeBlocked          = "merge_blocked"
	WordMergeRuleUnknown      = "merge_rule_unknown"
	WordMergeQueueRequired    = "merge_queue_required"
	WordMergeDraft            = "merge_draft"
	WordMergeMethodNotAllowed = "merge_method_not_allowed"
	WordMergeBaseNotDefault   = "merge_base_not_default"
	WordMergeLimit            = "merge_limit"
	WordMergeAuditFailed      = "merge_audit_failed"
	WordMergeAlreadyMerged    = "merge_already_merged"
	WordMergeClosed           = "merge_closed"
	WordMergeCredentialReject = "merge_credential_rejected"
	WordMergeCredentialScope  = "merge_credential_scope"
	WordMergeUnknown          = "merge_unknown"
	WordMergeRefused          = "merge_refused"
	WordMergeProjectOff       = "merge_project_off"
	WordMergeRequestUnknown   = "merge_request_unknown"
	WordMergeRequestExpired   = "merge_request_expired"
	WordMergeRequestDone      = "merge_request_done"
)

// WordMergeCredentialRejected is the word of a token GitHub did not accept (or none set).
const WordMergeCredentialRejected = WordMergeCredentialReject

var mergeWords = []string{WordMergeNotOurs, WordMergeUnavailable, WordMergeHeadMismatch, WordMergeHeadNotPushed, WordMergeChanged, WordMergeChecksFailed, WordMergeChecksPending, WordMergeChecksNone,
	WordMergeChecksUnreadable, WordMergeProtectedPath, WordMergeFilesUnreadable, WordMergeBlocked, WordMergeRuleUnknown, WordMergeQueueRequired, WordMergeDraft, WordMergeMethodNotAllowed,
	WordMergeBaseNotDefault, WordMergeLimit, WordMergeAuditFailed, WordMergeAlreadyMerged, WordMergeClosed, WordMergeCredentialReject, WordMergeCredentialScope, WordMergeUnknown, WordMergeRefused,
	WordMergeProjectOff, WordMergeRequestUnknown, WordMergeRequestExpired, WordMergeRequestDone}

var mergeSentences = map[string]string{
	WordMergeNotOurs:          "this pull request is not one Cirak opened for this project",
	WordMergeUnavailable:      "GitHub cannot be reached, or answered something Cirak does not read; nothing was merged",
	WordMergeHeadMismatch:     "the commit you named is not the head of the pull request; nothing was merged",
	WordMergeHeadNotPushed:    "the branch has a commit Cirak did not push: a person merges it",
	WordMergeChanged:          "the pull request changed while it was being merged: nothing was merged",
	WordMergeChecksFailed:     "a check of the pull request did not pass; nothing was merged",
	WordMergeChecksPending:    "a check of the pull request has not finished, or a required check has not reported; nothing was merged",
	WordMergeChecksNone:       "the pull request has no check at all; a person merges it",
	WordMergeChecksUnreadable: "Cirak cannot read all the checks of the pull request (a token without the right to, or more than one page); a person merges it",
	WordMergeProtectedPath:    "the pull request changes .github/ or a CODEOWNERS file: a person merges it",
	WordMergeFilesUnreadable:  "Cirak cannot read the whole list of the files the pull request changes; a person merges it",
	WordMergeBlocked:          "GitHub does not call this pull request ready to merge",
	WordMergeRuleUnknown:      "the repository has a rule Cirak does not know how to respect; a person merges it",
	WordMergeQueueRequired:    "the repository merges through a merge queue; a person merges it",
	WordMergeDraft:            "the pull request is a draft; a person marks it ready first",
	WordMergeMethodNotAllowed: "the repository does not allow the way Cirak merges",
	WordMergeBaseNotDefault:   "the pull request is not against the repository's default branch; a person merges it",
	WordMergeLimit:            "too many merge requests in the last hour, or this head was declined, or the count cannot be kept; nothing was merged",
	WordMergeAuditFailed:      "the line that records a merge could not be written; nothing was merged",
	WordMergeAlreadyMerged:    "this pull request is already merged",
	WordMergeClosed:           "this pull request is closed and not merged",
	WordMergeCredentialReject: "GitHub did not accept the publish token, or none is entered; enter a new one in the console",
	WordMergeCredentialScope:  "the publish token may not merge in this repository; a person merges it, or the token is changed",
	WordMergeUnknown:          "it is not known whether the pull request was merged: look at it on GitHub before anything else",
	WordMergeProjectOff:       "merging from Chat is not set to ask for this project; the maintainer turns it on in the console",
	WordMergeRequestUnknown:   "there is no such request to merge, or it is not for this project",
	WordMergeRequestExpired:   "the request waited more than 30 minutes and is closed; Chat asks again",
	WordMergeRequestDone:      "this request was already decided",
	WordMergeRefused:          "GitHub refused the merge for a reason Cirak does not read; a person looks at the pull request",
}

// MergeSentence is the one fixed sentence of a merge word.
func MergeSentence(word string) string { return mergeSentences[word] }

// The facts GuardMerge reads. Every flag is what the Bridge could read, never what it hoped.
type (
	RecordedPR struct {
		PR      int
		Branch  string
		Commit  string // the last tip the Bridge pushed
		Pending string
	}
	PullFacts struct {
		Number         int
		State          string
		Merged         bool
		Draft          bool
		Mergeable      *bool
		MergeableState string
		ChangedFiles   int
		Title          string // as GitHub gave it, cleaned and cut: shown as text only
		HeadRef        string
		HeadSHA        string
		HeadRepo       string // "" when GitHub names none (a deleted fork)
		BaseRef        string
		BaseRepo       string
	}
	FilesFacts struct {
		Names    []string // every filename and previous_filename
		Complete bool
	}
	RulesFacts struct {
		Types    []string
		Required []string // the contexts of the required_status_checks rules
		Readable bool
		Complete bool
	}
	RunFact struct{ Name, Status, Conclusion string }
	// ChecksFacts are the check runs of the head commit.
	ChecksFacts struct {
		Runs     []RunFact
		Readable bool
		Complete bool
	}
	StatusFact struct{ Context, State string }
	RepoFacts  struct {
		AllowSquash, AllowMerge, AllowRebase bool
		Readable                             bool
	}
	MergeFacts struct {
		Remote         projects.Remote
		Recorded       RecordedPR
		ExpectedHead   string
		DefaultBranch  string
		Method         string
		Pull           PullFacts
		Files          FilesFacts
		Rules          RulesFacts
		Checks         ChecksFacts
		Statuses       []StatusFact
		StatusReadable bool
		NoChecksOK     bool // DQ-MRG-3: a repository with no check at all may merge (never set by the engine: the answer is "no")
		Settings       RepoFacts
	}
)

var knownRules = map[string]bool{"creation": true, "update": true, "deletion": true, "non_fast_forward": true, "required_linear_history": true, "required_signatures": true,
	"pull_request": true, "required_status_checks": true}

func sameRepo(full string, rem projects.Remote) bool {
	return full != "" && strings.EqualFold(full, rem.Org+"/"+rem.Repo)
}

// GuardMerge is rules 1 to 8 of A4 section 4, in the table's order: the first that fails gives its word, "" is a yes. It reads nothing and calls nothing.
func GuardMerge(f MergeFacts) string {
	p, r := f.Pull, f.Recorded
	// 1. only a pull request the Bridge opened: the record, never a name
	if r.PR <= 0 || p.Number != r.PR || r.Branch == "" || p.HeadRef != r.Branch || !sameRepo(p.HeadRepo, f.Remote) || !sameRepo(p.BaseRepo, f.Remote) {
		return WordMergeNotOurs
	}
	if p.Merged {
		return WordMergeAlreadyMerged
	}
	if p.State != "open" {
		return WordMergeClosed
	}
	// 2. the exact head, and only what the Bridge pushed
	if !oidShape.MatchString(f.ExpectedHead) || f.ExpectedHead != p.HeadSHA {
		return WordMergeHeadMismatch
	}
	if r.Commit != p.HeadSHA {
		return WordMergeHeadNotPushed
	}
	if p.Draft {
		return WordMergeDraft
	}
	if f.DefaultBranch == "" || p.BaseRef != f.DefaultBranch {
		return WordMergeBaseNotDefault
	}
	// the method
	method := f.Method
	if method == "" {
		method = "squash"
	}
	if !f.Settings.Readable {
		return WordMergeUnavailable
	}
	allowed := false
	switch method {
	case "squash":
		allowed = f.Settings.AllowSquash
	case "merge":
		allowed = f.Settings.AllowMerge
	case "rebase":
		allowed = f.Settings.AllowRebase
	}
	if method == "merge" && contains(f.Rules.Types, "required_linear_history") {
		allowed = false
	}
	if !allowed {
		return WordMergeMethodNotAllowed
	}
	// the rules of the branch
	if !f.Rules.Readable || !f.Rules.Complete {
		return WordMergeChecksUnreadable
	}
	if contains(f.Rules.Types, "merge_queue") {
		return WordMergeQueueRequired
	}
	for _, t := range f.Rules.Types {
		if !knownRules[t] {
			return WordMergeRuleUnknown
		}
	}
	// 3. the checks: failing beats waiting, waiting beats nothing; a required check that never reports waits for ever
	if w := guardChecks(f); w != "" {
		return w
	}
	// 4. never .github/ or CODEOWNERS (the same function as the bundle's check), and only a whole list
	for _, n := range f.Files.Names {
		if protectedPath(n) {
			return WordMergeProtectedPath
		}
	}
	if !f.Files.Complete || len(f.Files.Names) < p.ChangedFiles {
		return WordMergeFilesUnreadable
	}
	// 5. GitHub's own verdict, as a second wall
	if p.Mergeable == nil || !*p.Mergeable || p.MergeableState != "clean" {
		return WordMergeBlocked
	}
	return ""
}

func guardChecks(f MergeFacts) string {
	if !f.Checks.Readable || !f.Checks.Complete || !f.StatusReadable {
		return WordMergeChecksUnreadable
	}
	req := map[string]bool{}
	for _, c := range f.Rules.Required {
		req[c] = true
	}
	failed, pending := false, false
	passed := map[string]bool{}
	for _, r := range f.Checks.Runs {
		if r.Status != "completed" {
			pending = true
			continue
		}
		switch r.Conclusion {
		case "success":
			passed[r.Name] = true
		case "neutral", "skipped":
			if req[r.Name] {
				failed = true
			}
		default:
			failed = true
		}
	}
	for _, s := range f.Statuses {
		switch s.State {
		case "success":
			passed[s.Context] = true
		case "pending":
			pending = true
		default:
			failed = true
		}
	}
	if failed {
		return WordMergeChecksFailed
	}
	if len(f.Checks.Runs) == 0 && len(f.Statuses) == 0 && len(req) == 0 {
		if f.NoChecksOK {
			return ""
		}
		return WordMergeChecksNone
	}
	for c := range req {
		if !passed[c] {
			pending = true
		}
	}
	if pending {
		return WordMergeChecksPending
	}
	return ""
}

// MergeRequest is one request to merge, after the person (level "ask") or Chat (level "allow") decided.
type MergeRequest struct {
	Principal     string
	Project       string
	WorkspaceID   string
	Name          string // the workspace's name (the record's)
	Agent         string
	Remote        projects.Remote
	Number        int
	ExpectedHead  string
	DefaultBranch string // optional: when set, it must be what GitHub says
	Method        string // "" is squash
	Level         string // "ask" or "allow"
	Decider       string // who decided, a word
}

type MergeResult struct {
	Word        string
	Merged      bool
	MergeCommit string
}

// Merger runs the guard against GitHub's answers and makes the one merge call.
type Merger struct {
	dir   string
	token func(context.Context, string, projects.Remote) ([]byte, *Error)
	gh    *GitHub
	log   *slog.Logger
	// Now, Sleep and MaxPerHour are the clock, the 3 s wait for a mergeable that is null, and rule 9's count (default 5).
	Now        func() time.Time
	Sleep      func(time.Duration)
	MaxPerHour int
	// Setting is the project's merge setting as it holds now (Switches.MergeSetting): Ask reads it itself (FIX-2498, review #2499 P3-4), so a request is never made for a project that has
	// merging off, for another repository or past the token it was set with. nil is off.
	Setting func(project, remote string) (level, method string, err error)
}

// clickShare is the part of rule 9's hourly count that Chat's asking cannot use: the person's click always has it (FIX-2498, review #2499 P2-1: a Chat that asks again and again must not be
// able to use up the count and so refuse the person's Merge).
const clickShare = 2

// MergeTokenReader is the token reader of a Merger in production: the operator's credential helper, asked for the one repository's token for this call only, exactly as the publisher asks it
// (the closed environment of its gits, bounded in time and output); the caller wipes what it returns.
func MergeTokenReader(cfg func() Config) func(context.Context, string, projects.Remote) ([]byte, *Error) {
	return func(ctx context.Context, project string, rem projects.Remote) ([]byte, *Error) {
		c := cfg().ForProject(project, rem, time.Now()) // PROJECT-KEY: the project's key, the common one or its own
		home, env, err := gitHome(c)
		if err != nil {
			return nil, fail(WordUnreachable)
		}
		defer os.RemoveAll(home)
		return readToken(ctx, c, rem, env, home)
	}
}

// NewMerger builds a Merger over a registry directory, the publish token's reader and the publisher's own GitHub client.
func NewMerger(registryDir string, token func(context.Context, string, projects.Remote) ([]byte, *Error), gh *GitHub, log *slog.Logger) *Merger {
	if log == nil {
		log = slog.Default()
	}
	return &Merger{dir: registryDir, token: token, gh: gh, log: log, Now: time.Now, Sleep: time.Sleep, MaxPerHour: 5}
}

var (
	deciderShape = regexp.MustCompile(`^[a-z_]{1,16}$`)
	auditName    = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,100}$`)
)

// Decline blocks the head of a request for an hour (a person said no).
func (m *Merger) Decline(req MergeRequest, now time.Time) error {
	lk := lockFor(m.dir, req.Project)
	lk.Lock()
	defer lk.Unlock()
	l, err := loadLedger(m.dir, req.Project)
	if err != nil {
		return err
	}
	return saveLedger(m.dir, req.Project, l.add(now, kindDeclined, req.ExpectedHead))
}

// Merge is the order of A4 section 5. It never repeats the merge call on its own.
func (m *Merger) Merge(ctx context.Context, req MergeRequest) MergeResult {
	lk := lockFor(m.dir, req.Project)
	lk.Lock()
	defer lk.Unlock()
	res, tried := m.run(ctx, req)
	m.result(ctx, req, res, tried)
	return res
}

func (m *Merger) fail(w string) (MergeResult, bool) { return MergeResult{Word: w}, false }

func (m *Merger) run(ctx context.Context, req MergeRequest) (MergeResult, bool) {
	lk, w := m.look(ctx, req, 0)
	if w != "" {
		return m.fail(w)
	}
	defer wipe(lk.tok)
	f, e, head, method, now := lk.f, lk.e, lk.head, lk.method, lk.now
	// the attempt is written BEFORE the call: a line that cannot be written stops the merge
	if m.audit(ctx, auditAttrs(req, f, "attempt", "")...) != nil {
		return m.fail(WordMergeAuditFailed)
	}
	prev := e.Merge
	if m.mark(req, e, &mergeMark{State: markPending, Head: head, At: now.UTC().Format(time.RFC3339)}) != nil {
		return m.fail(WordMergeUnavailable)
	}
	return m.send(ctx, lk.tok, req, e, prev, method, f), true
}

// looked is what every path (a merge, a request to merge) has after the rules that need no click: the record's entry, GitHub's facts, the credential (the caller wipes it).
type looked struct {
	tok    []byte
	e      entry
	f      MergeFacts
	head   string
	method string
	now    time.Time
}

// look is rule 9's count, the record, the credential and every rule of A4 section 4 up to the guard: "" is a yes and the credential is then the caller's to wipe; a word is a no and nothing is held.
// room is the part of the hourly count this call must leave free (Chat's asking leaves clickShare; a merge leaves nothing).
func (m *Merger) look(ctx context.Context, req MergeRequest, room int) (*looked, string) {
	if req.Number <= 0 || (req.Level != "ask" && req.Level != "allow") || !deciderShape.MatchString(req.Decider) {
		return nil, WordMergeRefused
	}
	method := req.Method
	if method == "" {
		method = "squash"
	}
	now := m.Now()
	// rule 9: the count, kept before anything is asked of GitHub
	l, err := loadLedger(m.dir, req.Project)
	if err != nil {
		return nil, WordMergeLimit
	}
	head := ""
	if oidShape.MatchString(req.ExpectedHead) {
		head = req.ExpectedHead
	}
	max := m.MaxPerHour
	if max <= 0 {
		max = 5
	}
	limit := max - room
	if limit < 1 {
		limit = 1
	}
	if (head != "" && l.within(now, kindDeclined, head) > 0) || l.within(now, kindCall, "") >= limit {
		return nil, WordMergeLimit
	}
	if saveLedger(m.dir, req.Project, l.add(now, kindCall, head)) != nil {
		return nil, WordMergeLimit
	}
	rec, err := loadRecord(m.dir, req.Project)
	if err != nil {
		return nil, WordMergeUnavailable
	}
	e, ok := rec.Entries[key(req.WorkspaceID, req.Agent)]
	if !ok || e.PR <= 0 || e.PR != req.Number {
		return nil, WordMergeNotOurs
	}
	if e.Merge != nil && e.Merge.State == markMerged && head != "" && e.Merge.Head == head {
		return nil, WordMergeAlreadyMerged
	}
	tk, terr := m.token(ctx, req.Project, req.Remote)
	if terr != nil || len(tk) == 0 {
		return nil, WordMergeCredentialReject
	}
	// the branch Cirak opened is the one the record lists for this entry (D168: its own `branch`, or the old name for an entry of before), never a name made from the workspace
	branch := rec.branchOf(key(req.WorkspaceID, req.Agent), e)
	f, mergeCommit, w := m.gather(ctx, tk, req, e, branch, method)
	if w != "" {
		wipe(tk)
		return nil, w
	}
	if f.Pull.Merged && e.Merge != nil && e.Merge.State != markMerged && e.Merge.Head == f.Pull.HeadSHA {
		_ = m.mark(req, e, &mergeMark{State: markMerged, Head: e.Merge.Head, Commit: mergeCommit, At: now.UTC().Format(time.RFC3339)})
	}
	if w := GuardMerge(f); w != "" {
		wipe(tk)
		return nil, w
	}
	return &looked{tok: tk, e: e, f: f, head: head, method: method, now: now}, ""
}

func (m *Merger) mergeMarkAt() string { return m.Now().UTC().Format(time.RFC3339) }

func (m *Merger) mark(req MergeRequest, e entry, mk *mergeMark) error {
	return saveRecordFor(m.dir, req.Project, req.WorkspaceID, e.Name, req.Agent, func(x *entry) { x.Merge = mk }, m.Now())
}

func (m *Merger) send(ctx context.Context, tok []byte, req MergeRequest, e entry, prev *mergeMark, method string, f MergeFacts) MergeResult {
	rem := req.Remote
	payload, _ := json.Marshal(map[string]any{
		"sha":            req.ExpectedHead,
		"merge_method":   method,
		"commit_title":   "Cirak: pull request #" + strconv.Itoa(req.Number),
		"commit_message": "Merged by Cirak after the checks of " + req.ExpectedHead + " passed.",
	})
	st, h, b, w := m.gh.call(ctx, tok, http.MethodPut, "/repos/"+rem.Org+"/"+rem.Repo+"/pulls/"+strconv.Itoa(req.Number)+"/merge", nil, payload, ghAnswerMax)
	refuse := func(word string) MergeResult { // a refusal that is sure: the pending mark goes back
		_ = m.mark(req, e, prev)
		return MergeResult{Word: word}
	}
	switch {
	case w != "" && st >= 300 && st < 400:
		return refuse(WordMergeUnavailable)
	case w != "":
		return m.unknown(ctx, tok, req, e)
	case st == http.StatusOK:
		var ans struct {
			Merged bool   `json:"merged"`
			SHA    string `json:"sha"`
		}
		if json.Unmarshal(b, &ans) != nil || !ans.Merged || !oidShape.MatchString(ans.SHA) {
			return m.unknown(ctx, tok, req, e)
		}
		_ = m.mark(req, e, &mergeMark{State: markMerged, Head: req.ExpectedHead, Commit: ans.SHA, At: m.mergeMarkAt()})
		return MergeResult{Merged: true, MergeCommit: ans.SHA}
	case st == http.StatusConflict:
		return refuse(WordMergeChanged)
	case st == http.StatusMethodNotAllowed:
		return refuse(m.explain405(ctx, tok, req))
	case st == http.StatusUnauthorized:
		return refuse(WordMergeCredentialReject)
	case st == http.StatusForbidden:
		if h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != "" {
			return refuse(WordMergeUnavailable)
		}
		return refuse(WordMergeCredentialScope)
	case st == http.StatusNotFound:
		return refuse(WordMergeNotOurs)
	case st == http.StatusTooManyRequests:
		return refuse(WordMergeUnavailable)
	case st >= 500:
		return m.unknown(ctx, tok, req, e)
	}
	return refuse(WordMergeRefused)
}

// explain405 reads the pull request once to say why GitHub refused (a state it can name), else merge_refused.
func (m *Merger) explain405(ctx context.Context, tok []byte, req MergeRequest) string {
	p, _, w := m.readPull(ctx, tok, req, false)
	switch {
	case w != "":
		return WordMergeRefused
	case p.Merged:
		return WordMergeAlreadyMerged
	case p.State != "open":
		return WordMergeClosed
	case p.HeadSHA != req.ExpectedHead:
		return WordMergeChanged
	case p.Mergeable == nil || !*p.Mergeable || p.MergeableState != "clean":
		return WordMergeBlocked
	}
	return WordMergeRefused
}

// unknown is the answer that was lost or never came: the pull request is read ONCE, the merge is never sent again.
func (m *Merger) unknown(ctx context.Context, tok []byte, req MergeRequest, e entry) MergeResult {
	p, mc, w := m.readPull(ctx, tok, req, false)
	if w == "" && p.Merged && p.HeadSHA == req.ExpectedHead {
		if !oidShape.MatchString(mc) {
			mc = ""
		}
		_ = m.mark(req, e, &mergeMark{State: markMerged, Head: req.ExpectedHead, Commit: mc, At: m.mergeMarkAt()})
		return MergeResult{Merged: true, MergeCommit: mc}
	}
	_ = m.mark(req, e, &mergeMark{State: markUnknown, Head: req.ExpectedHead, At: m.mergeMarkAt()})
	return MergeResult{Word: WordMergeUnknown}
}

// errAuditOff: the logger is not enabled at Info, so nothing would be written.
var errAuditOff = errors.New("the audit logger is not enabled at Info")

func (m *Merger) audit(ctx context.Context, attrs ...slog.Attr) error {
	h := m.log.Handler()
	if !h.Enabled(ctx, slog.LevelInfo) {
		return errAuditOff // rule 10: a merge that cannot be written to the audit is not made
	}
	r := slog.NewRecord(m.Now(), slog.LevelInfo, "workspace_merge", 0)
	r.AddAttrs(attrs...)
	return h.Handle(ctx, r)
}

func safeName(s string) string {
	if auditName.MatchString(s) {
		return s
	}
	return "-"
}

func auditAttrs(req MergeRequest, f MergeFacts, outcome, word string) []slog.Attr {
	method := req.Method
	if method == "" {
		method = "squash"
	}
	head := "-"
	if oidShape.MatchString(req.ExpectedHead) {
		head = req.ExpectedHead
	}
	a := []slog.Attr{slog.String("principal", safeName(req.Principal)), slog.String("project", safeName(req.Project)), slog.String("workspace", safeName(req.WorkspaceID)),
		slog.String("agent", safeName(req.Agent)), slog.Int("pr", req.Number), slog.String("head", head), slog.String("method", safeName(method)),
		slog.String("level", req.Level), slog.String("decider", req.Decider), slog.String("outcome", outcome)}
	if f.Pull.BaseRef != "" && f.Pull.BaseRef == f.DefaultBranch {
		a = append(a, slog.String("base", safeName(f.Pull.BaseRef)))
	}
	if word != "" {
		a = append(a, slog.String("word", word))
	}
	return a
}

// result writes the one line after: closed words only.
func (m *Merger) result(ctx context.Context, req MergeRequest, res MergeResult, tried bool) {
	if res.Word == WordMergeAuditFailed {
		return
	}
	outcome := "refused"
	switch {
	case res.Merged:
		outcome = "merged"
	case res.Word == WordMergeUnknown:
		outcome = "unknown"
	}
	attrs := auditAttrs(req, MergeFacts{}, outcome, res.Word)
	if res.Merged && res.MergeCommit != "" {
		attrs = append(attrs, slog.String("merge_commit", res.MergeCommit))
	}
	if err := m.audit(ctx, attrs...); err != nil {
		m.log.Warn("workspace_merge_audit", "project", safeName(req.Project), "outcome", "failed:audit")
	}
}

// ---- GitHub's answers ----

type ghMergePull struct {
	Number         int    `json:"number"`
	State          string `json:"state"`
	Merged         bool   `json:"merged"`
	Draft          bool   `json:"draft"`
	Mergeable      *bool  `json:"mergeable"`
	MergeableState string `json:"mergeable_state"`
	ChangedFiles   int    `json:"changed_files"`
	Title          string `json:"title"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	Head           struct {
		Ref  string `json:"ref"`
		SHA  string `json:"sha"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

// get is one read of a path under the repository; ok is a 200 whose body is within its bound. A 401 is kept apart: the token is not accepted.
func (m *Merger) get(ctx context.Context, tok []byte, path string, q url.Values, max int64) (ok bool, st int, h http.Header, b []byte) {
	st, h, b, w := m.gh.call(ctx, tok, http.MethodGet, path, q, nil, max)
	return w == "" && st == http.StatusOK, st, h, b
}

func (m *Merger) readPull(ctx context.Context, tok []byte, req MergeRequest, retry bool) (PullFacts, string, string) {
	rem := req.Remote
	path := "/repos/" + rem.Org + "/" + rem.Repo + "/pulls/" + strconv.Itoa(req.Number)
	for {
		ok, st, h, b := m.get(ctx, tok, path, nil, ghAnswerMax)
		if !ok {
			switch {
			case st == http.StatusUnauthorized:
				return PullFacts{}, "", WordMergeCredentialReject
			case st == http.StatusNotFound:
				return PullFacts{}, "", WordMergeNotOurs
			case st == http.StatusForbidden && h.Get("X-RateLimit-Remaining") != "0" && h.Get("Retry-After") == "":
				return PullFacts{}, "", WordMergeCredentialScope
			}
			return PullFacts{}, "", WordMergeUnavailable
		}
		var g ghMergePull
		if json.Unmarshal(b, &g) != nil || g.Number <= 0 {
			return PullFacts{}, "", WordMergeUnavailable
		}
		p := PullFacts{Number: g.Number, State: g.State, Merged: g.Merged, Draft: g.Draft, Mergeable: g.Mergeable, MergeableState: g.MergeableState, ChangedFiles: g.ChangedFiles, Title: cleanTitle(g.Title),
			HeadRef: g.Head.Ref, HeadSHA: g.Head.SHA, BaseRef: g.Base.Ref}
		if g.Head.Repo != nil {
			p.HeadRepo = g.Head.Repo.FullName
		}
		if g.Base.Repo != nil {
			p.BaseRepo = g.Base.Repo.FullName
		}
		if p.Mergeable == nil && retry && p.State == "open" && !p.Merged { // GitHub is still computing it: once more, after 3 s
			retry = false
			m.Sleep(3 * time.Second)
			continue
		}
		return p, g.MergeCommitSHA, ""
	}
}

func hasNext(h http.Header) bool { return strings.Contains(h.Get("Link"), `rel="next"`) }

// gather reads what the rules need: the pull request, the repository, the rules of its base, the checks of its head and the files. A source that cannot be read is a flag, not a guess.
func (m *Merger) gather(ctx context.Context, tok []byte, req MergeRequest, e entry, branch, method string) (MergeFacts, string, string) {
	rem := req.Remote
	base := "/repos/" + rem.Org + "/" + rem.Repo
	f := MergeFacts{Remote: rem, ExpectedHead: req.ExpectedHead, Method: method,
		Recorded: RecordedPR{PR: e.PR, Branch: branch, Commit: e.Commit, Pending: e.Pending}}
	p, mc, w := m.readPull(ctx, tok, req, true)
	if w != "" {
		return f, "", w
	}
	f.Pull = p
	mergeCommit := "" // returned, never kept on the Merger: two projects merge at once
	if oidShape.MatchString(mc) {
		mergeCommit = mc
	}
	cred := false
	// the repository: the methods and the default branch
	if ok, st, _, b := m.get(ctx, tok, base, nil, ghRepoMax); ok {
		var r struct {
			Squash  bool   `json:"allow_squash_merge"`
			Merge   bool   `json:"allow_merge_commit"`
			Rebase  bool   `json:"allow_rebase_merge"`
			Default string `json:"default_branch"`
		}
		if json.Unmarshal(b, &r) == nil && r.Default != "" {
			f.Settings = RepoFacts{AllowSquash: r.Squash, AllowMerge: r.Merge, AllowRebase: r.Rebase, Readable: true}
			f.DefaultBranch = r.Default
			if req.DefaultBranch != "" && req.DefaultBranch != r.Default {
				f.DefaultBranch = ""
			}
		}
	} else if st == http.StatusUnauthorized {
		cred = true
	}
	q := url.Values{"per_page": {strconv.Itoa(ghPerPage)}}
	// the rules of the base branch (only the default branch is ever merged into)
	if f.DefaultBranch != "" && p.BaseRef == f.DefaultBranch {
		if ok, st, h, b := m.get(ctx, tok, base+"/rules/branches/"+url.PathEscape(p.BaseRef), q, ghAnswerMax); ok {
			var rules []struct {
				Type       string `json:"type"`
				Parameters struct {
					Checks []struct {
						Context string `json:"context"`
					} `json:"required_status_checks"`
				} `json:"parameters"`
			}
			if json.Unmarshal(b, &rules) == nil {
				f.Rules.Readable, f.Rules.Complete = true, !hasNext(h) && len(rules) < ghPerPage
				for _, r := range rules {
					f.Rules.Types = append(f.Rules.Types, r.Type)
					for _, c := range r.Parameters.Checks {
						f.Rules.Required = append(f.Rules.Required, c.Context)
					}
				}
			}
		} else if st == http.StatusUnauthorized {
			cred = true
		}
	}
	// the checks of the head: only of the head that was named (a different head is refused before they matter)
	if oidShape.MatchString(p.HeadSHA) && p.HeadSHA == req.ExpectedHead {
		if ok, st, h, b := m.get(ctx, tok, base+"/commits/"+p.HeadSHA+"/check-runs", q, ghListMax); ok {
			var c struct {
				Total int `json:"total_count"`
				Runs  []struct {
					Name       string `json:"name"`
					Status     string `json:"status"`
					Conclusion string `json:"conclusion"`
				} `json:"check_runs"`
			}
			if json.Unmarshal(b, &c) == nil {
				f.Checks.Readable, f.Checks.Complete = true, !hasNext(h) && c.Total <= len(c.Runs)
				for _, r := range c.Runs {
					f.Checks.Runs = append(f.Checks.Runs, RunFact{Name: r.Name, Status: r.Status, Conclusion: r.Conclusion})
				}
			}
		} else if st == http.StatusUnauthorized {
			cred = true
		}
		if ok, st, h, b := m.get(ctx, tok, base+"/commits/"+p.HeadSHA+"/status", q, ghListMax); ok {
			var c struct {
				Total    int `json:"total_count"`
				Statuses []struct {
					Context string `json:"context"`
					State   string `json:"state"`
				} `json:"statuses"`
			}
			if json.Unmarshal(b, &c) == nil && !hasNext(h) && c.Total <= len(c.Statuses) {
				f.StatusReadable = true
				for _, s := range c.Statuses {
					f.Statuses = append(f.Statuses, StatusFact{Context: s.Context, State: s.State})
				}
			}
		} else if st == http.StatusUnauthorized {
			cred = true
		}
	}
	// the files: one page, the whole of changed_files, or nothing
	if ok, st, h, b := m.get(ctx, tok, base+"/pulls/"+strconv.Itoa(req.Number)+"/files", q, ghListMax); ok {
		var files []struct {
			Filename string `json:"filename"`
			Previous string `json:"previous_filename"`
		}
		if json.Unmarshal(b, &files) == nil {
			f.Files.Complete = !hasNext(h) && len(files) == p.ChangedFiles
			for _, x := range files {
				f.Files.Names = append(f.Files.Names, x.Filename)
				if x.Previous != "" {
					f.Files.Names = append(f.Files.Names, x.Previous)
				}
			}
		}
	} else if st == http.StatusUnauthorized {
		cred = true
	}
	if cred {
		return f, mergeCommit, WordMergeCredentialReject
	}
	return f, mergeCommit, ""
}

// maxAskTitle bounds the title of a pull request that is kept for the console's card.
const maxAskTitle = 120

// cleanTitle is a title as text for a card: control characters and line breaks become one space, runs of spaces one, cut at maxAskTitle characters. It is never markup.
func cleanTitle(s string) string {
	var b strings.Builder
	space := true
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 {
			r = ' '
		}
		if r == ' ' {
			if space {
				continue
			}
			space = true
		} else {
			space = false
		}
		if n >= maxAskTitle {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
