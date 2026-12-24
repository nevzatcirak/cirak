package docker

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"net"
	"strings"
	"sync"
	"time"
)

// ADR-038 A4 3.2 (CN2): the bounded helper that runs a login command. One throwaway container of the pinned image on the rootless daemon, its own process idle and its log driver
// `none`; the command runs as one exec with a pseudo-terminal; the stream is read only through the closed reader of connect_reader.go. This file has no HTTP client, no logging call and
// no formatting call: nothing the stream carried can reach a log, an error or a message, and the link is never fetched. No route calls it yet (CN3).

// The states of a connect (the state words of the card, A4 3.3).
const (
	ConnectConnecting  = "connecting"
	ConnectWaitingCode = "waiting_code"
	ConnectStored      = "stored"
	ConnectFailed      = "failed"
	ConnectCancelled   = "cancelled"
	ConnectTimeout     = "timeout"
)

// ErrConnectNotWaiting is the word `connect_not_waiting`: a code or a cancel for a connect that is not the active one, or not at its prompt, or already sent.
var ErrConnectNotWaiting = errors.New("connect_not_waiting")

// ConnectBusyError is `connect_busy`, with the seconds left of the active connect.
type ConnectBusyError struct{ SecondsLeft int }

func (e *ConnectBusyError) Error() string { return "connect_busy" }

// ConnectState is what the read route may show: a word, the link when the CLI printed one that passed, the seconds left, a closed reason word. Never a value.
type ConnectState struct {
	State       string
	Link        string
	SecondsLeft int
	Reason      string
}

// ConnectConfig is the helper's configuration. Shapes are injected (A4 3.5); OnToken receives the token as a []byte it must not keep (the caller of CN3 writes it to the store); Audit
// receives the state words only.
type ConnectConfig struct {
	Image, User, Network, BridgeID string
	IdleCmd                        []string
	Shapes                         ConnectShapes
	Wall                           time.Duration // the hard wall clock (default 10 minutes)
	Idle                           time.Duration // after the prompt (default 120 seconds)
	OnToken                        func(token []byte) error
	Audit                          func(word string)
}

type connectAPI interface {
	CreateConnectContainer(ctx context.Context, name string, body ConnectBody) error
	StartContainer(ctx context.Context, name string) error
	StopContainer(ctx context.Context, name string) error
	DeleteContainer(ctx context.Context, name string) error
	CreateExec(ctx context.Context, container string, body ExecBody) (string, error)
	StartExecTTY(ctx context.Context, id string) (net.Conn, *bufio.Reader, error)
	ListConnectContainers(ctx context.Context) ([]string, error)
}

// Connector runs at most one helper at a time in the whole Bridge.
type Connector struct {
	api connectAPI
	cfg ConnectConfig

	mu       sync.Mutex
	active   bool
	state    ConnectState
	deadline time.Time
	codeSent bool
	cancel   chan struct{}
	code     chan []byte
	wg       sync.WaitGroup
}

// NewConnector returns a connector over the engine (or a fake of it).
func NewConnector(api connectAPI, cfg ConnectConfig) *Connector {
	if cfg.Wall <= 0 {
		cfg.Wall = 10 * time.Minute
	}
	if cfg.Idle <= 0 {
		cfg.Idle = 120 * time.Second
	}
	return &Connector{api: api, cfg: cfg}
}

func (c *Connector) audit(w string) {
	if c.cfg.Audit != nil {
		c.cfg.Audit(w)
	}
}

// State is the current state (the last one, when no connect is active).
func (c *Connector) State() ConnectState {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state
	if c.active {
		if left := int(time.Until(c.deadline).Seconds() + 0.999); left > 0 {
			s.SecondsLeft = left
		}
	}
	return s
}

// Wait returns when the last started connect has ended and its container was removed (for tests and for a Bridge that is closing).
func (c *Connector) Wait() { c.wg.Wait() }

func newConnectName() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "cirak-cn-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])), nil
}

// Sweep removes every container labelled `cirak.connect=1` (an orphan of a crash) and returns how many it removed. The Bridge runs it before it serves the page.
func (c *Connector) Sweep(ctx context.Context) (int, error) {
	names, err := c.api.ListConnectContainers(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		_ = c.api.StopContainer(ctx, name)
		if c.api.DeleteContainer(ctx, name) == nil {
			n++
		}
	}
	return n, nil
}

// Start begins a connect. A second start while one is active is `connect_busy`, not queued. The run goes on after Start returns; its end is read with State.
func (c *Connector) Start(_ context.Context) error {
	body, err := BuildConnectBody(c.cfg.Image, c.cfg.User, c.cfg.BridgeID, c.cfg.Network, c.cfg.IdleCmd)
	if err != nil {
		return err
	}
	name, err := newConnectName()
	if err != nil {
		return err
	}
	c.mu.Lock()
	if c.active {
		left := int(time.Until(c.deadline).Seconds() + 0.999)
		c.mu.Unlock()
		if left < 1 {
			left = 1
		}
		return &ConnectBusyError{SecondsLeft: left}
	}
	c.active, c.codeSent = true, false
	c.deadline = time.Now().Add(c.cfg.Wall)
	c.state = ConnectState{State: ConnectConnecting}
	c.cancel, c.code = make(chan struct{}, 1), make(chan []byte, 1)
	cancel, code := c.cancel, c.code
	c.wg.Add(1)
	c.mu.Unlock()
	c.audit("connect_started")
	go c.run(name, body, cancel, code)
	return nil
}

