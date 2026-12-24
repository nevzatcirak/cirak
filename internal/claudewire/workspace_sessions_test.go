package claudewire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// WIRE-1d (task #1584, D97 item 1): the Claude sessions of a Docker workspace are found, admitted and resumed from the workspace's own directory (`<state_dir>/<id>/claude`), one
// Discovery per registered workspace, next to the host discovery. Admission is a fixed rule: only `<state_dir>/<id>/work` of a registered workspace, and the allowed-root set does
// not grow. A session id that two sources answer is refused, never guessed. The container user can write both directories, so what is in them is untrusted.

const (
	wsU1   = "11111111-1111-4111-8111-111111111111"
	wsU2   = "22222222-2222-4222-8222-222222222222"
	wsDup  = "33333333-3333-4333-8333-333333333333"
	wsHost = "44444444-4444-4444-8444-444444444444"
	wsA    = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	wsB    = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func encName(d string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, d)
}

// ctrName is the name the CLI in a workspace's container writes for a directory: its cwd is the container's /work (D101 item 3), so a directory under a workspace's work
// directory is named by its container path; any other directory by its own.
func ctrName(d string) string {
	if m := wsWorkPattern.FindStringSubmatchIndex(d); m != nil {
		return encName("/work" + d[m[2]:])
	}
	return encName(d)
}

var wsWorkPattern = regexp.MustCompile(`/ws_[a-z2-7]{26}/work((?:/.*)?)$`)

type wsRig struct {
	t       *testing.T
	base    string
	home    string
	state   string
	hostDir string
	dirs    []WorkspaceDir
	h       *Harness
	srcErr  error
}

func newWSRig(t *testing.T) *wsRig {
	t.Helper()
	base := realTemp(t)
	r := &wsRig{t: t, base: base, home: filepath.Join(base, "home"), state: filepath.Join(base, "state"), hostDir: filepath.Join(base, "srv", "host")}
	for _, p := range []string{r.hostDir, r.state, r.home} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.h = &Harness{disc: &claudecode.Discovery{FS: claudecode.OSTree{}, Home: r.home, Roots: []string{filepath.Join(base, "srv")}}, tree: claudecode.OSTree{}, home: r.home}
	r.h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) { return r.dirs, r.srcErr })
	return r
}

// ws registers a workspace with a project directory `proj` under its work directory and returns the directories.
func (r *wsRig) ws(id, proj string) (work, claude, projDir string) {
	r.t.Helper()
	work = filepath.Join(r.state, id, "work")
	claude = filepath.Join(r.state, id, "claude")
	projDir = filepath.Join(work, proj)
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		r.t.Fatal(err)
	}
	mkPrivate(r.t, filepath.Join(claude, "projects"))
	r.dirs = append(r.dirs, WorkspaceDir{ID: id, Work: work, Claude: claude})
	return
}

// transcript writes `<claude>/projects/<name of dir>/<uuid>.jsonl`.
func (r *wsRig) transcript(claude, dir, uuid string) string {
	r.t.Helper()
	nd := mkPrivate(r.t, filepath.Join(claude, "projects", ctrName(dir)))
	p := filepath.Join(nd, uuid+".jsonl")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return p
}

func ids(list []claudecode.Session) map[string]bool {
	m := map[string]bool{}
	for _, s := range list {
		m[s.ID] = true
	}
	return m
}

func TestASessionOfAWorkspaceIsListedAndAdmittedFromItsOwnDirectory(t *testing.T) {
	r := newWSRig(t)
	_, claude, proj := r.ws(wsA, "proj")
	tr := r.transcript(claude, proj, wsU1)
	list, err := r.h.ListByRoot(context.Background())
	if err != nil || len(list) != 1 || list[0].ID != "claudecode:"+wsU1 || list[0].Root != proj || list[0].Admitted == nil || list[0].Admitted.Transcript != tr {
		t.Fatalf("listing %+v %v", list, err)
	}
	s, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1)
	if err != nil || s.Root != proj || s.Admitted == nil || s.Admitted.Transcript != tr {
		t.Fatalf("admit %+v %v", s, err)
	}
	// the runner's own resolver (the per-call admission of a prompt) and the collision check see it too
	if a, err := r.h.resolveAll(context.Background(), wsU1); err != nil || a.Dir != proj {
		t.Fatalf("resolve %+v %v", a, err)
	}
	if ok, err := r.h.existsAll(context.Background(), wsU1); err != nil || !ok {
		t.Fatalf("exists %v %v", ok, err)
	}
	if ok, err := r.h.existsAll(context.Background(), wsU2); err != nil || ok {
		t.Fatalf("exists of an unknown id %v %v", ok, err)
	}
}

