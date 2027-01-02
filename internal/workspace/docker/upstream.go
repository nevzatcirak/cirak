package docker

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A3 UP2: the Upstream of OpenCode and of code-server is one exec per connection, in the workspace's own container, of the wrapper's `relay <port>` (UP1). The exec runs as the
// container's own user, has no terminal and no environment, and uses only the three exec calls the engine already allows; the connection is the upgraded stream: bytes written go to the
// relay's stdin as they are, and the relay's stdout comes out of the daemon's 8-byte-header frames. Nothing in production sets ExecRelay, so OpenCode and code-server stay refused until W7
// shows the daemon's exec behaviour (A3 section 5): UNVERIFIED live that closing the stream ends the exec's stdin and that a finished exec stays listed or is forgotten.

const (
	// RelayCap is how many relay connections one workspace may hold at once: the forwarder's own bound (64), kept here too so a caller of Upstream other than the forwarder cannot exceed it.
	RelayCap = 64
	// relayIDsKept bounds the set of exec ids of relay execs that ended. A running relay's id is in the runner's own set; this one keeps it ours afterwards, so a daemon that forgets a
	// finished instance (an inspect that fails counts as a human, 6.1) never makes a relay one.
	relayIDsKept = 512
	// appsRecheck is how long the answer of the apps volume's pin check is kept for relay connections (review #1575 P2-1): the check hashes the whole volume.
	appsRecheck = 60 * time.Second
	// relayQueueMax bounds the bytes taken off the daemon's stream and not yet read: the stream is not read further until the reader has caught up. A frame is appended after the wait, so
	// a relay that writes one large frame can leave relayQueueMax plus that frame (at most maxMuxFrame, 1 MiB; the wrapper's own are 32 KiB) unread per connection, 64 connections per
	// workspace (review #1580 P3-3).
	relayQueueMax = 256 << 10
)

func relayBusy() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonRelayBusy}
}

// relayBody is the whole exec body of a relay: fixed but for the port, which is one of the two of the closed list.
func relayBody(port int) ExecBody {
	return ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Env: []string{}, WorkingDir: "/", Cmd: []string{WrapperPath, "relay", strconv.Itoa(port)}}
}

// relayUpstream is the Upstream of this provider for one port of the closed list ({OpenCodePort, CodeServerPort}); any other port makes an Upstream that refuses.
func (p *Provider) relayUpstream(port int) func(ctx context.Context, id workspace.ID) (net.Conn, error) {
	if port != OpenCodePort && port != CodeServerPort {
		return func(context.Context, workspace.ID) (net.Conn, error) { return nil, notBuilt() }
	}
	return func(ctx context.Context, id workspace.ID) (net.Conn, error) {
		outer := ctx // the start of code-server has its own bound, longer than one call's
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		r, err := p.known(ctx, id)
		if err != nil {
			return nil, err
		}
		// D96 item 3: the wrapper only comes from the pinned read-only volume, so a template with no app (no volume) has no relay
		tpl, ok := p.cfg.Templates.Lookup(r.Template)
		if !ok || !hasApps(tpl.Apps) {
			return nil, refuseApps()
		}
		if err := p.checkAppsOncePerMinute(tpl); err != nil {
			return nil, err
		}
		if err := p.verify(ctx); err != nil {
			return nil, err
		}
		c, err := p.eng.InspectContainer(ctx, ContainerName(id))
		if err != nil {
			return nil, fail(err)
		}
		if stateOf(c.State.Status) != workspace.StatusRunning {
			return nil, unavailable()
		}
		if port == CodeServerPort && !tpl.Apps.CodeServer {
			return nil, refuseApps() // only a template that enables code-server has it started (item 1)
		}
		if port == CodeServerPort { // ADR-038 A1 CS2: code-server starts on the first connection, once; a connection that arrives meanwhile waits for the same start
			sctx, scancel := context.WithTimeout(outer, codeStartWait)
			err := p.ensureCodeServer(sctx, id, tpl)
			scancel()
			if err != nil {
				return nil, err
			}
		}
		if !p.relayTake(id) {
			return nil, relayBusy()
		}
		eid, err := p.eng.CreateExec(ctx, ContainerName(id), relayBody(port))
		if err != nil {
			p.relayFree(id)
			return nil, fail(err)
		}
		p.ownAdd(eid) // the exec exists from here: never an attached human, running or ended
		conn, br, err := p.eng.StartExec(ctx, eid)
		if err != nil {
			p.relayKeep(eid)
			p.ownDrop(eid)
			p.relayFree(id)
			return nil, fail(err)
		}
		if port == CodeServerPort {
			p.codeOpenAdd(id, 1)
		}
		return newRelayConn(conn, br, func() {
			if port == CodeServerPort {
				p.codeOpenAdd(id, -1)
			}
			p.relayKeep(eid) // first in the kept set, then out of the running one: there is no moment it is neither
			p.ownDrop(eid)
			p.relayFree(id)
		}), nil
	}
}

