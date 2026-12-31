package claudecode

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// FIX-2841 (task #2854, D's P2-1 of #2850): the lookup of an execution id the memory does not hold never reads every session's history again and again under the store's lock. An index
// execution -> session is built from each session once (at most a bounded number of sessions per call) and kept current by BeginTurn.

func idxUUID(n int) string { return fmt.Sprintf("1234abcd-1234-4abc-8abc-%012d", n) }

func writeTurn(t *testing.T, s *Store, uuid, exec string) {
	t.Helper()
	if err := s.BeginTurn(uuid, exec, TurnStart{Prompt: "p", Principal: "operator", KeyHashPrefix: "ab12cd34"}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndTurn(uuid, exec, TurnEnd{State: "completed", Row: "3"}); err != nil {
		t.Fatal(err)
	}
}

func reopen(t *testing.T, dir string, cfg StoreConfig) *Store {
	t.Helper()
	s, err := OpenStore(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFindExecutionReadsEachSessionOnceNotOncePerCall(t *testing.T) {
	s, dir := newStore(t, nil)
	var uuids []string
	for i := 0; i < 5; i++ {
		u := idxUUID(i)
		uuids = append(uuids, u)
		writeTurn(t, s, u, fmt.Sprintf("exec-%d", i))
	}
	s2 := reopen(t, dir, DefaultStoreConfig()) // a restart: the index is empty, the records are on disk
	if f := s2.FindExecution("exec-3", uuids); !f.Found || f.Session != idxUUID(3) {
		t.Fatalf("found %+v", f)
	}
	before := s2.readCount()
	for i := 0; i < 50; i++ { // an id that exists nowhere, asked again and again
		if f := s2.FindExecution(fmt.Sprintf("nope-%d", i), uuids); f.Found || f.More {
			t.Fatalf("call %d: %+v", i, f)
		}
	}
	after := s2.readCount()
	if after-before > len(uuids) {
		t.Errorf("50 misses read %d sessions: not once each", after-before)
	}
	if again := s2.readCount(); func() int { s2.FindExecution("nope-x", uuids); return s2.readCount() - again }() != 0 {
		t.Error("a miss after every session was read reads again")
	}
}

func TestFindExecutionReadsAtMostABoundedNumberOfSessionsPerCall(t *testing.T) {
	s, dir := newStore(t, nil)
	var uuids []string
	for i := 0; i < maxIndexScanPerCall+5; i++ {
		u := idxUUID(i)
		uuids = append(uuids, u)
		writeTurn(t, s, u, fmt.Sprintf("exec-%d", i))
	}
	s2 := reopen(t, dir, DefaultStoreConfig())
	f := s2.FindExecution("nope", uuids)
	if f.Found || !f.More {
		t.Fatalf("first call %+v: want More", f)
	}
	if n := s2.readCount(); n != maxIndexScanPerCall {
		t.Errorf("read %d sessions in one call, bound %d", n, maxIndexScanPerCall)
	}
	if f := s2.FindExecution("nope", uuids); f.More || f.Found {
		t.Errorf("second call %+v: the rest was read, nothing found", f)
	}
	if f := s2.FindExecution(fmt.Sprintf("exec-%d", maxIndexScanPerCall+4), uuids); !f.Found {
		t.Errorf("a run of the last session not found: %+v", f)
	}
}

func TestFindExecutionSeesATurnBegunAfterTheSessionWasRead(t *testing.T) {
	s, dir := newStore(t, nil)
	u := idxUUID(1)
	writeTurn(t, s, u, "exec-old")
	s2 := reopen(t, dir, DefaultStoreConfig())
	if f := s2.FindExecution("exec-old", []string{u}); !f.Found {
		t.Fatal("old")
	}
	writeTurn(t, s2, u, "exec-new") // the session is read already: the live turn is indexed by BeginTurn, not by a rescan
	n := s2.readCount()
	if f := s2.FindExecution("exec-new", []string{u}); !f.Found || f.Session != u || s2.readCount() != n {
		t.Errorf("new run %+v, reads %d -> %d", f, n, s2.readCount())
	}
}

func TestFindExecutionSaysADamagedSessionAndStillUsesItsRecordsBeforeTheDamage(t *testing.T) {
	s, dir := newStore(t, nil)
	good, bad := idxUUID(1), idxUUID(2)
	writeTurn(t, s, good, "exec-good")
	writeTurn(t, s, bad, "exec-before")
	p := filepath.Join(dir, segName(bad, 1))
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, []byte("{not json}\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := reopen(t, dir, DefaultStoreConfig())
	if f := s2.FindExecution("exec-before", []string{good, bad}); !f.Found || f.Session != bad {
		t.Errorf("a record before the damage not found: %+v", f)
	}
	if f := s2.FindExecution("exec-lost", []string{good, bad}); f.Found || !f.Damaged {
		t.Errorf("not found in a damaged store must say damaged: %+v", f)
	}
	if f := s2.FindExecution("exec-lost", []string{good}); f.Damaged {
		t.Errorf("a store of good sessions only is not damaged: %+v", f)
	}
}

func TestFindExecutionDoesNotHoldBeginTurnBehindAMissOverManySessions(t *testing.T) {
	s, dir := newStore(t, nil)
	var uuids []string
	for i := 0; i < 12; i++ {
		u := idxUUID(i)
		uuids = append(uuids, u)
		writeTurn(t, s, u, fmt.Sprintf("exec-%d", i))
	}
	s2 := reopen(t, dir, DefaultStoreConfig())
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			s2.FindExecution(fmt.Sprintf("miss-%d", i), uuids)
		}
	}()
	time.Sleep(5 * time.Millisecond)
	if err := s2.BeginTurn(idxUUID(99), "live-1", TurnStart{Prompt: "p", Principal: "operator", KeyHashPrefix: "ab12cd34"}); err != nil {
		t.Fatal(err)
	}
	close(stop)
	wg.Wait()
	if err := s2.EndTurn(idxUUID(99), "live-1", TurnEnd{State: "completed", Row: "3"}); err != nil {
		t.Fatal(err)
	}
	if f := s2.FindExecution("live-1", append(uuids, idxUUID(99))); !f.Found {
		t.Errorf("%+v", f)
	}
}

// FIX-2841-2 (#2892, D's P2-1 of #2873): a session whose history cannot be read at all costs ONE read, never blocks the sessions after it.
func TestAnUnreadableSessionIsReadOnceAndNeverStallsTheOthers(t *testing.T) {
	s, dir := newStore(t, nil)
	var uuids []string
	for i := 0; i < 40; i++ {
		u := idxUUID(i)
		uuids = append(uuids, u)
		writeTurn(t, s, u, fmt.Sprintf("exec-%d", i))
	}
	bad := filepath.Join(dir, segName(uuids[0], 1))
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o600) })
	if f, err := os.ReadFile(bad); err == nil {
		t.Skipf("this user reads a mode 0 file (%d bytes): the fault cannot be made", len(f))
	}
	s2 := reopen(t, dir, DefaultStoreConfig())
	var f FoundExecution
	for i := 0; i < 5 && !f.Found; i++ { // each call reads at most the budget; the unreadable one counts once
		f = s2.FindExecution("exec-39", uuids)
	}
	if !f.Found || f.Session != uuids[39] {
		t.Fatalf("exec-39 not found behind an unreadable session: %+v", f)
	}
	if n := s2.readCount(); n > len(uuids) {
		t.Errorf("%d reads for %d sessions: the unreadable one was read again", n, len(uuids))
	}
	if f := s2.FindExecution("exec-nowhere", uuids); f.Found || f.More || !f.Damaged {
		t.Errorf("a miss must be final and say damaged: %+v", f)
	}
	n := s2.readCount()
	s2.FindExecution("exec-nowhere-2", uuids)
	if s2.readCount() != n {
		t.Error("a later miss read a session again")
	}
	if f := s2.FindExecution("exec-1", uuids); !f.Found {
		t.Errorf("a session after the unreadable one is not found: %+v", f)
	}
	if f := s2.FindExecution("exec-0", uuids); f.Found || !f.Damaged {
		t.Errorf("the unreadable session's own run: %+v", f)
	}
}

