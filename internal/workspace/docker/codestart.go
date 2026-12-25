package docker

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ADR-038 A1 CS2: code-server starts on demand. The first connection of a running workspace whose template enables `apps.code_server` starts it, once: an exec of the wrapper's
// `serve-code <idle-seconds>` in the workspace's own container, started like every exec of the provider (the three calls the engine allows), recorded as the runner's own so that it is
// never an attached human by itself. The exec prints one line, `ready`, when code-server answers on its loopback port, and its stream stays open for as long as code-server runs: the end of
// the stream is the end of code-server (the wrapper stops it after the template's idle time with nothing connected, or the container stopped). Connections that arrive while it starts wait
// for the same start; one that fails is the closed reason `workspace_code_server_start`, and the next connection tries again.
//
// Why an exec of the wrapper and not the agent: the agent (cirak-ws-agent) answers questions about the workspace for the lifecycle and has a protocol of its own; code-server is a
// long-lived server that needs supervision (a process group, a stop on idle) and nothing of the agent's. The wrapper already does the supervision for the Claude runs and the relay, and
// it can be given a command line with one input, the idle time.
//
// What a terminal inside code-server can read: it runs as the container's own user, in the workspace's /work, with the environment of the wrapper's closed list (PATH, HOME, LANG and the
// two proxy variables when the workspace has the egress proxy), and none of the profile's secrets is in its ENVIRONMENT. Its FILES are another matter (reviews #1745 and #1746, P2-1):
// the profile's secrets are read-only binds of the CONTAINER, made at create (`profileMounts`, `/run/secrets/<name>`), not of one exec, so a terminal in the editor, which runs as the
// container's user, can read every one of them that the container user can read: the Claude OAuth token, a GitHub token, the OpenCode password, and a seeded .credentials.json under
// /home/ws/.claude; and two more binds of the same kind: /home/ws/.config/opencode/opencode.json, the profile's OpenCode configuration with every secret reference replaced by its VALUE
// (renderOpenCode), so a provider key of the profile is readable from the terminal just as OpenCode reads it, and /home/ws/.gitconfig, the profile's git identity (no secret). That is the set the runs and the agent in the same container read (A2 section 5: the container user reads them), so the editor adds the human at the console as
// one more reader of them. It reads and writes /work, its own settings in CodeDataDir, and /tmp; it reaches the network only through the workspace's proxy and its allow list. It shares
// the container's memory and process limits with the harness (the template's cpus, memory_mib and pids), so a runaway editor is bounded by the same cgroup, not by a new one.

const (
	// codeStartWait bounds how long a connection waits for the start (the wrapper's own bound is 60 s; this adds the exec calls).
	codeStartWait = 90 * time.Second
	// codeStreamMax bounds the bytes taken off the wrapper's stream before `ready`: a wrapper that prints more is not the wrapper.
	codeStreamMax = 4 << 10
)

// codeRun is one start of code-server in one workspace.
type codeRun struct {
	ready chan struct{} // closed when the start has an answer: err is then set (nil when code-server answers)
	ended chan struct{} // closed when the wrapper's exec ended: code-server is not running
	err   error
}

func codeStartFailed() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonCodeStart}
}

// codeIdleSeconds is the template's idle time for code-server, in seconds.
func codeIdleSeconds(t workspace.Template) int {
	m := t.Apps.CodeServerIdleMinutes
	if m <= 0 {
		m = workspace.DefaultCodeServerIdleMinutes
	}
	return m * 60
}

// CodeServeBody is the whole exec body that starts code-server: the wrapper's `serve-code` with the idle time, the workspace's /work, no terminal, no input, and a closed environment
// (the proxy's variables when the workspace has the proxy, nothing else).
func CodeServeBody(idleSeconds int, env []string) ExecBody {
	return ExecBody{AttachStdout: true, AttachStderr: true, Env: append([]string{}, env...), WorkingDir: containerWork, Cmd: []string{WrapperPath, "serve-code", strconv.Itoa(idleSeconds)}}
}

