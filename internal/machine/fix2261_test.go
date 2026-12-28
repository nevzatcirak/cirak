package machine

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"strconv"
	"strings"
	"testing"
	"time"
)

// FIX-2243-2 (task #2261): the findings of re-reviews #2255 and #2258 on PR #2243.

// #2258 P2-A: the audit limit must not be keyed by an id the caller made up.
func TestAnAttachFloodWithInventedIdsWritesFewLinesAndKeepsFewKeys(t *testing.T) {
	r := newRig(t, "m-1")
	for i := 0; i < 300; i++ {
		id := "x-" + strconv.Itoa(i)
		do(t, r, "GET", "/v1/attach", "", map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": id, "X-Cirak-Stream": randHex(16), "X-Cirak-Session": randHex(16), "X-Cirak-Sig": strings.Repeat("0", 128)}, nil)
	}
	n := 0
	r.audit.mu.Lock()
	for _, l := range r.audit.lines {
		if strings.HasPrefix(l, "attach_refused|") {
			n++
			if !strings.HasPrefix(l, "attach_refused||") {
				t.Errorf("an invented id reached the audit: %q", l)
			}
		}
	}
	r.audit.mu.Unlock()
	if n > 5 {
		t.Errorf("%d attach_refused lines for 300 requests with invented ids", n)
	}
	r.hub.mu.Lock()
	keys := len(r.hub.lastAudit) + len(r.hub.swallowed)
	r.hub.mu.Unlock()
	if keys > 16 {
		t.Errorf("%d audit keys kept for 300 invented ids", keys)
	}
	// a real id of the registry still has its own line (the registry is the bound, 16 ids at most)
	do(t, r, "GET", "/v1/attach", "", map[string]string{"Connection": "Upgrade", "Upgrade": Version, "X-Cirak-Machine": "m-1", "X-Cirak-Stream": randHex(16), "X-Cirak-Session": randHex(16), "X-Cirak-Sig": strings.Repeat("0", 128)}, nil)
	if !r.audit.has("attach_refused") {
		t.Error("no line at all")
	}
}

// the keys of the limiter are bounded even when a caller of auditLocked passes any string
func TestTheAuditLimiterKeepsABoundedNumberOfKeysWhateverItIsGiven(t *testing.T) {
	r := newRig(t, "m-1")
	for i := 0; i < 5000; i++ {
		r.hub.auditNow("attach_refused", "id-"+strconv.Itoa(i), "")
	}
	r.hub.mu.Lock()
	n := len(r.hub.lastAudit) + len(r.hub.swallowed)
	r.hub.mu.Unlock()
	if n > 2*maxAuditKeys {
		t.Fatalf("%d keys kept", n)
	}
	// and after a minute they are pruned
	r.hub.setNow(func() time.Time { return time.Now().Add(2 * time.Minute) })
	r.hub.auditNow("attach_refused", "id-new", "")
	r.hub.mu.Lock()
	n = len(r.hub.lastAudit) + len(r.hub.swallowed)
	r.hub.mu.Unlock()
	if n > 4 {
		t.Fatalf("%d keys kept after a minute of quiet", n)
	}
}

// #2258 P3-B: the memory of given-up calls is by time, not a count of 64.
func TestAnHonestLateAnswerIsStillIgnoredAfterManyOtherCallsWereGivenUp(t *testing.T) {
	r := newRig(t, "m-1")
	c, br, _ := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	var first uint64
	for i := 0; i < 70; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		_, _ = r.hub.Call(ctx, "m-1", CallList, nil)
		cancel()
		f, err := ReadFrame(br, FromServer)
		for err == nil && f.T == tHeartbeat {
			f, err = ReadFrame(br, FromServer)
		}
		if err != nil || f.T != tCall {
			t.Fatalf("call %d: %+v %v", i, f, err)
		}
		if i == 0 {
			first = f.ID
		}
	}
	writeLine(t, c, `{"t":"answer","id":`+itoa(first)+`,"ok":true}`)
	time.Sleep(300 * time.Millisecond)
	if !r.hub.Connected("m-1") {
		t.Fatal("the honest late answer to the oldest of 70 given-up calls ended the session")
	}
	// the list is bounded in memory all the same
	s := r.hub.session("m-1")
	s.mu.Lock()
	n := len(s.forgot)
	s.mu.Unlock()
	if n > maxForgotten {
		t.Fatalf("%d ids remembered, bound %d", n, maxForgotten)
	}
	// after twice the call timeout the id is forgotten, and an answer to it is an answer to nothing
	r.hub.setNow(func() time.Time { return time.Now().Add(2*callWait + time.Second) })
	r.hub.session("m-1").forget(999999) // runs the pruning
	ss := r.hub.session("m-1")
	ss.mu.Lock()
	left := len(ss.forgot)
	ss.mu.Unlock()
	if left != 1 {
		t.Fatalf("%d ids kept after twice the call timeout, want only the new one", left)
	}
	writeLine(t, c, `{"t":"answer","id":`+itoa(first)+`,"ok":true}`)
	if !closes(c, 3*time.Second) {
		t.Fatal("an answer to an id given up long ago did not end the session")
	}
}

