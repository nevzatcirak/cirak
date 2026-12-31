package machine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ListenAddr checks the address of `machines.listen`: a loopback IP literal and a port, never a name, never 0.0.0.0 or ::, never another interface (M1.1 has no TLS: it is loopback only).
func ListenAddr(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", errors.New(ReasonNotLoopback)
	}
	ip := net.ParseIP(host)
	n, perr := strconv.Atoi(port)
	if ip == nil || !ip.IsLoopback() || perr != nil || n < 0 || n > 65535 {
		return "", errors.New(ReasonNotLoopback)
	}
	return net.JoinHostPort(ip.String(), port), nil
}

// Audit is the hook for the audit lines of the hub: event is a closed word, machine the id when it is known and detail a closed word or empty. The hub never passes a key, a nonce, a signature or a stream id.
type Audit func(event, machine, detail string)

// Hub is the server half: it listens, authenticates a machine by its key, keeps one live control session per machine and gives the Bridge two things, Call and OpenRun.
type Hub struct {
	reg   Registry
	audit Audit
	nowMu sync.Mutex
	nowFn func() time.Time
	// preAuth is how long a connection may take before it is a machine's (a test shortens it; the production value is PreAuthTimeout).
	preAuth time.Duration
	// hbLimit is how long a session may be silent (a test shortens it; production is HeartbeatLimit).
	hbLimit time.Duration
	// verifyCalls counts the signature checks of the control step (a test pins that an unknown id costs the same check).
	verifyCalls atomic.Int64

	mu         sync.Mutex
	listen     string
	challenges map[string]challenge
	sessions   map[string]*session
	pre        map[net.Conn]string
	over       map[net.Conn]bool // connections the limit refused: their requests are never served (overLimitGate)
	preCount   map[string]int
	lastAudit  map[string]time.Time
	swallowed  map[string]int
	srv        *http.Server
	closed     bool
	pair       *Pairing      // M1.2: nil unless EnablePairing
	srvKey     *ServerKey    // the server's key: it signs the answer to a challenge and the first step of a join
	names      []string      // host names this server answers to besides its listen address (the name of the join command, from configuration)
	done       chan struct{} // closed by Close: the away clock's loop ends with the hub
	placement  bool          // NODE-N3: placement is off until it is switched on
}

type challenge struct {
	machine, nonce string
	exp            time.Time
}

// NewHub makes a hub. audit may be nil.
func NewHub(reg Registry, audit Audit) *Hub {
	if audit == nil {
		audit = func(string, string, string) {}
	}
	return &Hub{done: make(chan struct{}), reg: reg, audit: audit, nowFn: time.Now, preAuth: PreAuthTimeout, hbLimit: HeartbeatLimit, challenges: map[string]challenge{}, sessions: map[string]*session{}, pre: map[net.Conn]string{}, preCount: map[string]int{}, lastAudit: map[string]time.Time{}, swallowed: map[string]int{}}
}

func (h *Hub) now() time.Time {
	h.nowMu.Lock()
	f := h.nowFn
	h.nowMu.Unlock()
	return f()
}

func (h *Hub) setNow(f func() time.Time) {
	h.nowMu.Lock()
	h.nowFn = f
	h.nowMu.Unlock()
}

// Serve starts listening on addr (checked by ListenAddr) and returns the address it listens on.
func (h *Hub) Serve(addr string) (string, error) {
	a, err := ListenAddr(addr)
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", a)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	h.listen = ln.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/challenge", h.handleChallenge)
	mux.HandleFunc("/v1/control", h.handleControl)
	mux.HandleFunc("/v1/attach", h.handleAttach)
	mux.HandleFunc("/v1/pair/hello", h.handlePairHello)
	mux.HandleFunc("/v1/pair/join", h.handlePairJoin)
	mux.HandleFunc("/v1/pair/wait", h.handlePairWait)
	h.srv = &http.Server{Handler: h.overLimitGate(mux), ConnContext: connContext, ReadHeaderTimeout: h.preAuth, ReadTimeout: h.preAuth, WriteTimeout: h.preAuth, IdleTimeout: h.preAuth, MaxHeaderBytes: MaxHeaderBytes - 4096 /* net/http adds 4096 for the request line: the whole head is at most 8 KiB */, ConnState: h.connState}
	srv, listen := h.srv, h.listen
	h.mu.Unlock()
	go func() { _ = srv.Serve(loopbackOnly{ln}) }()
	return listen, nil
}

// loopbackOnly closes a peer that is not on loopback at once: the check is made at the accept, not trusted to the bind.
type loopbackOnly struct{ net.Listener }

