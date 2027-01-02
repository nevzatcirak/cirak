package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// OC-C2 (#3242, D266 (c)): an OpenCode agent of a project is made its OWN workspace (the name is a craft of the list, the workspace's name and its first agent's), and the Bridge reaches that
// workspace's OpenCode through the provider's endpoint.

func TestAnOpenCodeAgentGetsANewWorkspaceOfItsOwnNamedLikeItsAgent(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	r.e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) { return workspace.Endpoint{}, nil }
	if _, _, _, err := r.e.workDirNamed(ctx, seedProject, "", "", ""); err != nil { // main first
		t.Fatal(err)
	}
	r.e.setProjectMaxWorkspaces(func(string) int { return 4 })
	cw := createWorkspaces{e: r.e}
	agent, id, v, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "pkg", "")
	if err != nil || agent == "" || !v.Created || v.Name != agent || v.Agent != agent || v.Dir != "/work/"+agent+"/pkg" {
		t.Fatalf("%q %s %+v %v", agent, id, v, err)
	}
	if w := r.ws.byID[workspace.ID(id)]; w.Binding.Workspace != agent || w.Binding.Project != "api" {
		t.Fatalf("the workspace's record: %+v", w)
	}
	// a second agent is another name in another workspace: never the same container
	agent2, id2, _, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "", "")
	if err != nil || agent2 == agent || id2 == id {
		t.Fatalf("second: %q %s %v (first %q %s)", agent2, id2, err, agent, id)
	}
}

func TestTheOpenCodeAgentIsRefusedWhereTheRoomOrTheEndpointIsMissing(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	cw := createWorkspaces{e: r.e}
	var we *mcp.WorkspaceError
	if _, _, _, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "", ""); !errors.As(err, &we) || we.Reason != "workspace_opencode_not_wired" {
		t.Fatalf("no endpoint source: %v", err)
	}
	r.e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) { return workspace.Endpoint{}, nil }
	if _, _, _, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "", ""); err == nil { // no main yet: a further name is refused with the words of any further name
		t.Fatal("a named workspace next to no main was made")
	}
	if n := len(r.ws.byID); n != 0 {
		t.Fatalf("%d workspaces after a refusal", n)
	}
}

func TestTheNamePickedIsNeverALiveWorkspaceOfTheProjectOrMain(t *testing.T) {
	root := "/srv/clones/api"
	mk := func(name string, st workspace.Status, r string) workspace.Workspace {
		return workspace.Workspace{Root: r, Status: st, Binding: workspace.Binding{Project: "api", Workspace: name}}
	}
	list := []workspace.Workspace{mk("", workspace.StatusRunning, root), mk("turing", workspace.StatusRunning, root), mk("hopper", workspace.StatusDeleted, root), mk("other", workspace.StatusRunning, "/srv/clones/x")}
	got := pickOpenCodeAgentName(list, root, nil, nil)
	if got == "" || got == "main" || got == "turing" {
		t.Fatalf("picked %q", got)
	}
	for i := 0; i < 50; i++ { // a deleted name and another project's name are free again; a live one never
		if n := pickOpenCodeAgentName(list, root, nil, nil); n == "turing" || n == "main" {
			t.Fatalf("picked %q", n)
		}
	}
}

