package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// ADR-022 A1 WP3 (task #1835): the source of the Chat answer and of the catalog's project list, over the same fakes as the binding tests.

func TestTheProjectWorkspaceViewSaysWhatTheSeedMarkerSays(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	w := createWorkspaces{x.e}
	dir, id, v, err := w.ProjectWorkDir(context.Background(), bindClone+"/api", "pkg")
	if err != nil {
		t.Fatal(err)
	}
	if id != string(workspaceIDFor("b1", bindClone+"/api")) || !strings.HasSuffix(dir, "/work/pkg") {
		t.Errorf("%s %s", id, dir)
	}
	// the fake seeder marked it done between the create and the start: seeded, an untrusted template says so, nothing can be pushed, no .git/HEAD on disk: no branch
	if v != (mcp.WorkspaceView{State: "running", Created: true, Seeded: true, Reason: "untrusted_template", CanPush: false, Dir: "/work/pkg", Name: "main"}) { // Name: SPLIT-1, the workspace's name in its project
		t.Errorf("%+v", v)
	}
	// the second call finds it: created is false, the state is the running one
	_, _, v, err = w.ProjectWorkDir(context.Background(), bindClone+"/api", "")
	if err != nil || v.Created || v.State != "running" || !v.Seeded || v.CanPush {
		t.Errorf("%+v %v", v, err)
	}
	// a template that is not untrusted: seeded, and the only thing missing is the login
	x2 := newBindFx(t, "go-worker", 4)
	_, _, v, err = (createWorkspaces{x2.e}).ProjectWorkDir(context.Background(), bindClone+"/db", "")
	if err != nil || v.Reason != "no_github_login" || !v.Seeded || v.CanPush {
		t.Errorf("%+v %v", v, err)
	}
	// the marker is what decides, never the call having returned: a marker that is not done (or unreadable) says not seeded
	x3 := newBindFx(t, "go-worker", 4)
	x3.e.seeder.seeded = func(string) (bool, error) { return false, nil }
	x3.e.seeder.seed = func(context.Context, seed.Request) error { return nil }
	if _, _, v, err = (createWorkspaces{x3.e}).ProjectWorkDir(context.Background(), bindClone+"/db", ""); err != nil || v.Seeded || v.Reason != "not_seeded" || v.Branch != "" {
		t.Errorf("%+v %v", v, err)
	}
}

