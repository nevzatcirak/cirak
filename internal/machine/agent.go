package machine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ErrNoContainerRuntime is the refusal of an agent whose provider is not the container one (D159: a machine that joins runs only containers; ADR-042 14.2). There is no fallback to the host.
var ErrNoContainerRuntime = errors.New(ReasonNoContainerRuntime)

// ErrNotLoopback is the refusal to dial an address that is not on loopback: M1.1 has no TLS, so a signed hello never leaves the computer.
var ErrNotLoopback = errors.New(ReasonNotLoopback)

// RunHandler is the machine's side of a `run` data stream: it is given the workspace, the deadline and the stream, and returns when the run has ended. The machine builds whatever it runs from
// these fields alone, never from bytes the link carries as a command line (section 3). M1.1 has no handler wired in production: the stream is the transport, tested with a stand-in.
type RunHandler func(ctx context.Context, ws workspace.ID, deadline time.Duration, rw io.ReadWriteCloser) error

// Agent is the machine half.
type Agent struct {
	id        string
	key       ed25519.PrivateKey
	p         workspace.Provider
	run       RunHandler
	calls     chan struct{} // at most maxAgentCalls calls run at once
	attachs   chan struct{} // and at most maxAgentAttach data streams are opened at once
	dial      func(ctx context.Context, addr string) (net.Conn, error)
	pinned    ed25519.PublicKey // the key of the server this machine paired with, or nil
	load      func() Load       // the machine's report: sent after the hello and then on its own beat when set (NODE-N3)
	loadEvery time.Duration     // how often (a test shortens it); HeartbeatEvery when zero
	up        func()            // called once the link is up (the hello is sent): the node's Link says "linked"
}

// NewAgent makes an agent. The provider must be the container one: any other (the host provider, none) is ErrNoContainerRuntime, and the agent never starts.
func NewAgent(id string, key ed25519.PrivateKey, p workspace.Provider, run RunHandler) (*Agent, error) {
	if p == nil || p.Kind() != "docker" {
		return nil, ErrNoContainerRuntime
	}
	if !machineIDRE.MatchString(id) || len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("machine: a valid id and key are needed")
	}
	return &Agent{id: id, key: key, p: p, run: run, calls: make(chan struct{}, maxAgentCalls), attachs: make(chan struct{}, maxAgentAttach), dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}, nil
}

func loopbackAddr(addr string) bool {
	h, _, err := net.SplitHostPort(addr)
	ip := net.ParseIP(h)
	return err == nil && ip != nil && ip.IsLoopback()
}

type challengeAnswer struct {
	Challenge string `json:"challenge"`
	ServerSig string `json:"server_sig,omitempty"`
}

// Pin makes the agent check, before it signs a connect, that the server's answer is signed by the key it paired with (ADR-042 M1.2, the pinned key). An agent that is not pinned (M1.1's provisioned
// key) does not check.
func (a *Agent) Pin(server ed25519.PublicKey) { a.pinned = server }

