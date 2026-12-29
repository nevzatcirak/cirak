package publish

import (
	"errors"
	"io/fs"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PUB-3 part 2 (ADR-022 A3 section 14): what the console's card lists and the one thing a person may do to the record by hand. The record (`published.json`) is the Bridge's own and says which
// branches on GitHub it made. "Forget this branch" removes that statement and nothing else: the branch on GitHub is NOT touched, and the Bridge no longer calls it its own (so the next
// publication under that name is refused as `publish_name_taken` until the person deletes the branch at GitHub).

// Published is one line of the card's "last publishes": never a path, a URL or a token.
type Published struct {
	Workspace string
	Agent     string
	Commit    string // the first 12 hex digits of the last commit the Bridge pushed (or of the tip a crash left pending)
	At        string // RFC 3339
	Pending   bool   // the push was started and its end was not recorded
	Branch    string // the branch on GitHub (D168): the entry's own name, or cirak/<workspace>/<agent> for one of before
}

// MaxPublishedListed bounds what a card reads.
const MaxPublishedListed = 20

// ListPublished is the project's record, newest first, at most max lines (MaxPublishedListed when max is not positive). A project with no record has none; a record that cannot be read is an error
// (the card says so, it does not guess).
func ListPublished(registryDir, project string, max int) ([]Published, error) {
	if projects.ValidName(project) != nil {
		return nil, errors.New("not a project name")
	}
	if max <= 0 || max > MaxPublishedListed {
		max = MaxPublishedListed
	}
	rec, err := loadRecord(registryDir, project)
	if err != nil {
		return nil, err
	}
	var out []Published
	for k, e := range rec.Entries {
		i := strings.LastIndex(k, "/")
		if i < 0 || !agentShape.MatchString(k[i+1:]) {
			continue
		}
		c := e.Commit
		if c == "" {
			c = e.Pending
		}
		if len(c) > 12 {
			c = c[:12]
		}
		out = append(out, Published{Workspace: e.Name, Agent: k[i+1:], Commit: c, At: e.At, Pending: e.Commit == "" && e.Pending != "", Branch: rec.branchOf(k, e)})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].Workspace+"/"+out[i].Agent < out[j].Workspace+"/"+out[j].Agent
	})
	if len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// ErrBusy is returned by ForgetRecord while a publication of the project (or another forget) runs in this process.
var ErrBusy = errors.New("a publication of this project is running")

// ForgetRecord removes every entry of this workspace name and agent from the project's record and says how many it removed. It touches nothing on GitHub. Inside the Bridge it takes the project's
// lock (a publication and a forget do not run together: ErrBusy); `cirak publish forget`, another process, cannot share the lock: run it when nothing is being published.
func ForgetRecord(registryDir, project, workspace, agent string) (int, error) {
	if projects.ValidName(project) != nil || !nameShape.MatchString(workspace) || !agentShape.MatchString(agent) {
		return 0, errors.New("not a project, workspace or agent name")
	}
	lk := lockFor(registryDir, project)
	if !lk.TryLock() {
		return 0, ErrBusy
	}
	defer lk.Unlock()
	return forgetRecord(registryDir, project, workspace, agent)
}

func forgetRecord(registryDir, project, workspace, agent string) (int, error) {
	rec, err := loadRecord(registryDir, project)
	if err != nil {
		return 0, err
	}
	n := 0
	for k, e := range rec.Entries {
		if e.Name == workspace && strings.HasSuffix(k, "/"+agent) {
			delete(rec.Entries, k)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	return n, writeRecord(registryDir, project, rec)
}

// Forget is ForgetRecord with the closed words of a refusal.
func (p *Publisher) Forget(project, workspace, agent string) (int, *Error) {
	cfg := p.cfg()
	if projects.ValidName(project) != nil || !nameShape.MatchString(workspace) || !agentShape.MatchString(agent) || cfg.RegistryDir == "" {
		return 0, fail(WordNotFound)
	}
	n, err := ForgetRecord(cfg.RegistryDir, project, workspace, agent)
	switch {
	case errors.Is(err, ErrBusy):
		return 0, fail(WordBusy)
	case err != nil && errors.Is(err, fs.ErrNotExist):
		return 0, nil
	case err != nil:
		return 0, fail(WordRecordDamaged)
	}
	return n, nil
}
