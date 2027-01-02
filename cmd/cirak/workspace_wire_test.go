package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WIRE-1a (task #1508, ADR-038 W7 DQ-1, D89): the Bridge accepts a complete Docker configuration and builds the provider, the registry and the Claude spawner router
// from it. Every check of the startup stays: this file pins what changed (the acceptance), what the runtime is made of, and the rule of the router: a run in a
// workspace goes to that workspace's container and a path inside the state directory is never started on the host.

func wireEnv(t *testing.T, extra map[string]string) (func(string) string, string, string) {
	t.Helper()
	state := filepath.Join(realDir(t), "state")
	env, sock := dockerStartupEnv(t, state, filepath.Join(realDir(t), "overlay"))
	return func(k string) string {
		if v, ok := extra[k]; ok {
			return v
		}
		return env(k)
	}, state, sock
}

func TestADockerConfigurationThatPassesEveryCheckIsAccepted(t *testing.T) {
	env, _, sock := wireEnv(t, nil)
	uid := os.Geteuid()
	s, ts, err := workspaceStartupFull(env, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
	if err != nil {
		t.Fatalf("a complete docker configuration: %v", err)
	}
	if s.Provider != "docker" || ts == nil {
		t.Fatalf("settings %+v templates %v", s, ts)
	}
	if _, ok := ts.Lookup("go-worker"); !ok {
		t.Error("the loaded templates are not handed on")
	}
	// the host provider is unchanged: no templates, no runtime
	if hs, hts, err := workspaceStartupFull(wsEnv(t, "", "-", nil), uid, prodWorkspaceDeps()); err != nil || hs.Provider != "host" || hts != nil {
		t.Fatalf("host: %+v %v %v", hs, hts, err)
	}
}

func TestEveryRefusalOfTheStartupStaysARefusal(t *testing.T) {
	env, _, sock := wireEnv(t, nil)
	uid := os.Geteuid()
	good := goodSocketFS(sock, 1005)
	none := netFor("", "")
	for name, tc := range map[string]struct {
		deps workspaceDeps
		want string
	}{
		"a root-owned socket":        {workspaceDeps{fs: goodSocketFS(sock, 0), procNet: none}, "daemon_socket"},
		"the Bridge's own socket":    {workspaceDeps{fs: goodSocketFS(sock, uint32(uid)), procNet: none}, "daemon_socket"},
		"H1, OpenCode as the Bridge": {workspaceDeps{fs: good, procNet: netFor(tcpLine(0, lo4, "0A", uint32(uid)), "")}, "H1"},
	} {
		if _, _, err := workspaceStartupFull(env, uid, tc.deps); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the state directory inside the overlay directory
	nested, _, _ := wireEnv(t, map[string]string{"CIRAK_OVERLAY_DIR": "/"})
	if _, _, err := workspaceStartupFull(nested, uid, workspaceDeps{fs: good, procNet: none}); err == nil || !strings.Contains(err.Error(), "state_dir") {
		t.Errorf("a state directory inside the overlay directory: %v", err)
	}
}

func TestConfigCheckSaysTheDockerProviderIsWired(t *testing.T) {
	env, _, sock := wireEnv(t, nil)
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspaceWith(rep, env, os.Geteuid(), workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
	if rep.refused != 0 || !strings.Contains(out.String(), "workspace provider docker") || strings.Contains(out.String(), "workspace provider host") {
		t.Fatalf("refused %d: %q", rep.refused, out.String())
	}
}

// ---- the runtime ----

func wireRuntime(t *testing.T) (*workspaceRuntime, string) {
	t.Helper()
	env, state, sock := wireEnv(t, nil)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, state)
	uid := os.Geteuid()
	deps := workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}
	s, ts, err := workspaceStartupFull(env, uid, deps)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := openWorkspaceRuntime(env, uid, s, ts, deps)
	if err != nil {
		t.Fatalf("the runtime: %v", err)
	}
	return rt, state
}

func TestTheRuntimeIsTheDockerProviderOverARegistryInTheStateDirectory(t *testing.T) {
	rt, state := wireRuntime(t)
	defer rt.Close()
	if rt.Provider().Kind() != "docker" {
		t.Errorf("kind %q", rt.Provider().Kind())
	}
	recs, err := rt.Registry().List(context.Background())
	if err != nil || len(recs) != 0 {
		t.Fatalf("a new registry: %v %v", recs, err)
	}
	// the bridge identity (the label List matches) is a private regular file of the state directory
	fi, err := os.Lstat(filepath.Join(state, bridgeIDFile))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v %v", bridgeIDFile, fi, err)
	}
	// a run in a container is capped: the runner's default without CIRAK_CLAUDE_RUN_MAX
	if rt.RunMax() != 15*time.Minute {
		t.Errorf("run cap %v", rt.RunMax())
	}
	// OpenCode per workspace stays refused with a closed reason (WIRE-2): the provider was built without it
	if _, err := rt.Provider().OpenCode(context.Background(), "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"); err == nil {
		t.Error("OpenCode in a docker workspace is not refused")
	} else {
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonOpenCodeNotWired {
			t.Errorf("the refusal is not a closed workspace error: %v", err)
		}
	}
}

func TestARestartFindsTheRecordedWorkspacesAndTheSameBridgeIdentity(t *testing.T) {
	env, state, sock := wireEnv(t, nil)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, state)
	uid := os.Geteuid()
	deps := workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}
	open := func() *workspaceRuntime {
		s, ts, err := workspaceStartupFull(env, uid, deps)
		if err != nil {
			t.Fatal(err)
		}
		rt, err := openWorkspaceRuntime(env, uid, s, ts, deps)
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	first := open()
	id1 := first.BridgeID()
	rec := workspace.Record{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "go-worker", Root: "/srv/r", Status: workspace.StatusStopped, CreatedAt: nowForTest(), UpdatedAt: nowForTest()}
	if err := first.Registry().Put(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	first.Close()
	first.Close() // closing twice is harmless
	second := open()
	defer second.Close()
	if second.BridgeID() != id1 {
		t.Errorf("the identity changed across a restart: %q %q", id1, second.BridgeID())
	}
	got, err := second.Registry().Get(context.Background(), rec.ID)
	if err != nil || got.Template != "go-worker" || got.Status != workspace.StatusStopped {
		t.Fatalf("the record after a restart: %+v %v", got, err)
	}
}

func TestTheStoreAdapterKeepsWhatTheProviderDoesNotKnow(t *testing.T) {
	rt, _ := wireRuntime(t)
	defer rt.Close()
	ctx := context.Background()
	rec := workspace.Record{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Template: "go-worker", Root: "/srv/r", Status: workspace.StatusRunning, CreatedAt: nowForTest(), UpdatedAt: nowForTest(), Profile: "default", ProfileVersion: 2, ProfileFiles: []string{"a"}}
	if err := rt.Registry().Put(ctx, rec); err != nil {
		t.Fatal(err)
	}
	// the template state (TW1) is written by another part and is never wiped by a status change of the provider
	recs, err := rt.store.WorkspaceRecords()
	if err != nil || len(recs) != 1 {
		t.Fatalf("%v %v", recs, err)
	}
	r := recs[0]
	r.TemplateVersion, r.Options, r.AsksAgain = 3, []string{"tool:a"}, []string{"tool:b"}
	if err := rt.store.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	rec.Status, rec.UpdatedAt = workspace.StatusStopped, rec.UpdatedAt.Add(time.Minute)
	if err := rt.Registry().Put(ctx, rec); err != nil {
		t.Fatal(err)
	}
	recs, _ = rt.store.WorkspaceRecords()
	if len(recs) != 1 || recs[0].TemplateVersion != 3 || len(recs[0].Options) != 1 || len(recs[0].AsksAgain) != 1 || recs[0].State != "stopped" {
		t.Fatalf("template state after a status change: %+v", recs)
	}
	got, _ := rt.Registry().Get(ctx, rec.ID)
	if got.Profile != "default" || got.ProfileVersion != 2 || len(got.ProfileFiles) != 1 {
		t.Errorf("the profile state: %+v", got)
	}
}

// ---- the router ----

type markSpawner struct{ name string }

func (m markSpawner) Start(runner.Spec) (runner.Child, error) { return nil, errors.New(m.name) }

func TestTheRouterSendsAWorkspaceDirectoryToItsContainerAndNothingElseInTheStateDirectory(t *testing.T) {
	const state = "/var/lib/cirak/ws-state"
	const id = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	got := map[workspace.ID]int{}
	r := newWorkspaceRouter(state, markSpawner{"host"}, func(w workspace.ID) (runner.Spawner, error) {
		got[w]++
		return markSpawner{"ws:" + string(w)}, nil
	})
	which := func(dir string) string {
		_, err := r.Start(runner.Spec{Path: "/x", Dir: dir})
		if err == nil {
			return "none"
		}
		return err.Error()
	}
	if w := which(state + "/" + id + "/work"); w != "ws:"+id {
		t.Errorf("the work directory: %s", w)
	}
	if w := which(state + "/" + id + "/work/proj/sub"); w != "ws:"+id {
		t.Errorf("below the work directory: %s", w)
	}
	if w := which("/srv/repos/proj"); w != "host" {
		t.Errorf("a host root: %s", w)
	}
	if w := which("/var/lib/cirak/ws-state-other/x"); w != "host" {
		t.Errorf("a sibling whose name starts like the state directory: %s", w)
	}
	// inside the state directory but not a workspace's work directory: never the host
	for _, dir := range []string{state, state + "/", state + "/" + id, state + "/" + id + "/claude", state + "/" + id + "/claude/projects", state + "/" + id + "/workX",
		state + "/junk/work", state + "/ws_short/work", state + "/" + id + "/work/../claude", state + "/x/../" + id + "/work", state + "//" + id + "/work", state + "/workspaces.json", state + "/../escape/work", state + "/../ws-state/" + id + "/work/../../../x", "/srv/../var/lib/cirak/ws-state/" + id + "/work", "/var/lib/cirak/./ws-state/" + id + "/work"} {
		if w := which(dir); w != errRouterRefused.Error() {
			t.Errorf("%q went to %q, want the refusal", dir, w)
		}
	}
	if got[workspace.ID(id)] != 2 {
		t.Errorf("the container spawner was asked %d times, want 2 (the two valid directories): %v", got[workspace.ID(id)], got)
	}
}

func TestTheRouterRefusesWhenTheWorkspaceHasNoSpawner(t *testing.T) {
	const state = "/var/lib/cirak/ws-state"
	r := newWorkspaceRouter(state, markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) {
		return nil, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAppsVolume}
	})
	_, err := r.Start(runner.Spec{Path: "/x", Dir: state + "/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/work"})
	if err == nil || strings.Contains(err.Error(), "host") {
		t.Fatalf("a workspace without a spawner: %v", err)
	}
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonAppsVolume {
		t.Errorf("the closed reason is lost: %v", err)
	}
}