func (l loopbackOnly) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if a, ok := c.RemoteAddr().(*net.TCPAddr); ok && a.IP.IsLoopback() {
			return c, nil
		}
		_ = c.Close()
	}
}

// connState counts the connections that have not yet proved a key, per address: at most MaxConnsPerAddress; the next is closed without a byte read.
func (h *Hub) connState(c net.Conn, st http.ConnState) {
	ip := "?"
	if a, ok := c.RemoteAddr().(*net.TCPAddr); ok {
		ip = a.IP.String()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	switch st {
	case http.StateNew:
		if h.preCount[ip] >= MaxConnsPerAddress {
			if h.over == nil {
				h.over = map[net.Conn]bool{}
			}
			h.over[c] = true // set before the server reads a byte of it: the gate drops its request, and the close below ends the connection
			go c.Close()
			h.auditLocked("too_many_connections", "", "")
			return
		}
		h.pre[c] = ip
		h.preCount[ip]++
	case http.StateHijacked, http.StateClosed:
		delete(h.over, c)
		if ip, ok := h.pre[c]; ok {
			delete(h.pre, c)
			if h.preCount[ip]--; h.preCount[ip] <= 0 {
				delete(h.preCount, ip)
			}
		}
	}
}

// auditLocked writes an audit line for a refused handshake, at most one line a second for each event of each machine (a flood is one line, not a flood of lines, and one machine's
// line does not hide another's). A line that follows swallowed ones says how many. The caller holds h.mu.
func (h *Hub) auditLocked(event, machine, detail string) {
	now := h.now()
	h.pruneAuditLocked(now)
	key := event + "|" + machine
	if _, ok := h.lastAudit[key]; !ok && len(h.lastAudit) >= maxAuditKeys {
		machine, key = "", event+"|" // the table is full: one more id gets no key of its own (review #2258 P2-A: the id may be a caller's invention)
	}
	if last, ok := h.lastAudit[key]; ok && now.Sub(last) < time.Second {
		h.swallowed[key]++
		return
	}
	h.lastAudit[key] = now
	if n := h.swallowed[key]; n > 0 {
		delete(h.swallowed, key)
		h.audit("audit_suppressed", machine, strconv.Itoa(n))
	}
	h.audit(event, machine, detail)
}

// pruneAuditLocked drops the limiter's keys that were quiet for a minute and says how many lines they swallowed, so the tables are bounded by maxAuditKeys and by time.
func (h *Hub) pruneAuditLocked(now time.Time) {
	for key, last := range h.lastAudit {
		if now.Sub(last) < time.Minute {
			continue
		}
		_, machine, _ := strings.Cut(key, "|")
		if n := h.swallowed[key]; n > 0 {
			delete(h.swallowed, key)
			h.audit("audit_suppressed", machine, strconv.Itoa(n))
		}
		delete(h.lastAudit, key)
	}
}

func (h *Hub) auditNow(event, machine, detail string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.auditLocked(event, machine, detail)
}

// Close stops listening and ends every session.
func (h *Hub) Close() {
	h.mu.Lock()
	if !h.closed {
		close(h.done)
	}
	h.closed = true
	srv := h.srv
	var ss []*session
	for _, s := range h.sessions {
		ss = append(ss, s)
	}
	h.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
	for _, s := range ss {
		s.close()
	}
}

func refuse(w http.ResponseWriter, status int) {
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
}

// handleChallenge is step one of a connect: the machine says who it is and gives a nonce, the server answers with a challenge of its own. It answers the same way for an id it does not know (a stranger
// learns nothing about which ids exist).
func (h *Hub) handleChallenge(w http.ResponseWriter, r *http.Request) {
	// one request on a connection: a keep-alive connection must not be a way to fill the table (review #2249 P2-1)
	w.Header().Set("Connection", "close")
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || !h.hostOK(r.Host) || r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Origin")) > 0 {
		h.auditNow("handshake_refused", "", "challenge")
		refuse(w, http.StatusForbidden) // a page in a browser sends an Origin and may not send this content type with it: it never gets a challenge (review #2248 P3-7)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxChallengeBody))
	var in struct {
		Machine string `json:"machine"`
		Nonce   string `json:"nonce"`
	}
	if err != nil || !strictJSON(body, &in) || !machineIDRE.MatchString(in.Machine) || !hexRE32.MatchString(in.Nonce) {
		h.auditNow("handshake_refused", "", "challenge")
		refuse(w, http.StatusForbidden)
		return
	}
	c := randHex(16)
	// only a machine of the registry gets a challenge STORED: a stranger is answered the same way, with a challenge that is never kept, so the table cannot be filled with ids that do not exist
	if _, known := h.reg.Key(in.Machine); known {
		h.mu.Lock()
		now := h.now()
		for k, v := range h.challenges {
			if now.After(v.exp) {
				delete(h.challenges, k)
			}
		}
		// at most challengesPerMachine for one id: the oldest goes, so a flood in one id's name costs that id only
		for {
			n, oldest, oldestExp := 0, "", time.Time{}
			for k, v := range h.challenges {
				if v.machine == in.Machine {
					n++
					if oldest == "" || v.exp.Before(oldestExp) {
						oldest, oldestExp = k, v.exp
					}
				}
			}
			if n < challengesPerMachine {
				break
			}
			delete(h.challenges, oldest)
		}
		if len(h.challenges) >= maxChallenges {
			h.auditLocked("handshake_refused", "", "challenge_full")
			h.mu.Unlock()
			refuse(w, http.StatusServiceUnavailable)
			return
		}
		h.challenges[c] = challenge{machine: in.Machine, nonce: in.Nonce, exp: now.Add(challengeLife)}
		h.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	ans := map[string]string{"challenge": c}
	h.mu.Lock()
	key := h.srvKey
	h.mu.Unlock()
	if key != nil { // the pinned key (ADR-042 M1.2): the server signs this challenge, so a machine that paired with it knows it is the same server before it signs; a stranger gets the same shape
		ans["server_sig"] = key.sign(serverTranscript(in.Machine, in.Nonce, c, r.Host))
	}
	_ = json.NewEncoder(w).Encode(ans)
}

func (h *Hub) hostName() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listen
}

// hostOK says whether a Host header is a name of this server: its listen address, or a name it was given (the join command's host name).
func (h *Hub) hostOK(host string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if host == h.listen {
		return true
	}
	for _, n := range h.names {
		if host == n {
			return true
		}
	}
	return false
}

func strictJSON(b []byte, v any) bool {
	if !exactKeys(b, v) {
		return false
	}
	dec := json.NewDecoder(bytesReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func wantUpgrade(r *http.Request) bool {
	return r.Method == http.MethodGet && r.URL.RawQuery == "" && r.Header.Get("Upgrade") == Version && headerHasToken(r.Header.Get("Connection"), "upgrade")
}

func headerHasToken(v, tok string) bool {
	for _, p := range splitComma(v) {
		if equalFold(p, tok) {
			return true
		}
	}
	return false
}

// handleControl is step two: the upgrade to the control stream, signed over the challenge. One live control connection per machine key: the first wins.
func (h *Hub) handleControl(w http.ResponseWriter, r *http.Request) {
	machine := r.Header.Get("X-Cirak-Machine")
	if !wantUpgrade(r) || !h.hostOK(r.Host) || !machineIDRE.MatchString(machine) || len(r.Header.Values("Origin")) > 0 {
		h.auditNow("handshake_refused", "", "control")
		refuse(w, http.StatusForbidden)
		return
	}
	chal := r.Header.Get("X-Cirak-Challenge")
	h.mu.Lock()
	c, ok := h.challenges[chal]
	delete(h.challenges, chal) // single use, whatever follows
	h.mu.Unlock()
	pub, known := h.reg.Key(machine)
	if !known {
		pub = dummyKey // an unknown id costs the same signature check as a bad signature: nothing tells them apart (review #2248 P3-3)
	}
	h.verifyCalls.Add(1)
	sigOK := verify(pub, connectTranscript(machine, c.nonce, chal, r.Host), r.Header.Get("X-Cirak-Sig"))
	if !ok || !known || c.machine != machine || h.now().After(c.exp) || !sigOK {
		h.auditNow("handshake_refused", "", "control")
		refuse(w, http.StatusForbidden)
		return
	}
	s := newSession(h, machine)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		refuse(w, http.StatusServiceUnavailable)
		return
	}
	if _, live := h.sessions[machine]; live {
		h.auditLocked("machine_key_second_connection", machine, "")
		h.mu.Unlock()
		refuse(w, http.StatusConflict)
		return
	}
	h.sessions[machine] = s
	h.mu.Unlock()
	conn, br, err := upgrade(w, s.id)
	if err != nil {
		h.dropSession(s)
		return
	}
	s.run(conn, br)
}

// handleAttach opens a data stream: the id was issued to THIS live session of this machine, is single use, and the request is signed like the connect.
func (h *Hub) handleAttach(w http.ResponseWriter, r *http.Request) {
	machine, stream, sid := r.Header.Get("X-Cirak-Machine"), r.Header.Get("X-Cirak-Stream"), r.Header.Get("X-Cirak-Session")
	if !wantUpgrade(r) || !h.hostOK(r.Host) || !machineIDRE.MatchString(machine) || !hexRE32.MatchString(stream) || !hexRE32.MatchString(sid) || len(r.Header.Values("Origin")) > 0 {
		h.auditNow("attach_refused", "", "")
		refuse(w, http.StatusForbidden)
		return
	}
	pub, known := h.reg.Key(machine)
	h.mu.Lock()
	s := h.sessions[machine]
	h.mu.Unlock()
	if !known || s == nil || s.id != sid || !verify(pub, attachTranscript(stream, machine, sid), r.Header.Get("X-Cirak-Sig")) {
		if known {
			h.auditNow("attach_refused", machine, "")
		} else {
			h.auditNow("attach_refused", "", "") // an id the registry does not know is a caller's invention: it is not written and not kept
		}
		refuse(w, http.StatusForbidden)
		return
	}
	sw := s.takeStream(stream)
	if sw == nil {
		h.auditNow("attach_refused", machine, "stream")
		refuse(w, http.StatusForbidden)
		return
	}
	conn, br, err := upgrade(w, sid)
	if err != nil {
		return
	}
	if !sw.deliver(&streamConn{Conn: conn, r: br}) { // OpenRun gave up in the same instant: nobody will read this connection
		_ = conn.Close()
	}
}

func upgrade(w http.ResponseWriter, session string) (net.Conn, *bufio.Reader, error) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		refuse(w, http.StatusInternalServerError)
		return nil, nil, errors.New("no hijack")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(PreAuthTimeout))
	if _, err := fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\nX-Cirak-Session: %s\r\n\r\n", Version, session); err != nil || rw.Flush() != nil {
		_ = conn.Close()
		return nil, nil, errors.New("upgrade")
	}
	_ = conn.SetWriteDeadline(time.Time{})
	// what the HTTP reader already took (a hello pipelined behind the request) is kept: it is read first, then the connection
	pre, _ := rw.Reader.Peek(rw.Reader.Buffered())
	br := NewReader(io.MultiReader(bytes.NewReader(append([]byte(nil), pre...)), conn))
	return conn, br, nil
}