// ensureCodeServer makes sure code-server runs in the workspace, starting it when it does not, and returns when it answers or the start failed. One start at a time per workspace:
// a connection that arrives meanwhile waits for the same one.
func (p *Provider) ensureCodeServer(ctx context.Context, id workspace.ID, t workspace.Template) error {
	p.csMu.Lock()
	run := p.cs[id]
	if run != nil {
		select {
		case <-run.ended:
			run = nil
		default:
		}
	}
	if run == nil {
		run = &codeRun{ready: make(chan struct{}), ended: make(chan struct{})}
		if p.cs == nil {
			p.cs = map[workspace.ID]*codeRun{}
		}
		p.cs[id] = run
		go p.startCodeServer(id, t, run)
	}
	p.csMu.Unlock()
	select {
	case <-run.ready:
		return run.err
	case <-ctx.Done():
		return unavailable()
	}
}

// codeServerGone forgets a workspace's start (its container stopped or is being deleted): the next connection starts it again.
func (p *Provider) codeServerGone(id workspace.ID) {
	p.csMu.Lock()
	delete(p.cs, id)
	p.csMu.Unlock()
}

func (p *Provider) startCodeServer(id workspace.ID, t workspace.Template, run *codeRun) {
	ctx, cancel := context.WithTimeout(context.Background(), codeStartWait)
	fail := func() {
		run.err = codeStartFailed()
		p.csMu.Lock()
		if p.cs[id] == run {
			delete(p.cs, id) // the next connection starts afresh
		}
		p.csMu.Unlock()
		close(run.ready)
		close(run.ended)
	}
	var env []string
	if px, err := p.hasProxy(ctx, id); err == nil && px {
		env = ProxyEnv(id)
	}
	eid, err := p.eng.CreateExec(ctx, ContainerName(id), CodeServeBody(codeIdleSeconds(t), env))
	if err != nil {
		cancel()
		fail()
		return
	}
	p.ownAdd(eid) // the exec exists from here: never an attached human, running or ended
	conn, br, err := p.eng.StartExec(ctx, eid)
	if err != nil {
		p.relayKeep(eid)
		p.ownDrop(eid)
		cancel()
		fail()
		return
	}
	_ = conn.SetDeadline(time.Now().Add(codeStartWait))
	var seen bytes.Buffer
	errReady := errors.New("ready")
	derr := demux(br, func(stream byte, b []byte) error {
		if stream != 1 {
			return nil // stderr: never read
		}
		if seen.Len()+len(b) > codeStreamMax {
			return errors.New("docker: the wrapper printed too much")
		}
		seen.Write(b)
		if bytes.Equal(seen.Bytes(), []byte(wsrun.CodeReady)) {
			return errReady
		}
		return nil
	})
	cancel()
	if !errors.Is(derr, errReady) { // the stream ended or broke before `ready`: the start failed
		_ = conn.Close()
		p.relayKeep(eid)
		p.ownDrop(eid)
		fail()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	close(run.ready) // run.err stays nil
	// from here the stream is only waited on: its end is the end of code-server
	go func() {
		_ = demux(br, func(byte, []byte) error { return nil })
		_ = conn.Close()
		p.relayKeep(eid) // first in the kept set, then out of the running one: there is no moment it is neither
		p.ownDrop(eid)
		p.csMu.Lock()
		if p.cs[id] == run {
			delete(p.cs, id)
		}
		p.csMu.Unlock()
		close(run.ended)
	}()
}

// codeOpenAdd and codeOpenN count the connections an open editor holds (the relay's connections to code-server's port): they are use. An open editor keeps the workspace: Attached
// reports them, so the lifecycle's idle stop (ADR-038 6.1) does not stop a workspace somebody is editing in; a code-server nobody is connected to is not counted, and the wrapper stops
// it after the template's idle time.
func (p *Provider) codeOpenAdd(id workspace.ID, d int) {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	if p.codeN == nil {
		p.codeN = map[workspace.ID]int{}
	}
	p.codeN[id] += d
	if p.codeN[id] <= 0 {
		delete(p.codeN, id)
	}
}

func (p *Provider) codeOpenN(id workspace.ID) int {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	return p.codeN[id]
}