// relayTake reserves a slot of the workspace's relay connections; relayFree gives it back.
func (p *Provider) relayTake(id workspace.ID) bool {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	if p.relayN == nil {
		p.relayN = map[workspace.ID]int{}
	}
	if p.relayN[id] >= RelayCap {
		return false
	}
	p.relayN[id]++
	return true
}

func (p *Provider) relayFree(id workspace.ID) {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	if p.relayN[id] > 0 {
		p.relayN[id]--
	}
	if p.relayN[id] == 0 {
		delete(p.relayN, id)
	}
}

func (p *Provider) relayOpen(id workspace.ID) int {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	return p.relayN[id]
}

// relayKeep remembers an exec id of a relay that ended, oldest out first once relayIDsKept are held.
func (p *Provider) relayKeep(eid string) {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	if p.relaySet == nil {
		p.relaySet = map[string]struct{}{}
	}
	if _, ok := p.relaySet[eid]; ok {
		return
	}
	p.relaySet[eid] = struct{}{}
	p.relayQ = append(p.relayQ, eid)
	for len(p.relayQ) > relayIDsKept {
		delete(p.relaySet, p.relayQ[0])
		p.relayQ = p.relayQ[1:]
	}
}

func (p *Provider) relayKept() int {
	p.relayMu.Lock()
	defer p.relayMu.Unlock()
	return len(p.relaySet)
}

// appsStamp is the answer of one pin check and when it was made.
type appsStamp struct {
	at  time.Time
	err error
}

// checkAppsOncePerMinute is checkApps for the relay's connections (review #1575 P2-1). CheckVolume reads and hashes the whole apps volume, and the code gate makes one connection per
// HTTP request, so a check per connection would walk the volume for every request. Create, Start and the Claude spawner check the pin once per workspace or run (unchanged); a relay
// connection reuses the answer, a success and a refusal alike, for appsRecheck. Fail closed: a refusal is never turned into an acceptance without a new check, a clock that went back
// is a new check, and the lock is held during the check so connections that arrive meanwhile wait for the one walk instead of making their own. What the cache cannot see is a
// volume that changes within the minute: the directory was checked once, when the Bridge started (checkAppsDir: the Bridge's own, read-only, not group-writable), and is not re-checked here.
func (p *Provider) checkAppsOncePerMinute(tpl workspace.Template) error {
	// the key is everything the check asks of the volume: its directory, the pin, and which apps are enabled (each adds an entrypoint to look for), review #1580 P3-2
	key := fmt.Sprintf("%s\x00%s\x00%t%t%t%t", p.cfg.AppsDir, tpl.Apps.Volume, tpl.Apps.CodeServer, tpl.Apps.Agent, tpl.Apps.ClaudeCLI, tpl.Apps.OpenCode)
	p.appsMu.Lock()
	defer p.appsMu.Unlock()
	now := p.cfg.Now()
	if s, ok := p.appsSeen[key]; ok {
		if age := now.Sub(s.at); age >= 0 && age < appsRecheck {
			return s.err
		}
	}
	err := p.checkApps(tpl)
	if p.appsSeen == nil {
		p.appsSeen = map[string]appsStamp{}
	}
	p.appsSeen[key] = appsStamp{at: now, err: err}
	return err
}

