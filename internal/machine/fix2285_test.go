package machine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// FIX-2285 (reviews #2289 and #2290 of PR #2285; D164): the last approval binds the KEY, not only the name; the four real test gaps P25, P26, P27 and P30; the cheap P3s.

// D164: a holder of a leaked code takes the name first; the owner's approval carries the full fingerprint of the entry that was shown, so a different key behind the same name refuses.
func TestD164TheApprovalBindsTheKeyAndNotOnlyTheName(t *testing.T) {
	r := newPairRig(t)
	c1, _, _ := r.p.NewCode("default")
	c2, _, _ := r.p.NewCode("default")
	// the attacker holds a leaked copy of a code and takes the expected name first
	atk := r.hand(t, c1)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", atk.request("build", false)); st != 200 {
		t.Fatal("the attacker's join")
	}
	// the real machine, with its own code, is refused for the name
	real := r.hand(t, c2)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", real.request("build", false)); st != http.StatusConflict || !strings.Contains(body, "name_taken") {
		t.Fatalf("%d %s", st, body)
	}
	pi := waitPending(t, r.p, "build")
	if pi.Fingerprint != Fingerprint(atk.pub) || len(pi.Short) != 12 || !strings.HasSuffix(strings.TrimPrefix(pi.Fingerprint, "sha256:"), "") || !strings.HasPrefix(strings.TrimPrefix(pi.Fingerprint, "sha256:"), pi.Short) {
		t.Fatalf("what the owner is shown: %+v", pi)
	}
	// the owner expected the REAL machine's key (the fingerprint it printed): another key behind the name refuses and writes nothing
	if err := r.p.Approve("default", "build", Fingerprint(real.pub)); !errors.Is(err, ErrApproveKey) {
		t.Fatalf("another key behind the name: %v", err)
	}
	if r.reg.Len() != 0 || len(r.p.Pending("default")) != 1 {
		t.Fatal("a refused approval changed something")
	}
	// malformed fingerprints, a prefix and an empty one refuse too
	for _, bad := range []string{"", pi.Short, strings.TrimPrefix(pi.Fingerprint, "sha256:"), pi.Fingerprint + "0", strings.ToUpper(pi.Fingerprint)} {
		if err := r.p.Approve("default", "build", bad); !errors.Is(err, ErrApproveKey) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if r.reg.Len() != 0 {
		t.Fatal("the registry holds a machine")
	}
	// the owner who compared and approved the entry shown: written, with the fingerprint in the audit line
	if err := r.p.Approve("default", "build", pi.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if k, ok := r.reg.Key("build"); !ok || !k.Equal(atk.pub) {
		t.Fatal("the registry does not hold the approved key")
	}
	found := false
	for _, l := range strings.Split(r.audit.text(), "\n") {
		if strings.HasPrefix(l, "machine_paired|build|") && strings.Contains(l, pi.Fingerprint) {
			found = true
		}
	}
	if !found {
		t.Fatalf("the audit line holds no fingerprint: %v", r.audit.text())
	}
}

func TestD164TheShortFingerprintIsTwelveHexDigitsOfTheSameDigest(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	fp := Fingerprint(pub)
	s := ShortFingerprint(fp)
	if !regexp.MustCompile(`^[0-9a-f]{12}$`).MatchString(s) || !strings.HasPrefix(strings.TrimPrefix(fp, "sha256:"), s) {
		t.Fatalf("%q of %q", s, fp)
	}
	for _, bad := range []string{"", "sha256:zz", "sha256:ab", strings.Repeat("a", 64)} {
		if ShortFingerprint(bad) != "" {
			t.Errorf("a short form of %q", bad)
		}
	}
}

// the machine prints the same short form while it waits
func TestD164TheMachinePrintsTheShortFormOfItsOwnKeyWhileItWaits(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	got := make(chan string, 1)
	o := r.opts(code, "laptop")
	o.OnPending = func(name, fp string) { got <- fp }
	done := make(chan error, 1)
	go func() { _, err := Join(context.Background(), o); done <- err }()
	pi := waitPending(t, r.p, "laptop")
	fp := <-got
	if fp != pi.Fingerprint {
		t.Fatalf("the machine says %q, the owner is shown %q", fp, pi.Fingerprint)
	}
	if err := r.p.Approve("default", "laptop", pi.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// P25 (#2290): a join dials a loopback address only: nothing is dialed otherwise
func TestP25AJoinDialsALoopbackAddressOnly(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	var dialed atomic.Int32
	for _, c := range []struct{ host, dial string }{{"nodes.test", "192.0.2.1:9443"}, {"nodes.test", "[2001:db8::1]:9443"}, {"203.0.113.9:9443", ""}, {"nodes.example.org", ""}} {
		o := r.opts(code, "laptop")
		o.Host, o.Dial = c.host, c.dial
		o.DialFunc = func(ctx context.Context, addr string) (net.Conn, error) {
			dialed.Add(1)
			return nil, errors.New("must not dial")
		}
		if _, err := Join(context.Background(), o); !errors.Is(err, ErrNotLoopback) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if dialed.Load() != 0 {
		t.Fatal("a non-loopback address was dialed")
	}
}

// P26 (#2290): the labels are all different, and a signature made for one use is no good for another
func TestP26TheLabelsAreDistinctAndASignatureOfOneUseIsNoGoodForAnother(t *testing.T) {
	labels := []string{labelJoin, labelServer, labelProof, labelOwn, labelCodeID, labelCodeK}
	seen := map[string]bool{}
	for _, l := range labels {
		if seen[l] || !strings.HasPrefix(l, "cirak-machine-") || !strings.HasSuffix(l, "-v1") {
			t.Fatalf("label %q repeated or of another shape", l)
		}
		seen[l] = true
	}
	// the machine's own proof signature over the bytes of the PROOF's transcript (another label) is refused as a proof of holding the key
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	req := h.request("laptop", false)
	req.PSig = sign(h.priv, []byte(labelProof+"\x00"+h.mnonce+"\x00"+h.snonce+"\x00"+joinName+"\x00"+req.Pub+"\x00"+req.Name))
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", req); st != http.StatusBadRequest || !strings.Contains(body, "bad_key") {
		t.Fatalf("a signature over another label: %d %s", st, body)
	}
	// and the server's join signature is no good as its connect signature
	if string(joinTranscript("a", "b", "h")) == string(serverTranscript("a", "b", "c", "h")) {
		t.Fatal("equal transcripts")
	}
	if verify(r.key.Public(), serverTranscript("laptop", "m", "c", "h"), r.key.sign(joinTranscript("m", "c", "h"))) {
		t.Fatal("a join signature passes as a server signature")
	}
}

// P27 (#2290): at most maxJoinNonces hellos are held; the oldest goes, the newest works
func TestP27TheNonceTableIsBounded(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	first := r.hand(t, code)
	for i := 0; i < maxJoinNonces+6; i++ {
		post(t, r.addr, joinName, "/v1/pair/hello", map[string]string{"nonce": randHex(16)})
		r.advance(time.Millisecond)
	}
	r.p.mu.Lock()
	n := len(r.p.nonces)
	r.p.mu.Unlock()
	if n > maxJoinNonces {
		t.Fatalf("%d nonces held, at most %d", n, maxJoinNonces)
	}
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", first.request("laptop", false)); st == 200 {
		t.Fatal("the oldest nonce survived the flood")
	}
	last := r.hand(t, code)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", last.request("laptop", false)); st != 200 {
		t.Fatalf("the newest hello does not work: %d %s", st, body)
	}
}

// P30 (#2290): a pinned machine refuses an answer signed for another host name, though the key is the right one (a relay)
func TestP30APinnedMachineRefusesAnAnswerSignedForAnotherHostName(t *testing.T) {
	key, _ := NewServerKey()
	const id = "laptop"
	mk := func(signedHost string) (*Agent, string, func()) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Machine, Nonce string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			c := randHex(16)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"challenge": c, "server_sig": key.sign(serverTranscript(id, in.Nonce, c, signedHost))})
		}))
		addr := strings.TrimPrefix(srv.URL, "http://")
		a := &Agent{id: id, key: ed25519.NewKeyFromSeed(make([]byte, 32)), pinned: key.Public(), dial: func(ctx context.Context, addr string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		}}
		return a, addr, srv.Close
	}
	a, addr, stop := mk("relay.example")
	defer stop()
	if _, err := a.challenge(context.Background(), addr, randHex(16)); !errors.Is(err, ErrServerNotPinned) {
		t.Fatalf("an answer signed for another host: %v", err)
	}
	a2, addr2, stop2 := mk("")
	defer stop2()
	_ = a2
	// the same key signing for the host the machine dialed passes
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Machine, Nonce string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		c := randHex(16)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"challenge": c, "server_sig": key.sign(serverTranscript(id, in.Nonce, c, r.Host))})
	}))
	defer srv.Close()
	a.dial = func(ctx context.Context, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", strings.TrimPrefix(srv.URL, "http://"))
	}
	if _, err := a.challenge(context.Background(), strings.TrimPrefix(srv.URL, "http://"), randHex(16)); err != nil {
		t.Fatalf("the right host: %v", err)
	}
	_ = addr2
}

