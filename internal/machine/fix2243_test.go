package machine

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2243 (task #2251): the findings of reviews #2248 and #2249 on PR #2243.

var smallOrderKeys = []string{
	"0100000000000000000000000000000000000000000000000000000000000000", // the identity (y = 1)
	"0000000000000000000000000000000000000000000000000000000000000000", // y = 0 (order 4), the all-zero placeholder
	"0000000000000000000000000000000000000000000000000000000000000080", // y = 0, the other sign
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", // y = -1 (order 2)
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a", // order 8
	"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac03fa",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
	"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc85",
	"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", // y = p: a non-canonical encoding of the identity
	"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f", // y = p + 1
	"0100000000000000000000000000000000000000000000000000000000000080", // the identity with a sign bit
	"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", // y = -1 with a sign bit
}

// forgedSignature is the reviewer's proof: R = the base point, S = 1 verifies under the identity key for ANY message.
func forgedSignature() []byte {
	r, _ := hex.DecodeString("5866666666666666666666666666666666666666666666666666666666666666")
	s := make([]byte, 32)
	s[0] = 1
	return append(r, s...)
}

func TestASmallOrderKeyIsNotAMachineKey(t *testing.T) {
	id, _ := hex.DecodeString(smallOrderKeys[0])
	if !ed25519.Verify(ed25519.PublicKey(id), []byte("any message"), forgedSignature()) {
		t.Fatal("the premise: the forged signature verifies under the identity key")
	}
	for _, k := range smallOrderKeys {
		doc := `{"machines":[{"id":"m-1","public_key":"` + k + `"}]}`
		if _, err := ParseRegistry([]byte(doc)); err == nil {
			t.Errorf("the registry accepted the small-order key %s", k)
		}
		kb, _ := hex.DecodeString(k)
		if ValidPublicKey(ed25519.PublicKey(kb)) {
			t.Errorf("ValidPublicKey accepted %s", k)
		}
	}
	// a non-canonical alias (y + p) of a point that is a real key is refused too
	aliases := 0
	for y := 2; y < 19; y++ {
		k := make([]byte, 32)
		k[0] = byte(y)
		if ValidPublicKey(ed25519.PublicKey(k)) {
			alias := new(big.Int).Add(big.NewInt(int64(y)), edP).Bytes() // big endian, 32 bytes
			le := make([]byte, 32)
			for i := range alias {
				le[len(alias)-1-i] = alias[i]
			}
			if ValidPublicKey(ed25519.PublicKey(le)) {
				t.Errorf("the non-canonical alias of y=%d was accepted", y)
			}
			aliases++
		}
	}
	if aliases == 0 {
		t.Fatal("no small y is on the curve: the alias check proves nothing")
	}
	for i := 0; i < 20; i++ {
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		if !ValidPublicKey(pub) {
			t.Fatalf("a real key was refused: %x", pub)
		}
	}
	// the file loader and the check of `cirak config check` go through the same parser
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	f := filepath.Join(dir, "machines.json")
	_ = os.WriteFile(f, []byte(`{"machines":[{"id":"m-1","public_key":"`+smallOrderKeys[0]+`"}]}`), 0o600)
	if _, err := LoadRegistry(f); err == nil {
		t.Error("LoadRegistry accepted the identity key")
	}
}

func TestTheForgedSignatureOfASmallOrderKeyOpensNoSessionEvenIfTheRegistryHoldsTheKey(t *testing.T) {
	r := newRig(t, "m-1")
	idKey, _ := hex.DecodeString(smallOrderKeys[0])
	r.hub.reg = StaticRegistry{"m-1": ed25519.PublicKey(idKey)} // a registry that did not check (defence in depth: the hub checks too)
	a := &Agent{id: "m-1", dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
	mn := randHex(16)
	ch, err := a.challenge(context.Background(), r.addr, mn)
	if err != nil {
		t.Fatal(err)
	}
	resp := do(t, r, "GET", "/v1/control", "", map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "m-1", "X-Cirak-Challenge": ch, "X-Cirak-Sig": hex.EncodeToString(forgedSignature())}, nil)
	if resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("a forged signature of the identity key opened a control session")
	}
	if r.hub.Connected("m-1") {
		t.Fatal("connected")
	}
}

