package wsbind

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-022 A1 WP1 (task #1810): the rules of a binding, over a fake registry, fake records and a fake identity. Each refusal is a closed word.

const cloneRoot = "/srv/clones"

type fakeReg map[string]projects.Entry

func (f fakeReg) Get(name string) (projects.Entry, bool) { e, ok := f[name]; return e, ok }

type fakeRecs struct {
	list []workspace.Record
	err  error
}

func (f *fakeRecs) List(context.Context) ([]workspace.Record, error) { return f.list, f.err }

func idOf(dev, ino uint64, err error) Identity {
	return func(string, string) (uint64, uint64, error) { return dev, ino, err }
}

func api() projects.Entry {
	return projects.Entry{Name: "api", Remote: "acme/api", State: projects.StateCloned}
}

func newB(reg fakeReg, recs *fakeRecs, id Identity) *Binder {
	return New(cloneRoot, []string{"acme"}, reg, recs, id)
}

func boundRec() workspace.Record {
	return workspace.Record{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "untrusted", Root: cloneRoot + "/api", Status: workspace.StatusRunning,
		Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}
}

func reasonIs(t *testing.T, what string, err error, want string) {
	t.Helper()
	if err == nil || ReasonOf(err) != want {
		t.Errorf("%s: %v (reason %q), want %q", what, err, ReasonOf(err), want)
	}
}

func TestResolveRefusesEveryHostileOrUnfitName(t *testing.T) {
	b := newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(7, 99, nil))
	for _, n := range []string{"", "..", ".", "a/b", "../x", "API", "a b", "x\n", "x\x00", strings.Repeat("a", 65), "-a", "ü"} {
		_, err := b.Resolve(n)
		reasonIs(t, "name "+n, err, ReasonName)
	}
	_, err := b.Resolve("nothere")
	reasonIs(t, "not in the registry", err, ReasonUnknown)
	for _, st := range []string{projects.StateRegistered, projects.StateCloning, projects.StateCloneFailed, projects.StatePaused, projects.StateRemoving, "", "other"} {
		e := api()
		e.State = st
		_, err := newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Resolve("api")
		reasonIs(t, "state "+st, err, ReasonState)
	}
	for _, st := range []string{projects.StateCloned, projects.StateSessionReady} {
		e := api()
		e.State = st
		if _, err := newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Resolve("api"); err != nil {
			t.Errorf("state %s: %v", st, err)
		}
	}
	e := api()
	e.Remote = "evil/api"
	_, err = newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Resolve("api")
	reasonIs(t, "a remote outside projects.remote_allow", err, ReasonRemote)
	e.Remote = "acme/api; rm -rf"
	_, err = newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Resolve("api")
	reasonIs(t, "a malformed remote", err, ReasonRemote)
}

func TestResolveRecordsTheRootTheRemoteAndTheIdentity(t *testing.T) {
	c, err := newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(7, 99, nil)).Resolve("api")
	if err != nil || c.Root != cloneRoot+"/api" || c.Binding != (workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}) {
		t.Fatalf("%+v %v", c, err)
	}
	// the root is built from the clone root and the name, never taken from anywhere else
	if r, err := newB(nil, nil, nil).RootOf("api"); err != nil || r != cloneRoot+"/api" {
		t.Errorf("%q %v", r, err)
	}
}

func TestAnIdentityFailureIsAClosedWordAndNeverTheErrorText(t *testing.T) {
	_, err := newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(0, 0, errors.New("secret path /home/x"))).Resolve("api")
	reasonIs(t, "an unclassified error", err, ReasonRootUnsafe)
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "/home") {
		t.Errorf("the error carries the cause: %v", err)
	}
	_, err = newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(0, 0, refuse(ReasonCloneRoot))).Resolve("api")
	reasonIs(t, "the clone root", err, ReasonCloneRoot)
	if ReasonOf(errors.New("x")) != ReasonUnavailable {
		t.Error("an unknown error is not unavailable")
	}
}