// #2289 P3-1, #2290 P3-1: junk that names no code (an unknown nonce, an unknown code) never blocks the address; wrong proofs against a live code still do
func TestAnAddressIsBlockedOnlyByWrongProofsAgainstALiveCode(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	for i := 0; i < 3*wrongPerAddress; i++ {
		junk := joinRequest{NS: randHex(16), KID: randHex(8), Pub: strings.Repeat("a", 64), Name: "x", Proof: strings.Repeat("b", 64), PSig: strings.Repeat("c", 128)}
		if st, _ := post(t, r.addr, joinName, "/v1/pair/join", junk); st != http.StatusForbidden {
			t.Fatalf("junk %d: %d", i, st)
		}
		h := r.hand(t, code) // a good hello, then a join that names a code nobody made
		req := h.request("laptop", false)
		req.KID = randHex(8)
		if st, _ := post(t, r.addr, joinName, "/v1/pair/join", req); st != http.StatusForbidden {
			t.Fatalf("unknown code %d: %d", i, st)
		}
	}
	h := r.hand(t, code)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st != 200 {
		t.Fatalf("the owner's own join after the junk: %d %s", st, body)
	}
	if r.audit.has("pair_code_burned") {
		t.Fatal("a code was burned by junk")
	}
}

// #2290 P3-2 (c): a finished state is kept for as long as a pending one lives, so a slow machine still hears "approved"
func TestAnApprovalIsStillAnsweredAfterTheShortKeepOfTheOldCode(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	h := r.hand(t, code)
	st, body := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false))
	if st != 200 {
		t.Fatal(st, body)
	}
	var pend struct{ Pending string }
	_ = json.Unmarshal([]byte(body), &pend)
	if err := r.approve("laptop"); err != nil {
		t.Fatal(err)
	}
	r.advance(5 * time.Minute)
	if st, body := post(t, r.addr, joinName, "/v1/pair/wait", map[string]string{"pending": pend.Pending}); st != 200 || !strings.Contains(body, "approved") {
		t.Fatalf("five minutes after the approval: %d %s", st, body)
	}
	r.advance(PendingLife + time.Minute)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/wait", map[string]string{"pending": pend.Pending}); st != http.StatusForbidden {
		t.Fatalf("an old state is kept for ever: %d", st)
	}
}