func TestTheClientOfAWorkspacesOpenCodeReadsTheCredentialAndWaitsForTheServer(t *testing.T) {
	dir := t.TempDir()
	sock, pwf := filepath.Join(dir, "opencode.sock"), filepath.Join(dir, "opencode.password")
	if err := os.WriteFile(pwf, []byte("secret-pw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &workspaceEnsurer{}
	e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) {
		return workspace.Endpoint{URL: "unix://" + sock, Credential: pwf}, nil
	}
	old1, old2 := openCodeReady, openCodeReadyStep
	openCodeReady, openCodeReadyStep = 5*time.Second, 20*time.Millisecond
	defer func() { openCodeReady, openCodeReadyStep = old1, old2 }()
	var gotPass atomic.Value
	go func() { // the server starts a moment after the workspace does
		time.Sleep(150 * time.Millisecond)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			return
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, p, _ := r.BasicAuth()
			gotPass.Store(p)
			_, _ = io.WriteString(w, `[]`)
		})}
		go func() { _ = srv.Serve(ln) }()
		time.Sleep(3 * time.Second)
		srv.Close()
	}()
	cl, err := (createWorkspaces{e: e}).OpenCodeClient(context.Background(), "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || cl == nil || gotPass.Load() != "secret-pw" {
		t.Fatalf("%v %v", err, gotPass.Load())
	}
	// an endpoint that is not a socket with a credential, or a credential that cannot be read: closed, no text of the error about the file
	for _, ep := range []workspace.Endpoint{{URL: "http://127.0.0.1:1", Credential: pwf}, {URL: "unix://" + sock}, {URL: "unix://" + sock, Credential: filepath.Join(dir, "nope")}} {
		e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) { return ep, nil }
		_, err := (createWorkspaces{e: e}).OpenCodeClient(context.Background(), "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
		var we *mcp.WorkspaceError
		if !errors.As(err, &we) || we.Reason != "workspace_opencode_not_wired" {
			t.Errorf("%+v: %v", ep, err)
		}
	}
	// a server that never answers is the closed "unavailable" after the wait
	e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) {
		return workspace.Endpoint{URL: "unix://" + filepath.Join(dir, "none.sock"), Credential: pwf}, nil
	}
	openCodeReady = 100 * time.Millisecond
	_, err = (createWorkspaces{e: e}).OpenCodeClient(context.Background(), "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != "workspace_unavailable" {
		t.Errorf("no server: %v", err)
	}
}

// FIX-3248 (#3260) on the real ensurer: a workspace made for an agent is stopped when the create fails, and the same agent's name takes THAT workspace again (started, not created, not another)
func TestAStoppedOpenCodeWorkspaceIsTakenAgainAndNoOtherIsMade(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	r.e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) { return workspace.Endpoint{}, nil }
	r.e.stop = r.ws.Stop
	if _, _, _, err := r.e.workDirNamed(ctx, seedProject, "", "", ""); err != nil {
		t.Fatal(err)
	}
	r.e.setProjectMaxWorkspaces(func(string) int { return 4 })
	cw := createWorkspaces{e: r.e}
	agent, id, v, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "", "")
	if err != nil || !v.Created {
		t.Fatalf("%q %s %+v %v", agent, id, v, err)
	}
	if err := cw.StopOpenCodeAgent(ctx, id); err != nil {
		t.Fatal(err)
	}
	running := func() int {
		n := 0
		for _, w := range r.ws.byID {
			if w.Binding.Workspace == agent && w.Status == workspace.StatusRunning {
				n++
			}
		}
		return n
	}
	if running() != 0 {
		t.Fatal("the workspace of a failed create still runs")
	}
	before := len(r.ws.byID)
	a2, id2, v2, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "", agent)
	if err != nil || a2 != agent || id2 != id || v2.Created || running() != 1 || len(r.ws.byID) != before {
		t.Fatalf("resume: %q %s %+v %v running %d workspaces %d (was %d)", a2, id2, v2, err, running(), len(r.ws.byID), before)
	}
	// a name that is no workspace of the project is never taken, and one that does not have the agent's shape is refused
	for _, bad := range []string{"nobody", "main", "../x", "A B"} {
		if _, _, _, err := cw.ProjectOpenCodeAgent(ctx, seedProject, "", bad); err == nil {
			t.Errorf("%q was resumed", bad)
		}
	}
	if len(r.ws.byID) != before {
		t.Errorf("a refused resume made a workspace: %d", len(r.ws.byID))
	}
}

// P3-2 (L3): two creates at once never take one name, even when both read the same list before either has made its workspace
func TestTwoOpenCodeCreatesAtOnceNeverTakeOneName(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	r.e.openCode = func(context.Context, workspace.ID) (workspace.Endpoint, error) { return workspace.Endpoint{}, nil }
	if _, _, _, err := r.e.workDirNamed(ctx, seedProject, "", "", ""); err != nil {
		t.Fatal(err)
	}
	r.e.setProjectMaxWorkspaces(func(string) int { return 6 })
	r.ws.barrier = newListBarrier() // both callers hold the same (stale) list before either creates
	cw := createWorkspaces{e: r.e}
	var wg sync.WaitGroup
	names := make([]string, 2)
	errs := make([]error, 2)
	for i := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			names[i], _, _, errs[i] = cw.ProjectOpenCodeAgent(ctx, seedProject, "", "")
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || names[0] == names[1] || names[0] == "" {
		t.Fatalf("names %q, errors %v", names, errs)
	}
}