func TestTheRouterIsOffForTheHostProvider(t *testing.T) {
	if got := workspaceSpawnerFor(nil, markSpawner{"host"}); got.(markSpawner).name != "host" {
		t.Errorf("without a runtime the host spawner is used as is: %v", got)
	}
}

func nowForTest() time.Time { return time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC) }

func TestTheBridgeIdentityFileIsReadOnlyWhenItIsExactlyAPrivateFileOfThisUser(t *testing.T) {
	dir := realDir(t)
	id, err := ensureBridgeID(dir)
	if err != nil || !bridgeIDPattern.MatchString(id) {
		t.Fatalf("made: %q %v", id, err)
	}
	if again, err := ensureBridgeID(dir); err != nil || again != id {
		t.Fatalf("read back: %q %v", again, err)
	}
	p := filepath.Join(dir, bridgeIDFile)
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBridgeID(dir); err == nil {
		t.Error("a group-readable identity file is accepted")
	}
	_ = os.Remove(p)
	if err := os.WriteFile(p, []byte("not hex, not 32 bytes at all......"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBridgeID(dir); err == nil {
		t.Error("a malformed identity file is accepted")
	}
	_ = os.Remove(p)
	if err := os.Symlink("/etc/hostname", p); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBridgeID(dir); err == nil {
		t.Error("a linked identity file is followed")
	}
}

// ---- F1516-FIX-A (task #1523, review #1518 of PR #1516) ----

// P1-1: the single-user runner hands the spawner RESOLVED run directories. A state_dir that is a link must not make `<id>/work` and `<id>/claude` look like a host path.
func TestASymlinkedStateDirectoryIsResolvedOnceAndNeverRoutesToTheHost(t *testing.T) {
	env, state, sock := wireEnv(t, nil)
	real := state + "-real"
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, real)
	if err := os.Symlink(real, state); err != nil {
		t.Fatal(err)
	}
	uid := os.Geteuid()
	deps := workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}
	s, ts, err := workspaceStartupFull(env, uid, deps)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := openWorkspaceRuntime(env, uid, s, ts, deps)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	const id = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	host := markSpawner{"host"}
	sp := rt.Spawner(host)
	which := func(dir string) string {
		_, err := sp.Start(runner.Spec{Path: "/x", Dir: dir})
		if err == nil {
			return "none"
		}
		return err.Error()
	}
	resolved, _ := filepath.EvalSymlinks(real)
	for name, dir := range map[string]string{"resolved claude": resolved + "/" + id + "/claude", "resolved state": resolved, "the link spelling's claude": state + "/" + id + "/claude", "the link spelling": state} {
		if w := which(dir); w != errRouterRefused.Error() {
			t.Errorf("%s (%s) went to %q, want the refusal", name, dir, w)
		}
	}
	// a work directory, in either spelling, is never the host's: the resolved one is asked of the provider (unknown workspace: a closed error), the link spelling is refused
	for name, dir := range map[string]string{"resolved work": resolved + "/" + id + "/work", "link work": state + "/" + id + "/work"} {
		if w := which(dir); w == "host" || w == "none" {
			t.Errorf("%s went to %q", name, w)
		}
	}
	if w := which(resolved + "/" + id + "/work"); !strings.Contains(w, workspace.ReasonUnknown) {
		t.Errorf("the resolved work directory did not reach the provider: %q", w)
	}
	if which("/srv/repos/proj") != "host" {
		t.Error("a host root no longer goes to the host")
	}
	if rt.StateDir() != resolved {
		t.Errorf("the runtime's state directory %q is not the resolved one %q", rt.StateDir(), resolved)
	}
}