// ---- the three unpinned security lines of #2248 P2-2

func rawUpgrade(t *testing.T, r *rig, m string, hdr map[string]string, host string) *http.Response {
	t.Helper()
	h := map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": m}
	for k, v := range hdr {
		h[k] = v
	}
	return do(t, r, "GET", "/v1/control", host, h, nil)
}

func agentFor(r *rig, m string) *Agent {
	return &Agent{id: m, key: r.keys[m], dial: func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
}

func TestAChallengeIsSingleUseEvenAfterTheFirstSessionEnded(t *testing.T) {
	r := newRig(t, "m-1")
	a := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	hdr := map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "m-1", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, r.addr))}
	conn, br, _, err := a.upgrade(context.Background(), r.addr, "/v1/control", hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte(`{"t":"hello","version":"` + Version + `","machine":"m-1"}` + "\n"))
	_ = br
	r.waitConnected("m-1", true)
	conn.Close()
	r.waitConnected("m-1", false) // the first session is over: the key is free, so only the challenge can refuse the replay
	if resp := do(t, r, "GET", "/v1/control", "", hdr, nil); resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("the same challenge and signature opened a second session")
	}
}

func TestAnExpiredChallengeIsRefusedWithoutAnotherChallengeRequestSweepingIt(t *testing.T) {
	r := newRig(t, "m-1")
	a := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	r.hub.setNow(func() time.Time { return time.Now().Add(challengeLife + time.Second) })
	resp := rawUpgrade(t, r, "m-1", map[string]string{"X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, r.addr))}, "")
	if resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("an expired challenge opened a session")
	}
}

func TestTheHostDialedIsInTheSignatureNotOnlyInTheHostHeader(t *testing.T) {
	r := newRig(t, "m-1")
	a := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	// a fake server relays a signature the machine made for ITS address; the relay's Host header is the real one
	resp := rawUpgrade(t, r, "m-1", map[string]string{"X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, "127.0.0.1:1"))}, "")
	if resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("a signature made for another host was accepted under the right Host header")
	}
}

// ---- #2248 P3-3: an unknown id looks like a bad signature

// sameRefusal says two refusals are the same to a caller: the same status and the same headers, but for Date. Go's HTTP server stamps every response with a Date of one second's
// resolution, so two refusals that fall either side of a second differ in that header and in nothing the hub chose (FLAKE-MACHINE-2).
func sameRefusal(a, b *http.Response) bool {
	ha, hb := a.Header.Clone(), b.Header.Clone()
	ha.Del("Date")
	hb.Del("Date")
	return a.StatusCode == b.StatusCode && reflect.DeepEqual(ha, hb)
}

func TestSameRefusalLeavesOutDateAndNothingElse(t *testing.T) {
	mk := func(code int, kv ...string) *http.Response {
		h := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			h.Set(kv[i], kv[i+1])
		}
		return &http.Response{StatusCode: code, Header: h}
	}
	for name, c := range map[string]struct {
		a, b *http.Response
		want bool
	}{
		"only Date differs":      {mk(403, "Content-Length", "0", "Date", "a"), mk(403, "Content-Length", "0", "Date", "b"), true},
		"Date on one side only":  {mk(403, "Content-Length", "0", "Date", "a"), mk(403, "Content-Length", "0"), true},
		"another header differs": {mk(403, "Content-Length", "0", "Date", "a"), mk(403, "Content-Length", "0", "Date", "a", "X-Other", "1"), false},
		"a header value differs": {mk(403, "Content-Length", "0"), mk(403, "Content-Length", "1"), false},
		"the status differs":     {mk(403, "Date", "a"), mk(409, "Date", "a"), false},
	} {
		if got := sameRefusal(c.a, c.b); got != c.want {
			t.Errorf("%s: sameRefusal = %v, want %v", name, got, c.want)
		}
	}
}

// FLAKE-MACHINE-2: Go's HTTP server stamps every response with a Date header of one second's resolution, so two refusals that fall either side of a second differ in that header alone.
// This test makes them do so on purpose (it waits for the clock to pass a second between the two), so the comparison cannot depend on the speed of the machine.
func TestTwoRefusalsAcrossASecondAreTheSameRefusal(t *testing.T) {
	r := newRig(t, "m-1")
	first := rawUpgrade(t, r, "m-1", map[string]string{"X-Cirak-Challenge": randHex(16), "X-Cirak-Sig": strings.Repeat("0", 128)}, "")
	for start := time.Now().Unix(); time.Now().Unix() == start; {
		time.Sleep(20 * time.Millisecond)
	}
	second := rawUpgrade(t, r, "m-1", map[string]string{"X-Cirak-Challenge": randHex(16), "X-Cirak-Sig": strings.Repeat("0", 128)}, "")
	if first.Header.Get("Date") == second.Header.Get("Date") {
		t.Skip("the two refusals carry the same Date: the clock did not pass a second between them")
	}
	if !sameRefusal(first, second) {
		t.Fatalf("two refusals of one kind differ: (%d %v) and (%d %v)", first.StatusCode, first.Header, second.StatusCode, second.Header)
	}
}

func TestAnUnknownMachineIdIsRefusedExactlyLikeABadSignature(t *testing.T) {
	r := newRig(t, "m-1")
	a := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	bad := rawUpgrade(t, r, "m-1", map[string]string{"X-Cirak-Challenge": ch, "X-Cirak-Sig": strings.Repeat("0", 128)}, "")
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	b := &Agent{id: "m-9", key: other, dial: a.dial}
	ch2, err := b.challenge(context.Background(), r.addr, mn)
	if err != nil {
		t.Fatalf("a stranger gets a challenge: %v", err)
	}
	unk := rawUpgrade(t, r, "m-9", map[string]string{"X-Cirak-Challenge": ch2, "X-Cirak-Sig": sign(other, connectTranscript("m-9", mn, ch2, r.addr))}, "")
	if !sameRefusal(bad, unk) {
		t.Fatalf("a bad signature (%d %v) and an unknown id (%d %v) differ", bad.StatusCode, bad.Header, unk.StatusCode, unk.Header)
	}
	if got := r.hub.verifyCalls.Load(); got != 2 {
		t.Fatalf("the signature check ran %d times for two refusals: an unknown id must cost the same check", got)
	}
}

// ---- #2249 P2-1 and #2248 P3-7: the challenge table

func TestOneConnectionCannotFillTheChallengeTableAndStrangersStoreNothing(t *testing.T) {
	r := newRig(t, "m-1", "m-2")
	ask := func(m string) string {
		resp := do(t, r, "POST", "/v1/challenge", "", map[string]string{"Content-Type": "application/json"}, []byte(`{"machine":"`+m+`","nonce":"`+randHex(16)+`"}`))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("challenge for %s: %d", m, resp.StatusCode)
		}
		var out map[string]string
		b := make([]byte, 200)
		n, _ := resp.Body.Read(b)
		_ = out
		return string(b[:n])
	}
	real2 := ask("m-2")
	for i := 0; i < 300; i++ { // a flood in the name of m-1 and of ids that do not exist
		ask("m-1")
		ask("x-" + strings.Repeat("a", i%20))
	}
	r.hub.mu.Lock()
	n, per1 := len(r.hub.challenges), 0
	for _, c := range r.hub.challenges {
		if c.machine == "m-1" {
			per1++
		}
		if c.machine != "m-1" && c.machine != "m-2" {
			t.Errorf("a challenge was stored for the unknown id %q", c.machine)
		}
	}
	r.hub.mu.Unlock()
	if per1 > 4 || n > 8 {
		t.Fatalf("%d challenges stored, %d for m-1: the flood filled the table", n, per1)
	}
	_ = real2
	// m-2's own challenge survived the flood, and a genuine agent of m-2 still connects
	agent := r.agent("m-2", newFake("docker"), nil)
	r.serve(agent)
}

