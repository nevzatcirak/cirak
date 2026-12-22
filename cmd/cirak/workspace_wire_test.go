package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
		if !errors.As(err, &we) || we.Reason == "" {
			t.Errorf("the refusal is not a closed workspace error: %v", err)
		}
	}
}

func TestARestartFindsTheRecordedWorkspacesAndTheSameBridgeIdentity(t *testing.T) {
	env, state, sock := wireEnv(t, nil)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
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
