//go:build linux

package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// WS-DELETE-2 (task #2049, ADR-038 A14 slice 2), REAL-DOCKER: a project workspace with an uncommitted change is exported by the helper container of the real daemon, the export is
// verified, the workspace is removed, and a new one is made in its place. Runs only where the real-Docker cases run (GitHub Actions); skipped everywhere else.

type quietEvidence struct{}

func (quietEvidence) Activity(context.Context, workspace.ID) (wslife.Activity, error) {
	return wslife.Activity{}, nil
}

type sessionsDone struct{ archived int }

func (s *sessionsDone) ArchiveAll(context.Context, workspace.ID) (int, error) {
	s.archived++
	return 1, nil
}
func (*sessionsDone) UnarchiveAll(context.Context, workspace.ID) error       { return nil }
func (*sessionsDone) NotArchived(context.Context, workspace.ID) (int, error) { return 0, nil }

type lineLog struct{ lines []string }

func (l *lineLog) Line(_ context.Context, phase string, x wslife.Line) error {
	l.lines = append(l.lines, phase+":"+x.Transition+":"+x.Outcome+":"+x.Reason)
	return nil
}

// realDeleteWorld is the real-Docker world of the removal cases: a project workspace made through the Bridge with its first run done, delete on, an artifact directory.
func realDeleteWorld(t *testing.T) (r *e2eRig, cs *sdk.ClientSession, art, project, sid string, id workspace.ID, wsDir, name string) {
	t.Helper()
	r = newRealRigApps(t, "apps-rc23")
	art = filepath.Join(filepath.Dir(r.state), "artifacts")
	if err := os.Mkdir(art, 0o700); err != nil {
		t.Fatal(err)
	}
	r.artifacts = art
	r.rebuild(r.apps) // the provider again, with delete on
	cloneRoot := filepath.Join(realDir(t), "clones")
	project = filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(filepath.Join(project, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("the api project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitHere(t, project, "add", "-A")
	gitHere(t, project, "commit", "-q", "-m", "init")
	gitHere(t, project, "branch", "side")
	githome := filepath.Join(realDir(t), "githome")
	if err := os.Mkdir(githome, 0o700); err != nil {
		t.Fatal(err)
	}
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned}}
	wire := func(lc *lifecycleWiring, rt *workspaceRuntime, harness *claudewire.Harness, policy *security.Policy) {
		rt.defaultTemplate = "go-worker"
		b := wsbind.New(cloneRoot, []string{"acme"}, reg, rt.Registry(), nil)
		git, _ := exec.LookPath("git")
		cfg := &projects.Config{CloneRoot: cloneRoot, RegistryDir: githome, CloneMaxBytes: 1 << 30}
		lc.setBindings(rt, b, 4, projectSeeder(rt, cfg, git, os.Getuid()))
		rt.Ensurer().useBindings(b, rt.defaultTemplate, 4, "chat", bindAuditLine)
		if harness.RootAdmission() {
			harness.SetWorkspaceRootCheck(boundWorkspaceCheck(policy, admitsBound(b)))
		}
	}
	cs = rehearsalBridgeWith(t, r, wire)
	id = workspaceIDFor(realBridge, project)
	wsDir = filepath.Join(r.state, string(id))
	name = docker.ContainerName(id)

	created := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-del-0001"})
	sid, _ = created["session_id"].(string)
	if !strings.HasPrefix(sid, "claudecode:") {
		t.Fatalf("create_session = %v", created)
	}
	sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sid, "prompt": "read src/main.go", "idempotency_key": "realdocker-del-0002"})
	if done := rawait(t, cs, sent["execution_id"].(string)); done["state"] != "completed" {
		t.Fatalf("the first run ended %v", done)
	}
	return
}