// P2-1: a read-only ingress validates the workspace settings and builds nothing: no file, no lock.
func TestAReadOnlyStartValidatesTheWorkspaceSettingsAndBuildsNothing(t *testing.T) {
	env, state, sock := wireEnv(t, nil)
	deps := workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}
	rt, err := startWorkspaces(env, os.Geteuid(), deps, true)
	if err != nil || rt != nil {
		t.Fatalf("read-only: %v %v", rt, err)
	}
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Errorf("a read-only start touched the state directory: %v", err)
	}
	// the same read-only start still refuses what the writer refuses
	if _, err := startWorkspaces(env, os.Geteuid(), workspaceDeps{fs: goodSocketFS(sock, 0), procNet: netFor("", "")}, true); err == nil {
		t.Error("a read-only start accepted a root-owned socket")
	}
	// a writer takes the lock; a read-only start next to it neither fails nor changes anything
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	pinState(t, state)
	w, err := startWorkspaces(env, os.Geteuid(), deps, false)
	if err != nil || w == nil {
		t.Fatalf("writer: %v %v", w, err)
	}
	defer w.Close()
	if r, err := startWorkspaces(env, os.Geteuid(), deps, true); err != nil || r != nil {
		t.Errorf("a read-only start beside the writer: %v %v", r, err)
	}
}