func TestTheChallengeEndpointWantsJSONAndNoOrigin(t *testing.T) {
	r := newRig(t, "m-1")
	body := []byte(`{"machine":"m-1","nonce":"` + randHex(16) + `"}`)
	for name, h := range map[string]map[string]string{
		"text/plain":   {"Content-Type": "text/plain"},
		"no type":      {},
		"an Origin":    {"Content-Type": "application/json", "Origin": "https://evil.example"},
		"json+charset": {"Content-Type": "application/json; charset=utf-8; x=y"},
	} {
		if resp := do(t, r, "POST", "/v1/challenge", "", h, body); resp.StatusCode == http.StatusOK {
			t.Errorf("%s: answered", name)
		}
	}
	if resp := do(t, r, "POST", "/v1/challenge", "", map[string]string{"Content-Type": "application/json"}, body); resp.StatusCode != http.StatusOK || !resp.Close {
		t.Errorf("the agent's own request: %d, connection closed after it: %v", resp.StatusCode, resp.Close)
	}
	// a fully valid signed request with an Origin is still refused, on the control route
	ag := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := ag.challenge(context.Background(), r.addr, mn)
	if resp := rawUpgrade(t, r, "m-1", map[string]string{"Origin": "https://evil.example", "X-Cirak-Challenge": ch, "X-Cirak-Sig": sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, r.addr))}, ""); resp.StatusCode == http.StatusSwitchingProtocols {
		t.Error("an Origin on the control route")
	}
	// the answer says the connection ends after it (a keep-alive connection must not carry many requests): read it raw, as a client that did not ask to close
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("POST /v1/challenge HTTP/1.1\r\nHost: " + r.addr + "\r\nContent-Type: application/json\r\nContent-Length: " + itoa(uint64(len(body))) + "\r\n\r\n" + string(body)))
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	raw, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || raw.StatusCode != http.StatusOK || !raw.Close {
		t.Errorf("a challenge on a keep-alive connection: %v close=%v", err, raw != nil && raw.Close)
	}
}

