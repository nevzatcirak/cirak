package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A3 UP2 through the fake daemon: the Upstream of OpenCode and of code-server is one exec of the wrapper's `relay <port>` in the workspace's own container, and the
// connection is the de-multiplexed stream. Nothing in production selects it (no caller sets ExecRelay): OpenCode and code-server stay refused until W7.

// upRig is the exec rig with the apps volume of a template that enables the three apps; relayTo is the listener that answers the container's own loopback ports.
type upRig struct {
	*execRig
	dl *relayDialLog
}

func newUpRig(t *testing.T, mod func(*Config)) *upRig {
	t.Helper()
	r := newExecRig(t, func(c *Config) {
		tree := goodTree()
		c.Templates = appsTemplates(t, digestOf(t, tree), `"claude_cli":true,"agent":true,"code_server":true`)
		c.AppsFS = func(string) fs.FS { return tree }
		if mod != nil {
			mod(c)
		}
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no loopback:", err)
	}
	t.Cleanup(func() { ln.Close() })
	dl := &relayDialLog{to: ln.Addr().String()}
	r.d.Mu.Lock()
	r.d.RelayDial = dl.dial
	r.d.Mu.Unlock()
	go func() { // an echo server: the container's loopback port
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return &upRig{execRig: r, dl: dl}
}

func (r *upRig) up(t *testing.T, port int) net.Conn {
	t.Helper()
	c, err := r.p.relayUpstream(port)(context.Background(), wsA)
	if err != nil {
		t.Fatalf("upstream %d: %v", port, err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func reasonOf(err error) string {
	var we *workspace.Error
	if errors.As(err, &we) {
		return we.Reason
	}
	return ""
}

func TestTheUpstreamIsOneRelayExecAndTheBytesCrossBothWays(t *testing.T) {
	for _, port := range []int{OpenCodePort, CodeServerPort} {
		r := newUpRig(t, nil)
		c := r.up(t, port)
		out := make([]byte, 256<<10)
		_, _ = rand.Read(out)
		go func() { _, _ = c.Write(out) }()
		back := make([]byte, len(out))
		_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
		if _, err := io.ReadFull(c, back); err != nil || !bytes.Equal(back, out) {
			t.Fatalf("port %d: the echo did not come back whole: %v", port, err)
		}
		bodies := r.d.RelayExecs()
		if len(bodies) != 1 {
			t.Fatalf("port %d: %d relay execs", port, len(bodies))
		}
		b := bodies[0]
		cmd := strs(b["Cmd"])
		if len(cmd) != 3 || cmd[0] != WrapperPath || cmd[1] != "relay" || cmd[2] != map[int]string{OpenCodePort: "4096", CodeServerPort: "8080"}[port] {
			t.Errorf("port %d: command %v", port, cmd)
		}
		if b["AttachStdin"] != true || b["AttachStdout"] != true || b["AttachStderr"] != true || b["Tty"] != false || b["WorkingDir"] != "/" || len(strs(b["Env"])) != 0 || len(b) != 7 {
			t.Errorf("port %d: the exec body is not the fixed one: %v", port, b)
		}
		if got := r.dl.calls(); len(got) != 1 || got[0] != "tcp 127.0.0.1:"+map[int]string{OpenCodePort: "4096", CodeServerPort: "8080"}[port] {
			t.Errorf("port %d: dialled %v", port, got)
		}
		_ = c.Close() // the client ends: the relay ends and the exec with it
		ids := relayExecIDs(r.d)
		if len(ids) != 1 {
			t.Fatalf("port %d: relay exec ids %v", port, ids)
		}
		id := ids[0]
		for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if i, err := r.p.eng.InspectExec(context.Background(), id); err == nil && !i.Running && i.ExitCode == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("port %d: the relay exec did not end with 0", port)
			}
		}
		if n := r.p.RefusedCalls(); n != 0 {
			t.Errorf("port %d: the allowlist refused %d calls", port, n)
		}
	}
}

func relayExecIDs(d *fakeDaemon) []string {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	var ids []string
	for id, e := range d.Execs {
		if c := strs(e.Body["Cmd"]); len(c) >= 2 && c[1] == "relay" {
			ids = append(ids, id)
		}
	}
	return ids
}

func TestARelayExecNeverCountsAsAnAttachedHumanWhileItRunsOrAfterItEnded(t *testing.T) {
	for _, forget := range []bool{false, true} {
		r := newUpRig(t, nil)
		r.d.Mu.Lock()
		r.d.ForgetFinished = forget
		r.d.Mu.Unlock()
		c := r.up(t, OpenCodePort)
		if n, rel, err := r.p.Attached(context.Background(), wsA); err != nil || !rel || n != 0 {
			t.Fatalf("forget=%v while it runs: %d %v %v", forget, n, rel, err)
		}
		_ = c.Close()
		time.Sleep(300 * time.Millisecond)
		if n, rel, err := r.p.Attached(context.Background(), wsA); err != nil || !rel || n != 0 {
			t.Errorf("forget=%v after it ended: %d %v %v (a finished instance the daemon forgot is counted as a human)", forget, n, rel, err)
		}
		// the control: an exec nobody here started still counts
		r.d.PlantExec(ContainerName(wsA), 7, true)
		if n, _, _ := r.p.Attached(context.Background(), wsA); n != 1 {
			t.Errorf("forget=%v control: %d, want 1", forget, n)
		}
	}
}

func TestTheOwnSetOfRelayIdsIsBounded(t *testing.T) {
	r := newUpRig(t, nil)
	for i := 0; i < relayIDsKept+50; i++ {
		r.p.relayKeep(strings.Repeat("a", 60) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + "bb")
	}
	if n := r.p.relayKept(); n > relayIDsKept {
		t.Errorf("%d relay ids kept, bound %d", n, relayIDsKept)
	}
}

func TestAStoppedOrUnknownWorkspaceAnswersAClosedReasonAndMakesNoExec(t *testing.T) {
	r := newUpRig(t, nil)
	up := r.p.relayUpstream(OpenCodePort)
	if _, err := up(context.Background(), "ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); reasonOf(err) != workspace.ReasonUnknown {
		t.Errorf("unknown: %v", err)
	}
	if err := r.p.Stop(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	before := len(r.d.RelayExecs())
	_, err := up(context.Background(), wsA)
	if reasonOf(err) != workspace.ReasonUnavailable || reasonOf(err) == workspace.ReasonNotBuilt {
		t.Errorf("stopped: %v", err)
	}
	if len(r.d.RelayExecs()) != before {
		t.Error("an exec was made for a stopped workspace")
	}
}

func TestSixtyFourRelayConnectionsAreServedAndTheSixtyFifthIsRefused(t *testing.T) {
	r := newUpRig(t, nil)
	up := r.p.relayUpstream(OpenCodePort)
	var conns []net.Conn
	for i := 0; i < RelayCap; i++ {
		c, err := up(context.Background(), wsA)
		if err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
		conns = append(conns, c)
	}
	if _, err := up(context.Background(), wsA); reasonOf(err) != workspace.ReasonRelayBusy {
		t.Fatalf("the 65th: %v", err)
	}
	if n := len(r.d.RelayExecs()); n != RelayCap {
		t.Errorf("%d relay execs, want %d (the refused one made none)", n, RelayCap)
	}
	_ = conns[0].Close()
	c, err := up(context.Background(), wsA)
	if err != nil {
		t.Fatalf("after one closed: %v", err)
	}
	conns = append(conns[1:], c)
	for _, c := range conns {
		_ = c.Close()
	}
	if n := r.p.RefusedCalls(); n != 0 {
		t.Errorf("the allowlist refused %d calls", n)
	}
}

func TestAConnectionTheRemoteEndedFreesItsSlotAtOnce(t *testing.T) {
	r := newUpRig(t, func(c *Config) {})
	r.d.Mu.Lock()
	r.d.RelayDial = func(string, string) (net.Conn, error) { a, b := net.Pipe(); _ = b.Close(); return a, nil } // the port answers and hangs up
	r.d.Mu.Unlock()
	up := r.p.relayUpstream(OpenCodePort)
	for i := 0; i < RelayCap+10; i++ { // never Closed by the caller: the end of the stream frees the slot
		c, err := up(context.Background(), wsA)
		if err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("read from a hung-up port")
		}
		for deadline := time.Now().Add(5 * time.Second); r.p.relayOpen(wsA) != 0; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("connection %d: the slot was not freed", i+1)
			}
		}
	}
}

func TestAStreamThatIsNotUnderstoodEndsTheConnectionAndFreesTheSlot(t *testing.T) {
	r := newUpRig(t, nil)
	r.d.Mu.Lock()
	r.d.ExecScript = func(so, se io.Writer, raw io.Writer) int {
		_, _ = raw.Write([]byte{9, 9, 9, 9, 0, 0, 0, 1, 'x'})
		return 0
	}
	r.d.Mu.Unlock()
	c, err := r.p.relayUpstream(OpenCodePort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if n, err := c.Read(make([]byte, 8)); n != 0 || err == nil {
		t.Errorf("read %d %v from a stream that is not the daemon's", n, err)
	}
	for deadline := time.Now().Add(5 * time.Second); r.p.relayOpen(wsA) != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the slot was not freed")
		}
	}
}