// #2290 P3-2 (c): one transient error in the wait loop does not end a join that the owner then approves
func TestAJoinSurvivesATransientErrorWhileItWaits(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	var waits atomic.Int32
	o := r.opts(code, "laptop")
	base := func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	o.DialFunc = func(ctx context.Context, addr string) (net.Conn, error) {
		if pi := r.p.Pending("default"); len(pi) == 1 { // the machine is waiting: every second ask fails once
			if waits.Add(1)%2 == 1 {
				return nil, errors.New("a transient network error")
			}
		}
		return base(ctx, addr)
	}
	done := make(chan error, 1)
	go func() { _, err := Join(context.Background(), o); done <- err }()
	pi := waitPending(t, r.p, "laptop")
	time.Sleep(60 * time.Millisecond)
	if err := r.p.Approve("default", "laptop", pi.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("a transient error ended the join: %v", err)
	}
	if waits.Load() < 2 {
		t.Fatal("the test never made the network fail")
	}
}

// #2290 P3-4: a live code can be cancelled
func TestACodeCanBeCancelledBeforeItIsUsed(t *testing.T) {
	r := newPairRig(t)
	c1, _, _ := r.p.NewCode("default")
	c2, _, _ := r.p.NewCode("default")
	n, err := r.p.CancelCodes("default")
	if err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	for _, c := range []string{c1, c2} {
		h := r.hand(t, c)
		if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st == 200 {
			t.Fatal("a cancelled code joined")
		}
	}
	if !r.audit.has("pair_code_cancelled") {
		t.Fatalf("no audit line: %v", r.audit.text())
	}
	if n, err := r.p.CancelCodes("default"); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}
	if _, err := r.p.CancelCodes("someone-else"); err == nil {
		t.Fatal("a second owner's codes were cancelled by name")
	}
	// codes made after are good
	c3, _, _ := r.p.NewCode("default")
	h := r.hand(t, c3)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h.request("laptop", false)); st != 200 {
		t.Fatal("a new code")
	}
}

