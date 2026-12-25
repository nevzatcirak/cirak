package docker

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A1 slice CS1 (task #1391), the Docker side: code-server inside the workspace, from the read-only volume of VP1, reached only through a per-workspace Unix socket
// `<state_dir>/<id>/code.sock` (the forwarder pattern of ADR-038 7.4). No port is published in any generated spec. How bytes reach code-server's port inside the container
// (Upstream) and how code-server is started there are not built (DESIGN-QUESTIONs): the provider asks for them through the configuration, like W3's OpenCode.

type csRig struct {
	*appsRig
	mu      sync.Mutex
	listens []string // dir + "|" + name of every forwarder opened
	fwds    []*fakeFwd
	dialIDs []workspace.ID // the workspace each Upstream call was made for
	dials   []func(context.Context) (net.Conn, error)
}

func newCSRig(t *testing.T, mod func(*Config, *CodeServerConfig)) *csRig {
	t.Helper()
	cr := &csRig{}
	cr.appsRig = newAppsRig(t, allAppsJSON, func(c *Config) {
		cs := &CodeServerConfig{
			Upstream: func(_ context.Context, id workspace.ID) (net.Conn, error) {
				cr.mu.Lock()
				cr.dialIDs = append(cr.dialIDs, id)
				cr.mu.Unlock()
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			},
			Listen: func(dir, name string, dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
				cr.mu.Lock()
				defer cr.mu.Unlock()
				cr.listens = append(cr.listens, dir+"|"+name)
				cr.dials = append(cr.dials, dial)
				f := &fakeFwd{path: dir + "/" + name}
				cr.fwds = append(cr.fwds, f)
				return f, nil
			},
		}
		if mod != nil {
			mod(c, cs)
		}
		c.CodeServer = cs
	})
	return cr
}

func (c *csRig) running(t *testing.T) {
	t.Helper()
	if _, err := c.p.Create(context.Background(), claudeSpec); err != nil {
		t.Fatal(err)
	}
	if err := c.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
}

func TestCodeServerIsTheWorkspacesOwnSocketForARunningWorkspaceAndNothingElse(t *testing.T) {
	r := newCSRig(t, nil)
	ctx := context.Background()
	_, err := r.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonUnknown) // unknown workspace
	if _, err := r.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	_, err = r.p.CodeServer(ctx, wsA) // created, never started
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	ep, err := r.p.CodeServer(ctx, wsA)
	if err != nil {
		t.Fatal(err)
	}
	want := "unix://" + state + "/" + string(wsA) + "/code.sock"
	if ep.URL != want || ep.Credential != "" {
		t.Fatalf("endpoint %+v, want URL %q and no credential", ep, want)
	}
	for _, bad := range []string{"127.0.0.1", "localhost", "http", "8080"} {
		if strings.Contains(ep.String(), bad) {
			t.Errorf("the endpoint names %q: %s", bad, ep.String())
		}
	}
	// the daemon is the truth: a container that stopped behind the record's back has no endpoint
	r.d.SetState(ContainerName(wsA), "exited")
	_, err = r.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	r.d.SetState(ContainerName(wsA), "running")
	if _, err := r.p.CodeServer(ctx, wsA); err != nil {
		t.Fatalf("running again: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err = r.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
}

func TestCodeServerHasNoEndpointWithoutTheAppTheMechanismOrTheConfiguration(t *testing.T) {
	ctx := context.Background()
	// a template that does not enable code_server
	r := newCSRig(t, nil)
	r.d.ImageStays = true // `plain` has no part of ours, so no main process of ours (IDLE-MAIN)
	if _, err := r.p.Create(ctx, workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "plain"}); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err := r.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonUnknown)
	if len(r.listens) != 0 {
		t.Errorf("a forwarder was opened for a template without code_server: %v", r.listens)
	}
	// the app is enabled but only the agent and the CLI
	r2 := newAppsRig(t, `"agent":true,"claude_cli":true`, func(c *Config) {
		c.CodeServer = &CodeServerConfig{Upstream: func(context.Context, workspace.ID) (net.Conn, error) { return nil, nil }}
	})
	if _, err := r2.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	if err := r2.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err = r2.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonUnknown)
	// no configuration, and a configuration without an Upstream: the mechanism is not built
	r3 := newAppsRig(t, allAppsJSON, nil)
	if _, err := r3.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	if err := r3.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err = r3.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNotBuilt)
	r4 := newAppsRig(t, allAppsJSON, func(c *Config) { c.CodeServer = &CodeServerConfig{} })
	if _, err := r4.p.Create(ctx, claudeSpec); err != nil {
		t.Fatal(err)
	}
	if err := r4.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err = r4.p.CodeServer(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNotBuilt)
}