func TestAdmitIsTheRecordTheRegistryAndTheDirectoryAllAgreeing(t *testing.T) {
	b := newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(7, 99, nil))
	if err := b.Admit(boundRec()); err != nil {
		t.Fatalf("a good binding: %v", err)
	}
	for _, st := range []workspace.Status{workspace.StatusCreating, workspace.StatusRunning, workspace.StatusStopped} {
		r := boundRec()
		r.Status = st
		if err := b.Admit(r); err != nil {
			t.Errorf("status %s: %v", st, err)
		}
	}
	for _, st := range []workspace.Status{workspace.StatusDeleted, workspace.StatusFailed} {
		r := boundRec()
		r.Status = st
		reasonIs(t, "status "+string(st), b.Admit(r), ReasonRecord)
	}
	if err := b.Admit(workspace.Record{Root: "/x"}); !errors.Is(err, ErrNotBound) {
		t.Errorf("an unbound record: %v", err)
	}
	r := boundRec()
	r.Root = cloneRoot + "/other"
	reasonIs(t, "a root that is not <clone_root>/<project>", b.Admit(r), ReasonRoot)
	r.Root = cloneRoot + "/api/sub"
	reasonIs(t, "a root below the project", b.Admit(r), ReasonRoot)
	r = boundRec()
	r.Binding.Project = "../etc"
	reasonIs(t, "a hostile project name in a record", b.Admit(r), ReasonName)

	// the registry moves on: each is inert
	e := api()
	e.State = projects.StatePaused
	reasonIs(t, "paused", newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Admit(boundRec()), ReasonState)
	reasonIs(t, "removed from the registry", newB(fakeReg{}, &fakeRecs{}, idOf(7, 99, nil)).Admit(boundRec()), ReasonUnknown)
	e = api()
	e.Remote = "acme/other"
	reasonIs(t, "another remote under the same name", newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Admit(boundRec()), ReasonRemoteMoved)
	e.Remote = "evil/api"
	reasonIs(t, "a remote that is no longer allowed", newB(fakeReg{"api": e}, &fakeRecs{}, idOf(7, 99, nil)).Admit(boundRec()), ReasonRemote)
	// the directory moves on
	reasonIs(t, "another inode", newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(7, 100, nil)).Admit(boundRec()), ReasonRootChanged)
	reasonIs(t, "another device", newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(8, 99, nil)).Admit(boundRec()), ReasonRootChanged)
	reasonIs(t, "a directory that became a link", newB(fakeReg{"api": api()}, &fakeRecs{}, idOf(0, 0, refuse(ReasonRootUnsafe))).Admit(boundRec()), ReasonRootUnsafe)
}

func TestLookupFindsTheBoundRecordAndSaysWhyAnInertOneIsRefused(t *testing.T) {
	recs := &fakeRecs{list: []workspace.Record{
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Template: "go", Root: "/srv/cfg/root", Status: workspace.StatusRunning},
		boundRec(),
	}}
	b := newB(fakeReg{"api": api()}, recs, idOf(7, 99, nil))
	got, err := b.Lookup(context.Background(), cloneRoot+"/api")
	if err != nil || got.Binding.Project != "api" || got.Template != "untrusted" {
		t.Fatalf("%+v %v", got, err)
	}
	// a root that nobody bound, a configured root, a path that is not directly under the clone root, an unclean path: another rule's to decide
	for _, root := range []string{cloneRoot + "/db", "/srv/cfg/root", cloneRoot + "/api/sub", cloneRoot + "/api/", cloneRoot + "/./api", cloneRoot + "/../api", "", "api", cloneRoot} {
		if _, err := b.Lookup(context.Background(), root); !errors.Is(err, ErrNotBound) {
			t.Errorf("%q: %v", root, err)
		}
	}
	// bound but inert: the record comes back with the closed reason
	inert := newB(fakeReg{"api": api()}, recs, idOf(7, 5, nil))
	got, err = inert.Lookup(context.Background(), cloneRoot+"/api")
	reasonIs(t, "an inert binding", err, ReasonRootChanged)
	if got.Binding.Project != "api" {
		t.Errorf("the record is not returned with the refusal: %+v", got)
	}
	// the records cannot be read
	_, err = newB(fakeReg{"api": api()}, &fakeRecs{err: errors.New("boom: /var/secret")}, idOf(7, 99, nil)).Lookup(context.Background(), cloneRoot+"/api")
	reasonIs(t, "unreadable records", err, ReasonUnavailable)
	if strings.Contains(err.Error(), "secret") {
		t.Errorf("the text of the read error is told: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newB(fakeReg{"api": api()}, &fakeRecs{err: context.Canceled}, idOf(7, 99, nil)).Lookup(ctx, cloneRoot+"/api"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled context: %v", err)
	}
	// a Binder without a registry or records fails closed
	if _, err := New(cloneRoot, nil, nil, nil, nil).Resolve("api"); ReasonOf(err) != ReasonUnavailable {
		t.Errorf("no registry: %v", err)
	}
	if _, err := New(cloneRoot, nil, nil, nil, nil).Lookup(context.Background(), cloneRoot+"/api"); ReasonOf(err) != ReasonUnavailable {
		t.Errorf("no records: %v", err)
	}
}

