package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// JOIN-SEED (task #1863, item 4): the rehearsal of #1850 with a project. A real git repository is the Bridge's clone of the project; the workspace is bound to it, seeded by the real seed
// (real git, --no-local) between its create and its first start, and a session created on the clone's path runs in it: a prompt that reads a file of the repository, a second prompt that
// sees the first, a restart of the Bridge, a third prompt. The daemon is dockerfake and the container's claude is this test binary, as in the other rehearsal; real git is this machine's.

func gitHere(t *testing.T, dir string, args ...string) {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + home, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRehearsalAProjectIsBoundSeededCreatedPromptedAndSurvivesARestart(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on this machine")
	}
	r := newE2ERig(t)
	r.d.ClaudeMode = "rehearsal"
	rehearseAProject(t, r, "")
}

// M1821-2 (task #1894): each half was tested without the other, WS-WRITE (a work template) and WP2 (a project's seeded workspace). Here a project's workspace whose template has rights
// work: the create says seeded and rights work, a work run changes a file of the repository and commits it, a second prompt sees the commit, a restart of the Bridge and a prompt
// that still sees it. The pinned work body check (D119) accepts the seeded workspace, or the run would never start.
func TestRehearsalAProjectsWorkspaceWithWorkRightsChangesTheRepositoryAndCommitsAcrossARestart(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on this machine")
	}
	r := newE2ERig(t, func(r *e2eRig) { r.rights, r.egress, r.archive = "work", true, true })
	r.d.ClaudeMode = "rehearsal"
	rehearseAProject(t, r, "work")
}

