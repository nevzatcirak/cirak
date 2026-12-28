package machine

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// FIX-2285-2 (task #2309): the cheap P3s of #2301 and #2302 on the library side.

// #2301 P3-3: the count of failed asks starts again after an answer, so a long wait through a flaky network is not cut after five errors in all.
func TestTheWaitFailureCountStartsAgainAfterAnAnswer(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	o := r.opts(code, "laptop")
	var dials atomic.Int32
	base := func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	o.DialFunc = func(ctx context.Context, addr string) (net.Conn, error) {
		if len(r.p.Pending("default")) == 1 { // waiting: maxWaitErrors failures, then one answer, again and again
			if n := int(dials.Add(1)); n%(maxWaitErrors+1) != 0 {
				return nil, errors.New("a transient network error")
			}
		}
		return base(ctx, addr)
	}
	done := make(chan error, 1)
	go func() { _, err := Join(context.Background(), o); done <- err }()
	pi := waitPending(t, r.p, "laptop")
	for i := 0; i < 400 && dials.Load() < int32(3*(maxWaitErrors+1)); i++ { // three rounds: more failures than the count allows in a row, fewer than it allows between answers
		time.Sleep(10 * time.Millisecond)
	}
	if err := r.p.Approve("default", "laptop", pi.Fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the failures were counted across answers: %v (%d asks)", err, dials.Load())
	}
	if dials.Load() < int32(3*(maxWaitErrors+1)) {
		t.Fatalf("the test did not make enough failures: %d", dials.Load())
	}
}

// #2301 P3-3: EnablePairing refuses a nil key and a nil registry.
func TestEnablePairingRefusesANilKeyOrRegistry(t *testing.T) {
	r := newPairRig(t)
	h := NewHub(r.reg, nil)
	defer h.Close()
	if p, err := h.EnablePairing(nil, r.reg, "x"); p != nil || !errors.Is(err, ErrPairRegistry) {
		t.Fatalf("a nil key: %v %v", p, err)
	}
	if p, err := h.EnablePairing(r.key, nil, "x"); p != nil || !errors.Is(err, ErrPairRegistry) {
		t.Fatalf("a nil registry: %v %v", p, err)
	}
	if h.Pairing() != nil {
		t.Fatal("pairing was switched on by a refused call")
	}
}

// #2301 P3-1 and #2302 P3-D: a refused approval (the key is not the one shown) writes ONE closed line: the word, no name, no fingerprint. A name that waits for nobody writes none of it.
func TestARefusedApprovalWritesOneClosedAuditLine(t *testing.T) {
	r := newPairRig(t)
	code, _, _ := r.p.NewCode("default")
	o := r.opts(code, "laptop")
	done := make(chan error, 1)
	go func() { _, err := Join(context.Background(), o); done <- err }()
	pi := waitPending(t, r.p, "laptop")
	other := "sha256:" + strings.Repeat("ab", 32)
	if err := r.p.Approve("default", "phone", pi.Fingerprint); !errors.Is(err, ErrNoPending) { // first, alone: a name that waits for nobody writes no refusal line
		t.Fatalf("%v", err)
	}
	if strings.Contains(r.audit.text(), "machine_approve_refused") {
		t.Fatalf("a name that waits for nobody was audited as a refused key:\n%s", r.audit.text())
	}
	if err := r.p.Approve("default", "laptop", other); !errors.Is(err, ErrApproveKey) {
		t.Fatalf("%v", err)
	}
	var n int
	for _, l := range strings.Split(r.audit.text(), "\n") {
		if strings.HasPrefix(l, "machine_approve_refused|") {
			n++
			if l != "machine_approve_refused||" {
				t.Errorf("the line holds more than its word: %q", l)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d lines of machine_approve_refused, want 1:\n%s", n, r.audit.text())
	}
	if strings.Contains(r.audit.text(), "ab"+"ab"+"ab"+"ab") || strings.Contains(r.audit.text(), "|laptop|") && strings.Contains(r.audit.text(), "approve_refused|laptop") {
		t.Errorf("a name or a fingerprint is in the refusal line")
	}
	if err := r.p.Approve("default", "laptop", pi.Fingerprint); err != nil { // the refusal changed nothing: the right key is still approved
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// #2301 nit: PreflightJoined takes away the directory it made when it then refuses.
func TestPreflightJoinedTakesAwayTheDirectoryItMadeWhenItRefuses(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o777); err != nil { // open to others: the state directory under it can never be private enough
		t.Fatal(err)
	}
	dir := filepath.Join(parent, "state")
	if err := PreflightJoined(dir); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("%v", err)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Fatal("the directory it made stayed")
	}
	// a directory that was there before is never removed
	pre := filepath.Join(parent, "mine")
	if err := os.Mkdir(pre, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := PreflightJoined(pre); !errors.Is(err, ErrJoinedFile) {
		t.Fatalf("%v", err)
	}
	if _, err := os.Lstat(pre); err != nil {
		t.Fatal("a directory that was there is gone")
	}
}
