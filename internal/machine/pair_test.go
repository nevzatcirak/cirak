package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ADR-042 M1.2 (D163): pairing with the fingerprint in the join command. Section 3's attacks as tests: a fake server, a relay, a replay, a wrong name, an old code, two machines with one code.
// Fake keys and loopback listeners only.

const joinName = "nodes.test" // the host name of the join command in these tests: a value, the listener is on a loopback port

type pairRig struct {
	t     *testing.T
	h     *Hub
	p     *Pairing
	key   *ServerKey
	reg   *FileRegistry
	addr  string
	audit *auditLog
	dir   string
	mu    sync.Mutex
	clk   time.Time
}

func (r *pairRig) now() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.clk }
func (r *pairRig) advance(d time.Duration) {
	r.mu.Lock()
	r.clk = r.clk.Add(d)
	r.mu.Unlock()
}

func newPairRig(t *testing.T) *pairRig {
	t.Helper()
	r := &pairRig{t: t, audit: &auditLog{}, clk: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
	r.dir = t.TempDir()
	if err := os.Chmod(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	if r.reg, err = OpenFileRegistry(filepath.Join(r.dir, "registry.json"), true); err != nil {
		t.Fatal(err)
	}
	if r.key, err = NewServerKey(); err != nil {
		t.Fatal(err)
	}
	r.h = NewHub(r.reg, r.audit.add)
	r.h.preAuth = preAuthForTest
	r.h.setNow(r.now)
	if r.addr, err = r.h.Serve("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	var perr error
	if r.p, perr = r.h.EnablePairing(r.key, r.reg, joinName); perr != nil {
		t.Fatal(perr)
	}
	t.Cleanup(r.h.Close)
	return r
}

func (r *pairRig) opts(code, name string) JoinOptions {
	return JoinOptions{Host: joinName, Dial: r.addr, Code: code, Fingerprint: r.key.Fingerprint(), Name: name, Poll: 10 * time.Millisecond, Wait: 5 * time.Second}
}

// post is a raw request to the pairing routes with the Host header given.
func post(t *testing.T, addr, host, path string, body any) (int, string) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+path, bytes.NewReader(b))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, string(out)
}

// helloAndProof does the machine's first two steps by hand with a code, so that a test can send a wrong or a replayed second step.
type handJoin struct {
	mnonce, snonce string
	pub            ed25519.PublicKey
	priv           ed25519.PrivateKey
	code           []byte
}

func (r *pairRig) hand(t *testing.T, code string) *handJoin {
	t.Helper()
	cb, ok := ParseCode(code)
	if !ok {
		t.Fatal("code")
	}
	h := &handJoin{mnonce: randHex(16), code: cb}
	h.pub, h.priv, _ = ed25519.GenerateKey(rand.Reader)
	st, body := post(t, r.addr, joinName, "/v1/pair/hello", map[string]string{"nonce": h.mnonce})
	var hello struct{ Nonce string }
	_ = json.Unmarshal([]byte(strings.ToLower(body)), &hello)
	var m map[string]string
	_ = json.Unmarshal([]byte(body), &m)
	if st != 200 || m["nonce"] == "" {
		t.Fatalf("hello %d %s", st, body)
	}
	h.snonce = m["nonce"]
	return h
}

func (h *handJoin) request(name string, wrongProof bool) joinRequest {
	pubHex := hex.EncodeToString(h.pub)
	proof := joinProof(ProofKey(h.code), h.mnonce, h.snonce, joinName, pubHex, name)
	if wrongProof {
		proof = strings.Repeat("0", 64)
	}
	return joinRequest{NS: h.snonce, KID: CodeID(h.code), Pub: pubHex, Name: name, Proof: proof, PSig: sign(h.priv, ownTranscript(h.mnonce, h.snonce, joinName, pubHex, name))}
}

// approve is the owner's last approval of the machine of that name, with the fingerprint of the entry it was shown (D164).
func (r *pairRig) approve(name string) error {
	r.t.Helper()
	pi := waitPending(r.t, r.p, name)
	return r.p.Approve("default", name, pi.Fingerprint)
}

func waitPending(t *testing.T, p *Pairing, name string) PendingInfo {
	t.Helper()
	for i := 0; i < 300; i++ {
		for _, x := range p.Pending("default") {
			if x.Name == name {
				return x
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never became pending", name)
	return PendingInfo{}
}

func TestAMachineJoinsWithTheFingerprintAndOnlyTheOwnersApprovalByNameLetsItIn(t *testing.T) {
	r := newPairRig(t)
	code, _, err := r.p.NewCode("default")
	if err != nil {
		t.Fatal(err)
	}
	type res struct {
		j   Joined
		err error
	}
	done := make(chan res, 1)
	var seen atomic.Value
	o := r.opts(code, "laptop")
	o.OnPending = func(_, fp string) { seen.Store(fp) }
	go func() { j, err := Join(context.Background(), o); done <- res{j, err} }()
	info := waitPending(t, r.p, "laptop")
	for i := 0; i < 300 && seen.Load() == nil; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if fp, _ := seen.Load().(string); fp != info.Fingerprint || !ValidFingerprint(fp) {
		t.Fatalf("the machine's key fingerprint %q and the owner's %q differ", fp, info.Fingerprint)
	}
	if _, known := r.reg.Key("laptop"); known || r.reg.Len() != 0 {
		t.Fatal("a machine is in the registry before the owner's last approval")
	}
	// nothing connects before the approval: the id is not a machine
	a := &Agent{id: "laptop", key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32)), dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	mn := randHex(16)
	if ch, err := a.challenge(context.Background(), r.addr, mn); err == nil {
		hdr := map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "laptop", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(a.key, connectTranscript("laptop", mn, ch, r.addr))}
		if _, _, _, err := a.upgrade(context.Background(), r.addr, "/v1/control", hdr); err == nil {
			t.Fatal("a pending machine connected")
		}
	}
	if err := r.p.Approve("default", "laptop-2", Fingerprint(ed25519.PublicKey(make([]byte, 32)))); !errors.Is(err, ErrNoPending) {
		t.Fatalf("approval by another name: %v", err)
	}
	if err := r.p.Approve("default", "Laptop", Fingerprint(ed25519.PublicKey(make([]byte, 32)))); !errors.Is(err, ErrNoPending) {
		t.Fatalf("approval by another case: %v", err)
	}
	if r.reg.Len() != 0 {
		t.Fatal("a wrong name wrote the registry")
	}
	if err := r.approve("laptop"); err != nil {
		t.Fatal(err)
	}
	out := <-done
	if out.err != nil || out.j.ID != "laptop" || !bytes.Equal(out.j.Server, r.key.Public()) {
		t.Fatalf("%+v %v", out.j, out.err)
	}
	if k, ok := r.reg.Key("laptop"); !ok || !bytes.Equal(k, out.j.Key.Public().(ed25519.PublicKey)) {
		t.Fatal("the registry does not hold the machine's own key")
	}
	// the file is a registry the M1.1 loader reads, private
	if reg, err := LoadRegistry(filepath.Join(r.dir, "registry.json")); err != nil || len(reg) != 1 {
		t.Fatalf("LoadRegistry: %v %d", err, len(reg))
	}
	// and the joined machine connects, pinned to the server key
	pa := &Agent{id: out.j.ID, key: out.j.Key, pinned: out.j.Server, dial: a.dial}
	mn = randHex(16)
	ch, err := pa.challenge(context.Background(), r.addr, mn)
	if err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "laptop", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(pa.key, connectTranscript("laptop", mn, ch, r.addr))}
	conn, _, _, err := pa.upgrade(context.Background(), r.addr, "/v1/control", hdr)
	if err != nil {
		t.Fatalf("the joined machine could not connect: %v", err)
	}
	conn.Close()
	for _, l := range strings.Split(r.audit.text(), "\n") {
		if strings.Contains(l, code) || strings.Contains(l, hex.EncodeToString(out.j.Key.Public().(ed25519.PublicKey))) {
			t.Errorf("the audit holds a secret: %q", l)
		}
	}
	if !r.audit.has("machine_paired") {
		t.Error("no audit line of the pairing")
	}
}

// a server of its own that records what it is sent
type fakeJoinServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	hits []string
}