// #2258 P3-D: the table can hold every machine's quota, so challenge_full cannot be reached by honest quota use.
func TestTheChallengeTableHoldsTheQuotaOfEveryPossibleMachine(t *testing.T) {
	if MaxMachines*challengesPerMachine > maxChallenges {
		t.Fatalf("%d machines x %d challenges > the table of %d: the full table would be an oracle", MaxMachines, challengesPerMachine, maxChallenges)
	}
}

// #2255 P3-2 (N12): an unknown id costs a real Ed25519 verification, like a bad signature.
func TestAnUnknownIdRunsARealEd25519CheckLikeABadSignature(t *testing.T) {
	r := newRig(t, "m-1")
	a := agentFor(r, "m-1")
	mn := randHex(16)
	ch, _ := a.challenge(context.Background(), r.addr, mn)
	before := edChecks.Load()
	rawUpgrade(t, r, "m-1", map[string]string{"X-Cirak-Challenge": ch, "X-Cirak-Sig": strings.Repeat("0", 128)}, "")
	bad := edChecks.Load() - before
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	b := &Agent{id: "m-9", key: other, dial: a.dial}
	ch2, _ := b.challenge(context.Background(), r.addr, mn)
	before = edChecks.Load()
	rawUpgrade(t, r, "m-9", map[string]string{"X-Cirak-Challenge": ch2, "X-Cirak-Sig": sign(other, connectTranscript("m-9", mn, ch2, r.addr))}, "")
	unk := edChecks.Load() - before
	if bad != 1 || unk != 1 {
		t.Fatalf("Ed25519 verifications: bad signature %d, unknown id %d: both must be exactly 1", bad, unk)
	}
}

// a late answer is judged by the clock even when no later call was given up (nothing pruned the list yet)
func TestAnAnswerToACallGivenUpLongAgoEndsTheSessionEvenWithoutAnotherForget(t *testing.T) {
	r := newRig(t, "m-1")
	c, br, _ := r.rawSession("m-1")
	writeLine(t, c, `{"t":"hello","version":"`+Version+`","machine":"m-1"}`)
	r.waitConnected("m-1", true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	_, _ = r.hub.Call(ctx, "m-1", CallList, nil)
	cancel()
	f, err := ReadFrame(br, FromServer)
	for err == nil && f.T == tHeartbeat {
		f, err = ReadFrame(br, FromServer)
	}
	if err != nil || f.T != tCall {
		t.Fatalf("%+v %v", f, err)
	}
	r.hub.setNow(func() time.Time { return time.Now().Add(2*callWait + time.Second) })
	writeLine(t, c, `{"t":"answer","id":`+itoa(f.ID)+`,"ok":true}`)
	if !closes(c, 3*time.Second) {
		t.Fatal("an answer to a call given up more than twice the call timeout ago did not end the session")
	}
}

// the lines a quiet key swallowed are not lost when the limiter drops the key
func TestTheLinesAKeySwallowedAreReportedWhenItsEntryIsDropped(t *testing.T) {
	r := newRig(t, "m-1")
	for i := 0; i < 5; i++ {
		r.hub.auditNow("frame_refused", "m-1", "frame")
	}
	r.hub.setNow(func() time.Time { return time.Now().Add(2 * time.Minute) })
	r.hub.auditNow("frame_refused", "m-2", "frame")
	r.audit.mu.Lock()
	defer r.audit.mu.Unlock()
	ok := false
	for _, l := range r.audit.lines {
		if strings.HasPrefix(l, "audit_suppressed|m-1|4") {
			ok = true
		}
	}
	if !ok {
		t.Fatalf("no audit_suppressed line of 4 for m-1: %q", r.audit.lines)
	}
}