func TestTheConnectionHonoursItsDeadlinesAndRefusesUseAfterClose(t *testing.T) {
	r := newUpRig(t, nil)
	c := r.up(t, OpenCodePort)
	_ = c.SetReadDeadline(time.Now().Add(-time.Second))
	_, err := c.Read(make([]byte, 1))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Errorf("a past deadline: %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	if _, err := c.Write([]byte("ok")); err != nil {
		t.Errorf("write: %v", err)
	}
	_ = c.Close()
	if _, err := c.Write([]byte("x")); err == nil {
		t.Error("a write after Close succeeded")
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Error("a read after Close succeeded")
	}
	if err := c.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		t.Errorf("a second Close: %v", err)
	}
}

// D96 item 3: a template that has no app has no volume and no wrapper, so the relay is refused for it, at the connection and at the creation of the workspace.
func TestATemplateWithNoAppIsRefusedForTheRelayAtCreateAndAtTheConnection(t *testing.T) {
	var o *ocFS
	build := func(relay bool) *rig {
		return newRig(t, func(c *Config) {
			o = &ocFS{f: c.FS.(*fakeFS), data: map[string][]byte{}}
			c.OpenCode = &OpenCodeConfig{Rand: &seqReader{}, ProxyImage: proxyImage, WriteNew: o.WriteNew, ExecRelay: relay,
				Listen: func(string, func(context.Context) (net.Conn, error)) (Forwarder, error) {
					return &fakeFwd{path: "/x"}, nil
				}}
		})
	}
	r := build(true)
	_, err := r.p.Create(context.Background(), workspace.Spec{ID: wsA, Template: "go-worker", Root: "/srv/work/proj"})
	if reasonOf(err) != workspace.ReasonAppsVolume {
		t.Errorf("create with the relay on and no app: %v", err)
	}
	r = build(false) // off: unchanged
	if _, err := r.p.Create(context.Background(), workspace.Spec{ID: wsA, Template: "go-worker", Root: "/srv/work/proj"}); err != nil {
		t.Errorf("create with the relay off: %v", err)
	}
	// the connection checks the template of an existing workspace too
	r = build(false)
	if _, err := r.p.Create(context.Background(), workspace.Spec{ID: wsA, Template: "go-worker", Root: "/srv/work/proj"}); err != nil {
		t.Fatal(err)
	}
	_, err = r.p.relayUpstream(OpenCodePort)(context.Background(), wsA) // a workspace made before the rule, or with the relay off at the time
	if reasonOf(err) != workspace.ReasonAppsVolume {
		t.Errorf("connect with no app: %v", err)
	}
}

