package publish

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// MRG-2 (task #2476, ADR-022 A4 sections 2, 3 and 5, level "ask"): a request to merge waits in the console for a person's yes. The file is `merge_asks.json` in the project's registry directory
// (0600, atomic, strict, a damaged one is never repaired), beside the ledger of MRG-1 (`merge_requests.json`, which is rule 9's count and not this). A request is made only after every rule
// that needs no click has passed; the person's click authorises the merge and skips no rule: Decide runs them all again.

const (
	asksFile      = "merge_asks.json"
	askExpiry     = 30 * time.Minute
	maxAsks       = 40 // the entries kept: the pending ones and the newest decided
	maxPendingAsk = 10

	askPending  = "pending"
	askDeciding = "deciding" // a click is being carried out; a second click finds it so and does nothing
	askMerged   = "merged"
	askDeclined = "declined"
	askExpired  = "expired"
	askFailed   = "failed"
	askUnknown  = "unknown" // a "deciding" left by a stop of the process: whether GitHub merged is not known (FIX-2498, review #2499 P3-1)

	decidingLimit = 10 * time.Minute // a click's rules and merge call end well within it (each call is bounded to 20 s); a "deciding" older is one the process did not finish
)

var askIDShape = regexp.MustCompile(`^[0-9a-f]{32}$`)

// AskRecord is one request. The title is GitHub's, cleaned and cut, and only ever shown as text.
type AskRecord struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name"`
	Agent       string `json:"agent"`
	Org         string `json:"org"`
	Repo        string `json:"repo"`
	PR          int    `json:"pr"`
	Head        string `json:"head"`
	Title       string `json:"title,omitempty"`
	Files       int    `json:"files,omitempty"`
	At          string `json:"at"`
	Expires     string `json:"expires"`
	State       string `json:"state"`
	Word        string `json:"word,omitempty"` // the closed word of a failed request
	By          string `json:"by,omitempty"`   // who decided, a word
	Commit      string `json:"commit,omitempty"`
	Decided     string `json:"decided,omitempty"` // when the click was carried out (a "deciding" older than decidingLimit is unknown)
}

type askFile struct {
	V       int         `json:"v"`
	Entries []AskRecord `json:"entries"`
}

func (a AskRecord) valid() bool {
	if !askIDShape.MatchString(a.ID) || a.PR <= 0 || !oidShape.MatchString(a.Head) || a.Files < 0 || len(a.Title) > 4*maxAskTitle {
		return false
	}
	if _, err := projects.ParseRemote(a.Org+"/"+a.Repo, []string{a.Org}); err != nil {
		return false
	}
	switch a.State {
	case askPending, askDeciding, askMerged, askDeclined, askExpired, askFailed, askUnknown:
	default:
		return false
	}
	if (a.State == askFailed || a.State == askUnknown) && mergeSentences[a.Word] == "" {
		return false
	}
	if a.Decided != "" {
		if _, err := time.Parse(time.RFC3339, a.Decided); err != nil {
			return false
		}
	}
	if a.By != "" && !auditName.MatchString(a.By) {
		return false
	}
	if a.Commit != "" && !oidShape.MatchString(a.Commit) {
		return false
	}
	for _, t := range []string{a.At, a.Expires} {
		if _, err := time.Parse(time.RFC3339, t); err != nil {
			return false
		}
	}
	return a.WorkspaceID != "" && a.Agent != ""
}

func loadAsks(registryDir, project string) (askFile, error) {
	f := askFile{V: 1}
	b, err := readRegular(filepath.Join(registryDir, project), asksFile)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got askFile
	if err := dec.Decode(&got); err != nil || got.V != 1 || dec.More() || len(got.Entries) > maxAsks {
		return f, errors.New("the merge requests file is not the shape the Bridge writes")
	}
	seen := map[string]bool{}
	for _, a := range got.Entries {
		if !a.valid() || seen[a.ID] {
			return f, errors.New("the merge requests file holds a value the Bridge does not write")
		}
		seen[a.ID] = true
	}
	return got, nil
}

func saveAsks(registryDir, project string, f askFile) error {
	dir := filepath.Join(registryDir, project)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writeAtomic(dir, asksFile, append(b, '\n'))
}

// settle closes what waited too long and keeps the file within its bound (the pending first, then the newest decided). A "deciding" the process did not finish becomes "unknown": the person
// looks at the pull request on GitHub, and the entry is dropped like a decided one, so stopped clicks never fill the file.
func (f askFile) settle(now time.Time) askFile {
	out := askFile{V: 1}
	for _, a := range f.Entries {
		if a.State == askPending {
			if exp, err := time.Parse(time.RFC3339, a.Expires); err != nil || !now.Before(exp) {
				a.State = askExpired
			}
		}
		if a.State == askDeciding {
			since := a.Decided
			if since == "" { // written before the decided time was kept: the request's own time
				since = a.At
			}
			if t, err := time.Parse(time.RFC3339, since); err != nil || now.Sub(t) >= decidingLimit {
				a.State, a.Word = askUnknown, WordMergeUnknown
			}
		}
		out.Entries = append(out.Entries, a)
	}
	if over := len(out.Entries) - maxAsks; over > 0 {
		kept := out.Entries[:0:0]
		drop := over
		for _, a := range out.Entries {
			if drop > 0 && a.State != askPending && a.State != askDeciding {
				drop--
				continue
			}
			kept = append(kept, a)
		}
		out.Entries = kept
	}
	return out
}