// ---- #2249 P2-2 and #2248 P3-9: a late honest answer

func TestALateAnswerToAForgottenCallDoesNotEndTheSession(t *testing.T) {
	r := newRig(t, "m-1")
	c, br, _ := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.hub.Call(ctx, "m-1", CallList, nil); done <- err }()
	f, err := ReadFrame(br, FromServer)
	for err == nil && f.T == tHeartbeat {
		f, err = ReadFrame(br, FromServer)
	}
	if err != nil || f.T != tCall {
		t.Fatalf("call frame: %+v %v", f, err)
	}
	if e := <-done; e == nil {
		t.Fatal("the call should have timed out")
	}
	writeLine(t, c, `{"t":"answer","id":`+itoa(f.ID)+`,"ok":true}`) // the honest, late answer
	time.Sleep(300 * time.Millisecond)
	if !r.hub.Connected("m-1") {
		t.Fatal("a late honest answer ended the session")
	}
	writeLine(t, c, `{"t":"answer","id":`+itoa(f.ID)+`,"ok":true}`) // a second answer to the same forgotten call is ignored too
	writeLine(t, c, `{"t":"answer","id":99999,"ok":true}`)          // an answer to an id that was never issued still ends it
	if !closes(c, 3*time.Second) {
		t.Fatal("an answer to an id never issued did not end the session")
	}
}

func itoa(n uint64) string {
	return strings.TrimSpace(strings.Join(strings.Fields(string(appendUint(nil, n))), ""))
}