func (f *fakeJoinServer) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits...)
}

func newFakeServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte)) *fakeJoinServer {
	f := &fakeJoinServer{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		f.mu.Lock()
		f.hits = append(f.hits, r.URL.Path)
		f.mu.Unlock()
		handler(w, r, b)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeJoinServer) addr() string { return strings.TrimPrefix(f.srv.URL, "http://") }

func TestAFakeServerWithAnotherKeyGetsNothingDerivedFromTheCode(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	fk, _ := NewServerKey()
	f := newFakeServer(t, func(w http.ResponseWriter, rq *http.Request, body []byte) {
		var in struct{ Nonce string }
		_ = json.Unmarshal(body, &in)
		sn := randHex(16)
		_ = json.NewEncoder(w).Encode(map[string]string{"server_key": hex.EncodeToString(fk.Public()), "nonce": sn, "sig": fk.sign(joinTranscript(in.Nonce, sn, rq.Host))})
	})
	o := r.opts(code, "laptop")
	o.Dial = f.addr() // the person's mistyped or phished name leads here; the fingerprint in the join command is the real server's
	if _, err := Join(context.Background(), o); !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("%v", err)
	}
	if p := f.paths(); len(p) != 1 || p[0] != "/v1/pair/hello" {
		t.Fatalf("the fake server was sent %v: only the hello (the machine's own nonce) may go", p)
	}
}