// #2289 P3-3: pairing writes the registry the hub reads, or it is not switched on
func TestPairingMustWriteTheRegistryTheHubReads(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	hubReg, _ := OpenFileRegistry(filepath.Join(dir, "a.json"), true)
	other, _ := OpenFileRegistry(filepath.Join(dir, "b.json"), true)
	key, _ := NewServerKey()
	h := NewHub(hubReg, nil)
	if _, err := h.EnablePairing(key, other, "x.test"); !errors.Is(err, ErrPairRegistry) {
		t.Fatalf("another registry: %v", err)
	}
	if h.Pairing() != nil {
		t.Fatal("pairing is on with a registry the hub does not read")
	}
	if _, err := h.EnablePairing(key, hubReg, "x.test"); err != nil || h.Pairing() == nil {
		t.Fatalf("the hub's own registry: %v", err)
	}
}

// #2289 P3-4: the test gaps its mutants showed
func TestTwoWaitingMachinesCannotTakeOneName(t *testing.T) {
	r := newPairRig(t)
	c1, _, _ := r.p.NewCode("default")
	c2, _, _ := r.p.NewCode("default")
	h1 := r.hand(t, c1)
	if st, _ := post(t, r.addr, joinName, "/v1/pair/join", h1.request("same", false)); st != 200 {
		t.Fatal("first")
	}
	h2 := r.hand(t, c2)
	if st, body := post(t, r.addr, joinName, "/v1/pair/join", h2.request("same", false)); st != http.StatusConflict || !strings.Contains(body, "name_taken") {
		t.Fatalf("a second waiting machine of the same name: %d %s", st, body)
	}
	if len(r.p.Pending("default")) != 1 {
		t.Fatal("two pending")
	}
}