func newAskID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// AskResult is the answer to Chat's request: a word (nothing is shown to the person), or the id of the request that waits.
type AskResult struct {
	Word     string
	ID       string
	Existing bool // the same request was already waiting
}

func (m *Merger) askAudit(ctx context.Context, req MergeRequest, f MergeFacts, outcome, word string) error {
	return m.audit(ctx, auditAttrs(req, f, outcome, word)...)
}

// Ask is the request of level "ask": every rule that needs no click runs first, and a request that would be refused is refused to Chat at once and shown to nobody. At most one request waits for a
// pull request and head (the same call returns the same id); a project holds at most maxPendingAsk.
func (m *Merger) Ask(ctx context.Context, req MergeRequest) AskResult {
	lk := lockFor(m.dir, req.Project)
	lk.Lock()
	defer lk.Unlock()
	req.Level = "ask"
	if req.Decider == "" {
		req.Decider = "chat"
	}
	refused := func(w string) AskResult {
		if m.askAudit(ctx, req, MergeFacts{}, "refused", w) != nil {
			return AskResult{Word: WordMergeAuditFailed}
		}
		return AskResult{Word: w}
	}
	// the setting first, as it holds now: off, another repository or another token, and nothing is asked, counted or kept (review #2499 P3-4)
	if m.Setting == nil {
		return refused(WordMergeProjectOff)
	}
	level, method, err := m.Setting(req.Project, req.Remote.String())
	if err != nil || level != "ask" {
		return refused(WordMergeProjectOff)
	}
	req.Method = method
	now := m.Now()
	file, err := loadAsks(m.dir, req.Project)
	if err != nil {
		return AskResult{Word: WordMergeUnavailable}
	}
	file = file.settle(now)
	// the same request again is found before rule 9's count: asking again costs nothing and asks GitHub nothing (review #2499 P2-1)
	pending := 0
	for _, a := range file.Entries {
		if a.State != askPending {
			continue
		}
		pending++
		if a.WorkspaceID == req.WorkspaceID && a.Agent == req.Agent && a.PR == req.Number && a.Head == req.ExpectedHead && a.Org == req.Remote.Org && a.Repo == req.Remote.Repo {
			_ = saveAsks(m.dir, req.Project, file) // the expiry of the others is kept
			return AskResult{ID: a.ID, Existing: true}
		}
	}
	if pending >= maxPendingAsk {
		return AskResult{Word: WordMergeLimit}
	}
	l, w := m.look(ctx, req, clickShare) // Chat's asking leaves the person's click its share of the hour
	if w != "" {
		return refused(w)
	}
	wipe(l.tok) // a request makes no call to GitHub that writes: the credential is not needed again until the click
	id, err := newAskID()
	if err != nil {
		return AskResult{Word: WordMergeUnavailable}
	}
	if m.askAudit(ctx, req, l.f, "requested", "") != nil {
		return AskResult{Word: WordMergeAuditFailed}
	}
	file.Entries = append(file.Entries, AskRecord{ID: id, WorkspaceID: req.WorkspaceID, Name: req.Name, Agent: req.Agent, Org: req.Remote.Org, Repo: req.Remote.Repo, PR: req.Number,
		Head: req.ExpectedHead, Title: l.f.Pull.Title, Files: l.f.Pull.ChangedFiles, At: now.UTC().Format(time.RFC3339), Expires: now.Add(askExpiry).UTC().Format(time.RFC3339), State: askPending})
	file = file.settle(now)
	if err := saveAsks(m.dir, req.Project, file); err != nil {
		return AskResult{Word: WordMergeUnavailable}
	}
	return AskResult{ID: id}
}

// waitAgain are the words of a click that leave the request waiting: the hour's count, a check that has not finished, GitHub out of reach. Each is a sure refusal (nothing was sent, or GitHub
// refused before merging); every other word ends the request.
var waitAgain = map[string]bool{WordMergeLimit: true, WordMergeChecksPending: true, WordMergeUnavailable: true}