func TestAFakeServerThatShowsTheRealKeyButCannotSignGetsNothingDerivedFromTheCode(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	fk, _ := NewServerKey()
	f := newFakeServer(t, func(w http.ResponseWriter, rq *http.Request, body []byte) {
		var in struct{ Nonce string }
		_ = json.Unmarshal(body, &in)
		sn := randHex(16)
		// the real server's PUBLIC key (it can be shown by anyone) and a signature of its own key
		_ = json.NewEncoder(w).Encode(map[string]string{"server_key": hex.EncodeToString(r.key.Public()), "nonce": sn, "sig": fk.sign(joinTranscript(in.Nonce, sn, rq.Host))})
	})
	o := r.opts(code, "laptop")
	o.Dial = f.addr()
	if _, err := Join(context.Background(), o); !errors.Is(err, ErrServerSignature) {
		t.Fatalf("%v", err)
	}
	if p := f.paths(); len(p) != 1 {
		t.Fatalf("the fake server was sent %v", p)
	}
}

func TestARelayToTheRealServerIsRefusedByTheNameTheMachineTyped(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	// the relay forwards the machine's hello to the real server under the real server's own name and hands the real answer back
	f := newFakeServer(t, func(w http.ResponseWriter, rq *http.Request, body []byte) {
		st, out := post(t, r.addr, joinName, rq.URL.Path, json.RawMessage(body))
		w.WriteHeader(st)
		_, _ = io.WriteString(w, out)
	})
	o := r.opts(code, "laptop")
	o.Host, o.Dial = "evil.example", f.addr() // the machine typed another name than the real server's
	if _, err := Join(context.Background(), o); !errors.Is(err, ErrServerSignature) {
		t.Fatalf("relay under the real name: %v", err)
	}
	if p := f.paths(); len(p) != 1 {
		t.Fatalf("the relay was sent %v", p)
	}
	// a relay that keeps the name the machine typed is refused by the real server, which does not answer to it
	g := newFakeServer(t, func(w http.ResponseWriter, rq *http.Request, body []byte) {
		st, out := post(t, r.addr, rq.Host, rq.URL.Path, json.RawMessage(body))
		w.WriteHeader(st)
		_, _ = io.WriteString(w, out)
	})
	o.Dial = g.addr()
	if _, err := Join(context.Background(), o); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("relay under the typed name: %v", err)
	}
	if len(r.p.Pending("default")) != 0 || r.reg.Len() != 0 {
		t.Fatal("a relayed join made something")
	}
}

func TestAReplayedJoinIsRefusedAndAProofOfAnotherConnectionIsWrong(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	req := h.request("laptop", false)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", req); st != 200 {
		t.Fatalf("the first join: %d %s", st, body)
	}
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", req); st == 200 {
		t.Fatal("a recorded join was accepted twice")
	}
	// a new code, a proof recorded on one connection and sent on another: the nonce of the new hello is not in it
	code2, _, _ := r.p.NewCode("default")
	h1 := r.hand(t, code2)
	old := h1.request("second", false)
	h2 := r.hand(t, code2)
	old.NS = h2.snonce
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", old); st == 200 {
		t.Fatal("a proof of another connection was accepted")
	}
	if len(r.p.Pending("default")) != 1 {
		t.Fatalf("pending: %v", r.p.Pending("default"))
	}
}

