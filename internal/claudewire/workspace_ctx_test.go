package claudewire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Reviews #1649 and #1650 of PR #1634 (task #1674): the tail of a host session with a malformed registry entry, an ended caller context, and what the report may say.

// cancelTree ends the caller's context when the discovery opens `dir`: the caller gives up in the middle of the call, after the host and the workspaces before it were read.
type cancelTree struct {
	claudecode.TreeFS
	dir    string
	cancel context.CancelFunc
}

func (t cancelTree) OpenDir(p string) (claudecode.DirReader, error) {
	if p == t.dir {
		t.cancel()
	}
	return t.TreeFS.OpenDir(p)
}

func TestAMalformedWorkspaceEntryDoesNotStopTheTailOfAHostSession(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeB, projB, wsU1)
	r.dirs = append([]WorkspaceDir{{ID: "nope"}, {ID: wsA, Work: "work", Claude: "claude"}}, r.dirs...) // malformed first, then the healthy workspace
	ctx := context.Background()
	r.h.uid = uint32(os.Getuid())
	hostAdm, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsHost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(ctx, *hostAdm.Admitted, time.Now()); err != nil {
		t.Errorf("the tail of a host session with a malformed entry in the registry: %v", err)
	}
	r.h.uid = uint32(os.Getuid()) + 1 // now only a workspace's transcript may be read whatever its owner: the healthy workspace is still recognised behind the malformed entry
	wsAdm, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsU1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(ctx, *wsAdm.Admitted, time.Now()); err != nil {
		t.Errorf("the tail of a healthy workspace's transcript behind a malformed entry: %v", err)
	}
	if _, err := r.h.NativeTail(ctx, *hostAdm.Admitted, time.Now()); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a host transcript of another owner (the rule is unchanged): %v", err)
	}
}

// The caller gives up while the second of two workspaces that hold one id is read: nothing is admitted from the first (the second may answer the same id), the error is the caller's,
// and no workspace is reported for it.
func TestAnEndedCallerContextAdmitsNothingFromAWorkspaceAndReportsNoWorkspace(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, projA := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeA, projA, wsDup)
	r.transcript(claudeB, projB, wsDup)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.h.tree = cancelTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeB, "projects"), cancel: cancel}
	r.h.disc.FS = claudecode.OSTree{}
	a, err := r.h.resolveAll(ctx, wsDup)
	if err == nil {
		t.Fatalf("a workspace's copy was admitted while the other workspace of the id was not consulted: %+v", a)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error is not the caller's: %v", err)
	}
	if got := r.h.WorkspaceProblems(); len(got) != 0 || len(r.logs) != 0 {
		t.Errorf("the caller's cancellation was reported against a workspace: %v %v", got, r.logs)
	}
}

// The same for the create-time check and the list: the caller's error, no false report.
func TestAnEndedCallerContextIsNoWorkspacesFailure(t *testing.T) {
	for name, call := range map[string]func(context.Context, *isoRig) error{
		"resolve": func(ctx context.Context, r *isoRig) error { _, err := r.h.resolveAll(ctx, wsU2); return err },
		"exists":  func(ctx context.Context, r *isoRig) error { _, err := r.h.existsAll(ctx, wsU2); return err },
		"list": func(ctx context.Context, r *isoRig) error {
			_, err := r.h.listWorkspaces(ctx, nil)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newIsoRig(t)
			r.hostSession()
			_, claudeA, _ := r.ws(wsA, "proj")
			r.ws(wsB, "proj")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r.h.tree = cancelTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), cancel: cancel}
			if err := call(ctx, r); !errors.Is(err, context.Canceled) {
				t.Errorf("the error is not the caller's: %v", err)
			}
			if got := r.h.WorkspaceProblems(); len(got) != 0 {
				t.Errorf("healthy workspaces reported for the caller's cancellation: %v", got)
			}
			if len(r.logs) != 0 {
				t.Errorf("a log line for the caller's cancellation: %v", r.logs)
			}
		})
	}
}

// #1649 P3-3: the resolve path alone reports a duplicate (the list reports it too, so a test that lists first would not notice), and no text of the registry reaches the report.
func TestTheResolvePathReportsADuplicateAndNoRegistryTextReachesTheReport(t *testing.T) {
	r := newIsoRig(t)
	r.h.wsLogf = func(f string, a ...any) { r.logs = append(r.logs, fmt.Sprintf(f, a...)) } // the formatted line, not only its format
	r.hostSession()
	_, claudeA, projA := r.ws(wsA, "proj")
	r.transcript(claudeA, projA, wsHost)
	if a, err := r.h.resolveAll(context.Background(), wsHost); err != nil || a.Dir != r.hostDir {
		t.Fatalf("the host's copy: %+v %v", a, err)
	}
	if got := r.h.WorkspaceProblems(); got[wsA] != "duplicate" || len(got) != 1 {
		t.Errorf("the resolve path did not report the planted copy: %v", got)
	}
	r.dirs = append(r.dirs, WorkspaceDir{ID: "nope/../secret", Work: "/x", Claude: "/y"})
	r.mustStillWork("")
	for id := range r.h.WorkspaceProblems() {
		if strings.Contains(id, "nope") || strings.Contains(id, "secret") {
			t.Errorf("text of a malformed registry entry is a key of the report: %q", id)
		}
	}
	for _, l := range r.logs {
		if strings.Contains(l, "nope") || strings.Contains(l, "secret") {
			t.Errorf("text of a malformed registry entry is in a log line: %q", l)
		}
	}
	if got := r.h.WorkspaceProblems(); got["invalid"] != "malformed" {
		t.Errorf("a malformed entry without a usable id is reported under a fixed word: %v", got)
	}
}

// #1650 P3-4: the log memory does not grow for ever: after the window and a recovery nothing is kept.
func TestTheLogMemoryIsPrunedAfterTheWindow(t *testing.T) {
	r := newIsoRig(t)
	r.hostSession()
	_, claudeA, _ := r.ws(wsA, "proj")
	r.h.tree = bloatTree{TreeFS: claudecode.OSTree{}, dir: filepath.Join(claudeA, "projects"), n: 250_000}
	r.mustStillWork("")
	r.h.wsmu.Lock()
	n := len(r.h.wsLogged)
	r.h.wsmu.Unlock()
	if n != 1 {
		t.Fatalf("one failure: %d entries", n)
	}
	r.h.tree = claudecode.OSTree{}
	r.now = r.now.Add(10 * time.Minute)
	r.mustStillWork("")
	r.h.wsmu.Lock()
	n = len(r.h.wsLogged)
	r.h.wsmu.Unlock()
	if n != 0 {
		t.Errorf("%d entries kept after the window and a recovery", n)
	}
}
