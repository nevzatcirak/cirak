package machine

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-042 M1.2 (D163, section 16): pairing. The owner makes a one-time code of 128 bits (the console's copy button, the shell's command), prints the join command with the host name, the code and the
// fingerprint of the server key, and the machine joins in three requests on the loopback listener:
//
//	hello  the machine sends a nonce; the server answers with its public key, a nonce of its own and a SIGNATURE over a transcript (label, both nonces, the host name dialed). The machine checks
//	       the fingerprint of that key against the join command AND the signature, and only then goes on: a fake server, a relay and a mistyped host name end here, before anything derived from the code is sent.
//	join   the machine sends the public key it made, a name, a proof (an HMAC under the code over both nonces, the host, the key and the name) and a proof that it holds the private key. The code is
//	       consumed in the same step that makes the machine PENDING (a compare-and-delete under one lock); wrong proofs are counted.
//	wait   the machine asks whether the owner approved it. Only the owner's LAST APPROVAL BY NAME (the owner types the name the machine asked for) writes it into the registry.
//
// The code is never stored: the server keeps the key derived from it, in memory only. A restart ends every code and every pending machine (nothing is persisted but the registry).

const (
	// JoinCodeLife is how long a code is good.
	JoinCodeLife = 10 * time.Minute
	// PendingLife is how long a machine that proved the code waits for the owner's approval.
	PendingLife = 10 * time.Minute

	pairNonceLife   = 30 * time.Second
	pairDoneKeep    = PendingLife // a finished state is kept as long as a waiting one lives: a slow machine still hears "approved" (review #2290 P3-2)
	maxJoinNonces   = 64
	maxJoinCodes    = 4
	maxPendingJoins = 4
	wrongPerCode    = 5
	wrongPerAddress = 10
	addressWindow   = time.Minute
	codeBytes       = 16
)

// Closed errors of the owner's side.
var (
	ErrTooManyCodes = errors.New("machines_too_many_codes")
	ErrNoPending    = errors.New("machines_no_pending_machine")
	ErrNoMachine    = errors.New("machines_no_machine")
	ErrApproveKey   = errors.New("machines_approve_key_differs") // the key behind the name is not the one the owner was shown (D164)
	ErrPairRegistry = errors.New("machines_pairing_registry")    // pairing must write the registry the hub reads
)