func TestAnOldCodeAndAUsedCodeAreRefused(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	r.advance(JoinCodeLife + time.Second)
	if _, err := Join(context.Background(), r.opts(code, "laptop")); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("an old code: %v", err)
	}
	code, _, _ = r.p.NewCode("default")
	h := r.hand(t, code)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("one", false)); st != 200 {
		t.Fatal("the first use")
	}
	if _, err := Join(context.Background(), r.opts(code, "two")); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("a used code: %v", err)
	}
	// a pending machine that nobody approved expires, and an approval after that finds nothing
	pid := r.pendingID(t)
	r.advance(PendingLife + time.Second)
	if err := r.p.Approve("default", "one", Fingerprint(ed25519.PublicKey(make([]byte, 32)))); !errors.Is(err, ErrNoPending) {
		t.Fatalf("an expired approval: %v", err)
	}
	if st, body := post(t, r.addr, joinName, "/v1/pair/wait", map[string]string{"pending": pid}); st != 200 || !strings.Contains(body, "expired") {
		t.Fatalf("the machine is told %d %s", st, body)
	}
	if r.reg.Len() != 0 {
		t.Fatal("an expired machine is in the registry")
	}
}

func (r *pairRig) pendingID(t *testing.T) string {
	t.Helper()
	r.p.mu.Lock()
	defer r.p.mu.Unlock()
	for k := range r.p.pending {
		return k
	}
	t.Fatal("none pending")
	return ""
}

func TestTwoMachinesWithOneCodeOnlyOneWins(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	hs := make([]*handJoin, 8)
	for i := range hs {
		hs[i] = r.hand(t, code)
	}
	// the eight hello connections are closed by the server a moment after their answers; the eight joins that follow are at the limit of one address (8) only when those are counted out
	// (PAIR-ANSWER-LOST: the first version of this test did not wait, and a join of a connection the limit refused was served and its answer cut)
	r.waitNoPreAuth(t)
	type outcome struct {
		status int
		err    error
	}
	res := make([]outcome, len(hs))
	var wg sync.WaitGroup
	for i := range hs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b, _ := json.Marshal(hs[i].request("m-"+string(rune('a'+i)), false))
			req, _ := http.NewRequest(http.MethodPost, "http://"+r.addr+"/v1/pair/join", bytes.NewReader(b))
			req.Host = joinName
			req.Header.Set("Content-Type", "application/json")
			resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
			res[i].err = err
			if err == nil {
				res[i].status = resp.StatusCode
				resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()
	won := 0
	for _, o := range res {
		if o.err == nil && o.status == 200 {
			won++
		}
	}
	// what the hub took and what the machines were told must be the same number: a join taken whose answer was not seen is a machine that spent its code for nothing
	if pending := len(r.p.Pending("default")); won != 1 || pending != 1 {
		t.Fatalf("%d joins won, %d pending: a code is single use; the answers were %+v", won, pending, res)
	}
}

// waitNoPreAuth waits until the hub has counted out every connection that has not proved a key (the state it settles to, not a time).
func (r *pairRig) waitNoPreAuth(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.h.mu.Lock()
		n := len(r.h.pre)
		r.h.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections are still counted before a key", n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestFiveWrongProofsBurnTheCodeAndTenInAMinuteBlockTheAddress(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	for i := 0; i < wrongPerCode; i++ {
		h := r.hand(t, code)
		if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", true)); st == 200 {
			t.Fatal("a wrong proof")
		}
	}
	h := r.hand(t, code)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st == 200 {
		t.Fatal("the right proof of a burned code")
	}
	// ten wrong proofs in a minute from one address block it for the rest of the minute, a fresh code with them
	// (a wrong proof counts against the address only against a LIVE code, and a code dies at five: two codes make ten)
	for c := 0; c < wrongPerAddress/wrongPerCode; c++ {
		code2, _, _ := r.p.NewCode("default")
		for i := 0; i < wrongPerCode; i++ {
			h := r.hand(t, code2)
			post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", true))
		}
	}
	code3, _, _ := r.p.NewCode("default")
	h = r.hand(t, code3)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st != http.StatusTooManyRequests {
		t.Fatalf("a blocked address: %d", st)
	}
	r.advance(addressWindow + time.Second)
	h = r.hand(t, code3)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st != 200 {
		t.Fatalf("after the minute: %d %s", st, body)
	}
}

