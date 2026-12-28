package wslife

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): the archive of one agent: mark, export of the agent, verify, no stash, its sessions archived, its directory removed; the record unchanged.

type fakeArchiver struct {
	fakeDeleter
	beginErr  error
	removeErr error
	src       *fakeSource
	removed   []string // agent stamp sha
	ended     int
}

func (f *fakeArchiver) BeginAgentArchive(_ context.Context, _ workspace.ID, agent string) (func(), error) {
	f.w.note("mark " + agent)
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return func() { f.ended++; f.w.note("end") }, nil
}

func (f *fakeArchiver) AgentSource(agent string, _ int64) Source {
	f.w.note("source " + agent)
	return f.src
}

func (f *fakeArchiver) RemoveAgent(_ context.Context, _ workspace.ID, agent, stamp, sha string, max int64) error {
	if max <= 0 {
		f.w.t.Errorf("the removal was given no bound: %d", max)
	}
	f.w.note("remove " + agent)
	if f.removeErr != nil {
		return f.removeErr
	}
	f.removed = append(f.removed, agent+" "+stamp+" "+sha)
	return nil
}

type agentSess struct {
	sess
	err   error
	unerr error
}

func (s agentSess) ArchiveAgent(_ context.Context, _ workspace.ID, agent string) (int, error) {
	s.w.note("archive " + agent)
	return 1, s.err
}

func (s agentSess) UnarchiveAgent(_ context.Context, _ workspace.ID, agent string) error {
	s.w.note("unarchive " + agent)
	return s.unerr
}

func archivable(t *testing.T, st workspace.Status) (*world, *fakeArchiver) {
	t.Helper()
	w := newWorld(t, Config{})
	w.add(wsA, st, 5*time.Minute)
	a := &fakeArchiver{fakeDeleter: fakeDeleter{w: w}, src: src("a1.work.bundle", "B", "a1.working-tree.diff", "D")}
	w.m.d.Deleter, w.m.d.Kind = a, "docker"
	w.m.d.Sessions = agentSess{sess: sess{w}}
	w.audit = nil
	return w, a
}

func TestArchivingAnAgentExportsItArchivesItsSessionsAndRemovesItInThatOrder(t *testing.T) {
	for _, st := range []workspace.Status{workspace.StatusStopped} {
		w, a := archivable(t, st)
		before := w.recs[wsA]
		if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
		want := []string{"mark a1", "source a1", "archive a1", "remove a1", "end"}
		var got []string
		for _, l := range w.log {
			if !strings.HasPrefix(l, "export") && !strings.HasPrefix(l, "audit") {
				got = append(got, l)
			}
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s: steps %v, want %v", st, w.log, want)
		}
		if len(a.removed) != 1 || !strings.HasPrefix(a.removed[0], "a1 ") {
			t.Fatalf("%s: removed %v", st, a.removed)
		}
		parts := strings.Fields(a.removed[0])
		if _, err := Verify(w.dir+"/"+string(wsA)+"/"+parts[1], parts[2]); err != nil {
			t.Errorf("%s: the removal was given a receipt that does not verify: %v", st, err)
		}
		if !reflect.DeepEqual(w.recs[wsA], before) || w.has("stop") != 0 || w.has("delete") != 0 {
			t.Errorf("%s: the workspace was touched: %+v %v", st, w.recs[wsA], w.log)
		}
		if strings.Join(w.audit, "|") != "attempt archive_agent  operator_archive_agent|result archive_agent done operator_archive_agent" {
			t.Errorf("%s: audit %q", st, w.audit)
		}
	}
}