var (
	codeText   = base32.StdEncoding.WithPadding(base32.NoPadding)
	joinCodeRE = regexp.MustCompile(`^[A-Z2-7]{26}$`)
	kidRE      = regexp.MustCompile(`^[0-9a-f]{16}$`)
	hexRE64    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ParseCode reads a join code: 26 characters of the base32 alphabet, canonical (the last character carries three bits, the other two must be zero), 16 bytes.
func ParseCode(s string) ([]byte, bool) {
	if !joinCodeRE.MatchString(s) {
		return nil, false
	}
	b, err := codeText.DecodeString(s)
	if err != nil || len(b) != codeBytes || codeText.EncodeToString(b) != s {
		return nil, false
	}
	return b, true
}

// codeKeys derives, from the 16 bytes of a code, its public identifier (sent only after the server is proven) and the key of the proof. The server keeps these two, never the code.
func codeKeys(code []byte) (kid string, key []byte) {
	i := sha256.Sum256(append([]byte(labelCodeID+"\x00"), code...))
	k := sha256.Sum256(append([]byte(labelCodeK+"\x00"), code...))
	return hex.EncodeToString(i[:8]), k[:]
}

// CodeID is the identifier of a code, what the machine sends once the server is proven.
func CodeID(code []byte) string { k, _ := codeKeys(code); return k }

// joinProof is the HMAC the machine sends: both nonces, the host it dialed, the public key it made and the name it asks for are under the code, so that a proof cannot be moved to another connection,
// another key or another name.
func joinProof(codeKey []byte, mnonce, snonce, host, pubHex, name string) string {
	m := hmac.New(sha256.New, codeKey)
	m.Write([]byte(labelProof + "\x00" + mnonce + "\x00" + snonce + "\x00" + host + "\x00" + pubHex + "\x00" + name))
	return hex.EncodeToString(m.Sum(nil))
}

// ProofKey is the key of the proof a machine derives from its code.
func ProofKey(code []byte) []byte { _, k := codeKeys(code); return k }

// JoinProof is joinProof for the machine's side.
func JoinProof(codeKey []byte, mnonce, snonce, host, pubHex, name string) string {
	return joinProof(codeKey, mnonce, snonce, host, pubHex, name)
}

func ownTranscript(mnonce, snonce, host, pubHex, name string) []byte {
	return []byte(labelOwn + "\x00" + mnonce + "\x00" + snonce + "\x00" + host + "\x00" + pubHex + "\x00" + name)
}

type joinCode struct {
	owner string
	key   []byte
	exp   time.Time
	wrong int
}

type joinNonce struct {
	mnonce, host string
	exp          time.Time
}

type addrFails struct {
	n            int
	since, until time.Time
}

const (
	statePending  = "pending"
	stateApproved = "approved"
	stateDenied   = "denied"
	stateExpired  = "expired"
)

type pendingJoin struct {
	id, owner string
	pub       ed25519.PublicKey
	made, exp time.Time
	state     string
	done      time.Time
}

// PendingInfo is what the owner sees of a machine that proved a code and waits: the name it asked for and the fingerprint of the key it made (the machine prints the same fingerprint, so the owner
// can compare). The name is the machine's own word, shaped like an id and nothing else.
type PendingInfo struct {
	Name        string
	Fingerprint string
	Short       string // the first 12 hex digits of the fingerprint: what a person compares (D164)
	Expires     time.Time
}

// ShortFingerprint is the short form of a fingerprint that the owner compares with the one the machine prints (D164): 12 hex digits.
func ShortFingerprint(fp string) string {
	if !ValidFingerprint(fp) {
		return ""
	}
	return strings.TrimPrefix(fp, "sha256:")[:12]
}

type auditEvent struct{ event, machine, detail string }

// Pairing is the server's half of pairing. It is made by Hub.EnablePairing.
type Pairing struct {
	h   *Hub
	key *ServerKey
	reg *FileRegistry

	mu      sync.Mutex
	codes   map[string]*joinCode
	pending map[string]*pendingJoin
	nonces  map[string]joinNonce
	addrs   map[string]*addrFails

	gap time.Duration // the most one count of the away clock may add (maxTickGap; a test lengthens it to move the clock by days)

	afterDue func()     // a test: runs between the decision to remove and the removal
	tmu      sync.Mutex // the away clocks
	lastTick time.Time
	clocks   map[string]time.Duration
}

// EnablePairing switches pairing on: the server key (whose fingerprint the join command carries), the registry that a last approval writes, and the host names this server answers to besides its listen
// address (the name of the join command, from configuration). Without it the three routes do not exist.
func (h *Hub) EnablePairing(key *ServerKey, reg *FileRegistry, names ...string) (*Pairing, error) {
	if key == nil || reg == nil || h.reg != Registry(reg) { // review #2289 P3-3: a machine approved into a registry the hub does not read could never connect, a revoked one could
		return nil, ErrPairRegistry
	}
	h.mu.Lock()
	on := h.pair != nil
	h.mu.Unlock()
	if on {
		return nil, ErrPairingOn // a second call would leave two counters of the away clock
	}
	p := &Pairing{h: h, key: key, reg: reg, codes: map[string]*joinCode{}, pending: map[string]*pendingJoin{}, nonces: map[string]joinNonce{}, addrs: map[string]*addrFails{}, gap: maxTickGap, clocks: map[string]time.Duration{}}
	h.mu.Lock()
	h.pair, h.srvKey = p, key
	h.names = append(h.names[:0:0], names...)
	h.mu.Unlock()
	p.Tick(h.now()) // the first count after a start adds nothing: the Bridge's own downtime is not absence
	go p.sweepLoop()
	return p, nil
}

// Pairing is the owner's side of pairing, nil when it is off.
func (h *Hub) Pairing() *Pairing {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.pair
}

func (p *Pairing) flush(out []auditEvent) {
	for _, e := range out {
		p.h.auditNow(e.event, e.machine, e.detail)
	}
}

// sweepLocked ends what is old: nonces, codes, pending machines (state expired, kept for the machine's next ask), finished ones and quiet addresses.
func (p *Pairing) sweepLocked(now time.Time, out *[]auditEvent) {
	for k, n := range p.nonces {
		if now.After(n.exp) {
			delete(p.nonces, k)
		}
	}
	for k, c := range p.codes {
		if now.After(c.exp) {
			delete(p.codes, k)
		}
	}
	for k, j := range p.pending {
		switch {
		case j.state == statePending && now.After(j.exp):
			j.state, j.done = stateExpired, now
			*out = append(*out, auditEvent{"machine_pair_expired", "", ""})
		case j.state != statePending && now.Sub(j.done) > pairDoneKeep:
			delete(p.pending, k)
		}
	}
	for k, a := range p.addrs {
		if now.After(a.until) && now.Sub(a.since) > addressWindow {
			delete(p.addrs, k)
		}
	}
}

// NewCode makes a one-time join code for an owner: 128 bits from the system's random source, good JoinCodeLife, at most maxJoinCodes at once. The code is returned once and not kept.
func (p *Pairing) NewCode(own string) (code string, expires time.Time, err error) {
	if owner.Check(own) != nil {
		return "", time.Time{}, owner.ErrNotSupported
	}
	b := make([]byte, codeBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", time.Time{}, err
	}
	kid, key := codeKeys(b)
	var out []auditEvent
	p.mu.Lock()
	now := p.h.now()
	p.sweepLocked(now, &out)
	if len(p.codes) >= maxJoinCodes {
		p.mu.Unlock()
		p.flush(out)
		return "", time.Time{}, ErrTooManyCodes
	}
	exp := now.Add(JoinCodeLife)
	p.codes[kid] = &joinCode{owner: owner.Read(own), key: key, exp: exp}
	p.mu.Unlock()
	p.flush(out)
	return codeText.EncodeToString(b), exp, nil
}

// CancelCodes ends the owner's live codes (a join line pasted in the wrong place) and says how many it ended.
func (p *Pairing) CancelCodes(own string) (int, error) {
	if owner.Check(own) != nil {
		return 0, owner.ErrNotSupported
	}
	var out []auditEvent
	p.mu.Lock()
	p.sweepLocked(p.h.now(), &out)
	n := 0
	for k, c := range p.codes {
		if c.owner == owner.Read(own) {
			delete(p.codes, k)
			n++
		}
	}
	if n > 0 {
		out = append(out, auditEvent{"pair_code_cancelled", "", strconv.Itoa(n)})
	}
	p.mu.Unlock()
	p.flush(out)
	return n, nil
}

// Pending lists the machines that proved a code and wait for the owner.
func (p *Pairing) Pending(own string) []PendingInfo {
	var out []auditEvent
	p.mu.Lock()
	p.sweepLocked(p.h.now(), &out)
	var list []PendingInfo
	for _, j := range p.pending {
		if j.state == statePending && j.owner == owner.Read(own) {
			list = append(list, PendingInfo{Name: j.id, Fingerprint: Fingerprint(j.pub), Short: ShortFingerprint(Fingerprint(j.pub)), Expires: j.exp})
		}
	}
	p.mu.Unlock()
	p.flush(out)
	return list
}

func (p *Pairing) find(own, name string) *pendingJoin {
	for _, j := range p.pending {
		if j.state == statePending && j.id == name && j.owner == owner.Read(own) {
			return j
		}
	}
	return nil
}

// Approve is the LAST APPROVAL: the owner names a pending machine, exactly, AND carries the full fingerprint of the key of the entry that was shown to them (D164: a name can be taken by whoever holds a
// leaked code, so the approval binds the key as well), and only then is the machine written into the registry. A name that matches no pending machine is ErrNoPending; a fingerprint that is not the
// key behind that name is ErrApproveKey; neither changes anything. The audit line holds the fingerprint.
func (p *Pairing) Approve(own, typed, fingerprint string) error {
	var out []auditEvent
	p.mu.Lock()
	p.sweepLocked(p.h.now(), &out)
	j := p.find(own, typed)
	if j == nil {
		p.mu.Unlock()
		p.flush(out)
		return ErrNoPending
	}
	if !ValidFingerprint(fingerprint) || !FingerprintEqual(Fingerprint(j.pub), fingerprint) {
		out = append(out, auditEvent{"machine_approve_refused", "", ""}) // ONE closed word: no name, no fingerprint (reviews #2301 P3-1, #2302 P3-D)
		p.mu.Unlock()
		p.flush(out)
		return ErrApproveKey
	}
	err := p.reg.Add(Entry{ID: j.id, PublicKey: hex.EncodeToString(j.pub), Owner: ownerStored(j.owner)})
	if err != nil {
		if errors.Is(err, ErrMachineKnown) {
			j.state, j.done = stateDenied, p.h.now()
		}
		p.mu.Unlock()
		p.flush(out)
		return err
	}
	j.state, j.done = stateApproved, p.h.now()
	out = append(out, auditEvent{"machine_paired", j.id, Fingerprint(j.pub)})
	p.mu.Unlock()
	p.flush(out)
	return nil
}

func ownerStored(o string) string {
	if o == owner.Fixed {
		return ""
	}
	return o
}

// Deny refuses a pending machine by name.
func (p *Pairing) Deny(own, typed string) error {
	var out []auditEvent
	p.mu.Lock()
	p.sweepLocked(p.h.now(), &out)
	j := p.find(own, typed)
	if j == nil {
		p.mu.Unlock()
		p.flush(out)
		return ErrNoPending
	}
	j.state, j.done = stateDenied, p.h.now()
	out = append(out, auditEvent{"machine_pair_denied", j.id, ""})
	p.mu.Unlock()
	p.flush(out)
	return nil
}

// Revoke removes a machine from the registry and ends its live session.
func (p *Pairing) Revoke(own, id string) error {
	if owner.Check(own) != nil {
		return owner.ErrNotSupported
	}
	if err := p.removeMachine(id); err != nil {
		return err
	}
	p.h.auditNow("machine_revoked", id, "")
	return nil
}

// failLocked counts a wrong proof against a live code from an address. Ten in a minute block the address for the rest of the minute and burn the code it named.
func (p *Pairing) failLocked(addr, kid string, now time.Time, out *[]auditEvent) {
	a := p.addrs[addr]
	if a == nil || now.Sub(a.since) > addressWindow {
		a = &addrFails{since: now}
		p.addrs[addr] = a
	}
	if a.n++; a.n >= wrongPerAddress && !now.Before(a.until) {
		a.until = a.since.Add(addressWindow)
		*out = append(*out, auditEvent{"pair_code_burned", "", "address"})
	}
	if a.n >= wrongPerAddress {
		delete(p.codes, kid)
	}
}

func (p *Pairing) blockedLocked(addr string, now time.Time) bool {
	a := p.addrs[addr]
	return a != nil && now.Before(a.until)
}

type pairStatus struct {
	status int
	body   any
}

var pairRefused = pairStatus{http.StatusForbidden, nil}

// hello answers the first request: the server's key and its signature over the transcript of this connection.
func (p *Pairing) hello(host, mnonce string) pairStatus {
	snonce := randHex(16)
	var out []auditEvent
	p.mu.Lock()
	now := p.h.now()
	p.sweepLocked(now, &out)
	for len(p.nonces) >= maxJoinNonces { // the oldest goes: a flood of hellos costs the others a retry, nothing else
		oldest, at := "", time.Time{}
		for k, n := range p.nonces {
			if oldest == "" || n.exp.Before(at) {
				oldest, at = k, n.exp
			}
		}
		delete(p.nonces, oldest)
	}
	p.nonces[snonce] = joinNonce{mnonce: mnonce, host: host, exp: now.Add(pairNonceLife)}
	p.mu.Unlock()
	p.flush(out)
	return pairStatus{http.StatusOK, map[string]string{"server_key": hex.EncodeToString(p.key.Public()), "nonce": snonce, "sig": p.key.sign(joinTranscript(mnonce, snonce, host))}}
}

type joinRequest struct {
	NS    string `json:"ns"`
	KID   string `json:"kid"`
	Pub   string `json:"pub"`
	Name  string `json:"name"`
	Proof string `json:"proof"`
	PSig  string `json:"psig"`
}

// join answers the second request. Every refusal before the proof holds is the same bare 403.
func (p *Pairing) join(addr, host string, in joinRequest) pairStatus {
	var out []auditEvent
	defer func() { p.flush(out) }()
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.h.now()
	p.sweepLocked(now, &out)
	if p.blockedLocked(addr, now) {
		return pairStatus{http.StatusTooManyRequests, nil}
	}
	n, ok := p.nonces[in.NS]
	delete(p.nonces, in.NS) // single use, whatever follows
	if !ok || now.After(n.exp) || n.host != host {
		return pairRefused // not counted against the address: it names no code, and the address is shared on a loopback listener (reviews #2289 and #2290 P3-1)
	}
	c := p.codes[in.KID]
	if c == nil || now.After(c.exp) {
		return pairRefused // the same: only a wrong proof against a live code counts
	}
	want := joinProof(c.key, n.mnonce, in.NS, n.host, in.Pub, in.Name)
	if !hmac.Equal([]byte(want), []byte(in.Proof)) {
		if c.wrong++; c.wrong >= wrongPerCode {
			delete(p.codes, in.KID)
			out = append(out, auditEvent{"pair_code_burned", "", "wrong_proofs"})
		}
		p.failLocked(addr, in.KID, now, &out)
		return pairRefused
	}
	// the code is proven: what follows is the holder of the code asking, so it may be told why
	pubB, err := hex.DecodeString(in.Pub)
	if err != nil || len(pubB) != ed25519.PublicKeySize || !ValidPublicKey(ed25519.PublicKey(pubB)) || !verify(ed25519.PublicKey(pubB), ownTranscript(n.mnonce, in.NS, n.host, in.Pub, in.Name), in.PSig) {
		return pairStatus{http.StatusBadRequest, map[string]string{"error": "bad_key"}}
	}
	if _, known := p.reg.Key(in.Name); known {
		return pairStatus{http.StatusConflict, map[string]string{"error": "name_taken"}}
	}
	live := 0
	for _, j := range p.pending {
		if j.state == statePending {
			live++
			if j.id == in.Name {
				return pairStatus{http.StatusConflict, map[string]string{"error": "name_taken"}}
			}
		}
	}
	if live >= maxPendingJoins {
		return pairStatus{http.StatusTooManyRequests, map[string]string{"error": "too_many_pending"}}
	}
	delete(p.codes, in.KID) // consumed: the check and the delete are one step under this lock, so two machines with one code cannot both pass
	pid := randHex(16)
	p.pending[pid] = &pendingJoin{id: in.Name, owner: c.owner, pub: ed25519.PublicKey(pubB), made: now, exp: now.Add(PendingLife), state: statePending}
	out = append(out, auditEvent{"pair_pending", "", ""})
	return pairStatus{http.StatusOK, map[string]any{"pending": pid, "expires_s": int(PendingLife / time.Second)}}
}

// wait answers the third request: where the owner's approval stands.
func (p *Pairing) wait(pid string) pairStatus {
	var out []auditEvent
	p.mu.Lock()
	p.sweepLocked(p.h.now(), &out)
	j := p.pending[pid]
	p.mu.Unlock()
	p.flush(out)
	if j == nil {
		return pairRefused
	}
	p.mu.Lock()
	st := j.state
	p.mu.Unlock()
	return pairStatus{http.StatusOK, map[string]string{"state": st}}
}

// pairPre is what every pairing request must be: a POST of one JSON object from a client that is not a browser page, to a host name of this server, nothing in the query.
func (h *Hub) pairPre(w http.ResponseWriter, r *http.Request, detail string) ([]byte, bool) {
	w.Header().Set("Connection", "close")
	p := h.Pairing()
	if p == nil {
		http.NotFound(w, r)
		return nil, false
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || !h.hostOK(r.Host) || r.Header.Get("Content-Type") != "application/json" || len(r.Header.Values("Origin")) > 0 {
		h.auditNow("handshake_refused", "", detail)
		refuse(w, http.StatusForbidden)
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxChallengeBody))
	if err != nil {
		h.auditNow("handshake_refused", "", detail)
		refuse(w, http.StatusForbidden)
		return nil, false
	}
	return body, true
}

func (h *Hub) pairReply(w http.ResponseWriter, st pairStatus) {
	if st.body == nil {
		refuse(w, st.status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(st.status)
	_ = json.NewEncoder(w).Encode(st.body)
}

func peerAddr(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "?"
	}
	return h
}

func (h *Hub) handlePairHello(w http.ResponseWriter, r *http.Request) {
	body, ok := h.pairPre(w, r, "pair_hello")
	if !ok {
		return
	}
	var in struct {
		Nonce string `json:"nonce"`
	}
	if !strictJSON(body, &in) || !hexRE32.MatchString(in.Nonce) {
		h.auditNow("handshake_refused", "", "pair_hello")
		refuse(w, http.StatusForbidden)
		return
	}
	h.pairReply(w, h.Pairing().hello(r.Host, in.Nonce))
}

func (h *Hub) handlePairJoin(w http.ResponseWriter, r *http.Request) {
	body, ok := h.pairPre(w, r, "pair_join")
	if !ok {
		return
	}
	var in joinRequest
	if !strictJSON(body, &in) || !hexRE32.MatchString(in.NS) || !kidRE.MatchString(in.KID) || !hexRE64.MatchString(in.Pub) || !machineIDRE.MatchString(in.Name) || !hexRE64.MatchString(in.Proof) || !hexRE128.MatchString(in.PSig) {
		h.auditNow("handshake_refused", "", "pair_join")
		refuse(w, http.StatusForbidden)
		return
	}
	h.pairReply(w, h.Pairing().join(peerAddr(r), r.Host, in))
}

func (h *Hub) handlePairWait(w http.ResponseWriter, r *http.Request) {
	body, ok := h.pairPre(w, r, "pair_wait")
	if !ok {
		return
	}
	var in struct {
		Pending string `json:"pending"`
	}
	if !strictJSON(body, &in) || !hexRE32.MatchString(in.Pending) {
		h.auditNow("handshake_refused", "", "pair_wait")
		refuse(w, http.StatusForbidden)
		return
	}
	h.pairReply(w, h.Pairing().wait(in.Pending))
}