// rehearseAProject is the rehearsal of #1850 with a project; rights is "" for the read template of the rig and "work" for the one with rights work, which adds the commit steps.
func rehearseAProject(t *testing.T, r *e2eRig, rights string) {
	t.Helper()
	cloneRoot := filepath.Join(realDir(t), "clones")
	project := filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("the api project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "add", "-A")
	gitHere(t, project, "commit", "-q", "-m", "init")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned}}
	r.ens.useACL(uint32(os.Getuid()), r.p.ContainerUID)
	wire := func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
		rt.defaultTemplate = "go-worker"
		b := wsbind.New(cloneRoot, []string{"acme"}, reg, rt.Registry(), nil)
		git, _ := exec.LookPath("git")
		cfg := &projects.Config{CloneRoot: cloneRoot, RegistryDir: githome, CloneMaxBytes: 1 << 30}
		lc.setBindings(rt, b, 4, projectSeeder(rt, cfg, git, os.Getuid()))
		rt.Ensurer().useBindings(b, rt.defaultTemplate, 4, "chat", func(context.Context, string, string, string) error { return nil }) // the test has no audit log
		if harness.RootAdmission() {
			harness.SetWorkspaceRootCheck(boundWorkspaceCheck(policy, admitsBound(b)))
		}
	}
	cs := rehearsalBridgeWith(t, r, wire)
	id := workspaceIDFor(e2eBridge, project)
	wsDir := filepath.Join(r.state, string(id))

	// 0. Chat is offered the project by name: bindable (a clone, a default template and a wired seeder). The rig's Bridge has no OpenCode upstream, so list_catalog itself cannot answer
	// here (it lists native sessions first, UPSTREAM_FAILURE); the source the tool calls is asked directly, and the tool's own filter is pinned in internal/mcp.
	var catalog mcp.ProjectOpenLister
	listed := func() []mcp.CatalogProject { t.Helper(); return catalog.ChatProjects(context.Background()) }
	catalog = chatProjects{b: wsbind.New(cloneRoot, []string{"acme"}, reg, workspace.NewRegistry(r.store), nil), reg: listReg{reg}, tpl: "go-worker", wired: func() bool { return r.ens.seederWired() }}
	if ps := listed(); len(ps) != 1 || (ps[0].Name != "api" || ps[0].State != "bindable") {
		t.Fatalf("the catalog's projects before the create: %v", ps)
	}

	// 1. create_session{project: "api"} (a name, never a path): bound, seeded between the create and the first start, then the session; the answer tells what Chat may be told
	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "rehearsal-proj-0001"})
	sid, _ := created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") {
		t.Fatalf("create_session = %v", created)
	}
	if w, _ := created["workspace"].(map[string]any); w == nil || w["seeded"] != true || w["branch"] != "cirak/nakkas" || w["agent"] != "nakkas" || w["directory"] != "/work/nakkas" || w["can_push"] == true || w["created"] != true || w["id"] != string(id) {
		t.Errorf("the workspace of the answer: %v", created["workspace"])
	}
	// WP5: the rig's clone is a plain `git init` with no origin, which the refresh's checks refuse (and a test must not reach a network): the workspace is still seeded from it, and the answer
	// says in one sentence that the repository could not be refreshed. (The refresh itself is proven with the real git, offline, in internal/projects.)
	if w, _ := created["workspace"].(map[string]any); w == nil || !strings.HasPrefix(fmt.Sprint(w["note"]), "The repository could not be refreshed from its origin just now: ") {
		t.Errorf("the note of the answer: %v", created["workspace"])
	}
	wantRights := "read"
	if rights != "" {
		wantRights = rights
	}
	if created["rights"] != wantRights {
		t.Errorf("the rights of the answer: %v, want %s", created["rights"], wantRights)
	}
	if _, has := created["root"]; has {
		t.Errorf("the project form told a root: %v", created)
	}
	if ps := listed(); len(ps) != 1 || (ps[0].Name != "api" || ps[0].State != "bound") {
		t.Errorf("the catalog's projects after the create: %v", ps)
	}
	if b, _ := os.ReadFile(filepath.Join(wsDir, "seed")); strings.TrimSpace(string(b)) != "done" {
		t.Fatalf("the seed marker is %q", b)
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "nakkas", "README.md")); err != nil || string(b) != "the api project\n" {
		t.Fatalf("work/README.md: %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(wsDir, "work", "nakkas", ".git", "HEAD")); strings.TrimSpace(string(b)) != "ref: refs/heads/cirak/nakkas" {
		t.Errorf(".git/HEAD says %q", b)
	}
	rec, err := workspace.NewRegistry(r.store).Get(context.Background(), id)
	if err != nil || rec.Binding.Project != "api" || rec.Binding.Remote != "acme/api" || rec.Template != "go-worker" {
		t.Errorf("the record %+v %v", rec, err)
	}
	// HOME-CACHE (D124): the seeded workspace has its cache directory, the seed did not put anything in it, and it is not inside the work tree the seed filled
	cacheDir := docker.CacheDir(r.state, id)
	if es, err := os.ReadDir(cacheDir); err != nil || len(es) != 0 {
		t.Fatalf("the cache of a seeded workspace: %v %v (a directory the seed did not touch)", es, err)
	}
	if strings.HasPrefix(cacheDir, filepath.Join(wsDir, "work")+"/") {
		t.Fatal("the cache is inside the work tree")
	}
	uuid := strings.TrimPrefix(sid, "claudecode:")
	transcript := filepath.Join(wsDir, "claude", "projects", "-work-nakkas", uuid+".jsonl")
	last := func() string {
		b, err := os.ReadFile(transcript)
		if err != nil {
			t.Fatalf("the transcript: %v", err)
		}
		ls := strings.Split(strings.TrimSpace(string(b)), "\n")
		return ls[len(ls)-1]
	}
	prompt := func(cs *sdk.ClientSession, key, text string) {
		t.Helper()
		sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": text, "idempotency_key": key})
		if done := rawait(t, cs, sent["execution_id"].(string)); done["state"] != "completed" {
			t.Fatalf("the execution of %q ended %v", text, done)
		}
	}

	// 2. a prompt that reads a file of the repository: the container sees the project's own file, in /work
	prompt(cs, "rehearsal-proj-0002", "read README.md")
	if l := last(); !strings.Contains(l, "seen 1 earlier turn(s) in /work/nakkas") || !strings.Contains(l, "file says: the api project") {
		t.Fatalf("the first prompt did not read the repository: %s", l)
	}
	// 3. a second prompt sees the first
	prompt(cs, "rehearsal-proj-0003", "again")
	if l := last(); !strings.Contains(l, "seen 2 earlier turn(s) in /work/nakkas") {
		t.Fatalf("the second prompt: %s", l)
	}
	if r.archive {
		// WP4: the session of the bound project's workspace is archived and unarchived (its directory lies under no configured root; the binding's root is admitted instead, at this call)
		if out := rcall(t, cs, "archive_session", map[string]any{"session_id": sid}); out["archived"] != true || out["changed"] != true {
			t.Fatalf("archive_session of a bound project's session: %v", out)
		}
		if out := rcall(t, cs, "unarchive_session", map[string]any{"session_id": sid}); out["changed"] != true {
			t.Fatalf("unarchive_session of a bound project's session: %v", out)
		}
	}
	extra := 0
	if rights == "work" {
		// a work run in the seeded workspace: it changes a file of the repository and commits it (the pinned body check accepted the seeded workspace, or Start would have refused), the
		// next prompt sees the commit, and the project's own clone, which only the seed read, is untouched
		prompt(cs, "rehearsal-proj-0010", "commit a change")
		if l := last(); !strings.Contains(l, "changed=true committed=true") {
			t.Fatalf("the work run did not change the repository and commit: %s", l)
		}
		prompt(cs, "rehearsal-proj-0011", "last commit")
		if l := last(); !strings.Contains(l, "last commit: a change by the run") {
			t.Fatalf("the next prompt does not see the commit: %s", l)
		}
		if b, _ := os.ReadFile(filepath.Join(wsDir, "work", "nakkas", "README.md")); string(b) != "the api project\nchanged by the run\n" {
			t.Errorf("the workspace's README.md: %q", b)
		}
		if b, _ := os.ReadFile(filepath.Join(project, "README.md")); string(b) != "the api project\n" {
			t.Errorf("the project's own clone changed: %q", b)
		}
		if got := rcall(t, cs, "get_session", map[string]any{"session_id": sid}); got["rights"] != "work" {
			t.Errorf("get_session: %v", got)
		}
		extra = 2
		// the same workspace has the cache of D124: a run downloads a module, it lands in the workspace's cache directory and not in the repository the seed made
		prompt(cs, "rehearsal-proj-0013", "download a module")
		if l := last(); !strings.Contains(l, "downloaded=true") {
			t.Fatalf("the work run could not write the cache of the seeded workspace: %s", l)
		}
		if _, err := os.Stat(filepath.Join(cacheDir, "go-mod", "example.com", "m@v1.0.0", "go.mod")); err != nil {
			t.Fatalf("the module is not in the workspace's cache directory: %v", err)
		}
		if _, err := os.Stat(filepath.Join(wsDir, "work", "example.com")); err == nil {
			t.Fatal("the cache reached the repository")
		}
		if b, _ := os.ReadFile(filepath.Join(wsDir, "seed")); strings.TrimSpace(string(b)) != "done" {
			t.Errorf("the seed marker after a cache write is %q", b)
		}
		extra = 3
	}
	if err := os.WriteFile(filepath.Join(wsDir, "work", "scratch.txt"), []byte("kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantCreates := 1 // a work template has an egress proxy: its container is the second create, made once for the workspace
	if rights == "work" {
		wantCreates = 2
	}
	if r.creates() != wantCreates {
		t.Errorf("%d container creates, want %d", r.creates(), wantCreates)
	}

	// 4. the Bridge restarts: the same workspace, seeded once (the marker and the file written after the seed are still there), and the third prompt continues the session
	r.boot(t)
	r.ens.useACL(uint32(os.Getuid()), r.p.ContainerUID)
	cs2 := rehearsalBridgeWith(t, r, wire)
	prompt(cs2, "rehearsal-proj-0004", "read README.md")
	if l := last(); !strings.Contains(l, fmt.Sprintf("seen %d earlier turn(s) in /work", 3+extra)) || !strings.Contains(l, "file says: the api project") {
		t.Fatalf("after a restart: %s", l)
	}
	if rights == "work" {
		prompt(cs2, "rehearsal-proj-0014", "use the module")
		if l := last(); !strings.Contains(l, "found=true") {
			t.Fatalf("after a restart the cache of the seeded workspace is gone: %s", l)
		}
		prompt(cs2, "rehearsal-proj-0012", "last commit")
		if l := last(); !strings.Contains(l, "last commit: a change by the run") {
			t.Fatalf("after a restart the commit is gone: %s", l)
		}
		if got := rcall(t, cs2, "get_session", map[string]any{"session_id": sid}); got["rights"] != "work" {
			t.Errorf("get_session after a restart: %v", got)
		}
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "scratch.txt")); err != nil || string(b) != "kept\n" {
		t.Errorf("a restart seeded the workspace again: %q %v", b, err)
	}
	if r.creates() != wantCreates {
		t.Errorf("a restart made %d container creates, want %d", r.creates(), wantCreates)
	}
}
