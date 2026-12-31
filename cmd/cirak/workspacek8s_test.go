package main

import (
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

const k8sWS = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"

type specSpawner struct{ got *runner.Spec }

func (s specSpawner) Start(sp runner.Spec) (runner.Child, error) {
	*s.got = sp
	return nil, errors.New("recorded")
}

// K8S-6 (task #2660): the router hands a run its host directory, <state>/<id>/work or below; the pod knows the same tree as /work. The Kubernetes spawner is given the pod's path, and a
// directory that is not the workspace's own is refused before the spawner is asked.
func TestTheKubernetesSpawnerIsGivenThePodsPath(t *testing.T) {
	state := "/var/lib/cirak/ws"
	var got runner.Spec
	m := kubeDirSpawner{inner: specSpawner{&got}, work: filepath.Join(state, k8sWS, "work")}
	for dir, want := range map[string]string{
		state + "/" + k8sWS + "/work":       "/work",
		state + "/" + k8sWS + "/work/a/b":   "/work/a/b",
		state + "/" + k8sWS + "/work/coder": "/work/coder",
	} {
		got = runner.Spec{}
		if _, err := m.Start(runner.Spec{Dir: dir, Path: "/x"}); err == nil || err.Error() != "recorded" || got.Dir != want || got.Path != "/x" {
			t.Errorf("%s: %v %q", dir, err, got.Dir)
		}
	}
	for _, dir := range []string{state + "/" + k8sWS + "/claude", state + "/" + k8sWS + "/workx", state + "/" + k8sWS + "/work/../claude", "/tmp", "rel", state + "/" + k8sWS + "/work/"} {
		got = runner.Spec{}
		var refusal runner.StartRefusal
		if _, err := m.Start(runner.Spec{Dir: dir}); !errors.As(err, &refusal) || refusal.StartRefusedWord() != workspace.ReasonPath || got.Dir != "" {
			t.Errorf("%q: %v (the spawner got %q)", dir, err, got.Dir)
		}
	}
}

// The lifecycle starts a bound Kubernetes workspace only when the registry says its seed is done (DQ-2633-2 (a): the marker is the registry's); a workspace that is not bound keeps the
// older rule (not held unless copying). The seeder starts its pod below the lifecycle, so the guard never stands in the seed's way.
func TestTheKubernetesStartGuardReadsTheRegistry(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	other := workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	for _, id := range []workspace.ID{k8sWS, other} {
		if err := st.PutWorkspace(ctx, overlay.WorkspaceRecord{ID: string(id), Template: "t", Root: "/r/" + string(id) + "/p", State: "stopped", Project: "p", ProjectRemote: "o/p", RootIno: 7, CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(1, 0).UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	bound := func(context.Context) (map[workspace.ID]bool, error) { return map[workspace.ID]bool{k8sWS: true}, nil }
	g := kubeSeedStartGuard(st, bound)
	if g(ctx, k8sWS) == nil {
		t.Error("a bound workspace without a seed starts")
	}
	if err := g(ctx, other); err != nil {
		t.Errorf("an unbound workspace without a seed: %v", err)
	}
	if err := st.SetWorkspaceSeed(ctx, k8sWS, "copying", 2, []string{"coder"}); err != nil {
		t.Fatal(err)
	}
	if g(ctx, k8sWS) == nil {
		t.Error("a copying seed starts")
	}
	if err := st.SetWorkspaceSeed(ctx, k8sWS, "done", 2, []string{"coder"}); err != nil {
		t.Fatal(err)
	}
	if err := g(ctx, k8sWS); err != nil {
		t.Errorf("a done seed: %v", err)
	}
	if err := st.SetWorkspaceSeed(ctx, string(other), "copying", 0, nil); err != nil {
		t.Fatal(err)
	}
	if g(ctx, other) == nil {
		t.Error("an unbound copying seed starts")
	}
	if g(ctx, "ws_x") == nil || kubeSeedStartGuard(st, func(context.Context) (map[workspace.ID]bool, error) { return nil, errors.New("x") })(ctx, other) == nil {
		t.Error("an invalid ID or an unreadable bound set starts")
	}
}

// The runtime of the kubernetes provider is built from the pod's service account (a fake tree here): the API server from KUBERNETES_SERVICE_HOST and _PORT, the CA and the token from
// their files. Building it reads the CA and contacts nothing.
func TestTheKubernetesRuntimeIsBuiltFromTheServiceAccount(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("the API server was contacted: %s", r.URL) }))
	defer srv.Close()
	sa := t.TempDir()
	if err := os.WriteFile(filepath.Join(sa, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sa, "token"), []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(realDir(t), "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	env := kubernetesStartupEnv(t, map[string]string{"CIRAK_WORKSPACE_STATE_DIR": state})
	s, ts, err := workspaceStartupFull(env, os.Geteuid(), workspaceDeps{})
	if err != nil {
		t.Fatal(err)
	}
	u := srv.Listener.Addr().String()
	host, port, _ := net.SplitHostPort(u)
	d := workspaceDeps{serviceAccount: sa, clusterEnv: map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}}
	rt, err := openWorkspaceRuntime(env, os.Geteuid(), s, ts, d)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if rt.Provider().Kind() != "kubernetes" || rt.Ensurer() == nil || rt.life == nil {
		t.Fatalf("%v", rt.Provider().Kind())
	}
	if _, err := openWorkspaceRuntime(env, os.Geteuid(), s, ts, workspaceDeps{serviceAccount: sa}); err == nil {
		t.Error("a runtime without the cluster's address")
	}
	if _, err := openWorkspaceRuntime(env, os.Geteuid(), s, ts, workspaceDeps{serviceAccount: t.TempDir(), clusterEnv: d.clusterEnv}); err == nil {
		t.Error("a runtime without the CA")
	}
}