// the index cap is real: past it no more are added (and the answer is a plain miss)
func TestTheIndexStopsAtItsCap(t *testing.T) {
	s, dir := newStore(t, nil)
	var uuids []string
	for i := 0; i < 6; i++ {
		u := idxUUID(i)
		uuids = append(uuids, u)
		writeTurn(t, s, u, fmt.Sprintf("exec-%d", i))
	}
	s2 := reopen(t, dir, DefaultStoreConfig())
	s2.idxMax = 3
	var found int
	for i := 0; i < 6; i++ {
		if f := s2.FindExecution(fmt.Sprintf("exec-%d", i), uuids); f.Found {
			found++
		}
	}
	if found != 3 {
		t.Errorf("%d of 6 found with a cap of 3", found)
	}
	s2.mu.Lock()
	n := len(s2.idx.at)
	s2.mu.Unlock()
	if n != 3 {
		t.Errorf("the index holds %d entries, cap 3", n)
	}
	s2.mu.Lock()
	s2.idxMax = 0
	s2.mu.Unlock()
	if s3 := reopen(t, dir, DefaultStoreConfig()); func() int {
		s3.FindExecution("exec-5", uuids)
		s3.mu.Lock()
		defer s3.mu.Unlock()
		return len(s3.idx.at)
	}() != 6 {
		t.Error("the default cap is lower than 6")
	}
}