// The forwarder is the one named code.sock in THIS workspace's directory, it dials the upstream of THIS workspace, and Stop closes it.
func TestTheCodeForwarderIsThisWorkspacesAndStopClosesIt(t *testing.T) {
	r := newCSRig(t, nil)
	r.running(t)
	if _, err := r.p.CodeServer(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.CodeServer(context.Background(), wsA); err != nil { // a second call keeps the open one
		t.Fatal(err)
	}
	if len(r.listens) != 1 || r.listens[0] != state+"/"+string(wsA)+"|code.sock" {
		t.Fatalf("forwarders opened: %v", r.listens)
	}
	if _, err := r.dials[0](context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.dialIDs) != 1 || r.dialIDs[0] != wsA {
		t.Fatalf("the forwarder dialled for %v, want %s", r.dialIDs, wsA)
	}
	if r.fwds[0].isClosed() {
		t.Fatal("closed while the workspace runs")
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if !r.fwds[0].isClosed() {
		t.Error("a stopped workspace keeps its code-server way in")
	}
}

// A workspace with code-server and OpenCode keeps two forwarders: closing one never closes the other.
func TestTheCodeForwarderAndTheOpenCodeForwarderAreSeparate(t *testing.T) {
	r := newCSRig(t, nil)
	r.running(t)
	if _, err := r.p.CodeServer(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	p := r.p
	p.fmu.Lock()
	_, inOC := p.fwds[wsA]
	p.fmu.Unlock()
	if inOC {
		t.Error("the code forwarder was kept among OpenCode's")
	}
	p.closeCodeForwarder(wsA)
	if !r.fwds[0].isClosed() {
		t.Error("closeCodeForwarder did not close it")
	}
}

// No port in any generated spec (7.4): every body the provider sends for a code-server workspace is free of port keys, the container's command is not code-server's own, and
// the command that serves code-server binds the container's loopback, never a published or wildcard address.
func TestNoPortIsPublishedForACodeServerWorkspace(t *testing.T) {
	r := newCSRig(t, nil)
	r.running(t)
	if _, err := r.p.CodeServer(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, q := range r.d.Requests() {
		if len(q.Body) == 0 {
			continue
		}
		n++
		if err := CheckNoPorts(q.Body); err != nil {
			t.Errorf("%s %s sent a body with a port key: %s", q.Method, q.Path, q.Body)
		}
		low := strings.ToLower(string(q.Body))
		for _, bad := range []string{"portbindings", "exposedports", "publishallports", "hostport", ":8080", "8080/tcp"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s %s mentions %q", q.Method, q.Path, bad)
			}
		}
	}
	if n == 0 {
		t.Fatal("no body was inspected")
	}
	cmd := strings.Join(CodeServerCommand(), " ")
	if cmd == "" || !strings.HasPrefix(cmd, CodeServerPath+" ") {
		t.Fatalf("the command is %q, want it to start with the volume's code-server", cmd)
	}
	for _, want := range []string{"--bind-addr 127.0.0.1:8080", "--auth none", "--disable-telemetry", "--disable-file-downloads"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("the command lacks %q: %s", want, cmd)
		}
	}
	for _, bad := range []string{"0.0.0.0", "::", "--socket", "--cert", "--password"} {
		if strings.Contains(cmd, bad) {
			t.Errorf("the command carries %q: %s", bad, cmd)
		}
	}
	// the body builder cannot carry a port at all, with or without the apps volume
	for _, dir := range []string{"", appsDir} {
		raw, _ := json.Marshal(BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", dir))
		if CheckNoPorts(raw) != nil {
			t.Errorf("BuildBody carries a port key: %s", raw)
		}
	}
}

// Start opens the way in for a code-server workspace, so the console can reach it without a call to CodeServer first.
func TestStartOpensTheCodeForwarder(t *testing.T) {
	r := newCSRig(t, nil)
	r.running(t)
	if len(r.listens) != 1 || r.listens[0] != state+"/"+string(wsA)+"|code.sock" {
		t.Fatalf("forwarders opened by Start: %v", r.listens)
	}
	// a template without the app opens none
	r2 := newCSRig(t, nil)
	r2.d.ImageStays = true // `plain` has no part of ours, so no main process of ours (IDLE-MAIN)
	if _, err := r2.p.Create(context.Background(), workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "plain"}); err != nil {
		t.Fatal(err)
	}
	if err := r2.p.Start(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if len(r2.listens) != 0 {
		t.Errorf("a template without code_server opened %v", r2.listens)
	}
}

// Review #1426 P3-2: Delete closes both ways in. A container that stopped without the Bridge's Stop (an OOM, an outside `docker stop`) leaves its listeners open, and a deleted workspace has none.
func TestDeleteClosesTheCodeAndTheOpenCodeForwarderOfTheWorkspace(t *testing.T) {
	var cf []*fakeFwd
	var mu sync.Mutex
	d := newDelRigWith(t, true, 0, func(c *Config) {
		c.CodeServer = &CodeServerConfig{
			Upstream: func(context.Context, workspace.ID) (net.Conn, error) {
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			},
			Listen: func(dir, name string, _ func(context.Context) (net.Conn, error)) (Forwarder, error) {
				mu.Lock()
				defer mu.Unlock()
				f := &fakeFwd{path: dir + "/" + name}
				cf = append(cf, f)
				return f, nil
			},
		}
	})
	ctx := context.Background()
	if err := d.p.ensureCodeForwarder(wsA); err != nil {
		t.Fatal(err)
	}
	if err := d.p.ensureForwarder(wsA); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	oc := append([]*fakeFwd(nil), d.fwds...)
	d.mu.Unlock()
	if len(cf) != 1 || len(oc) != 1 || cf[0].isClosed() || oc[0].isClosed() {
		t.Fatalf("setup: %d code and %d OpenCode forwarders", len(cf), len(oc))
	}
	if err := d.p.Delete(ctx, wsA, d.rcpt); err != nil {
		t.Fatal(err)
	}
	if !cf[0].isClosed() || !oc[0].isClosed() {
		t.Errorf("after Delete: code forwarder closed %v, OpenCode forwarder closed %v", cf[0].isClosed(), oc[0].isClosed())
	}
}

// Review #1427 finding 2 (c): the second close in Stop is for a CodeServer call that lands while the container is still stopping; without it that call leaves a way in to a stopped workspace.
func TestACodeForwarderOpenedWhileStopIsStoppingDoesNotOutliveTheStop(t *testing.T) {
	r := newCSRig(t, nil)
	r.running(t)
	ctx := context.Background()
	r.d.OnStop = func() {
		if _, err := r.p.CodeServer(ctx, wsA); err != nil {
			t.Errorf("the interleaved CodeServer: %v", err)
		}
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.fwds) != 2 {
		t.Fatalf("the interleaving did not happen: %d forwarders", len(r.fwds))
	}
	for i, f := range r.fwds {
		if !f.isClosed() {
			t.Errorf("code forwarder %d is still open after Stop: a stopped workspace has an open way in", i)
		}
	}
}
