package claudewire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// WIRE-1g (task #1622, D101 item 4; findings #1594 P2-1, #1595 P2-1 and P3-2): a workspace's own failure (its budget, a store that is a link, a malformed entry) makes that workspace
// contribute nothing and is reported; the host's sessions and the other workspaces stay usable. Host errors and an unreadable registry still fail closed.

// bloatTree is the tree of the Bridge with one directory that holds `n` names (the reviewers' probe of 110 000 and 250 000 entries without creating them).
type bloatTree struct {
	claudecode.TreeFS
	dir string
	n   int
}

type bloatReader struct{ left, i int }

func (b *bloatReader) Next(n int) ([]string, bool, error) {
	var out []string
	for len(out) < n && b.left > 0 {
		out = append(out, "-bloat-"+strconv.Itoa(b.i))
		b.i++
		b.left--
	}
	return out, b.left == 0, nil
}
func (b *bloatReader) Close() error { return nil }

func (t bloatTree) OpenDir(p string) (claudecode.DirReader, error) {
	if p == t.dir {
		return &bloatReader{left: t.n}, nil
	}
	return t.TreeFS.OpenDir(p)
}

type isoRig struct {
	*wsRig
	logs []string
	now  time.Time
}

func newIsoRig(t *testing.T) *isoRig {
	r := &isoRig{wsRig: newWSRig(t), now: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}
	r.h.wsLogf = func(f string, a ...any) { r.logs = append(r.logs, f) }
	r.h.wsNow = func() time.Time { return r.now }
	return r
}

func (r *isoRig) hostSession() string {
	hostName := mkPrivate(r.t, filepath.Join(r.home, ".claude", "projects", encName(r.hostDir)))
	if err := os.WriteFile(filepath.Join(hostName, wsHost+".jsonl"), []byte("x"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return wsHost
}

// the host's session, the healthy workspace's and the create-time check all work, whatever the broken workspace did
func (r *isoRig) mustStillWork(good string) {
	r.t.Helper()
	ctx := context.Background()
	if s, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsHost); err != nil || s.Root != r.hostDir {
		r.t.Errorf("the host session: %+v %v", s, err)
	}
	if a, err := r.h.resolveAll(ctx, wsHost); err != nil || a.Dir != r.hostDir {
		r.t.Errorf("resolveAll of the host session: %+v %v", a, err)
	}
	l, err := r.h.ListByRoot(ctx)
	if err != nil || !ids(l)["claudecode:"+wsHost] || (good != "" && !ids(l)["claudecode:"+good]) {
		r.t.Errorf("list: %v %v", ids(l), err)
	}
	if good != "" {
		if _, err := r.h.AdmitByRoot(ctx, "claudecode:"+good); err != nil {
			r.t.Errorf("the healthy workspace's session: %v", err)
		}
	}
	if ok, err := r.h.existsAll(ctx, wsHost); err != nil || !ok {
		r.t.Errorf("exists of the host session: %v %v", ok, err)
	}
	if ok, err := r.h.existsAll(ctx, wsU2); err != nil || ok {
		r.t.Errorf("exists of an unknown id (create must not be refused): %v %v", ok, err)
	}
}

func TestAWorkspaceWithHugeProjectsCannotStopHostSessions(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, _ := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeB, projB, wsU1)
	r.h.tree = bloatTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), n: 250_000}
	r.mustStillWork(wsU1)
	if got := r.h.WorkspaceProblems(); got[wsA] != "budget" || len(got) != 1 {
		t.Errorf("reported %v", got)
	}
}

func TestAWorkspaceWhoseProjectsIsALinkCannotStopHostSessions(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, _ := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeB, projB, wsU1)
	outside := filepath.Join(r.base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(claudeA, "projects")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(claudeA, "projects")); err != nil {
		t.Fatal(err)
	}
	r.mustStillWork(wsU1)
	if got := r.h.WorkspaceProblems(); got[wsA] != "unreadable" || len(got) != 1 {
		t.Errorf("reported %v", got)
	}
}

func TestAMalformedWorkspaceEntryIsSkippedAndReported(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeB, projB, wsU1)
	r.dirs = append(r.dirs, WorkspaceDir{ID: wsA, Work: "work", Claude: "claude"}, WorkspaceDir{ID: "nope"})
	r.mustStillWork(wsU1)
	if got := r.h.WorkspaceProblems(); got[wsA] != "malformed" || len(got) != 2 {
		t.Errorf("reported %v", got)
	}
}

