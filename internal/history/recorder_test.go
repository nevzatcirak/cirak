package history

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestTheRecorderWritesEverythingItWasGivenBeforeItCloses(t *testing.T) {
	s, _ := open(t)
	r := StartRecorder(s)
	for i := 0; i < 100; i++ {
		r.Record(entry(t0.Add(time.Duration(i)*time.Second), fmt.Sprintf("exe_%d", i), "running"))
	}
	r.Close()
	res, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(res.Entries) != 100 {
		t.Fatalf("%d entries", len(res.Entries))
	}
	r.Record(entry(t0, "exe_late", "running")) // after Close: ignored, no panic
	r.Close()                                  // twice: fine
}

func TestAFullStoreNeverBlocksOrPanicsTheCaller(t *testing.T) {
	s, _ := open(t)
	s.MaxDayBytes = 300
	r := StartRecorder(s)
	done := make(chan struct{})
	go func() {
		for i := 0; i < 5000; i++ {
			r.Record(entry(t0.Add(time.Duration(i)*time.Millisecond), fmt.Sprintf("exe_%d", i), "running"))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Record blocked")
	}
	r.Close()
}

func TestABrokenStoreNeverBlocksTheCaller(t *testing.T) {
	s, dir := open(t)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	r := StartRecorder(s)
	for i := 0; i < 1000; i++ {
		r.Record(entry(t0, fmt.Sprintf("exe_%d", i), "running"))
	}
	r.Close()
}

func TestWhatTheQueueDroppedIsAGapTheReadingNames(t *testing.T) {
	s, _ := open(t)
	r := &Recorder{st: s, ch: make(chan Entry, 1), done: make(chan struct{}), stop: make(chan struct{})}
	// no writer yet: the queue holds one entry and the rest are dropped
	for i := 0; i < 5; i++ {
		r.Record(entry(t0, fmt.Sprintf("exe_%d", i), "running"))
	}
	if r.Dropped() != 4 {
		t.Fatalf("dropped %d", r.Dropped())
	}
	r.pruneEvery = time.Hour
	go r.loop()
	r.Close()
	res, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(res.Entries) != 1 {
		t.Fatalf("%+v", res.Entries)
	}
	// the gap is pending in memory until a later write puts it on record
	if err := s.Append(entry(t0.Add(time.Second), "exe_next", "completed")); err != nil {
		t.Fatal(err)
	}
	res, _ = s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(res.Gaps) != 1 || res.Gaps[0].Why != "busy" {
		t.Fatalf("gaps %+v", res.Gaps)
	}
}

func TestTheWriterPrunesOldDaysOnItsOwnClock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(dir, time.Now().UTC().AddDate(0, 0, -100).Format("2006-01-02")+".jsonl")
	if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := startRecorder(s, 10*time.Millisecond)
	defer r.Close()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(old); err != nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the old day was not removed by the daily prune")
}

func TestManyWritersAndAClose(t *testing.T) {
	s, _ := open(t)
	r := StartRecorder(s)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				r.Record(entry(t0.Add(time.Duration(i)*time.Second), fmt.Sprintf("exe_%d_%d", g, i), "running"))
			}
		}(g)
	}
	wg.Wait()
	r.Close()
}

func TestDropsThatCameAfterTheLastWriteAreStillANotedGapAtClose(t *testing.T) {
	s, _ := open(t)
	r := &Recorder{st: s, ch: make(chan Entry), done: make(chan struct{}), stop: make(chan struct{}), pruneEvery: time.Hour}
	close(r.ch)
	r.drops.Store(3)
	r.first.Store(t0.UnixNano())
	r.loop()
	if err := s.Append(entry(t0.Add(time.Second), "exe_1", "completed")); err != nil {
		t.Fatal(err)
	}
	res, _ := s.Read(t0.Add(-time.Hour), t0.Add(time.Hour), "")
	if len(res.Gaps) != 1 || res.Gaps[0].Why != "busy" {
		t.Fatalf("gaps %+v", res.Gaps)
	}
}