func TestTheFileRegistryRefusesAKnownMachineAndASeventeenth(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	reg, err := OpenFileRegistry(filepath.Join(dir, "r.json"), true)
	if err != nil {
		t.Fatal(err)
	}
	pubs := map[string]ed25519.PublicKey{}
	for i := 0; i < 16; i++ {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		id := "m-" + string(rune('a'+i))
		pubs[id] = pub
		if err := reg.Add(Entry{ID: id, PublicKey: hex.EncodeToString(pub)}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	if err := reg.Add(Entry{ID: "m-a", PublicKey: hex.EncodeToString(pubs["m-b"])}); !errors.Is(err, ErrMachineKnown) {
		t.Fatalf("a known id: %v", err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := reg.Add(Entry{ID: "m-z", PublicKey: hex.EncodeToString(pub)}); !errors.Is(err, ErrRegistryFull) {
		t.Fatalf("a seventeenth: %v", err)
	}
	if reg.Len() != 16 {
		t.Fatal(reg.Len())
	}
}

// #2289 P3-2, #2290 P3-2 (a, b): the state directory is checked BEFORE a join is tried
func TestPreflightJoinedStopsBeforeTheJoinWhenTheIdentityCannotBeKept(t *testing.T) {
	base := t.TempDir()
	_ = os.Chmod(base, 0o700)
	// a fresh directory is made private
	d := filepath.Join(base, "fresh")
	if err := PreflightJoined(d); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("%v %v", fi, err)
	}
	// an identity already there, readable or not, stops it
	if err := os.WriteFile(filepath.Join(d, joinedName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := PreflightJoined(d); !errors.Is(err, ErrAlreadyJoined) {
		t.Fatalf("a file of mode 0644: %v", err)
	}
	// a directory open to others stops it
	open := filepath.Join(base, "open")
	_ = os.Mkdir(open, 0o777)
	_ = os.Chmod(open, 0o777)
	if err := PreflightJoined(open); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("a directory of mode 0777: %v", err)
	}
	// a directory that cannot be made stops it
	ro := filepath.Join(base, "ro")
	_ = os.Mkdir(ro, 0o500)
	if os.Geteuid() != 0 {
		if err := PreflightJoined(filepath.Join(ro, "inner")); !errors.Is(err, ErrJoinedFile) {
			t.Fatalf("an unwritable parent: %v", err)
		}
	}
	// a name that is a file
	f := filepath.Join(base, "afile")
	_ = os.WriteFile(f, nil, 0o600)
	if err := PreflightJoined(f); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("a file where the directory should be: %v", err)
	}
}

func TestLoadJoinedAndSaveJoinedKeepToAPrivateDirectory(t *testing.T) {
	base := t.TempDir()
	_ = os.Chmod(base, 0o700)
	open := filepath.Join(base, "open")
	_ = os.Mkdir(open, 0o777)
	_ = os.Chmod(open, 0o777)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	srv, _, _ := ed25519.GenerateKey(rand.Reader)
	j := Joined{ID: "laptop", Key: priv, Server: srv, Host: "nodes.test"}
	if err := SaveJoined(open, j); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("a save into a directory open to others: %v", err)
	}
	good := filepath.Join(base, "good")
	if err := SaveJoined(good, j); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadJoined(good); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(good, 0o777)
	if _, err := LoadJoined(good); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("a load from a directory open to others: %v", err)
	}
}

// #2289 P3-5: the server key is not made in a directory that is not private
func TestTheServerKeyIsNotMadeInADirectoryOthersCanWriteTo(t *testing.T) {
	base := t.TempDir()
	_ = os.Chmod(base, 0o700)
	open := filepath.Join(base, "open")
	_ = os.Mkdir(open, 0o777)
	_ = os.Chmod(open, 0o777)
	p := filepath.Join(open, "server.key")
	if _, err := LoadServerKey(p, true); err == nil {
		t.Fatal("a key in an open directory")
	}
	if _, err := os.Lstat(p); err == nil {
		t.Fatal("a key file was left behind in a directory that is not private")
	}
}

// a wait that never gets an answer ends after a few network errors in a row: it does not go on for ever
func TestAJoinEndsWhenTheNetworkStaysDownWhileItWaits(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	o := r.opts(code, "laptop")
	var after atomic.Int32
	base := func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	o.DialFunc = func(ctx context.Context, addr string) (net.Conn, error) {
		if len(r.p.Pending("default")) == 1 {
			after.Add(1)
			return nil, errors.New("the network is down")
		}
		return base(ctx, addr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := Join(ctx, o); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("a network that stays down: %v", err)
	}
	if n := after.Load(); n < 2 || int(n) > maxWaitErrors+2 {
		t.Fatalf("%d asks while the network was down, want a few", n)
	}
}