// relayConn is the net.Conn over an upgraded exec stream: reads are the relay's stdout frames, writes are the relay's stdin. Reads take bytes from one queue under one lock, so any number
// of readers lose none (review #1575 P3-1). When the stream ends by itself (the relay exited, or the stream was not understood) the daemon connection is closed and the slot freed
// without the caller's help; the bytes already taken off the stream stay readable to their end.
type relayConn struct {
	conn net.Conn
	end  func()

	once    sync.Once
	endOnce sync.Once

	mu     sync.Mutex
	cond   *sync.Cond
	q      [][]byte
	qBytes int
	ended  bool // the stream ended: endErr is its end (nil is a clean end)
	endErr error
	closed bool // the caller's Close
	rdl    time.Time
	timer  *time.Timer // wakes the readers when the read deadline passes
}

func newRelayConn(conn net.Conn, br io.Reader, end func()) *relayConn {
	c := &relayConn{conn: conn, end: end}
	c.cond = sync.NewCond(&c.mu)
	go func() {
		err := demux(br, func(stream byte, p []byte) error {
			if stream != 1 || len(p) == 0 { // the relay's stderr (a refused command line) is never passed on
				return nil
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			for c.qBytes >= relayQueueMax && !c.closed {
				c.cond.Wait()
			}
			if c.closed {
				return net.ErrClosed
			}
			c.q = append(c.q, p)
			c.qBytes += len(p)
			c.cond.Broadcast()
			return nil
		})
		if err == net.ErrClosed {
			err = nil
		}
		c.mu.Lock()
		c.ended, c.endErr = true, err
		c.cond.Broadcast()
		c.mu.Unlock()
		_ = c.conn.Close()
		c.release()
	}()
	return c
}

func (c *relayConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if c.closed {
			return 0, net.ErrClosed
		}
		if len(c.q) > 0 {
			n := copy(p, c.q[0])
			c.q[0] = c.q[0][n:]
			if len(c.q[0]) == 0 {
				c.q = c.q[1:]
			}
			c.qBytes -= n
			c.cond.Broadcast() // the stream's reader may go on
			return n, nil
		}
		if c.ended {
			if c.endErr != nil {
				return 0, c.endErr
			}
			return 0, io.EOF
		}
		if !c.rdl.IsZero() && !time.Now().Before(c.rdl) {
			return 0, os.ErrDeadlineExceeded
		}
		c.cond.Wait()
	}
}

func (c *relayConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return 0, net.ErrClosed
	}
	return c.conn.Write(p)
}

// Close ends the stream (the relay sees its stdin end and exits, closing its own side), frees the slot and forgets the running exec; a second Close is the first one's answer.
func (c *relayConn) Close() error {
	var err error
	c.once.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.timer != nil {
			c.timer.Stop()
		}
		c.cond.Broadcast()
		c.mu.Unlock()
		err = c.conn.Close()
		c.release()
	})
	return err
}

func (c *relayConn) release() { c.endOnce.Do(c.end) }

func (c *relayConn) LocalAddr() net.Addr  { return c.conn.LocalAddr() }
func (c *relayConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }

func (c *relayConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	return c.SetWriteDeadline(t)
}

// SetReadDeadline sets the deadline of the reads that are waiting now and of the next ones; a timer wakes the waiting readers when it passes, and is stopped explicitly (no defer in a loop).
func (c *relayConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rdl = t
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if !t.IsZero() && !c.closed {
		if d := time.Until(t); d > 0 {
			c.timer = time.AfterFunc(d, func() {
				c.mu.Lock()
				c.cond.Broadcast()
				c.mu.Unlock()
			})
		}
	}
	c.cond.Broadcast()
	return nil
}

func (c *relayConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }
