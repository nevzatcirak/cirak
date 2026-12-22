package docker

import (
	"context"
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
		if err := p.checkApps(tpl); err != nil {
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
		return newRelayConn(conn, br, func() {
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

// relayConn is the net.Conn over an upgraded exec stream: reads are the relay's stdout frames, writes are the relay's stdin. When the stream ends by itself (the relay exited, or the
// stream was not understood) the daemon connection is closed and the slot freed without the caller's help; the bytes already taken off the stream stay readable to their end.
type relayConn struct {
	conn net.Conn
	end  func()

	chunks  chan []byte
	done    chan struct{} // closed by the caller's Close
	once    sync.Once
	endOnce sync.Once
	endErr  error // set before chunks is closed: nil is a clean end of the stream

	mu    sync.Mutex
	buf   []byte
	rdl   time.Time
	rdlCh chan struct{} // closed and replaced when the read deadline changes
}

func newRelayConn(conn net.Conn, br io.Reader, end func()) *relayConn {
	c := &relayConn{conn: conn, end: end, chunks: make(chan []byte, 4), done: make(chan struct{}), rdlCh: make(chan struct{})}
	go func() {
		err := demux(br, func(stream byte, p []byte) error {
			if stream != 1 { // the relay's stderr (a refused command line) is never passed on
				return nil
			}
			select {
			case c.chunks <- p:
				return nil
			case <-c.done:
				return net.ErrClosed
			}
		})
		if err == net.ErrClosed {
			err = nil
		}
		c.endErr = err
		close(c.chunks)
		_ = c.conn.Close()
		c.release()
	}()
	return c
}

func (c *relayConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		select {
		case <-c.done:
			return 0, net.ErrClosed
		default:
		}
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		dl, ch := c.rdl, c.rdlCh
		c.mu.Unlock()
		var timeout <-chan time.Time
		if !dl.IsZero() {
			d := time.Until(dl)
			if d <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			t := time.NewTimer(d)
			defer t.Stop()
			timeout = t.C
		}
		select {
		case b, ok := <-c.chunks:
			if !ok {
				if c.endErr != nil {
					return 0, c.endErr
				}
				return 0, io.EOF
			}
			c.mu.Lock()
			c.buf = b
			c.mu.Unlock()
		case <-timeout:
			return 0, os.ErrDeadlineExceeded
		case <-ch:
		case <-c.done:
		}
	}
}

func (c *relayConn) Write(p []byte) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
	}
	return c.conn.Write(p)
}

// Close ends the stream (the relay sees its stdin end and exits, closing its own side), frees the slot and forgets the running exec; a second Close is the first one's answer.
func (c *relayConn) Close() error {
	var err error
	c.once.Do(func() {
		close(c.done)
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

func (c *relayConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.rdl = t
	close(c.rdlCh)
	c.rdlCh = make(chan struct{})
	c.mu.Unlock()
	return nil
}

func (c *relayConn) SetWriteDeadline(t time.Time) error { return c.conn.SetWriteDeadline(t) }