func TestTwoWorkspacesCannotSeeEachOthersSessions(t *testing.T) {
	r := newWSRig(t)
	_, claudeA, projA := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeA, projA, wsU1)
	r.transcript(claudeB, projB, wsU2)
	// B's directory holds a transcript named by A's project directory, and A's by B's (the host spelling: a container name can only ever mean the workspace's own /work):
	// neither is admitted, since a workspace's discovery admits only the container's names, mapped to its own work directory (D101 item 3)
	hostName := func(claude, dir, uuid string) {
		nd := mkPrivate(t, filepath.Join(claude, "projects", encName(dir)))
		if err := os.WriteFile(filepath.Join(nd, uuid+".jsonl"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hostName(claudeB, projA, wsDup)
	hostName(claudeA, projB, "55555555-5555-4555-8555-555555555555")
	got := ids(mustList(t, r.h))
	want := map[string]bool{"claudecode:" + wsU1: true, "claudecode:" + wsU2: true}
	if len(got) != 2 || !got["claudecode:"+wsU1] || !got["claudecode:"+wsU2] {
		t.Fatalf("listed %v, want %v", got, want)
	}
	for _, id := range []string{wsDup, "55555555-5555-4555-8555-555555555555"} {
		if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+id); !errors.Is(err, claudecode.ErrNotAdmitted) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func mustList(t *testing.T, h *Harness) []claudecode.Session {
	t.Helper()
	l, err := h.ListByRoot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAPlantedLinkOrAForeignDirectoryIsRefused(t *testing.T) {
	r := newWSRig(t)
	work, claude, proj := r.ws(wsA, "proj")
	outside := filepath.Join(r.base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	// 1. a transcript whose name directory is a link to a directory of the host
	hostT := r.transcript(filepath.Join(r.base, "hostclaude"), proj, wsU1)
	if err := os.Symlink(filepath.Dir(hostT), filepath.Join(claude, "projects", ctrName(proj))); err != nil {
		t.Fatal(err)
	}
	// 2. a project directory under work that is a link to a directory outside: the name resolves to a path that is not under work
	if err := os.Symlink(outside, filepath.Join(work, "ln")); err != nil {
		t.Fatal(err)
	}
	r.transcript(claude, filepath.Join(work, "ln"), wsU2)
	// 3. a transcript file that is a link
	p2 := filepath.Join(work, "proj2")
	if err := os.MkdirAll(p2, 0o755); err != nil {
		t.Fatal(err)
	}
	nd := mkPrivate(t, filepath.Join(claude, "projects", ctrName(p2)))
	if err := os.WriteFile(filepath.Join(outside, "t.jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "t.jsonl"), filepath.Join(nd, wsDup+".jsonl")); err != nil {
		t.Fatal(err)
	}
	// 4. a transcript for a directory of the host
	r.transcript(claude, r.hostDir, wsHost)
	for id, why := range map[string]string{wsU1: "linked name directory", wsU2: "project directory that is a link", wsDup: "linked transcript", wsHost: "a host directory"} {
		if s, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+id); err == nil {
			t.Errorf("%s was admitted: %+v", why, s)
		}
	}
	if got := ids(mustList(t, r.h)); len(got) != 0 {
		t.Errorf("listed %v", got)
	}
}

func TestASessionIdTwoSourcesAnswerIsRefusedNotGuessed(t *testing.T) {
	r := newWSRig(t)
	_, claudeA, projA := r.ws(wsA, "proj")
	_, claudeB, projB := r.ws(wsB, "proj")
	r.transcript(claudeA, projA, wsDup)
	r.transcript(claudeB, projB, wsDup)
	r.transcript(claudeA, projA, wsU1)
	// the same id on the host and in a workspace
	hostName := mkPrivate(t, filepath.Join(r.home, ".claude", "projects", encName(r.hostDir)))
	if err := os.WriteFile(filepath.Join(hostName, wsU1+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{wsDup, wsU1} {
		_, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+id)
		var rf *claudecode.Refusal
		if !errors.As(err, &rf) || !errors.Is(err, claudecode.ErrNotAdmitted) {
			t.Errorf("%s: %v", id, err)
		}
		if _, err := r.h.resolveAll(context.Background(), id); !errors.Is(err, claudecode.ErrNotAdmitted) {
			t.Errorf("resolve %s: %v", id, err)
		}
	}
	if got := ids(mustList(t, r.h)); got["claudecode:"+wsDup] || got["claudecode:"+wsU1] {
		t.Errorf("an id answered by two sources is listed: %v", got)
	}
}

func TestARemovedOrUnregisteredWorkspaceAdmitsNothing(t *testing.T) {
	r := newWSRig(t)
	_, claude, proj := r.ws(wsA, "proj")
	r.transcript(claude, proj, wsU1)
	if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1); err != nil {
		t.Fatal(err)
	}
	r.dirs = nil // the registry no longer holds it
	if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1); !errors.Is(err, claudecode.ErrNotAdmitted) {
		t.Errorf("a removed workspace's session: %v", err)
	}
	if got := ids(mustList(t, r.h)); len(got) != 0 {
		t.Errorf("listed %v", got)
	}
	// a registered workspace whose directories do not exist yet admits nothing and breaks nothing
	r.dirs = []WorkspaceDir{{ID: wsB, Work: filepath.Join(r.state, wsB, "work"), Claude: filepath.Join(r.state, wsB, "claude")}}
	if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU2); !errors.Is(err, claudecode.ErrNotAdmitted) {
		t.Errorf("a workspace with no directories: %v", err)
	}
}

func TestAnUnreadableRegistryFailsClosedAndTheHostPathIsOtherwiseUnchanged(t *testing.T) {
	r := newWSRig(t)
	hostName := mkPrivate(t, filepath.Join(r.home, ".claude", "projects", encName(r.hostDir)))
	if err := os.WriteFile(filepath.Join(hostName, wsHost+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// no workspace: the host session is admitted exactly as before
	s, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsHost)
	if err != nil || s.Root != r.hostDir {
		t.Fatalf("host session %+v %v", s, err)
	}
	r.srcErr = errors.New("registry unreadable")
	if s, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsHost); err == nil || errors.Is(err, claudecode.ErrNotAdmitted) {
		t.Errorf("an unreadable registry admitted or plainly refused: %+v %v", s, err)
	}
	if _, err := r.h.ListByRoot(context.Background()); err == nil {
		t.Error("an unreadable registry listed")
	}
	// a Harness with no workspace source at all behaves as it did
	h := &Harness{disc: r.h.disc, tree: claudecode.OSTree{}, home: r.home}
	if s, err := h.AdmitByRoot(context.Background(), "claudecode:"+wsHost); err != nil || s.Root != r.hostDir {
		t.Errorf("no source: %+v %v", s, err)
	}
	if a, err := h.resolveAll(context.Background(), wsHost); err != nil || a.Dir != r.hostDir {
		t.Errorf("no source, resolve: %+v %v", a, err)
	}
}

func TestADirectoryThatIsNotACleanWorkspaceDirectoryIsNeverUsed(t *testing.T) {
	r := newWSRig(t)
	_, claude, proj := r.ws(wsA, "proj")
	r.transcript(claude, proj, wsU1)
	for name, d := range map[string]WorkspaceDir{
		"relative work":  {ID: wsA, Work: "work", Claude: claude},
		"unclean claude": {ID: wsA, Work: filepath.Join(r.state, wsA, "work"), Claude: claude + "/../claude"},
		"claude is work": {ID: wsA, Work: claude, Claude: claude},
		"claude in work": {ID: wsA, Work: filepath.Join(r.state, wsA), Claude: claude},
		"empty":          {},
		"a bad id":       {ID: "nope", Work: filepath.Join(r.state, wsA, "work"), Claude: claude},
	} {
		r.dirs = []WorkspaceDir{d}
		if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1); err == nil {
			t.Errorf("%s: admitted", name)
		}
	}
}

// The history of a workspace session is the tail of its transcript, written by the container user: its owner is not the service user's. The owner test is relaxed for exactly the
// transcripts of a registered workspace's own claude directory; every other check of the reader (regular file, one link, bounded, redacted, the admitted chain unchanged) stays.
func TestTheTailOfAWorkspaceTranscriptIsReadWhateverItsOwnerAndOnlyThere(t *testing.T) {
	r := newWSRig(t)
	r.h.uid = uint32(os.Getuid()) + 1 // the files of this test belong to another user than the service user: a host transcript is refused, a workspace one is not
	_, claude, proj := r.ws(wsA, "proj")
	r.transcript(claude, proj, wsU1)
	hostName := mkPrivate(t, filepath.Join(r.home, ".claude", "projects", encName(r.hostDir)))
	if err := os.WriteFile(filepath.Join(hostName, wsHost+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	wsAdm, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsU1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(ctx, *wsAdm.Admitted, time.Now()); err != nil {
		t.Errorf("the tail of a workspace transcript: %v", err)
	}
	hostAdm, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsHost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(ctx, *hostAdm.Admitted, time.Now()); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a host transcript of another owner: %v", err)
	}
	// the workspace left the registry: its transcript is no longer read as one
	r.dirs = nil
	if _, err := r.h.NativeTail(ctx, *wsAdm.Admitted, time.Now()); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a transcript of a workspace the registry no longer holds: %v", err)
	}
}

func TestAWorkspaceTranscriptWithTwoLinksIsStillRefused(t *testing.T) {
	r := newWSRig(t)
	r.h.uid = uint32(os.Getuid()) + 1
	_, claude, proj := r.ws(wsA, "proj")
	tr := r.transcript(claude, proj, wsU1)
	adm, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tr, filepath.Join(r.base, "second")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(context.Background(), *adm.Admitted, time.Now()); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a transcript with two links: %v", err)
	}
}

// The fixed rule: only the work directory of a workspace and below. A directory of the workspace that is not under it (its claude, its profile, the workspace directory itself) has a
// transcript name of its own in the claude directory and is not admitted. (A Discovery rooted at the workspace directory instead of its work directory would admit them.)
func TestOnlyTheWorkDirectoryOfAWorkspaceAdmitsASession(t *testing.T) {
	r := newWSRig(t)
	work, claude, proj := r.ws(wsA, "proj")
	wsDir := filepath.Dir(work)
	other := filepath.Join(wsDir, "profile")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	r.transcript(claude, proj, wsU1) // the one that must be admitted
	r.transcript(claude, other, wsU2)
	r.transcript(claude, wsDir, wsDup)
	r.transcript(claude, work, wsHost)
	got := ids(mustList(t, r.h))
	if len(got) != 2 || !got["claudecode:"+wsU1] || !got["claudecode:"+wsHost] {
		t.Errorf("listed %v: only a project under work and the work directory itself may be", got)
	}
	for _, id := range []string{wsU2, wsDup} {
		if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+id); !errors.Is(err, claudecode.ErrNotAdmitted) {
			t.Errorf("%s: %v", id, err)
		}
	}
}