func TestAWrongProofAnUnknownCodeAndAWrongHostAreAnsweredAlike(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	wrong := h.request("laptop", true)
	st1, b1 := post(t, r.addr, joinName, "/v1/pair/join", wrong)
	h2 := r.hand(t, code)
	unk := h2.request("laptop", false)
	unk.KID = strings.Repeat("a", 16)
	st2, b2 := post(t, r.addr, joinName, "/v1/pair/join", unk)
	h3 := r.hand(t, code)
	st3, b3 := post(t, r.addr, "127.0.0.1:1", "/v1/pair/join", h3.request("laptop", false))
	if st1 != st2 || b1 != b2 || st1 != st3 || b1 != b3 || st1 != http.StatusForbidden {
		t.Fatalf("%d %q / %d %q / %d %q", st1, b1, st2, b2, st3, b3)
	}
}

func TestANameThatExistsOrWaitsIsRefusedAndTheCodeIsNotSpent(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st != 200 {
		t.Fatal("first")
	}
	if err := r.approve("laptop"); err != nil {
		t.Fatal(err)
	}
	code2, _, _ := r.p.NewCode("default")
	h = r.hand(t, code2)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st != http.StatusConflict || !strings.Contains(body, "name_taken") {
		t.Fatalf("a machine's name taken again: %d %s", st, body)
	}
	h = r.hand(t, code2)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", h.request("other", false)); st != 200 {
		t.Fatalf("the code was spent by a refusal: %d %s", st, body)
	}
}

func TestPairingIsOffUnlessSwitchedOn(t *testing.T) {
	rr := newRig(t, "m-1")
	st, _ := post(t, rr.addr, rr.addr, "/v1/pair/hello", map[string]string{"nonce": randHex(16)})
	if st != http.StatusNotFound {
		t.Fatalf("pairing without EnablePairing answers %d", st)
	}
	r := newPairRig(t)
	for name, c := range map[string]struct {
		host, ct, method string
		origin           bool
	}{
		"a host that is not ours": {"evil.example", "application/json", "POST", false},
		"text/plain":              {joinName, "text/plain", "POST", false},
		"an Origin":               {joinName, "application/json", "POST", true},
		"a GET":                   {joinName, "application/json", "GET", false},
	} {
		req, _ := http.NewRequest(c.method, "http://"+r.addr+"/v1/pair/hello", strings.NewReader(`{"nonce":"`+randHex(16)+`"}`))
		req.Host = c.host
		req.Header.Set("Content-Type", c.ct)
		if c.origin {
			req.Header.Set("Origin", "http://evil.example")
		}
		resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
}

func TestAPinnedMachineRefusesAServerOfAnotherKeyAndAStrangerGetsTheSameShape(t *testing.T) {
	r := newPairRig(t)
	other, _ := NewServerKey()
	pa := &Agent{id: "laptop", key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, 32)), pinned: other.Public(), dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	if _, err := pa.challenge(context.Background(), r.addr, randHex(16)); !errors.Is(err, ErrServerNotPinned) {
		t.Fatalf("a server of another key: %v", err)
	}
	pa.pinned = r.key.Public()
	if _, err := pa.challenge(context.Background(), r.addr, randHex(16)); err != nil {
		t.Fatalf("the right server, an id it does not know: %v (a stranger is signed for like a machine)", err)
	}
}

func TestRevokeRemovesTheMachineAndEndsItsSession(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false))
	if err := r.approve("laptop"); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Revoke("default", "laptop"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.reg.Key("laptop"); ok || r.reg.Len() != 0 {
		t.Fatal("still a machine")
	}
	if err := r.p.Revoke("default", "laptop"); !errors.Is(err, ErrNoMachine) {
		t.Fatalf("%v", err)
	}
	if reg, err := OpenFileRegistry(filepath.Join(r.dir, "registry.json"), false); err != nil || reg.Len() != 0 {
		t.Fatalf("the file: %v", err)
	}
}