// P2-2: only the single-user Claude mode takes the router; with the two-user mode a run would start on the host, so it is refused until DQ-4 is decided.
func TestDockerWithTheTwoUserClaudeModeIsRefused(t *testing.T) {
	_, _, sock := wireEnv(t, nil)
	deps := workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}
	for name, tc := range map[string]struct {
		extra   map[string]string
		refused bool
	}{
		"claude off":              {nil, false},
		"two_user with a command": {map[string]string{"CIRAK_CLAUDE_COMMAND": "/opt/claude/bin/claude"}, true},
		"explicit two_user":       {map[string]string{"CIRAK_CLAUDE_COMMAND": "/opt/claude/bin/claude", "CIRAK_CLAUDE_MODE": "two_user"}, true},
		"single_user":             {map[string]string{"CIRAK_CLAUDE_COMMAND": "/opt/claude/bin/claude", "CIRAK_CLAUDE_MODE": "single_user"}, false},
	} {
		env, _, _ := wireEnv(t, tc.extra)
		_, err := workspaceStartupWith(env, os.Geteuid(), deps)
		if tc.refused != (err != nil) {
			t.Errorf("%s: refused=%v err=%v", name, tc.refused, err)
		}
		if tc.refused && (!strings.Contains(err.Error(), "single_user") || !strings.Contains(err.Error(), "D95 item 4") || strings.Contains(err.Error(), "DQ-4")) {
			t.Errorf("%s: the refusal does not say why: %v", name, err)
		}
	}
	// the host provider is not touched by the rule
	if _, err := workspaceStartupWith(wsEnv(t, "", "-", map[string]string{"CIRAK_CLAUDE_COMMAND": "/opt/claude/bin/claude"}), os.Geteuid(), deps); err != nil {
		t.Errorf("host with a two-user Claude: %v", err)
	}
}