func TestExecRelayIsOffByDefaultAndCannotBeBothWays(t *testing.T) {
	r := newRig(t, func(c *Config) {
		c.OpenCode = &OpenCodeConfig{Rand: &seqReader{}, ProxyImage: proxyImage, WriteNew: func(string, []byte, os.FileMode) error { return nil }}
		c.CodeServer = &CodeServerConfig{}
	})
	if r.p.cfg.OpenCode.Upstream != nil || r.p.cfg.CodeServer.Upstream != nil {
		t.Error("an Upstream without ExecRelay")
	}
	if _, err := r.p.OpenCode(context.Background(), wsA); reasonOf(err) != workspace.ReasonOpenCodeNotWired && reasonOf(err) != workspace.ReasonUnknown {
		t.Errorf("OpenCode: %v", err)
	}
	up := func(context.Context, workspace.ID) (net.Conn, error) { return nil, errors.New("x") }
	var base Config
	newRig(t, func(c *Config) { base = *c })
	cfgOf := func(mod func(*Config)) error {
		c := base
		mod(&c)
		_, err := New(c)
		return err
	}
	if cfgOf(func(c *Config) {
		c.OpenCode = &OpenCodeConfig{Rand: &seqReader{}, ProxyImage: proxyImage, WriteNew: func(string, []byte, os.FileMode) error { return nil }, ExecRelay: true, Upstream: up}
	}) == nil {
		t.Error("ExecRelay together with an Upstream of the caller's own was accepted")
	}
	if cfgOf(func(c *Config) { c.CodeServer = &CodeServerConfig{ExecRelay: true, Upstream: up} }) == nil {
		t.Error("code-server: ExecRelay together with an Upstream was accepted")
	}
	r = newRig(t, func(c *Config) {
		c.OpenCode = &OpenCodeConfig{Rand: &seqReader{}, ProxyImage: proxyImage, WriteNew: func(string, []byte, os.FileMode) error { return nil }, ExecRelay: true}
		c.CodeServer = &CodeServerConfig{ExecRelay: true}
	})
	if r.p.cfg.OpenCode.Upstream == nil || r.p.cfg.CodeServer.Upstream == nil {
		t.Error("ExecRelay did not set the Upstreams")
	}
}