// streamConn is a data stream: the connection and its reader.
type streamConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *streamConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CallError is the closed refusal of a call: the code and the reason the machine gave, both of a fixed shape.
type CallError struct{ Code, Reason string }

func (e *CallError) Error() string { return "machine: " + e.Code + " " + e.Reason }

// Call sends one call of the closed set to a machine and waits for its answer.
func (h *Hub) Call(ctx context.Context, machine, call string, args any) (json.RawMessage, error) {
	if !knownCall(call) {
		return nil, &CallError{Code: "INVALID_INPUT", Reason: ReasonUnknownCall}
	}
	s := h.session(machine)
	if s == nil {
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonMachineAway}
	}
	return s.call(ctx, call, args)
}

// OpenRun asks the machine to open a `run` data stream for a workspace and returns it when the machine attaches. deadline is how long the run may last.
func (h *Hub) OpenRun(ctx context.Context, machine, workspace string, deadline time.Duration) (net.Conn, error) {
	s := h.session(machine)
	if s == nil {
		return nil, &CallError{Code: "UPSTREAM_FAILURE", Reason: ReasonMachineAway}
	}
	return s.openRun(ctx, workspace, deadline)
}

// Connected says whether the machine has a live control session.
func (h *Hub) Connected(machine string) bool { return h.session(machine) != nil }

// session is the machine's live session once its hello has been read; before that nobody may call it or open a stream on it.
func (h *Hub) session(machine string) *session {
	h.mu.Lock()
	s := h.sessions[machine]
	h.mu.Unlock()
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return nil
	}
	return s
}

func (h *Hub) dropSession(s *session) {
	h.mu.Lock()
	if h.sessions[s.machine] == s {
		delete(h.sessions, s.machine)
	}
	h.mu.Unlock()
}

type connKey struct{}

// connContext gives every request the connection it came on (the gate asks whether the limit refused it).
func connContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

// overLimitGate is what makes "closed without a byte read" true (PAIR-ANSWER-LOST, task #2742): the limit closes the ninth connection of an address in a goroutine, and the server may already
// have read its request by then. Such a request must never be served: a join taken on it spends the machine's code, and the answer is cut by the close, so the machine never hears of it.
// The handler is left by http.ErrAbortHandler, which sends nothing.
func (h *Hub) overLimitGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := r.Context().Value(connKey{}).(net.Conn); ok {
			h.mu.Lock()
			refused := h.over[c]
			h.mu.Unlock()
			if refused {
				panic(http.ErrAbortHandler)
			}
		}
		next.ServeHTTP(w, r)
	})
}