func TestACodeIsOf128BitsInACanonicalShapeAndIsNeverKept(t *testing.T) {
	r := newPairRig(t)
	code, exp, err := r.p.NewCode("default")
	if err != nil || len(code) != 26 || !exp.After(r.now()) {
		t.Fatalf("%q %v %v", code, exp, err)
	}
	b, ok := ParseCode(code)
	if !ok || len(b) != 16 {
		t.Fatal("not 16 bytes")
	}
	for name, bad := range map[string]string{"lowercase": strings.ToLower(code), "short": code[:25], "long": code + "A", "a char outside the alphabet": code[:25] + "1", "a non-canonical last char": code[:25] + "B"} {
		if bad == code {
			continue
		}
		if _, ok := ParseCode(bad); ok && bad != code {
			t.Errorf("%s accepted", name)
		}
	}
	r.p.mu.Lock()
	for _, c := range r.p.codes {
		if bytes.Contains(c.key, b) {
			t.Error("the code is in the table")
		}
	}
	r.p.mu.Unlock()
	for i := 0; i < maxJoinCodes; i++ {
		_, _, _ = r.p.NewCode("default")
	}
	if _, _, err := r.p.NewCode("default"); !errors.Is(err, ErrTooManyCodes) {
		t.Fatalf("%v", err)
	}
	if _, _, err := r.p.NewCode("someone-else"); err == nil {
		t.Fatal("a second owner")
	}
}

func TestTheServerKeyFileIsPrivateMadeOnceAndNeverOverwritten(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	f := filepath.Join(dir, "server.key")
	k1, err := LoadServerKey(f, true)
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	k2, err := LoadServerKey(f, true)
	if err != nil || k1.Fingerprint() != k2.Fingerprint() {
		t.Fatalf("a second load made another key: %v", err)
	}
	if !ValidFingerprint(k1.Fingerprint()) {
		t.Fatal("fingerprint shape")
	}
	_ = os.Chmod(f, 0o640)
	if _, err := LoadServerKey(f, true); err == nil {
		t.Fatal("a group-readable key file was read")
	}
	_ = os.Chmod(f, 0o600)
	_ = os.WriteFile(f, []byte("not hex"), 0o600)
	if _, err := LoadServerKey(f, true); err == nil {
		t.Fatal("a bad key file was read")
	}
	if _, err := LoadServerKey(filepath.Join(dir, "none"), false); err == nil {
		t.Fatal("a missing key file was made without create")
	}
}

func TestTheJoinedIdentityIsSavedPrivateAndNeverOverwritten(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	k, _ := NewServerKey()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	j := Joined{ID: "laptop", Key: priv, Server: k.Public(), Host: joinName, Fingerprint: k.Fingerprint()}
	if err := SaveJoined(dir, j); err != nil {
		t.Fatal(err)
	}
	if err := SaveJoined(dir, j); !errors.Is(err, ErrAlreadyJoined) {
		t.Fatalf("overwritten: %v", err)
	}
	back, err := LoadJoined(dir)
	if err != nil || back.ID != "laptop" || !bytes.Equal(back.Key, priv) || !bytes.Equal(back.Server, k.Public()) || back.Fingerprint != k.Fingerprint() {
		t.Fatalf("%+v %v", back, err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir %v", fi.Mode())
	}
	_ = os.Chmod(filepath.Join(dir, joinedName), 0o644)
	if _, err := LoadJoined(dir); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("a world-readable identity: %v", err)
	}
	if _, err := LoadJoined(t.TempDir()); !errors.Is(err, ErrNoJoined) {
		t.Fatalf("%v", err)
	}
}