// The runner asks its own resolver for every prompt (executor.admitByRoot), so OpenSingleUser must give it the composite one, not the host discovery alone.
func TestTheRunnersResolverOfAnOpenedHarnessSeesTheWorkspaces(t *testing.T) {
	h := openSU(t, nil, nil)
	base := realTemp(t)
	state := filepath.Join(base, "state")
	work, claude := filepath.Join(state, wsA, "work"), filepath.Join(state, wsA, "claude")
	proj := filepath.Join(work, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	nd := mkPrivate(t, filepath.Join(claude, "projects", ctrName(proj)))
	if err := os.WriteFile(filepath.Join(nd, wsU1+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := h.su.Resolve(ctx, wsU1); !errors.Is(err, claudecode.ErrNotAdmitted) {
		t.Fatalf("before a workspace is registered: %v", err)
	}
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{{ID: wsA, Work: work, Claude: claude}}, nil
	})
	if a, err := h.su.Resolve(ctx, wsU1); err != nil || a.Dir != proj {
		t.Fatalf("the runner's resolver: %+v %v", a, err)
	}
	if ok, err := h.su.Exists(ctx, wsU1); err != nil || !ok {
		t.Fatalf("the runner's collision check: %v %v", ok, err)
	}
}

// ---- F1589-FIX-A (task #1604, review #1595 C P2-2): the transcript is opened through directories the container can swap ----

// swapOpen is a TailFS that makes the swap an attacker would: after the Bridge's recheck and before the open, the name directory is exchanged for a link to another directory that
// holds a file of the same name. O_NOFOLLOW guards only the last component, so without the check of the descriptor's identity the other file is read.
type swapOpen struct {
	real claudecode.TailFS
	swap func()
}

func (s swapOpen) OpenTail(path string) (claudecode.TailFile, error) {
	s.swap()
	return s.real.OpenTail(path)
}

func swapNameDirForALink(t *testing.T, nameDir, other string) func() {
	return func() {
		if err := os.Rename(nameDir, nameDir+".orig"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, nameDir); err != nil {
			t.Fatal(err)
		}
	}
}

func TestATranscriptWhoseParentIsSwappedForALinkBetweenTheRecheckAndTheOpenIsRefused(t *testing.T) {
	for _, kind := range []string{"workspace", "host"} {
		r := newWSRig(t)
		r.h.uid = uint32(os.Getuid()) + 1 // a workspace transcript may have another owner; the host one is refused on the owner test, so use the real uid there
		var uuid, nameDir string
		if kind == "workspace" {
			_, claude, proj := r.ws(wsA, "proj")
			tr := r.transcript(claude, proj, wsU1)
			uuid, nameDir = wsU1, filepath.Dir(tr)
		} else {
			r.h.uid = uint32(os.Getuid())
			nameDir = mkPrivate(t, filepath.Join(r.home, ".claude", "projects", encName(r.hostDir)))
			if err := os.WriteFile(filepath.Join(nameDir, wsHost+".jsonl"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			uuid = wsHost
		}
		// the file the swap points at: a regular, one-link file of the same name, readable, in a directory the attacker chose
		other := mkPrivate(t, filepath.Join(r.base, "other-"+kind))
		if err := os.WriteFile(filepath.Join(other, uuid+".jsonl"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		adm, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+uuid)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		r.h.tail = swapOpen{real: OSTail{}, swap: swapNameDirForALink(t, nameDir, other)}
		if _, err := r.h.NativeTail(context.Background(), *adm.Admitted, time.Now()); !errors.Is(err, claudecode.ErrTailRefused) {
			t.Errorf("%s: a transcript opened through a swapped parent was read (err %v)", kind, err)
		}
	}
}

// Without a swap the same read still works, for both kinds: the check of the identity does not refuse an honest file.
func TestAnUnswappedTranscriptIsStillReadAfterTheIdentityCheck(t *testing.T) {
	r := newWSRig(t)
	r.h.uid = uint32(os.Getuid()) + 1
	_, claude, proj := r.ws(wsA, "proj")
	r.transcript(claude, proj, wsU1)
	adm, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(context.Background(), *adm.Admitted, time.Now()); err != nil {
		t.Errorf("an honest workspace transcript: %v", err)
	}
	r.h.uid = uint32(os.Getuid())
	hostName := mkPrivate(t, filepath.Join(r.home, ".claude", "projects", encName(r.hostDir)))
	if err := os.WriteFile(filepath.Join(hostName, wsHost+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	hadm, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsHost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.h.NativeTail(context.Background(), *hadm.Admitted, time.Now()); err != nil {
		t.Errorf("an honest host transcript: %v", err)
	}
}

// ---- F1589-FIX-A: the pins of the survivors of review #1594 P3-1 and #1595 P3-1 ----

// (#1594 P3-1 b, #1595 C4) a host discovery error that is not a plain refusal stops the call while a source is installed: a workspace that would admit the id is NOT used then.
func TestAHostErrorIsNotAnswerForAWorkspaceToAdmitInstead(t *testing.T) {
	r := newWSRig(t)
	_, claude, proj := r.ws(wsA, "proj")
	r.transcript(claude, proj, wsU1)
	// the host half exceeds its budget (a plain refusal it is not): its projects directory has more names than the call may read
	for i := 0; i < 6; i++ {
		mkPrivate(t, filepath.Join(r.home, ".claude", "projects", "-srv-name"+string(rune('a'+i))))
	}
	r.h.disc = &claudecode.Discovery{FS: claudecode.OSTree{}, Home: r.home, Roots: []string{filepath.Join(r.base, "srv")}, Limits: claudecode.DiscoveryLimits{Entries: 3}}
	if _, err := r.h.disc.Resolve(context.Background(), wsU1); !errors.Is(err, claudecode.ErrBudget) {
		t.Fatalf("the host half was expected to exceed its budget: %v", err)
	}
	for name, f := range map[string]func() error{
		"resolveAll":  func() error { _, err := r.h.resolveAll(context.Background(), wsU1); return err },
		"AdmitByRoot": func() error { _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1); return err },
	} {
		if err := f(); err == nil || errors.Is(err, claudecode.ErrNotAdmitted) {
			t.Errorf("%s: the host error was ignored or turned into a refusal: %v", name, err)
		}
	}
}

// (#1594 P3-1 a) the id-directory of a workspace's directories must be the workspace's own id: `<state>/<other id>/work` for the id A is not A's.
func TestTheDirectoriesOfAnotherWorkspaceUnderThisIDAreNotThisWorkspaces(t *testing.T) {
	r := newWSRig(t)
	_, claude, proj := r.ws(wsA, "proj")
	r.transcript(claude, proj, wsU1)
	r.dirs = []WorkspaceDir{{ID: wsB, Work: filepath.Join(r.state, wsA, "work"), Claude: claude}}
	if _, err := r.h.AdmitByRoot(context.Background(), "claudecode:"+wsU1); err == nil {
		t.Error("the directories of workspace A were taken for workspace B's")
	}
}

// (#1594 P3-1 c, #1595 A2 and C1) which transcripts count as a workspace's: only under `projects/` of a valid registered entry; a registry that cannot be read or holds a malformed
// entry is a closed failure, never "no".
func TestInWorkspaceClaudeDirIsScopedAndFailsClosed(t *testing.T) {
	r := newWSRig(t)
	_, claude, _ := r.ws(wsA, "proj")
	ctx := context.Background()
	for p, want := range map[string]bool{
		claude + "/projects/n/" + wsU1 + ".jsonl": true,
		claude + "/other/" + wsU1 + ".jsonl":      false, // inside the claude directory but not under projects
		claude + "x/projects/n/u.jsonl":           false, // a sibling whose name starts like it
		filepath.Join(r.base, "elsewhere", "u"):   false,
	} {
		if got, err := r.h.inWorkspaceClaudeDir(ctx, p); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", p, got, err, want)
		}
	}
	r.srcErr = errors.New("registry unreadable")
	if got, err := r.h.inWorkspaceClaudeDir(ctx, claude+"/projects/n/u.jsonl"); err == nil || got {
		t.Errorf("an unreadable registry: %v %v", got, err)
	}
	r.srcErr = nil
	r.dirs = append(r.dirs, WorkspaceDir{ID: "not-an-id", Work: "w", Claude: "c"})
	if got, err := r.h.inWorkspaceClaudeDir(ctx, filepath.Join(r.base, "elsewhere", "u")); err == nil || got {
		t.Errorf("a malformed entry was skipped: %v %v", got, err)
	}
	// and a NativeTail with an unreadable registry fails closed rather than reading as a host file
	r.srcErr = errors.New("registry unreadable")
	if _, err := r.h.NativeTail(ctx, claudecode.Admitted{Transcript: "/x/y.jsonl"}, time.Now()); err == nil {
		t.Error("a tail was read with an unreadable registry")
	}
}