// Cancel ends the active connect; with none it is `connect_not_waiting`.
func (c *Connector) Cancel() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.active {
		return ErrConnectNotWaiting
	}
	select {
	case c.cancel <- struct{}{}:
	default:
	}
	return nil
}

// SendCode writes the pasted code to the terminal's input, once, and only while the connect is at its prompt. The code is one printable line of at most 256 characters; the caller zeroes
// its own slice. The code is never echoed, logged or returned.
func (c *Connector) SendCode(code []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.active || c.state.State != ConnectWaitingCode || c.codeSent {
		return ErrConnectNotWaiting
	}
	if len(code) == 0 || len(code) > 256 {
		return errors.New("connect_bad_code")
	}
	for _, b := range code {
		if b < 0x20 || b > 0x7e {
			return errors.New("connect_bad_code")
		}
	}
	c.codeSent = true
	c.code <- append(append([]byte(nil), code...), '\n')
	return nil
}

func (c *Connector) finish(state, reason string) {
	c.mu.Lock()
	c.active = false
	c.state = ConnectState{State: state, Reason: reason}
	c.mu.Unlock()
	switch state {
	case ConnectStored:
		c.audit("connect_stored")
	case ConnectFailed:
		c.audit("connect_failed:" + reason)
	case ConnectCancelled:
		c.audit("connect_cancelled")
	case ConnectTimeout:
		c.audit("connect_timeout")
	}
}

func (c *Connector) run(name string, body ConnectBody, cancel <-chan struct{}, code <-chan []byte) {
	defer c.wg.Done()
	ctx, stop := context.WithTimeout(context.Background(), c.cfg.Wall)
	state, reason := c.drive(ctx, name, body, cancel, code)
	stop()
	// whatever happened, the container is removed (AutoRemove does it after the stop; a remove by the Bridge covers the rest), on a context of its own
	rc, done := context.WithTimeout(context.Background(), 15*time.Second)
	_ = c.api.StopContainer(rc, name)
	_ = c.api.DeleteContainer(rc, name)
	done()
	c.finish(state, reason)
}

func (c *Connector) setLink(l string) {
	c.mu.Lock()
	c.state.Link = l
	c.mu.Unlock()
}

func (c *Connector) setWaiting() {
	c.mu.Lock()
	c.state.State = ConnectWaitingCode
	c.mu.Unlock()
	c.audit("connect_waiting")
}

func (c *Connector) drive(ctx context.Context, name string, body ConnectBody, cancel <-chan struct{}, code <-chan []byte) (string, string) {
	if c.api.CreateConnectContainer(ctx, name, body) != nil {
		return ConnectFailed, "helper_create"
	}
	if c.api.StartContainer(ctx, name) != nil {
		return ConnectFailed, "helper_start"
	}
	eid, err := c.api.CreateExec(ctx, name, ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true, Env: connectEnv, Cmd: connectCmd})
	if err != nil {
		return ConnectFailed, "helper_exec"
	}
	conn, br, err := c.api.StartExecTTY(ctx, eid)
	if err != nil {
		return ConnectFailed, "helper_exec"
	}
	defer conn.Close()
	rd := NewConnectReader(c.cfg.Shapes)
	defer rd.Close()
	type chunk struct {
		b   []byte
		err error
	}
	chunks := make(chan chunk, 1)
	quit := make(chan struct{})
	defer close(quit)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := br.Read(buf)
			var cp []byte
			if n > 0 {
				cp = append([]byte(nil), buf[:n]...)
			}
			select {
			case chunks <- chunk{cp, err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	var idle *time.Timer
	var idleC <-chan time.Time
	defer func() {
		if idle != nil {
			idle.Stop()
		}
	}()
	armIdle := func() {
		if idle != nil {
			idle.Stop()
		}
		idle = time.NewTimer(c.cfg.Idle)
		idleC = idle.C
	}
	for {
		select {
		case <-ctx.Done():
			return ConnectTimeout, ""
		case <-idleC:
			return ConnectTimeout, ""
		case <-cancel:
			return ConnectCancelled, ""
		case in := <-code:
			_, werr := conn.Write(in)
			ZeroBytes(in)
			if werr != nil {
				return ConnectFailed, "helper_ended"
			}
			armIdle()
		case ch := <-chunks:
			evs, ferr := rd.Feed(ch.b)
			ZeroBytes(ch.b)
			for i, ev := range evs {
				switch ev.Kind {
				case EventLink:
					c.setLink(ev.Link)
				case EventLinkRefused:
					return ConnectFailed, "link_refused"
				case EventCodePrompt:
					c.setWaiting()
					armIdle()
				case EventToken:
					defer ZeroBytes(ev.Token)
					for _, rest := range evs[i+1:] {
						ZeroBytes(rest.Token)
					}
					if c.cfg.OnToken == nil {
						return ConnectFailed, "no_store"
					}
					if c.cfg.OnToken(ev.Token) != nil {
						return ConnectFailed, "store_failed"
					}
					return ConnectStored, ""
				}
			}
			if ferr != nil {
				return ConnectFailed, "connect_output_too_long"
			}
			if ch.err != nil {
				return ConnectFailed, "helper_ended"
			}
		}
	}
}