func TestAJoinWithABadInputSendsNothing(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	n := 0
	f := newFakeServer(t, func(w http.ResponseWriter, rq *http.Request, body []byte) { n++ })
	for name, mut := range map[string]func(o *JoinOptions){
		"a code of another shape":        func(o *JoinOptions) { o.Code = strings.ToLower(o.Code) },
		"a fingerprint of another shape": func(o *JoinOptions) { o.Fingerprint = "sha256:ab" },
		"a name of another shape":        func(o *JoinOptions) { o.Name = "Bad Name" },
		"a host with a space":            func(o *JoinOptions) { o.Host = "a b" },
		"a dial that is not loopback":    func(o *JoinOptions) { o.Dial = "192.0.2.1:9" },
	} {
		o := r.opts(code, "laptop")
		o.Dial = f.addr()
		mut(&o)
		if _, err := Join(context.Background(), o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// a hello's nonce is for one join request: a wrong proof spends it, so the proofs cannot be tried one after another on one hello
func TestAHelloNonceIsSpentByTheFirstJoinRequestWhateverItWas(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", true)); st == 200 {
		t.Fatal("a wrong proof")
	}
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st == 200 {
		t.Fatal("the right proof on a nonce a wrong one already used")
	}
}

// the join must come under the host name the hello came under
func TestAJoinUnderAnotherHostNameThanTheHelloIsRefused(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code) // hello under joinName
	if st, _ := post(t, r.addr, r.addr, "/v1/pair/join", h.request("laptop", false)); st == 200 {
		t.Fatal("a join under the listen address after a hello under the join name")
	}
}

// the holder of the code must also hold the private key it names, and the pending list is bounded without spending the code of the one refused
func TestTheKeyMustBeHeldAndThePendingListIsBounded(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	req := h.request("laptop", false)
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	req.PSig = sign(other, ownTranscript(h.mnonce, h.snonce, joinName, req.Pub, req.Name)) // a key that is not the one it names
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", req); st != http.StatusBadRequest || !strings.Contains(body, "bad_key") {
		t.Fatalf("a key that is not held: %d %s", st, body)
	}
	h = r.hand(t, code)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", h.request("m-0", false)); st != 200 {
		t.Fatalf("the code was spent by the refusal: %d %s", st, body)
	}
	for i := 1; i < maxPendingJoins; i++ {
		c, _, err := r.p.NewCode("default")
		if err != nil {
			t.Fatal(err)
		}
		hh := r.hand(t, c)
		if st, body := post(t, r.addr, joinName, "/v1/pair/join", hh.request("m-"+string(rune('0'+i)), false)); st != 200 {
			t.Fatalf("pending %d: %d %s", i, st, body)
		}
	}
	// the code of the fifth is not spent by the refusal
	c5, _, err := r.p.NewCode("default")
	if err != nil {
		t.Fatal(err)
	}
	hh := r.hand(t, c5)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", hh.request("m-5", false)); st != http.StatusTooManyRequests || !strings.Contains(body, "too_many_pending") {
		t.Fatalf("a fifth waiting machine: %d %s", st, body)
	}
	if err := r.p.Deny("default", "m-0"); err != nil {
		t.Fatal(err)
	}
	hh = r.hand(t, c5)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", hh.request("m-5", false)); st != 200 {
		t.Fatalf("the code was spent by the cap: %d %s", st, body)
	}
}

// FIX-2308 (#2322 P3-1, mutant M2): a machine with a LIVE session is revoked: its session ends, it is no longer connected, and it cannot come back (the key is gone).
func TestRevokeEndsTheLiveSessionOfTheMachine(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false))
	if err := r.approve("laptop"); err != nil {
		t.Fatal(err)
	}
	a := &Agent{id: "laptop", key: h.priv, dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	mn := randHex(16)
	ch, err := a.challenge(context.Background(), r.addr, mn)
	if err != nil {
		t.Fatal(err)
	}
	conn, br, _, err := a.upgrade(context.Background(), r.addr, "/v1/control", map[string]string{"X-Cirak-Machine": "laptop", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(a.key, connectTranscript("laptop", mn, ch, r.addr))})
	if err != nil {
		t.Fatalf("an approved machine could not connect: %v", err)
	}
	defer conn.Close()
	_ = br
	writeLine(t, conn, `{"t":"hello","version":"`+Version+`","machine":"laptop"}`)
	for i := 0; i < 200 && !r.h.Connected("laptop"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !r.h.Connected("laptop") {
		t.Fatal("the machine never became connected")
	}
	if err := r.p.Revoke("default", "laptop"); err != nil {
		t.Fatal(err)
	}
	if !closes(conn, 3*time.Second) {
		t.Fatal("the session of a revoked machine is still open")
	}
	for i := 0; i < 200 && r.h.Connected("laptop"); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if r.h.Connected("laptop") {
		t.Fatal("a revoked machine is still connected")
	}
}