// The branch is read from the seeded repository's .git/HEAD, through os.Root, in the one shape `ref: refs/heads/<name>`; anything else is no branch.
func TestTheSeededBranchIsReadFromHEADInTheOneShapeOnly(t *testing.T) {
	work := t.TempDir()
	put := func(content string) {
		t.Helper()
		_ = os.RemoveAll(filepath.Join(work, ".git"))
		if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, ".git", "HEAD"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for content, want := range map[string]string{
		"ref: refs/heads/main\n":                     "main",
		"ref: refs/heads/feat/x-1":                   "feat/x-1",
		"0123456789abcdef0123456789abcdef01234567\n": "", // a detached HEAD
		"ref: refs/tags/v1\n":                        "",
		"ref: refs/heads/\n":                         "",
		"":                                           "",
		"ref: refs/heads/a\x00b\n":                   "",
	} {
		put(content)
		if got := seededBranch(work); got != want {
			t.Errorf("HEAD %q: branch %q, want %q", content, got, want)
		}
	}
	// a .git that is a symlink out of work/ is not followed
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "HEAD"), []byte("ref: refs/heads/outside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Join(work, ".git"))
	if err := os.Symlink(out, filepath.Join(work, ".git")); err != nil {
		t.Fatal(err)
	}
	if got := seededBranch(work); got != "" {
		t.Errorf("a .git symlinked out of work/ was followed: %q", got)
	}
	if seededBranch(filepath.Join(work, "nope")) != "" {
		t.Error("a missing work/ has a branch")
	}
	// the name is data: a long or unsafe one is still only text here, and mcp.SafeBranch is what limits it before Chat is told
	put("ref: refs/heads/" + strings.Repeat("a", 300))
	if _, unknown := mcp.SafeBranch(seededBranch(work)); !unknown {
		t.Error("a name of 300 characters was told as safe")
	}
}

func TestAProjectViewRefusalIsAClosedReasonAndNeverAPath(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	_, _, _, err := (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/nope", "")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != wsbind.ReasonUnknown || strings.Contains(err.Error(), bindClone) {
		t.Errorf("%v", err)
	}
	x = newBindFx(t, "untrusted", 0)
	_, _, _, err = (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/api", "")
	if !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Errorf("%v", err)
	}
}

func TestProjectRootIsBuiltFromAValidNameOnly(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	p := projectBindings{b: x.b, tpl: "untrusted"}
	if r, ok := p.ProjectRoot("api"); !ok || r != bindClone+"/api" {
		t.Errorf("%q %v", r, ok)
	}
	for _, n := range []string{"", "..", "a/b", "../x", "A", "x\n", strings.Repeat("a", 65)} {
		if r, ok := p.ProjectRoot(n); ok || r != "" {
			t.Errorf("%q gave %q", n, r)
		}
	}
}

type listReg struct{ bindReg }

func (l listReg) List() []projects.Entry {
	var out []projects.Entry
	for _, e := range l.bindReg {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}

func TestTheCatalogListsBoundAndBindableProjectsOnly(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	x.reg["old"] = projects.Entry{Name: "old", Remote: "acme/old", State: projects.StatePaused}
	x.reg["bad"] = projects.Entry{Name: "bad", Remote: "evil/bad", State: projects.StateCloned}
	x.reg["Up"] = projects.Entry{Name: "Up", Remote: "acme/up", State: projects.StateCloned}
	ctx := context.Background()
	lister := func(tpl string) chatProjects {
		return chatProjects{b: x.b, reg: listReg{x.reg}, tpl: tpl, wired: x.e.seederWired}
	}
	got := lister("untrusted").ChatProjects(ctx)
	if len(got) != 2 || (got[0].Name != "api" || got[0].State != "bindable") || (got[1].Name != "db" || got[1].State != "bindable") {
		t.Fatalf("%+v", got)
	}
	// no seeder wired: nothing is bindable (a create would be refused seeder_not_wired), review #1870 P3-1; and a nil wired says no too
	wiredNow := x.e.seeder
	x.e.setSeeder(nil)
	if got := lister("untrusted").ChatProjects(ctx); len(got) != 0 {
		t.Errorf("a project is offered as bindable while no seeder is wired: %+v", got)
	}
	if got := (chatProjects{b: x.b, reg: listReg{x.reg}, tpl: "untrusted"}).ChatProjects(ctx); len(got) != 0 {
		t.Errorf("a list with no readiness function offers %+v", got)
	}
	x.e.setSeeder(wiredNow)
	// with no default template Chat can open only what is already bound: nothing yet
	if got := lister("").ChatProjects(ctx); len(got) != 0 {
		t.Errorf("a bindable project listed without a default template: %+v", got)
	}
	// api gets its workspace: it is bound; and still listed without a default template
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	got = lister("untrusted").ChatProjects(ctx)
	if len(got) != 2 || (got[0].Name != "api" || got[0].State != "bound") || got[1].State != "bindable" {
		t.Errorf("%+v", got)
	}
	if got := lister("").ChatProjects(ctx); len(got) != 1 || (got[0].Name != "api" || got[0].State != "bound") {
		t.Errorf("%+v", got)
	}
	// the directory is replaced: the binding is inert and is not offered
	x.ino = 5
	for _, p := range lister("untrusted").ChatProjects(ctx) {
		if p.Name == "api" {
			t.Errorf("an inert binding is listed: %+v", p)
		}
	}
	// a cancelled context lists nothing
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := lister("untrusted").ChatProjects(cctx); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// Task #1844: create_session{project} on a NEW bound workspace is refused `seeder_not_wired` while no seeder is wired (FIX-1825); nothing is created or started, and an existing one is served.
func TestCreateSessionProjectIsRefusedSeederNotWiredWhileNoSeederIsWired(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	x.e.setSeeder(nil)
	creates, starts, lines := x.ws.creates, x.ws.starts, len(x.lines)
	_, _, _, err := (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/api", "")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != ReasonSeederNotWired || x.ws.creates != creates || x.ws.starts != starts || len(x.lines) != lines {
		t.Fatalf("%v creates %d starts %d lines %d", err, x.ws.creates, x.ws.starts, len(x.lines))
	}
	x.e.setSeeder(x.seeder())
	if _, _, _, err := (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/api", ""); err != nil {
		t.Fatalf("with a seeder: %v", err)
	}
}

// The wiring gives the catalog the list of projects with the ensurer's own readiness (source pin: wireProjectBindings needs a projects registry and a runtime): without it the list
// would offer projects that a create refuses `seeder_not_wired` (review #1870 P3-1).
func TestTheWiringGivesTheCatalogTheEnsurersSeederReadiness(t *testing.T) {
	b, err := os.ReadFile("workspacebind.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "lc.catalog.Projects = chatProjects{b: b, reg: pw.reg, tpl: rt.defaultTemplate, wired: rt.Ensurer().seederWired, agentsOf: rt.Ensurer().catalogAgents(running), roomOf: room,") ||
		!strings.Contains(string(b), "sizes: registrySizes{pw.reg}, templates: rt.templates}") { // RESOURCES-BY-JOB: and the ceiling's sources
		t.Error("workspacebind.go does not give the catalog's project list the ensurer's seederWired")
	}
}

// Review #1883 P2-1: work/ is the container user's, so after the first start a FIFO or a link at .git/HEAD (or a link at .git) must give no branch at once: never a wait that hangs every
// create_session{project}, never a read of what a link points at.
func seededBranchWithin(t *testing.T, work string) string {
	t.Helper()
	got := make(chan string, 1)
	go func() { got <- seededBranch(work) }()
	select {
	case b := <-got:
		return b
	case <-time.After(3 * time.Second):
		t.Fatal("seededBranch blocked (a FIFO in work/ hangs the create)")
		return ""
	}
}

func TestAFifoAtHEADIsNoBranchAndNoWait(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(work, ".git", "HEAD"), 0o644); err != nil {
		t.Skipf("no FIFO here: %v", err)
	}
	if b := seededBranchWithin(t, work); b != "" {
		t.Errorf("a FIFO has the branch %q", b)
	}
	// a FIFO that has data and a writer: the read would succeed, so only the regular-file check keeps it from being a branch
	pipe := filepath.Join(work, ".git", "HEAD")
	w, err := os.OpenFile(pipe, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.WriteString("ref: refs/heads/fromPipe\n"); err != nil {
		t.Fatal(err)
	}
	if b := seededBranchWithin(t, work); b != "" {
		t.Errorf("a FIFO with data gave the branch %q", b)
	}
}

func TestALinkAtHEADIsNoBranchAndIsNotFollowed(t *testing.T) {
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(work, "real")
	if err := os.WriteFile(real, []byte("ref: refs/heads/viaLink\n"), 0o644); err != nil { // inside work/: the root would follow it, O_NOFOLLOW must not
		t.Fatal(err)
	}
	if err := os.Symlink("../real", filepath.Join(work, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if b := seededBranchWithin(t, work); b != "" {
		t.Errorf("a link at .git/HEAD gave the branch %q", b)
	}
	// a link to a FIFO: no wait either
	_ = os.Remove(filepath.Join(work, ".git", "HEAD"))
	if err := syscall.Mkfifo(filepath.Join(work, "pipe"), 0o644); err != nil {
		t.Skipf("no FIFO here: %v", err)
	}
	if err := os.Symlink("../pipe", filepath.Join(work, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if b := seededBranchWithin(t, work); b != "" {
		t.Errorf("a link to a FIFO gave the branch %q", b)
	}
}

func TestALinkAtDotGitIsNoBranch(t *testing.T) {
	work := t.TempDir()
	real := filepath.Join(work, "elsewhere")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "HEAD"), []byte("ref: refs/heads/viaDotGit\n"), 0o644); err != nil { // inside work/: the root follows it, the Lstat must refuse it
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(work, ".git")); err != nil {
		t.Fatal(err)
	}
	if b := seededBranchWithin(t, work); b != "" {
		t.Errorf("a link at .git gave the branch %q", b)
	}
	// a real .git directory with a regular HEAD still works (the control)
	ok := t.TempDir()
	_ = os.Mkdir(filepath.Join(ok, ".git"), 0o755)
	_ = os.WriteFile(filepath.Join(ok, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	if b := seededBranchWithin(t, ok); b != "main" {
		t.Errorf("control: %q", b)
	}
}