// P3-1: an empty or relative directory is never a host run in the router, and a state directory of "/" is refused at startup.
func TestTheRouterRefusesAnEmptyOrRelativeDirectoryAndStartupRefusesARootStateDirectory(t *testing.T) {
	r := newWorkspaceRouter("/var/lib/cirak/ws-state", markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) { return markSpawner{"ws"}, nil })
	for _, dir := range []string{"", ".", "rel/x", "work", ".."} {
		if _, err := r.Start(runner.Spec{Path: "/x", Dir: dir}); err == nil || err.Error() != errRouterRefused.Error() {
			t.Errorf("Dir %q: %v", dir, err)
		}
	}
	env, _, sock := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_STATE_DIR": "/", "CIRAK_OVERLAY_DIR": ""})
	_, err := workspaceStartupWith(env, os.Geteuid(), workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
	if err == nil || !strings.Contains(err.Error(), "must not be /") {
		t.Errorf("state_dir /: %v", err)
	}
}

// P3-2: the identity file is never seen empty or half written, and a crash leaves no zero-byte file to refuse.
func TestTheBridgeIdentityIsMadeCompleteOrNotAtAll(t *testing.T) {
	dir := realDir(t)
	const n = 16
	ids := make(chan string, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func() {
			id, err := ensureBridgeID(dir)
			ids <- id
			errs <- err
		}()
	}
	first := ""
	for i := 0; i < n; i++ {
		id, err := <-ids, <-errs
		if err != nil {
			t.Fatalf("a concurrent start: %v", err)
		}
		if first == "" {
			first = id
		} else if id != first {
			t.Fatalf("two identities: %q %q", first, id)
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != bridgeIDFile {
		t.Errorf("leftovers beside the identity file: %v", ents)
	}
}

// P3-4: a link is never followed, even to a file that would otherwise be accepted (the earlier test linked to a file refused for its mode).
func TestAnIdentityFileThatIsALinkToAGoodFileIsRefused(t *testing.T) {
	dir, other := realDir(t), realDir(t)
	good := filepath.Join(other, "good")
	if err := os.WriteFile(good, []byte("0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(good, filepath.Join(dir, bridgeIDFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBridgeID(dir); err == nil {
		t.Error("a link to a good identity file is followed")
	}
}

// the identity file is the only name of its inode: a second hard link (the file shared with another place) is refused
func TestAnIdentityFileWithAnotherHardLinkIsRefused(t *testing.T) {
	dir := realDir(t)
	if _, err := ensureBridgeID(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, bridgeIDFile), filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureBridgeID(dir); err == nil {
		t.Error("an identity file with two names is accepted")
	}
}

// WIRE-1b: the runtime hands out the ensurer over its own provider, with the lifecycle's templated roots.
func TestTheRuntimeHasAnEnsurerForItsTemplatedRoots(t *testing.T) {
	rt, _ := wireRuntime(t)
	defer rt.Close()
	if rt.Ensurer() == nil || rt.Ensurer().bridge != rt.BridgeID() || rt.Ensurer().state != rt.StateDir() {
		t.Fatalf("ensurer %+v", rt.Ensurer())
	}
	if len(rt.Ensurer().roots) != 1 {
		t.Errorf("roots %v: the lifecycle's one templated root is expected", rt.Ensurer().roots)
	}
}

// ADR-038 A3 UP2, changed by A1 CS2: the exec relay is built in the provider and selected in exactly one place of the Bridge: the code-server key (workspace.code_server_exec_relay, off by
// default), in workspaceruntime.go, for code-server only. OpenCode stays refused (workspace_opencode_not_wired, D95). A change that wires it elsewhere is a change of this test, with the
// review that goes with it.
var execRelayField = regexp.MustCompile(`\bExecRelay\b`)

func TestNoProductionCodeSelectsTheExecRelay(t *testing.T) {
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		n := strings.Count(string(b), "ExecRelay")
		if e.Name() == "workspaceruntime.go" {
			// exactly the code-server place: the key's value, the one field set from it, and no other mention
			// OC-C1 (ADR-038 A19 part 3): the second place, for OpenCode, behind its own key workspace.opencode_in_workspaces (off by default): one mention more
			if n != 3 || !strings.Contains(string(b), "docker.CodeServerConfig{ExecRelay: true}") || !strings.Contains(string(b), "if s.CodeServerExecRelay {") ||
				!strings.Contains(string(b), "docker.OpenCodeConfig{ExecRelay: true}") || !strings.Contains(string(b), "if s.OpenCodeInWorkspaces {") {
				t.Errorf("%s selects the exec relay in more than the code-server place (%d mentions)", e.Name(), n)
			}
			continue
		}
		if n != 0 {
			t.Errorf("%s selects the exec relay", e.Name())
		}
	}
	// the claim is about the whole Bridge, not only this directory (review #1746 P3-5): outside the provider's own package, the field is named nowhere else
	root := "../../"
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || p == root+"internal/workspace/docker" || p == root+"cmd/cirak" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if execRelayField.Match(b) { // the provider's field CodeServerConfig.ExecRelay, not the setting's names (CodeServerExecRelay, EnvCodeServerExecRelay)
			t.Errorf("%s mentions ExecRelay: the exec relay is selected in cmd/cirak/workspaceruntime.go only", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// WIRE-1d (task #1584, D97 item 1): the Claude harness finds the sessions of the registered workspaces in `<state_dir>/<id>/work` and `<state_dir>/<id>/claude`, the state directory as
// the runtime resolved it; a deleted workspace is not one.
func TestTheRuntimeNamesTheDirectoriesOfTheRegisteredWorkspaces(t *testing.T) {
	rt, _ := wireRuntime(t)
	defer rt.Close()
	ctx := context.Background()
	if d, err := rt.WorkspaceDirs(ctx); err != nil || len(d) != 0 {
		t.Fatalf("a new registry: %v %v", d, err)
	}
	for id, st := range map[string]workspace.Status{"ws_aaaaaaaaaaaaaaaaaaaaaaaaaa": workspace.StatusRunning, "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb": workspace.StatusStopped, "ws_cccccccccccccccccccccccccc": workspace.StatusDeleted} {
		rec := workspace.Record{ID: workspace.ID(id), Template: "go-worker", Root: "/srv/r", Status: st, CreatedAt: nowForTest(), UpdatedAt: nowForTest()}
		if err := rt.Registry().Put(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	got, err := rt.WorkspaceDirs(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for _, w := range got {
		// D101 item 1: the record's root travels with it, for the Policy's check of a workspace directory
		if w.Work != rt.StateDir()+"/"+w.ID+"/work" || w.Claude != rt.StateDir()+"/"+w.ID+"/claude" || w.ID == "ws_cccccccccccccccccccccccccc" || w.Root != "/srv/r" || w.Remote != nil {
			t.Errorf("%+v", w)
		}
	}
	// K8S-7b: on Kubernetes every workspace's directories are its claim's, read through its Remote under the same two paths
	rt.provider = &kubeProvider{}
	got, err = rt.WorkspaceDirs(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	for _, w := range got {
		if r, ok := w.Remote.(kubeRemote); !ok || r.id != workspace.ID(w.ID) || r.work != w.Work || r.claude != w.Claude {
			t.Errorf("%+v", w)
		}
	}
}

func TestMainGivesTheClaudeHarnessTheRegisteredWorkspaces(t *testing.T) {
	// task #1657: through installInto, which also gives it both spellings of the state directory
	if !strings.Contains(readSource(t, "main.go"), "wsrt.installInto(claude)") || !strings.Contains(readSource(t, "workspaceruntime.go"), "c.SetWorkspaces(r.WorkspaceDirs)") {
		t.Error("serve does not hand the registry's workspaces to the Claude harness")
	}
}

// ADR-038 A1 CS2: the key is what turns the editor's exec relay on; unset or "0" leaves code-server unreachable, and nothing else of the configuration changes.
func TestTheCodeServerKeyIsTheOnlyThingThatSelectsTheExecRelay(t *testing.T) {
	if got := codeServerConfig(workspace.Settings{Provider: "docker"}); got != nil {
		t.Fatalf("the key is off: %+v", got)
	}
	got := codeServerConfig(workspace.Settings{Provider: "docker", CodeServerExecRelay: true})
	if got == nil || !got.ExecRelay || got.Upstream != nil || got.Listen != nil {
		t.Fatalf("the key is on: %+v", got)
	}
	s, err := workspace.SettingsFromEnv(func(k string) string {
		return map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker", "CIRAK_WORKSPACE_STATE_DIR": "/s", "CIRAK_WORKSPACE_ARTIFACT_DIR": "/a", "CIRAK_WORKSPACE_TEMPLATES_FILE": "/t.json",
			"CIRAK_WORKSPACE_DOCKER_HOST": "unix:///run/user/1005/docker.sock", "CIRAK_WORKSPACE_CODE_SERVER_EXEC_RELAY": "1"}[k]
	})
	if err != nil || codeServerConfig(s) == nil {
		t.Fatalf("%v %+v", err, s)
	}
}

// SHOW-PROJ (D138): a bound workspace carries its name in the project and its layout (read from `<state_dir>/<id>/layout`, the seeder's own file), for what get_session tells; a workspace of a
// configured root carries neither, and its layout is not read.
func TestTheRuntimeGivesABoundWorkspaceItsNameAndLayout(t *testing.T) {
	rt, _ := wireRuntime(t)
	defer rt.Close()
	ctx := context.Background()
	const one, two, plain, bad = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "ws_cccccccccccccccccccccccccc", "ws_dddddddddddddddddddddddddd"
	for id, b := range map[string]workspace.Binding{one: {Project: "api", Remote: "acme/api", Ino: 7}, two: {Project: "api", Remote: "acme/api", Ino: 7, Workspace: "second"}, plain: {}, bad: {Project: "web", Remote: "acme/web", Ino: 8}} {
		if err := os.MkdirAll(filepath.Join(rt.StateDir(), id), 0o700); err != nil {
			t.Fatal(err)
		}
		root := "/srv/r"
		if b.Project != "" {
			root = "/srv/clones/" + b.Project // a bound record's root is <clone_root>/<project>
		}
		rec := workspace.Record{ID: workspace.ID(id), Template: "go-worker", Root: root, Status: workspace.StatusRunning, CreatedAt: nowForTest(), UpdatedAt: nowForTest(), Binding: b}
		if err := rt.Registry().Put(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rt.StateDir(), two, "layout"), []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rt.StateDir(), bad, "layout"), []byte("seven\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := rt.WorkspaceDirs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][3]any{one: {"api", "main", 1}, two: {"api", "second", 2}, plain: {"", "", 0}, bad: {"web", "main", 0}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for _, w := range got {
		if g := ([3]any{w.Project, w.Workspace, w.Layout}); g != want[w.ID] {
			t.Errorf("%s: %v, want %v", w.ID, g, want[w.ID])
		}
	}
}