// Asks are the requests of a project as the card shows them: the pending first (newest first), then the last decided.
func Asks(registryDir, project string, now time.Time) ([]AskRecord, error) {
	f, err := loadAsks(registryDir, project)
	if err != nil {
		return nil, err
	}
	f = f.settle(now)
	var pend, done []AskRecord
	for i := len(f.Entries) - 1; i >= 0; i-- {
		if a := f.Entries[i]; a.State == askPending {
			pend = append(pend, a)
		} else {
			done = append(done, a)
		}
	}
	return append(pend, done...), nil
}

// DecideResult is the answer to the person's click.
type DecideResult struct {
	Word        string
	Merged      bool
	Declined    bool
	MergeCommit string
}

// Decide carries out the person's Merge or Decline of one request. Merge runs every rule again and merges with the project's method, the remote it is now and the head the request names;
// Decline blocks that head for an hour. A request decided, expired or not of this project is a word, and nothing is done.
func (m *Merger) Decide(ctx context.Context, project, id, action, operator string, remote projects.Remote, method string) DecideResult {
	if !askIDShape.MatchString(id) || (action != "merge" && action != "decline") || !auditName.MatchString(operator) {
		return DecideResult{Word: WordMergeRequestUnknown}
	}
	lk := lockFor(m.dir, project)
	lk.Lock()
	now := m.Now()
	file, err := loadAsks(m.dir, project)
	if err != nil {
		lk.Unlock()
		return DecideResult{Word: WordMergeUnavailable}
	}
	file = file.settle(now)
	idx := -1
	for i, a := range file.Entries {
		if a.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		lk.Unlock()
		return DecideResult{Word: WordMergeRequestUnknown}
	}
	a := file.Entries[idx]
	req := MergeRequest{Principal: operator, Project: project, WorkspaceID: a.WorkspaceID, Name: a.Name, Agent: a.Agent, Remote: remote, Number: a.PR, ExpectedHead: a.Head,
		Method: method, Level: "ask", Decider: "console"}
	finish := func(res DecideResult, st string) DecideResult { // the lock is held
		file.Entries[idx].State, file.Entries[idx].By, file.Entries[idx].Word, file.Entries[idx].Commit = st, operator, res.Word, res.MergeCommit
		file.Entries[idx].Decided = m.Now().UTC().Format(time.RFC3339)
		if st != askFailed {
			file.Entries[idx].Word = ""
		}
		if saveAsks(m.dir, project, file) != nil && res.Word == "" {
			res.Word = WordMergeUnavailable
		}
		return res
	}
	switch a.State {
	case askExpired:
		_ = saveAsks(m.dir, project, file)
		lk.Unlock()
		return DecideResult{Word: WordMergeRequestExpired}
	case askPending:
	case askUnknown:
		lk.Unlock()
		return DecideResult{Word: WordMergeUnknown}
	default:
		lk.Unlock()
		return DecideResult{Word: WordMergeRequestDone}
	}
	if a.Org != remote.Org || a.Repo != remote.Repo { // the repository changed since the request: it is not carried out
		res := finish(DecideResult{Word: WordMergeNotOurs}, askFailed)
		lk.Unlock()
		return res
	}
	if action == "decline" {
		if l, err := loadLedger(m.dir, project); err == nil {
			_ = saveLedger(m.dir, project, l.add(now, kindDeclined, a.Head))
		}
		if m.askAudit(ctx, req, MergeFacts{}, "declined", "") != nil {
			lk.Unlock()
			return DecideResult{Word: WordMergeAuditFailed}
		}
		res := finish(DecideResult{Declined: true}, askDeclined)
		lk.Unlock()
		return res
	}
	file.Entries[idx].State, file.Entries[idx].By, file.Entries[idx].Decided = askDeciding, operator, now.UTC().Format(time.RFC3339)
	if saveAsks(m.dir, project, file) != nil {
		lk.Unlock()
		return DecideResult{Word: WordMergeUnavailable}
	}
	lk.Unlock()
	r := m.Merge(ctx, req) // takes the project's lock itself; every rule runs again
	lk.Lock()
	defer lk.Unlock()
	file, err = loadAsks(m.dir, project)
	if err != nil {
		return DecideResult{Word: r.Word, Merged: r.Merged, MergeCommit: r.MergeCommit}
	}
	idx = -1
	for i, x := range file.Entries {
		if x.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return DecideResult{Word: r.Word, Merged: r.Merged, MergeCommit: r.MergeCommit}
	}
	res := DecideResult{Word: r.Word, Merged: r.Merged, MergeCommit: r.MergeCommit}
	if !r.Merged && waitAgain[r.Word] { // a refusal that is not about the request: it waits again, and the person presses once the check ends or the hour moves on (review #2499 P2-1, P3-2)
		file.Entries[idx].State, file.Entries[idx].By, file.Entries[idx].Word, file.Entries[idx].Decided = askPending, "", "", ""
		if saveAsks(m.dir, project, file) != nil {
			res.Word = WordMergeUnavailable
		}
		return res
	}
	st := askMerged
	if !r.Merged {
		st = askFailed
	}
	return finish(res, st)
}