func appendUint(b []byte, n uint64) []byte {
	if n == 0 {
		return append(b, '0')
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return append(b, d...)
}

// ---- #2249 P3-2: bytes right behind the upgrade request

func TestAHelloSentBehindTheUpgradeRequestIsNotLost(t *testing.T) {
	r := newRig(t, "m-1")
	a := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := "GET /v1/control HTTP/1.1\r\nHost: " + r.addr + "\r\nConnection: Upgrade\r\nUpgrade: " + Version + "\r\nX-Cirak-Machine: m-1\r\nX-Cirak-Challenge: " + ch + "\r\nX-Cirak-Sig: " + sign(r.keys["m-1"], connectTranscript("m-1", mn, ch, r.addr)) + "\r\n\r\n"
	_, _ = conn.Write([]byte(req + `{"t":"hello","version":"` + Version + `","machine":"m-1"}` + "\n"))
	r.waitConnected("m-1", true)
}

// ---- #2249 P3-3: exact keys, no duplicates

func TestFramesAndArgumentsAreExactNoCaseVariantsNoDuplicateKeys(t *testing.T) {
	for _, bad := range []string{`{"T":"heartbeat"}`, `{"t":"heartbeat","t":"heartbeat"}`, `{"t":"hello","t":"heartbeat","version":"` + Version + `","machine":"m-1"}`, `{"t":"answer","ID":1,"ok":true}`} {
		if _, err := ReadFrame(NewReader(strings.NewReader(bad+"\n")), FromMachine); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := ReadFrame(NewReader(strings.NewReader(`{"t":"heartbeat"}`+"\n")), FromMachine); err != nil {
		t.Errorf("a good frame: %v", err)
	}
	p := newFake("docker")
	a, _ := NewAgent("m-1", func() ed25519.PrivateKey { _, k, _ := ed25519.GenerateKey(rand.Reader); return k }(), p, nil)
	ws := newWS(t)
	for _, raw := range []string{`{"ID":"` + ws + `"}`, `{"id":"` + ws + `","id":"` + ws + `"}`, `{"id":"` + ws + `","Id":"` + ws + `"}`} {
		if _, code, reason := a.handle(context.Background(), CallStart, []byte(raw)); code == "" || reason != ReasonBadArgs {
			t.Errorf("accepted args %s", raw)
		}
	}
	if len(p.log) != 0 {
		t.Fatalf("reached the provider: %v", p.log)
	}
}

// ---- #2248 P3-4, P3-5, P3-6, P3-11

func TestTheStreamLimitIsEightAndACallFrameCarriesNothingBeyondItsFields(t *testing.T) {
	if MaxStreams != 8 {
		t.Fatalf("MaxStreams is %d: the ADR says 8", MaxStreams)
	}
	for _, f := range []Frame{
		{T: tCall, ID: 1, Call: CallList, Stream: randHex(16)},
		{T: tCall, ID: 1, Call: CallList, Kind: KindRun},
		{T: tCall, ID: 1, Call: CallList, Workspace: "ws_x"},
		{T: tCall, ID: 1, Call: CallList, DeadlineS: 5},
		{T: tCall, ID: 1, Call: CallList, OK: true},
		{T: tCall, ID: 1, Call: CallList, Code: "X"},
		{T: tCall, ID: 1, Call: CallList, Version: Version},
		{T: tAttach, Stream: randHex(16), Kind: KindRun, Workspace: "ws_x", DeadlineS: 5, Call: CallList},
		{T: tAttach, Stream: randHex(16), Kind: KindRun, Workspace: "ws_x", DeadlineS: 5, ID: 3},
	} {
		if err := f.Validate(FromServer); err == nil {
			t.Errorf("accepted %+v", f)
		}
	}
}

func TestNoArgumentStructCanCarryAnEnvironmentAMountAnArgvOrASecret(t *testing.T) {
	allowed := map[string]bool{"id": true, "root": true, "template": true, "worker": true, "kind": true, "exported": true, "ref": true, "receipt": true, "status": true}
	for _, v := range []any{createArgs{}, idArgs{}, deleteArgs{}, receiptArgs{}, summary{}} {
		ty := reflect.TypeOf(v)
		for i := 0; i < ty.NumField(); i++ {
			tag := strings.Split(ty.Field(i).Tag.Get("json"), ",")[0]
			if !allowed[tag] {
				t.Errorf("%s has the field %q", ty.Name(), tag)
			}
		}
	}
}

func TestTheWorkerNameHasACharsetAndTheMachineRefusesTheRest(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	p := newFake("docker")
	a, _ := NewAgent("m-1", priv, p, nil)
	for _, w := range []string{"a b", "a;b", "../x", "a\nb", "$(id)", strings.Repeat("a", 65)} {
		raw := `{"id":"` + newWS(t) + `","root":"/srv/a","template":"dev","worker":` + jsonString(w) + `}`
		if _, _, reason := a.handle(context.Background(), CallCreate, []byte(raw)); reason != ReasonBadArgs {
			t.Errorf("worker %q accepted", w)
		}
	}
	for _, w := range []string{"", "w1", "worker-2.a_b"} {
		raw := `{"id":"` + newWS(t) + `","root":"/srv/a","template":"dev","worker":` + jsonString(w) + `}`
		if _, code, _ := a.handle(context.Background(), CallCreate, []byte(raw)); code != "" {
			t.Errorf("worker %q refused", w)
		}
	}
}

func jsonString(s string) string {
	b, _ := jsonMarshal(s)
	return string(b)
}

// ---- #2249 P3-1: the audit rate limit is per event and machine, and says what it swallowed

func TestTwoMachinesConnectingTogetherAreBothAuditedAndASwallowedLineIsCounted(t *testing.T) {
	r := newRig(t, "m-1", "m-2")
	r.serve(r.agent("m-1", newFake("docker"), nil))
	r.serve(r.agent("m-2", newFake("docker"), nil))
	n1, n2 := 0, 0
	r.audit.mu.Lock()
	for _, l := range r.audit.lines {
		if l == "machine_connected|m-1|" {
			n1++
		}
		if l == "machine_connected|m-2|" {
			n2++
		}
	}
	r.audit.mu.Unlock()
	if n1 != 1 || n2 != 1 {
		t.Fatalf("m-1 audited %d times, m-2 %d: %q", n1, n2, r.audit.text())
	}
	for i := 0; i < 5; i++ {
		do(t, r, "GET", "/v1/other", "", nil, nil)
		do(t, r, "POST", "/v1/challenge", "", map[string]string{"Content-Type": "text/plain"}, []byte("x"))
	}
	r.hub.setNow(func() time.Time { return time.Now().Add(5 * time.Second) })
	do(t, r, "POST", "/v1/challenge", "", map[string]string{"Content-Type": "text/plain"}, []byte("x"))
	if !r.audit.has("audit_suppressed") {
		t.Errorf("no line says how many were swallowed: %q", r.audit.text())
	}
}

// ---- #2248 P3-10: the agent's own cap

type blockingProvider struct {
	*fakeProvider
	release chan struct{}
}

func (b *blockingProvider) Start(ctx context.Context, id workspace.ID) error {
	<-b.release
	return b.fakeProvider.Start(ctx, id)
}

func TestTheAgentRunsAtMostEightCallsAtOnceAndAnswersTheRestInTheOpenWithAClosedWord(t *testing.T) {
	r := newRig(t, "m-1")
	bp := &blockingProvider{fakeProvider: newFake("docker"), release: make(chan struct{})}
	bp.ws[workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")] = &workspace.Workspace{}
	r.serve(r.agent("m-1", bp, nil))
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused := 0
	for i := 0; i < 14; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := r.hub.Call(ctx, "m-1", CallStart, idArgs{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"})
			if ce, ok := err.(*CallError); ok && ce.Reason == ReasonTooManyCalls {
				mu.Lock()
				refused++
				mu.Unlock()
			}
		}()
	}
	time.Sleep(1 * time.Second)
	close(bp.release)
	wg.Wait()
	if refused < 6 {
		t.Fatalf("%d calls were refused with %q, want at least 6 of 14", refused, ReasonTooManyCalls)
	}
}

var _ = bufio.NewReader

// #2249 P3-4 / #2248 P3-8: a data stream that arrives after its waiter gave up is closed, not leaked.
func TestAStreamThatArrivesAfterTheCallerGaveUpIsClosed(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	w := newStreamWait()
	w.abandon()
	if w.deliver(&streamConn{Conn: a, r: bufio.NewReader(a)}) {
		t.Fatal("a connection was delivered to a waiter that had gone")
	}
	// delivered a moment before the waiter gave up: abandon closes it
	c, d := net.Pipe()
	defer d.Close()
	w2 := newStreamWait()
	if !w2.deliver(&streamConn{Conn: c, r: bufio.NewReader(c)}) {
		t.Fatal("deliver")
	}
	w2.abandon()
	_ = d.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := d.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the delivered connection was not closed: %v", err)
	}
}