// Serve connects once and serves the control stream until it ends, the context is done or the server closes it. The caller decides whether to connect again.
func (a *Agent) Serve(ctx context.Context, addr string) error {
	if !loopbackAddr(addr) {
		return ErrNotLoopback
	}
	mnonce := randHex(16)
	chal, err := a.challenge(ctx, addr, mnonce)
	if err != nil {
		return err
	}
	conn, br, session, err := a.upgrade(ctx, addr, "/v1/control", map[string]string{
		"X-Cirak-Machine":   a.id,
		"X-Cirak-Challenge": chal,
		"X-Cirak-Sig":       sign(a.key, connectTranscript(a.id, mnonce, chal, addr)),
	})
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-ctx.Done(); _ = conn.Close() }()
	var wmu sync.Mutex
	send := func(f Frame) error {
		b, err := encode(f)
		if err != nil {
			return err
		}
		wmu.Lock()
		defer wmu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(PreAuthTimeout))
		_, err = conn.Write(b)
		return err
	}
	if err := send(Frame{T: tHello, Version: Version, Machine: a.id}); err != nil {
		return err
	}
	if a.up != nil {
		a.up()
	}
	if a.load != nil { // NODE-N3: the machine's report, after the hello and then on its own beat
		go func() {
			every := a.loadEvery
			if every <= 0 {
				every = HeartbeatEvery
			}
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				if l := a.load(); l.valid() {
					if send(Frame{T: tLoad, Load: &l}) != nil {
						cancel()
						return
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	go func() {
		t := time.NewTicker(HeartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if send(Frame{T: tHeartbeat}) != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(HeartbeatLimit))
		f, err := ReadFrame(br, FromServer)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) {
				return nil
			}
			return err // a frame outside the set closes the connection
		}
		switch f.T {
		case tCall:
			if a.calls != nil {
				select {
				case a.calls <- struct{}{}:
				default: // the server asks for more than the machine will run: answered at once, with a closed word, and nothing is started
					if send(Frame{T: tAnswer, ID: f.ID, Code: "UPSTREAM_FAILURE", Reason: ReasonTooManyCalls}) != nil {
						cancel()
					}
					continue
				}
			}
			go func(f Frame) {
				if a.calls != nil {
					defer func() { <-a.calls }()
				}
				res, code, reason := a.handle(ctx, f.Call, f.Args)
				ans := Frame{T: tAnswer, ID: f.ID}
				if code == "" {
					ans.OK, ans.Result = true, res
				} else {
					ans.Code, ans.Reason = code, reason
				}
				if send(ans) != nil {
					cancel()
				}
			}(f)
		case tAttach:
			if a.attachs != nil {
				select {
				case a.attachs <- struct{}{}:
				default:
					continue // the waiting caller times out: that is the refusal
				}
			}
			go func(f Frame) {
				if a.attachs != nil {
					defer func() { <-a.attachs }()
				}
				a.attach(ctx, addr, session, f)
			}(f)
		}
	}
}

// challenge is step one: the nonce and the id go to the server, the challenge comes back.
func (a *Agent) challenge(ctx context.Context, addr, mnonce string) (string, error) {
	body, _ := json.Marshal(map[string]string{"machine": a.id, "nonce": mnonce})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/challenge", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	cl := &http.Client{Timeout: PreAuthTimeout, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return a.dial(ctx, addr) }, DisableKeepAlives: true}}
	resp, err := cl.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("machine: the server refused")
	}
	var ans challengeAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<10)).Decode(&ans); err != nil || !hexRE32.MatchString(ans.Challenge) {
		return "", errors.New("machine: the server refused")
	}
	if a.pinned != nil && !verify(a.pinned, serverTranscript(a.id, mnonce, ans.Challenge, addr), ans.ServerSig) {
		return "", ErrServerNotPinned
	}
	return ans.Challenge, nil
}

// ErrServerNotPinned is the closed refusal of a server that does not sign with the key this machine paired with: a connect is not signed for it.
var ErrServerNotPinned = errors.New("server_key_mismatch")

// upgrade opens a connection and upgrades it to the link protocol.
func (a *Agent) upgrade(ctx context.Context, addr, path string, hdr map[string]string) (net.Conn, *bufio.Reader, string, error) {
	conn, err := a.dial(ctx, addr)
	if err != nil {
		return nil, nil, "", err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", Version)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	_ = conn.SetDeadline(time.Now().Add(PreAuthTimeout))
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, nil, "", err
	}
	br := NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Upgrade") != Version {
		conn.Close()
		return nil, nil, "", errors.New("machine: the server refused")
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, br, resp.Header.Get("X-Cirak-Session"), nil
}

// attach opens the data stream the server asked for and hands it to the run handler.
func (a *Agent) attach(ctx context.Context, addr, session string, f Frame) {
	if a.run == nil || !workspace.ValidID(f.Workspace) {
		return // no stream is opened: the server's OpenRun times out, which is the refusal
	}
	conn, br, _, err := a.upgrade(ctx, addr, "/v1/attach", map[string]string{
		"X-Cirak-Machine": a.id,
		"X-Cirak-Stream":  f.Stream,
		"X-Cirak-Session": session,
		"X-Cirak-Sig":     sign(a.key, attachTranscript(f.Stream, a.id, session)),
	})
	if err != nil {
		return
	}
	defer conn.Close()
	rctx, cancel := context.WithTimeout(ctx, time.Duration(f.DeadlineS)*time.Second)
	defer cancel()
	_ = a.run(rctx, workspace.ID(f.Workspace), time.Duration(f.DeadlineS)*time.Second, &streamConn{Conn: conn, r: br})
}

type idArgs struct {
	ID string `json:"id"`
}

type createArgs struct {
	ID       string `json:"id"`
	Root     string `json:"root"`
	Template string `json:"template"`
	Worker   string `json:"worker,omitempty"`
}

type receiptArgs struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Exported bool   `json:"exported"`
	Ref      string `json:"ref"`
}

type deleteArgs struct {
	ID      string      `json:"id"`
	Receipt receiptArgs `json:"receipt"`
}