// Work not yet exported is never lost: whatever refuses or fails before the removal, nothing is removed, and the mark ends.
func TestAnArchiveOfAnAgentThatIsRefusedRemovesNothing(t *testing.T) {
	cases := map[string]struct {
		mod  func(w *world, a *fakeArchiver)
		st   workspace.Status
		want string
	}{
		"the agent runs": {mod: func(_ *world, a *fakeArchiver) {
			a.beginErr = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentRunning}
		}, want: workspace.ReasonAgentRunning},
		"a stash":        {mod: func(_ *world, a *fakeArchiver) { a.src.stashes = 1 }, want: workspace.ReasonStashes},
		"over the bound": {mod: func(_ *world, a *fakeArchiver) { a.src.items["a1.work.bundle"] = strings.Repeat("x", 2<<20) }, want: workspace.ReasonExportOverBound},
		"an unknown agent": {mod: func(w *world, a *fakeArchiver) {
			w.override = nil
			a.src.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentUnknown}
		}, want: workspace.ReasonAgentUnknown},
		"an export that failed":  {mod: func(_ *world, a *fakeArchiver) { a.src.err = errors.New("daemon text /srv/x") }, want: workspace.ReasonUnavailable},
		"sessions not archived":  {mod: func(w *world, _ *fakeArchiver) { w.m.d.Sessions = agentSess{sess: sess{w}, err: errors.New("x")} }, want: workspace.ReasonUnavailable},
		"a dormant workspace":    {st: workspace.StatusDormant, want: ReasonDormant},
		"a running workspace":    {st: workspace.StatusRunning, want: workspace.ReasonNotStopped},
		"a workspace being made": {st: workspace.StatusCreating, want: workspace.ReasonBusy},
		"no intent line":         {mod: func(w *world, _ *fakeArchiver) { w.auditErr["attempt archive_agent"] = errors.New("x") }, want: workspace.ReasonUnavailable},
	}
	for name, c := range cases {
		st := c.st
		if st == "" {
			st = workspace.StatusStopped
		}
		w, a := archivable(t, st)
		if c.mod != nil {
			c.mod(w, a)
		}
		err := w.m.ArchiveAgent(context.Background(), wsA, "a1")
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
		if w.has("remove") != 0 || len(a.removed) != 0 {
			t.Errorf("%s: removed %v", name, w.log)
		}
		if a.beginErr == nil && a.ended != 1 {
			t.Errorf("%s: the mark ended %d times", name, a.ended)
		}
		if strings.Contains(err.Error(), "/srv") {
			t.Errorf("%s: a path was passed on: %v", name, err)
		}
	}
	w, a := archivable(t, workspace.StatusStopped)
	a.removeErr = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentChanged}
	if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err == nil || !strings.Contains(err.Error(), workspace.ReasonAgentChanged) {
		t.Errorf("the provider's refusal: %v", err)
	}
	if !strings.Contains(strings.Join(w.audit, "|"), "result archive_agent failed remove_failed") || indexOf(w.log, "unarchive a1") < indexOf(w.log, "remove a1") || indexOf(w.log, "remove a1") < 0 {
		t.Errorf("a failed removal leaves the sessions as they were: audit %q log %v", w.audit, w.log)
	}
	w, a = archivable(t, workspace.StatusStopped)
	a.removeErr = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentChanged}
	w.m.d.Sessions = agentSess{sess: sess{w}, unerr: errors.New("x")}
	if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err == nil || !strings.Contains(err.Error(), workspace.ReasonAgentChanged) || !strings.Contains(strings.Join(w.audit, "|"), "failed unarchive_failed") {
		t.Errorf("a failed unarchive: %v %q", err, w.audit)
	}
}

// Without the whole chain (a provider that archives agents, its delete on, sessions that archive one agent's, an artifact directory, not a host workspace) nothing runs.
func TestArchivingAnAgentIsOffUnlessTheWholeChainIsWired(t *testing.T) {
	for name, mod := range map[string]func(w *world){
		"no deleter":                func(w *world) { w.m.d.Deleter = nil },
		"a deleter of another kind": func(w *world) { w.m.d.Deleter = &fakeDeleter{w: w} },
		"sessions of another kind":  func(w *world) { w.m.d.Sessions = sess{w} },
		"no artifact directory":     func(w *world) { w.m.d.ArtifactDir = "" },
		"a host workspace":          func(w *world) { w.m.d.Kind = "host" },
	} {
		w, _ := archivable(t, workspace.StatusStopped)
		mod(w)
		if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err == nil {
			t.Errorf("%s: archived", name)
		}
		if w.has("mark") != 0 || w.has("remove") != 0 {
			t.Errorf("%s: a step ran: %v", name, w.log)
		}
	}
}

// Export passes on a closed refusal of its source as itself, and nothing else: an upstream error, even a workspace one, is still the export's own failure.
func TestExportPassesOnOnlyAClosedRefusalOfItsSource(t *testing.T) {
	w := newWorld(t, Config{})
	for _, c := range []struct {
		err  error
		pass bool
	}{
		{&workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentUnknown}, true},
		{&workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}, false},
		{&workspace.Error{Code: workspace.CodeForbidden}, false},
	} {
		_, err := Export(context.Background(), w.dir, wsA, &fakeSource{err: c.err}, 1<<20, w.now)
		var we *workspace.Error
		if got := errors.As(err, &we); got != c.pass {
			t.Errorf("%v: passed on %v (%v)", c.err, got, err)
		}
	}
}

// FIX-2270 (P3-3 of #2273): the archive checks its export itself, whatever the provider would do: an export that does not verify removes nothing and archives no session.
func TestAnExportThatDoesNotVerifyIsNeverRemovedAgainst(t *testing.T) {
	w, a := archivable(t, workspace.StatusStopped)
	verifyExport = func(string, string) (NotKept, error) { return NotKept{}, errors.New("changed") }
	defer func() { verifyExport = Verify }()
	err := w.m.ArchiveAgent(context.Background(), wsA, "a1")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonExportUnverified || w.has("archive a1") != 0 || w.has("remove") != 0 || len(a.removed) != 0 {
		t.Fatalf("%v %v", err, w.log)
	}
}

// FIX-2270 (P2-1 of #2273): what an agent's export does not keep is a closed list, told before the name is typed (the project page and the ADR say it).
func TestWhatAnAgentsExportDoesNotKeepIsAClosedList(t *testing.T) {
	if strings.Join(AgentArchiveNotKept, ",") != "ignored_files,caches_and_build_outputs,linked_worktrees,hooks,reflog,local_git_config" {
		t.Fatalf("%v", AgentArchiveNotKept)
	}
}
