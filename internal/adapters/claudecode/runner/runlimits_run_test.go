package runner

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// RUN-ANSWERS (#3019): the limits a run names are the limits OF THAT RUN: the session's own, or the lower ones named for the one prompt; and a lower time really ends it.

func (h *harness) sendJob(n int, key string, turns, minutes int) execution.Execution {
	h.t.Helper()
	x, _, err := h.ex.Send(context.Background(), Request{Session: h.sessions[n-1].ID, Prompt: "p", Key: key, Principal: "tester", MaxTurns: turns, MaxMinutes: minutes})
	if err != nil {
		h.t.Fatalf("send: %v", err)
	}
	return x
}

func TestTheStatusOfARunNamesTheLimitsOfThatRunTheLowerOnesIncluded(t *testing.T) {
	for _, c := range []struct {
		name           string
		turns, minutes int // named for the job
		wantT, wantM   int
	}{
		{"nothing named: the session's own", 0, 0, 20, 180},
		{"a lower time", 0, 20, 20, 20},
		{"a lower number of turns", 5, 0, 5, 180},
		{"both lower", 5, 20, 5, 20},
		{"named as the session's own", 20, 180, 20, 180},
	} {
		h := newHarness(t, func(cfg *Config, _ *claudecode.StoreConfig) { cfg.MaxTurns, cfg.RunMax = 20, 180*time.Minute })
		x := h.sendJob(1, "key-run-limits-0001", c.turns, c.minutes)
		ch := h.next(1)
		ch.emit(h.initLine(1))
		for i := 0; i < 100; i++ { // the child is attached once the machine says running
			if y, _ := h.ex.Get(x.ID); y.State == "running" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		y, err := h.ex.Get(x.ID)
		if err != nil || y.Limits == nil || y.Limits.MaxTurns != c.wantT || y.Limits.MaxMinutes != c.wantM {
			t.Errorf("%s: limits %+v (want %d turns, %d minutes) %v", c.name, y.Limits, c.wantT, c.wantM, err)
		}
		ch.emit(h.resultLine(1, nil))
		ch.finish(Exit{Code: 0})
		if z := h.wait(x.ID); z.Limits == nil || z.Limits.MaxTurns != c.wantT || z.Limits.MaxMinutes != c.wantM {
			t.Errorf("%s: the finished run says %+v", c.name, z.Limits)
		}
	}
}

// A minute named for the job is a minute of the job: with the minute made short, the run ends by its own time while the session's limit is far away, and a run with no time named is still going.
func TestALowerTimeNamedForOneJobReallyEndsTheRun(t *testing.T) {
	old := jobMinute
	jobMinute = 40 * time.Millisecond
	t.Cleanup(func() { jobMinute = old })
	h := newHarness(t, func(cfg *Config, _ *claudecode.StoreConfig) { cfg.RunMax = time.Hour })
	x := h.sendJob(1, "key-job-minute-0001", 0, 1)
	c := h.next(1)
	c.emit(h.initLine(1))
	if !c.gotSignal(SigInt) {
		t.Fatal("the job's own time did not interrupt the run")
	}
	if y := h.wait(x.ID); y.State != "unknown" || y.StopReason != "limit_time" {
		t.Fatalf("%q %q", y.State, y.StopReason)
	}
	// the same session, no time named: the cap is the session's, an hour away
	h2 := newHarness(t, func(cfg *Config, _ *claudecode.StoreConfig) { cfg.RunMax = time.Hour })
	x2 := h2.sendJob(1, "key-job-minute-0002", 0, 0)
	c2 := h2.next(1)
	c2.emit(h2.initLine(1))
	time.Sleep(300 * time.Millisecond)
	if y, _ := h2.ex.Get(x2.ID); y.State != "running" {
		t.Fatalf("a run with no time named ended: %q", y.State)
	}
}