func TestRealDockerAProjectWorkspaceWithAnUncommittedChangeIsExportedVerifiedRemovedAndMadeAgain(t *testing.T) {
	r, cs, art, project, sid, id, wsDir, name := realDeleteWorld(t)
	// what the person made: a tracked change, a staged file and an untracked file (and an ignored one, which is not kept)
	for p, s := range map[string]string{"README.md": "the api project\nchanged by the agent\n", "staged.txt": "staged\n", "untracked.txt": "not added\n", "src/new.go": "package main // new\n"} {
		if err := os.WriteFile(filepath.Join(wsDir, "work", "main", p), []byte(s), 0o644); err != nil {
			t.Fatalf("the change in /work: %v", err)
		}
	}
	gitHere(t, filepath.Join(wsDir, "work", "main"), "add", "staged.txt")
	gitHere(t, filepath.Join(wsDir, "work", "main"), "branch", "side") // a second branch that exists only in the workspace: the bundle must hold it
	ctx := context.Background()
	if err := r.p.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	aud := &lineLog{}
	sess := &sessionsDone{}
	mgr := wslife.New(wslife.Deps{Config: wslife.Config{ArtifactMaxBytes: 1 << 30}, Controls: r.p, Records: workspace.NewRegistry(r.store), Evidence: quietEvidence{}, Humans: r.p,
		Sessions: sess, Source: r.p.ExportSource(1 << 30), Audit: aud, Deleter: r.p, Manual: true, Kind: "docker", ArtifactDir: art, Now: time.Now, Health: func(context.Context, workspace.ID) error { return nil }})
	if err := mgr.Remove(ctx, id); err != nil {
		t.Fatalf("Remove: %v\naudit: %v", err, aud.lines)
	}

	// the export: four items and a manifest, verified by the code the provider's delete used
	stamps, err := os.ReadDir(filepath.Join(art, string(id)))
	if err != nil || len(stamps) != 1 {
		t.Fatalf("the export directory: %v %v", stamps, err)
	}
	exp := filepath.Join(art, string(id), stamps[0].Name())
	var man struct {
		Files []struct{ Name string } `json:"files"`
	}
	mb, err := os.ReadFile(filepath.Join(exp, "manifest.json"))
	if err != nil || json.Unmarshal(mb, &man) != nil {
		t.Fatalf("the manifest: %v", err)
	}
	var names []string
	for _, f := range man.Files {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "main.untracked.tar,main.work.bundle,main.working-tree.diff,transcripts.tar" && strings.Join(names, ",") != "main.work.bundle,main.working-tree.diff,main.untracked.tar,transcripts.tar" {
		t.Errorf("the export's files: %v", names)
	}
	if out := gitHere2(t, project, "bundle", "list-heads", filepath.Join(exp, "main.work.bundle")); strings.Count(out, "refs/heads/") < 2 || !strings.Contains(out, "refs/heads/side") {
		t.Errorf("the bundle does not hold every branch (the seeded one and side):\n%s", out)
	}
	if d, _ := os.ReadFile(filepath.Join(exp, "main.working-tree.diff")); !strings.Contains(string(d), "+changed by the agent") || !strings.Contains(string(d), "staged.txt") {
		t.Errorf("the diff:\n%s", d)
	}
	un := tarEntries(t, filepath.Join(exp, "main.untracked.tar"))
	if !un["untracked.txt"] || !un["src/new.go"] || un["README.md"] || un["staged.txt"] {
		t.Errorf("the untracked files: %v", un)
	}
	tr := tarEntries(t, filepath.Join(exp, "transcripts.tar"))
	found := false
	for n := range tr {
		if strings.HasSuffix(n, strings.TrimPrefix(sid, "claudecode:")+".jsonl") {
			found = true
		}
	}
	if !found {
		t.Errorf("the transcript of %s is not in the export: %v", sid, tr)
	}

	// removed: no container, no state directory, the sessions archived, the record a tombstone
	if names := strings.Fields(dockerCLI(t, "", "ps", "-a", "--filter", "name=^"+name, "--format", "{{.Names}}")); len(names) != 0 {
		t.Errorf("containers of the removed workspace: %v", names)
	}
	if left := strings.Fields(dockerCLI(t, "", "ps", "-a", "--filter", "label=cirak.workspace="+string(id), "--format", "{{.Names}}")); len(left) != 0 {
		t.Errorf("helper containers left: %v", left)
	}
	if _, err := os.Stat(wsDir); err == nil {
		t.Error("the workspace's state directory is still there")
	}
	if sess.archived != 1 {
		t.Errorf("sessions archived %d times", sess.archived)
	}
	if rec, err := workspace.NewRegistry(r.store).Get(ctx, id); err != nil || rec.Status != workspace.StatusDeleted {
		t.Errorf("the record: %+v %v", rec, err)
	}
	// the export is kept after the workspace is gone
	if _, err := os.Stat(filepath.Join(exp, "main.work.bundle")); err != nil {
		t.Errorf("the export was removed with the workspace: %v", err)
	}

	// a new workspace is made in its place: another id, a container, the project seeded again from the clone
	again := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-del-0003"})
	if s2, _ := again["session_id"].(string); !strings.HasPrefix(s2, "claudecode:") {
		t.Fatalf("create_session after the removal = %v", again)
	}
	sent2 := rcall(t, cs, "send_prompt", map[string]any{"session_id": again["session_id"], "prompt": "read src/main.go", "idempotency_key": "realdocker-del-0004"})
	if done := rawait(t, cs, sent2["execution_id"].(string)); done["state"] != "completed" {
		t.Fatalf("the run in the new workspace ended %v", done)
	}
	nowNames := strings.Fields(dockerCLI(t, "", "ps", "-a", "--filter", "name=^cirak-ws-", "--format", "{{.Names}}"))
	if len(nowNames) != 1 || nowNames[0] == name {
		t.Errorf("the containers of the new workspace: %v (the removed one was %s)", nowNames, name)
	}
}

// startsDuringExport is a Source that, while the real helper container exports, asks the provider (and, through the Bridge, a run) to start the workspace, and then fails the export.
type startsDuringExport struct {
	inner   wslife.Source
	p       *docker.Provider
	id      workspace.ID
	started error
	ranFine bool
}

func (s *startsDuringExport) Export(ctx context.Context, id workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	nk, err := s.inner.Export(ctx, id, emit) // the real export, by the helper container
	s.started = s.p.Start(ctx, s.id)         // a start between the export and the end of the removal
	if err != nil {
		return nk, err
	}
	return nk, errors.New("the removal is made to fail after its export")
}

// FIX-2063, REAL-DOCKER: a start while the removal runs is refused (workspace_busy) and starts no container; a removal that fails leaves the workspace whole (marked no more, startable, its files
// there, its record not deleted); a run in the Bridge afterwards works.
func TestRealDockerAStartDuringARemovalIsRefusedAndAFailedRemovalLeavesTheWorkspaceWhole(t *testing.T) {
	r, cs, art, _, _, id, wsDir, name := realDeleteWorld(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(wsDir, "work", "main", "kept.txt"), []byte("still here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Stop(ctx, id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	src := &startsDuringExport{inner: r.p.ExportSource(1 << 30), p: r.p, id: id}
	mgr := wslife.New(wslife.Deps{Config: wslife.Config{ArtifactMaxBytes: 1 << 30}, Controls: r.p, Records: workspace.NewRegistry(r.store), Evidence: quietEvidence{}, Humans: r.p,
		Sessions: &sessionsDone{}, Source: src, Audit: &lineLog{}, Deleter: r.p, Manual: true, Kind: "docker", ArtifactDir: art, Now: time.Now, Health: func(context.Context, workspace.ID) error { return nil }})
	if err := mgr.Remove(ctx, id); err == nil {
		t.Fatal("the removal that was made to fail succeeded")
	}
	var we *workspace.Error
	if !errors.As(src.started, &we) || we.Reason != workspace.ReasonBusy {
		t.Errorf("a start during the removal: %v, want workspace_busy", src.started)
	}
	if r.p.Removing(id) {
		t.Error("the workspace is still marked after the removal ended")
	}
	if got := strings.Fields(dockerCLI(t, "", "ps", "--filter", "name=^"+name, "--format", "{{.Names}}")); len(got) != 0 {
		t.Errorf("a container of the workspace is running after the refused start: %v", got)
	}
	if b, err := os.ReadFile(filepath.Join(wsDir, "work", "main", "kept.txt")); err != nil || string(b) != "still here\n" {
		t.Errorf("the workspace's files after the failed removal: %q %v", b, err)
	}
	if rec, err := workspace.NewRegistry(r.store).Get(ctx, id); err != nil || rec.Status == workspace.StatusDeleted {
		t.Errorf("the record: %+v %v", rec, err)
	}
	// whole: it starts again, and a run of the Bridge works in it
	if err := r.p.Start(ctx, id); err != nil {
		t.Fatalf("Start after the failed removal: %v", err)
	}
	if got := strings.Fields(dockerCLI(t, "", "ps", "--filter", "name=^"+name, "--format", "{{.Names}}")); len(got) != 1 {
		t.Errorf("the workspace does not run after the failed removal: %v", got)
	}
	sess := rcall(t, cs, "create_session", map[string]any{"harness": "claudecode", "project": "api", "idempotency_key": "realdocker-del-0005"})
	sent := rcall(t, cs, "send_prompt", map[string]any{"session_id": sess["session_id"], "prompt": "read src/main.go", "idempotency_key": "realdocker-del-0006"})
	if done := rawait(t, cs, sent["execution_id"].(string)); done["state"] != "completed" {
		t.Errorf("a run after the failed removal ended %v", done)
	}
}

func gitHere2(t *testing.T, dir string, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return string(b)
}

func tarEntries(t *testing.T, p string) map[string]bool {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]bool{}
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = true
	}
}