// The closed list of ports is the wrapper's own: an Upstream for any other port refuses and makes no exec.
func TestAnUpstreamForAnotherPortRefusesAndMakesNoExec(t *testing.T) {
	r := newUpRig(t, nil)
	for _, port := range []int{0, 22, 80, 3128, 4097, 8081, 65535} {
		_, err := r.p.relayUpstream(port)(context.Background(), wsA)
		if reasonOf(err) != workspace.ReasonNotBuilt {
			t.Errorf("port %d: %v", port, err)
		}
	}
	if n := len(r.d.RelayExecs()); n != 0 {
		t.Errorf("%d relay execs for ports that are not in the list", n)
	}
}

// What the relay writes on stderr (a refused command line) is never part of the connection's bytes.
func TestTheRelaysStderrIsNeverPartOfTheConnection(t *testing.T) {
	r := newUpRig(t, nil)
	r.d.Mu.Lock()
	r.d.ExecScript = func(so, se io.Writer, raw io.Writer) int {
		_, _ = se.Write([]byte("STDERRTEXT"))
		_, _ = so.Write([]byte("stdout-bytes"))
		return 0
	}
	r.d.Mu.Unlock()
	c, err := r.p.relayUpstream(OpenCodePort)(context.Background(), wsA)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	b, err := io.ReadAll(c) // the relay's end of stream: EOF, with every byte taken off the stream readable first
	if err != nil || string(b) != "stdout-bytes" {
		t.Errorf("read %q %v", b, err)
	}
}