// summary is what the machine says of a workspace: closed fields, text only.
type summary struct {
	ID       string `json:"id"`
	Template string `json:"template,omitempty"`
	Worker   string `json:"worker,omitempty"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
}

func summarize(w workspace.Workspace) summary {
	return summary{ID: string(w.ID), Template: w.Template, Worker: w.Worker, Kind: w.Kind, Status: string(w.Status)}
}

func decodeArgs(raw json.RawMessage, v any) bool {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	return strictJSON(raw, v)
}

// handle is the closed set of calls mapped onto the provider. The machine builds the provider's call from the structured fields it validates here; it takes no argv, path to use, image, mount or
// environment from the link (section 3). `root` is the server's path (a key), shape-checked and never opened by the machine.
func (a *Agent) handle(ctx context.Context, call string, raw json.RawMessage) (json.RawMessage, string, string) {
	bad := func() (json.RawMessage, string, string) { return nil, "INVALID_INPUT", ReasonBadArgs }
	fail := func(err error) (json.RawMessage, string, string) {
		var we *workspace.Error
		if errors.As(err, &we) && codeRE.MatchString(we.Code) && reasonRE.MatchString(we.Reason) {
			return nil, we.Code, we.Reason
		}
		return nil, workspace.CodeUpstream, workspace.ReasonUnavailable
	}
	ok := func(v any) (json.RawMessage, string, string) {
		b, err := json.Marshal(v)
		if err != nil || len(b) > MaxFrame-512 {
			return nil, workspace.CodeUpstream, workspace.ReasonUnavailable
		}
		return b, "", ""
	}
	switch call {
	case CallCreate:
		var c createArgs
		if !decodeArgs(raw, &c) || !workspace.ValidID(c.ID) || !filepath.IsAbs(c.Root) || filepath.Clean(c.Root) != c.Root || !templateRE.MatchString(c.Template) || !workerOK(c.Worker) {
			return bad()
		}
		w, err := a.p.Create(ctx, workspace.Spec{ID: workspace.ID(c.ID), Root: c.Root, Template: c.Template, Worker: c.Worker})
		if err != nil {
			return fail(err)
		}
		return ok(summarize(w))
	case CallStart, CallStop, CallStatus:
		var i idArgs
		if !decodeArgs(raw, &i) || !workspace.ValidID(i.ID) {
			return bad()
		}
		id := workspace.ID(i.ID)
		switch call {
		case CallStart:
			if err := a.p.Start(ctx, id); err != nil {
				return fail(err)
			}
			return ok(struct{}{})
		case CallStop:
			if err := a.p.Stop(ctx, id); err != nil {
				return fail(err)
			}
			return ok(struct{}{})
		}
		st, err := a.p.Status(ctx, id)
		if err != nil {
			return fail(err)
		}
		return ok(map[string]string{"status": string(st)})
	case CallList:
		var none struct{}
		if !decodeArgs(raw, &none) {
			return bad()
		}
		ws, err := a.p.List(ctx)
		if err != nil {
			return fail(err)
		}
		out := make([]summary, 0, len(ws))
		for _, w := range ws {
			if len(out) == maxList {
				break
			}
			out = append(out, summarize(w))
		}
		return ok(out)
	case CallDelete:
		var d deleteArgs
		if !decodeArgs(raw, &d) || !workspace.ValidID(d.ID) || d.Receipt.ID != d.ID || len(d.Receipt.Kind) > 16 || len(d.Receipt.Ref) > 256 {
			return bad()
		}
		if err := a.p.Delete(ctx, workspace.ID(d.ID), workspace.Receipt{ID: workspace.ID(d.Receipt.ID), Kind: d.Receipt.Kind, Exported: d.Receipt.Exported, Ref: d.Receipt.Ref}); err != nil {
			return fail(err)
		}
		return ok(struct{}{})
	}
	return nil, "INVALID_INPUT", ReasonUnknownCall
}

const (
	maxAgentCalls  = 8
	maxAgentAttach = 8
)

var workerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// workerOK: a worker name has a charset (review #2248 P3-11); empty is allowed.
func workerOK(w string) bool { return w == "" || workerRE.MatchString(w) }

// AgentFromJoined makes the agent of a joined machine: its key is the one it made, and it checks the server's signature with the key it pinned at pairing before it signs a connect.
func AgentFromJoined(j Joined, p workspace.Provider, run RunHandler) (*Agent, error) {
	a, err := NewAgent(j.ID, j.Key, p, run)
	if err != nil {
		return nil, err
	}
	a.Pin(j.Server)
	return a, nil
}