func TestTheRealFileSystemIdentityRefusesALinkAReplacedDirectoryAndAnUnsafeRoot(t *testing.T) {
	base, err := os.MkdirTemp("", "wsb")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	root := filepath.Join(base, "clones")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	dev, ino, err := fsIdentity(root, "api")
	if err != nil || ino == 0 {
		t.Skipf("the clone root of a temporary directory is not accepted here (%v): the rules are tested through the fake identity", err)
	}
	// the same directory again: the same identity
	if d2, i2, err := fsIdentity(root, "api"); err != nil || d2 != dev || i2 != ino {
		t.Errorf("%d %d %v", d2, i2, err)
	}
	// deleted and made again: another inode is possible, but at least not an error; a link is refused
	if err := os.Mkdir(filepath.Join(root, "real"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "ln")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fsIdentity(root, "ln"); ReasonOf(err) != ReasonRootUnsafe {
		t.Errorf("a link: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fsIdentity(root, "file"); ReasonOf(err) != ReasonRootUnsafe {
		t.Errorf("a file: %v", err)
	}
	if _, _, err := fsIdentity(root, "missing"); ReasonOf(err) != ReasonRootUnsafe {
		t.Errorf("a missing directory: %v", err)
	}
	for _, n := range []string{"../x", "a/b", ""} { // a name that could leave the root never reaches a path
		if _, _, err := fsIdentity(root, n); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
	// a group-writable clone root is refused
	if err := os.Chmod(root, 0o770); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fsIdentity(root, "api"); ReasonOf(err) != ReasonCloneRoot {
		t.Errorf("a group-writable clone root: %v", err)
	}
	// a clone root that is itself a link is refused
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	lnRoot := filepath.Join(base, "lnroot")
	if err := os.Symlink(root, lnRoot); err != nil {
		t.Fatal(err)
	}
	if _, _, err := fsIdentity(lnRoot, "api"); ReasonOf(err) != ReasonCloneRoot {
		t.Errorf("a link as the clone root: %v", err)
	}
}

func TestNameOfIsOnlyADirectChildOfTheCloneRootWithAValidName(t *testing.T) {
	b := newB(fakeReg{}, &fakeRecs{}, idOf(7, 99, nil))
	if n, ok := b.NameOf(cloneRoot + "/api"); !ok || n != "api" {
		t.Errorf("%q %v", n, ok)
	}
	for _, root := range []string{"", cloneRoot, cloneRoot + "/", cloneRoot + "/api/sub", cloneRoot + "/api/", "/srv/clones2/api", "/srv/other/api", "/api", cloneRoot + "/Api", cloneRoot + "/..", cloneRoot + "/a b", "api", cloneRoot + "/../clones/api"} {
		if n, ok := b.NameOf(root); ok {
			t.Errorf("%q gave %q", root, n)
		}
	}
}

func TestATombstoneIsNotLiveReleasesItsRootAndBoundRootsLeavesItOut(t *testing.T) {
	tomb := boundRec()
	tomb.Status = workspace.StatusDeleted
	other := workspace.Record{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Root: cloneRoot + "/db", Status: workspace.StatusRunning, Binding: workspace.Binding{Project: "db", Remote: "acme/db", Dev: 7, Ino: 5}}
	plain := workspace.Record{ID: "ws_cccccccccccccccccccccccccc", Root: "/srv/cfg/root", Status: workspace.StatusRunning}
	nested := workspace.Record{ID: "ws_dddddddddddddddddddddddddd", Root: cloneRoot + "/db/sub", Status: workspace.StatusRunning, Binding: workspace.Binding{Project: "db", Remote: "acme/db", Dev: 7, Ino: 5}}
	recs := &fakeRecs{list: []workspace.Record{tomb, other, plain, nested}}
	b := newB(fakeReg{"api": api()}, recs, idOf(7, 99, nil))
	// WS-DELETE (task #1973) changed this answer: a deleted record at the root used to be found and refused project_not_live ("nothing re-binds it") because nothing could delete a
	// workspace; now a person can, and the binding is released: the root is bindable again (ErrNotBound), Admit still refuses the tombstone itself
	if _, err := b.Lookup(context.Background(), cloneRoot+"/api"); !errors.Is(err, ErrNotBound) {
		t.Errorf("a tombstone still binds the root: %v", err)
	}
	reasonIs(t, "the tombstone itself", b.Admit(tomb), ReasonRecord)
	roots, err := b.BoundRoots(context.Background())
	if err != nil || len(roots) != 1 || roots[other.ID] != cloneRoot+"/db" {
		t.Errorf("%v %v", roots, err)
	}
	if _, err := newB(nil, &fakeRecs{err: errors.New("x")}, nil).BoundRoots(context.Background()); err == nil || ReasonOf(err) != ReasonUnavailable {
		t.Errorf("%v", err)
	}
	if r, err := New(cloneRoot, nil, nil, nil, nil).BoundRoots(context.Background()); err != nil || len(r) != 0 {
		t.Errorf("%v %v", r, err)
	}
}

// JOIN-SEED, D120: BoundIDs is every bound record that is not deleted, whatever its root is now (a refusal holds what the binding rules no longer admit); an unreadable source is an error.
func TestBoundIDsAreEveryBoundNotDeletedRecordWhateverItsRoot(t *testing.T) {
	live := boundRec()
	gone := workspace.Record{ID: "ws_gggggggggggggggggggggggggg", Root: cloneRoot + "/old", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "old", Remote: "acme/old", Dev: 1, Ino: 1}}
	moved := workspace.Record{ID: "ws_hhhhhhhhhhhhhhhhhhhhhhhhhh", Root: "/not/the/clone/root", Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "x", Remote: "acme/x", Dev: 1, Ino: 1}}
	plain := workspace.Record{ID: "ws_iiiiiiiiiiiiiiiiiiiiiiiiii", Root: "/srv/cfg/root", Status: workspace.StatusRunning}
	b := newB(fakeReg{"api": api()}, &fakeRecs{list: []workspace.Record{live, gone, moved, plain}}, idOf(7, 99, nil))
	ids, err := b.BoundIDs(context.Background())
	if err != nil || len(ids) != 2 || !ids[live.ID] || !ids[moved.ID] {
		t.Errorf("%v %v", ids, err)
	}
	if _, err := newB(nil, &fakeRecs{err: errors.New("x")}, nil).BoundIDs(context.Background()); err == nil || ReasonOf(err) != ReasonUnavailable {
		t.Errorf("%v", err)
	}
	if r, err := New(cloneRoot, nil, nil, nil, nil).BoundIDs(context.Background()); err != nil || len(r) != 0 {
		t.Errorf("%v %v", r, err)
	}
}

// WS-DELETE (task #1973): the binding of a deleted workspace is released. Its tombstone is no binding at that root: Lookup says ErrNotBound (the project can be opened again), and a
// live record at the same root still wins.
func TestLookupTreatsADeletedRecordAsNoBinding(t *testing.T) {
	gone := boundRec()
	gone.Status = workspace.StatusDeleted
	b := newB(fakeReg{"api": api()}, &fakeRecs{list: []workspace.Record{gone}}, idOf(7, 99, nil))
	if _, err := b.Lookup(context.Background(), cloneRoot+"/api"); !errors.Is(err, ErrNotBound) {
		t.Fatalf("a tombstone binds the root: %v", err)
	}
	live := boundRec()
	b = newB(fakeReg{"api": api()}, &fakeRecs{list: []workspace.Record{gone, live}}, idOf(7, 99, nil))
	if got, err := b.Lookup(context.Background(), cloneRoot+"/api"); err != nil || got.Status == workspace.StatusDeleted {
		t.Fatalf("a live record behind a tombstone: %+v %v", got, err)
	}
	// a failed workspace is still bound (inert), only a deleted one is released
	failed := boundRec()
	failed.Status = workspace.StatusFailed
	b = newB(fakeReg{"api": api()}, &fakeRecs{list: []workspace.Record{failed}}, idOf(7, 99, nil))
	if _, err := b.Lookup(context.Background(), cloneRoot+"/api"); err == nil || errors.Is(err, ErrNotBound) {
		t.Fatalf("a failed workspace was released: %v", err)
	}
}