// An unreadable registry and a host error still fail closed (the existing tests); a registry that lists a broken entry is not one.
func TestTheRegistryAndTheHostStillFailClosed(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	r.srcErr = errors.New("registry unreadable")
	for name, f := range map[string]func() error{
		"admit":  func() error { _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsHost); return err },
		"list":   func() error { _, err := r.h.ListByRoot(context.Background()); return err },
		"exists": func() error { _, err := r.h.existsAll(context.Background(), wsU2); return err },
	} {
		if err := f(); err == nil || errors.Is(err, claudecode.ErrNotAdmitted) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The host's session is usable when a workspace plants the same id; the workspace's copy is refused and reported. Two workspaces with one id: neither is usable, both reported.
func TestAPlantedHostIdKeepsTheHostSessionAndTheWorkspaceCopyIsRefused(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, projA := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeA, projA, wsHost) // planted: the host's uuid under A's own work directory
	r.transcript(claudeA, projA, wsDup)
	r.transcript(claudeB, projB, wsDup)
	r.mustStillWork("")
	ctx := context.Background()
	l, _ := r.h.ListByRoot(ctx)
	n := 0
	for _, s := range l {
		if s.ID == "claudecode:"+wsHost {
			n++
			if s.Root != r.hostDir {
				t.Errorf("the listed copy of the host id is not the host's: %s", s.Root)
			}
		}
		if s.ID == "claudecode:"+wsDup {
			t.Errorf("an id of two workspaces is listed")
		}
	}
	if n != 1 {
		t.Errorf("the host session is listed %d times", n)
	}
	if _, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsDup); !errors.Is(err, claudecode.ErrNotAdmitted) {
		t.Errorf("an id of two workspaces: %v", err)
	}
	if got := r.h.WorkspaceProblems(); got[wsA] != "duplicate" || got[wsB] != "duplicate" {
		t.Errorf("reported %v", got)
	}
}

func TestAWorkspaceThatRecoversIsNoLongerReported(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, _ := r.ws(wsA, "proj")
	r.h.tree = bloatTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), n: 250_000}
	r.mustStillWork("")
	if len(r.h.WorkspaceProblems()) != 1 {
		t.Fatalf("reported %v", r.h.WorkspaceProblems())
	}
	r.h.tree = claudecode.OSTree{}
	r.mustStillWork("")
	if got := r.h.WorkspaceProblems(); len(got) != 0 {
		t.Errorf("a recovered workspace is still reported: %v", got)
	}
	// a workspace that left the registry is not reported either
	r.h.tree = bloatTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), n: 250_000}
	r.mustStillWork("")
	r.dirs = nil
	r.mustStillWork("")
	if got := r.h.WorkspaceProblems(); len(got) != 0 {
		t.Errorf("a removed workspace is still reported: %v", got)
	}
}

// One log line per workspace and reason per window, never a path, and the reason is one of the closed words.
func TestTheReportIsOneRateLimitedLogLineWithNoPath(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, _ := r.ws(wsA, "proj")
	r.h.tree = bloatTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), n: 250_000}
	for i := 0; i < 5; i++ {
		r.mustStillWork("")
	}
	if len(r.logs) != 1 {
		t.Fatalf("%d log lines for one failure repeated: %v", len(r.logs), r.logs)
	}
	if strings.Contains(r.logs[0], "/") || strings.Contains(r.logs[0], r.base) {
		t.Errorf("the log line carries a path: %q", r.logs[0])
	}
	r.now = r.now.Add(10 * time.Minute)
	r.mustStillWork("")
	if len(r.logs) != 2 {
		t.Errorf("after the window: %d lines", len(r.logs))
	}
	for id, reason := range r.h.WorkspaceProblems() {
		switch reason {
		case "budget", "unreadable", "malformed", "duplicate":
		default:
			t.Errorf("%s: reason %q is not a closed word", id, reason)
		}
	}
}

// WS-DELETE, review #1983 P2-2: the removal needs the listing of ONE workspace to be whole. ListByRoot swallows a workspace's own failure (and drops the sessions of a duplicate) so
// that the others keep working; ListByRootChecked says, in the same round, which workspaces were left out and why, so a caller that must not act on a partial answer can refuse.
func TestTheCheckedListingNamesTheWorkspacesItLeftOutInTheSameRound(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, _ := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeB, projB, wsU1)
	r.h.tree = bloatTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), n: 250_000} // this workspace's own listing fails (its call budget)
	list, problems, err := r.h.ListByRootChecked(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if problems[wsA] != "budget" || len(problems) != 1 {
		t.Errorf("the problems of the round: %v", problems)
	}
	found := false
	for _, s := range list {
		if strings.HasSuffix(s.ID, wsU1) {
			found = true
		}
	}
	if !found {
		t.Errorf("the healthy workspace's session is missing: %+v", list)
	}
	// the plain listing is unchanged: no error, and the failed workspace's sessions are simply not there
	if plain, err := r.h.ListByRoot(context.Background()); err != nil || len(plain) != len(list) {
		t.Errorf("ListByRoot changed: %d vs %d %v", len(plain), len(list), err)
	}
}

func TestTheCheckedListingReportsADuplicateAgainstTheWorkspaceWhoseCopyWasDropped(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, projA := r.ws(wsA, "proj")
	r.transcript(claudeA, projA, wsHost) // the id the host lists: the workspace's copy is dropped
	_, problems, err := r.h.ListByRootChecked(context.Background())
	if err != nil || problems[wsA] != "duplicate" {
		t.Fatalf("%v %v", problems, err)
	}
	// a healthy round reports nothing, and the map is the round's own copy (changing it changes nothing)
	r2 := newIsoRig(t)
	r2.hostSession()
	r2.ws(wsA, "proj")
	_, p2, err := r2.h.ListByRootChecked(context.Background())
	if err != nil || len(p2) != 0 {
		t.Fatalf("%v %v", p2, err)
	}
	p2["x"] = "y"
	if got := r2.h.WorkspaceProblems(); len(got) != 0 {
		t.Errorf("the round's map is the harness's own: %v", got)
	}
}
